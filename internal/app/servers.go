package app

import (
	"errors"
	"fmt"
	"slices"

	"github.com/zki/vless-client/internal/vless"
)

// AddServer parses link, appends it, and (if it is the first) selects it. An
// http(s) URL is added as a subscription instead.
func (s *Service) AddServer(link string) error {
	if isSubscriptionURL(link) {
		return s.AddSubscription(link)
	}
	cfg, err := vless.ParseLink(link)
	if err != nil {
		return fmt.Errorf("parse link: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prevServers := append([]*vless.ServerConfig(nil), s.state.Servers...)
	prevActive := s.state.ActiveServer
	s.state.Servers = append(s.state.Servers, cfg)
	if s.state.ActiveServer < 0 {
		s.state.ActiveServer = 0
	}
	if err := s.persist(); err != nil {
		s.state.Servers = prevServers
		s.state.ActiveServer = prevActive
		return err
	}
	s.emitState()
	return nil
}

// RemoveServer deletes the server at index and keeps ActiveServer valid.
func (s *Service) RemoveServer(index int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.state.Servers) {
		return fmt.Errorf("server index %d out of range", index)
	}
	// The running session would keep using a server that no longer exists.
	if s.connector != nil && slices.Contains(s.sessionServers(), s.state.Servers[index]) {
		return fmt.Errorf("сервер используется — сначала отключитесь")
	}
	prevServers := append([]*vless.ServerConfig(nil), s.state.Servers...)
	prevActive := s.state.ActiveServer
	s.state.Servers = append(s.state.Servers[:index], s.state.Servers[index+1:]...)
	switch {
	case len(s.state.Servers) == 0:
		s.state.ActiveServer = -1
	case s.state.ActiveServer > index:
		s.state.ActiveServer--
	case s.state.ActiveServer == index:
		s.state.ActiveServer = 0
	}
	if err := s.persist(); err != nil {
		s.state.Servers = prevServers
		s.state.ActiveServer = prevActive
		return err
	}
	s.emitState()
	return nil
}

// SetActiveServer selects the active server by index. When connected, the
// session is restarted on the newly selected server.
func (s *Service) SetActiveServer(index int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.state.Servers) {
		return fmt.Errorf("server index %d out of range", index)
	}
	prev, prevAuto := s.state.ActiveServer, s.state.ActiveAuto
	s.state.ActiveServer, s.state.ActiveAuto = index, ""
	if err := s.persist(); err != nil {
		s.state.ActiveServer, s.state.ActiveAuto = prev, prevAuto
		return err
	}
	s.emitState()
	// Switch a live session over; otherwise the UI shows the new server as
	// active while traffic still flows through the old one.
	if index != prev || prevAuto != "" {
		return s.reconnectLocked()
	}
	return nil
}

// SetAuto balances over the servers of subscription subID ("" turns auto
// off and returns to the single active server). A live session is restarted.
func (s *Service) SetAuto(subID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if subID != "" {
		if s.findSub(subID) == nil {
			return errors.New("подписка не найдена")
		}
		n := 0
		for _, sv := range s.state.Servers {
			if sv.SubID == subID {
				n++
			}
		}
		if n < 2 {
			return errors.New("Авто доступно для подписки с несколькими серверами")
		}
	}
	prev := s.state.ActiveAuto
	if subID == prev {
		return nil
	}
	s.state.ActiveAuto = subID
	if err := s.persist(); err != nil {
		s.state.ActiveAuto = prev
		return err
	}
	s.emitState()
	return s.reconnectLocked()
}
