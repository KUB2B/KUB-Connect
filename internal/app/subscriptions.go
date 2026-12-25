package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/zki/vless-client/internal/store"
	"github.com/zki/vless-client/internal/subscription"
	"github.com/zki/vless-client/internal/vless"
)

// subMinAge: a subscription fetched this recently is skipped, so a
// connect → refresh → reconnect chain doesn't hit the panel twice in a row.
const subMinAge = time.Minute

// isSubscriptionURL reports whether input should be treated as a subscription
// rather than a share link.
func isSubscriptionURL(input string) bool {
	l := strings.ToLower(strings.TrimSpace(input))
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// subHost is the part of a subscription URL safe to show and log: the URL
// itself carries the access token.
func subHost(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "подписка"
}

func newSubID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) fetchSub(raw string) (*subscription.Result, error) {
	res, err := subscription.Fetch(context.Background(), raw, s.deps.Version, "")
	if err == nil {
		return res, nil
	}
	// The panel may be blocked on this network but reachable through the VPN.
	if proxy := s.VPNProxy(); proxy != "" {
		if viaVPN, verr := subscription.Fetch(context.Background(), raw, s.deps.Version, proxy); verr == nil {
			s.bus.Append(fmt.Sprintf("info: subscription %s fetched through the VPN", subHost(raw)))
			return viaVPN, nil
		}
	}
	return nil, err
}

// AddSubscription downloads the subscription first and saves it only on
// success, so a bad URL leaves no trace.
func (s *Service) AddSubscription(raw string) error {
	raw = strings.TrimSpace(raw)
	s.mu.Lock()
	for _, sub := range s.state.Subscriptions {
		if sub.URL == raw {
			s.mu.Unlock()
			return errors.New("эта подписка уже добавлена")
		}
	}
	s.mu.Unlock()

	res, err := s.fetchSub(raw) // network I/O outside s.mu
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := &store.Subscription{ID: newSubID(), URL: raw}
	return s.applyLocked(sub, res, true)
}

// RefreshSubscription re-downloads one subscription. On failure the current
// servers are kept and the error is recorded on the subscription.
func (s *Service) RefreshSubscription(id string) error {
	s.mu.Lock()
	sub := s.findSub(id)
	if sub == nil {
		s.mu.Unlock()
		return errors.New("подписка не найдена")
	}
	raw := sub.URL
	s.mu.Unlock()

	res, ferr := s.fetchSub(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	sub = s.findSub(id) // may have been removed while fetching
	if sub == nil {
		return errors.New("подписка удалена")
	}
	if ferr != nil {
		s.bus.Append(fmt.Sprintf("warning: subscription %s refresh failed: %v", subHost(raw), ferr))
		prev := sub.LastError
		sub.LastError = ferr.Error()
		if err := s.persist(); err != nil {
			sub.LastError = prev
		}
		s.emitState()
		return ferr
	}
	return s.applyLocked(sub, res, false)
}

// RefreshStale re-downloads every subscription not fetched within subMinAge
// of now — called at startup, after each connect and periodically, so the
// user never has to refresh by hand. Errors are recorded on the
// subscriptions, not returned.
func (s *Service) RefreshStale(now time.Time) {
	s.mu.Lock()
	var due []string
	for _, sub := range s.state.Subscriptions {
		if now.Sub(sub.UpdatedAt) >= subMinAge {
			due = append(due, sub.ID)
		}
	}
	s.mu.Unlock()
	for _, id := range due {
		_ = s.RefreshSubscription(id)
	}
}

// RemoveSubscription deletes a subscription and all its servers.
func (s *Service) RemoveSubscription(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findSub(id) == nil {
		return errors.New("подписка не найдена")
	}
	active := s.activeServer()
	inUse := slices.ContainsFunc(s.sessionServers(), func(sv *vless.ServerConfig) bool { return sv.SubID == id })
	if inUse && s.connector != nil {
		return fmt.Errorf("сервер используется — сначала отключитесь")
	}
	prevServers, prevSubs, prevActive, prevAuto := s.state.Servers, s.state.Subscriptions, s.state.ActiveServer, s.state.ActiveAuto
	if s.state.ActiveAuto == id {
		s.state.ActiveAuto = ""
	}

	var subs []*store.Subscription
	for _, sub := range s.state.Subscriptions {
		if sub.ID != id {
			subs = append(subs, sub)
		}
	}
	var servers []*vless.ServerConfig
	for _, sv := range s.state.Servers {
		if sv.SubID != id {
			servers = append(servers, sv)
		}
	}
	s.state.Subscriptions, s.state.Servers = subs, servers
	s.state.ActiveServer = indexOf(servers, active)
	if s.state.ActiveServer < 0 && len(servers) > 0 {
		s.state.ActiveServer = 0
	}
	if err := s.persist(); err != nil {
		s.state.Servers, s.state.Subscriptions, s.state.ActiveServer, s.state.ActiveAuto = prevServers, prevSubs, prevActive, prevAuto
		return err
	}
	s.emitState()
	return nil
}

// applyLocked replaces sub's servers with res and updates its metadata (adding
// sub to the state when isNew). The active server is tracked by identity; if
// it vanished from the subscription, the first new server takes its place and
// a live session is restarted on it. Caller holds s.mu.
func (s *Service) applyLocked(sub *store.Subscription, res *subscription.Result, isNew bool) error {
	prevServers, prevSubs, prevActive, prevAuto := s.state.Servers, s.state.Subscriptions, s.state.ActiveServer, s.state.ActiveAuto
	prevSub := *sub

	var oldSubServers []*vless.ServerConfig
	for _, sv := range s.state.Servers {
		if sv.SubID == sub.ID {
			oldSubServers = append(oldSubServers, sv)
		}
	}
	active := s.activeServer()
	for _, sv := range res.Servers {
		sv.SubID = sub.ID
	}

	// Rebuild the list: the subscription's servers go where its first old
	// server was (end of list if none), everything else keeps its order.
	servers := make([]*vless.ServerConfig, 0, len(s.state.Servers)+len(res.Servers))
	inserted := false
	for _, sv := range s.state.Servers {
		if sv.SubID != sub.ID {
			servers = append(servers, sv)
			continue
		}
		if !inserted {
			servers = append(servers, res.Servers...)
			inserted = true
		}
	}
	if !inserted {
		servers = append(servers, res.Servers...)
	}

	newActive := active
	switchActive := false
	if active != nil && active.SubID == sub.ID {
		newActive = matchServer(res.Servers, active)
		if newActive == nil {
			newActive = res.Servers[0]
			switchActive = true
		}
	}
	s.state.Servers = servers
	s.state.ActiveServer = indexOf(servers, newActive)
	if s.state.ActiveServer < 0 && len(servers) > 0 {
		s.state.ActiveServer = 0
	}

	sub.Name = res.Info.Title
	if sub.Name == "" {
		sub.Name = subHost(sub.URL)
	}
	sub.UpdatedAt = time.Now()
	sub.LastError = ""
	sub.Skipped = res.Skipped
	sub.Upload, sub.Download, sub.Total, sub.Expire = res.Info.Upload, res.Info.Download, res.Info.Total, res.Info.Expire
	sub.IntervalHours = int(res.Info.UpdateInterval / time.Hour)
	sub.SupportURL, sub.WebPageURL, sub.Announce = res.Info.SupportURL, res.Info.WebPageURL, res.Info.Announce
	if isNew {
		s.state.Subscriptions = append(append([]*store.Subscription(nil), s.state.Subscriptions...), sub)
	}
	// Like Hiddify: a new multi-server subscription is balanced right away.
	enableAuto := isNew && len(res.Servers) >= 2
	if enableAuto {
		s.state.ActiveAuto = sub.ID
		s.state.ActiveServer = indexOf(servers, res.Servers[0])
	}
	autoChanged := s.state.ActiveAuto == sub.ID && !sameSessions(oldSubServers, res.Servers)
	if s.state.ActiveAuto == sub.ID && len(res.Servers) < 2 {
		s.state.ActiveAuto = "" // nothing left to balance
		s.state.ActiveServer = indexOf(servers, res.Servers[0])
	}

	if err := s.persist(); err != nil {
		s.state.Servers, s.state.Subscriptions, s.state.ActiveServer, s.state.ActiveAuto = prevServers, prevSubs, prevActive, prevAuto
		*sub = prevSub
		return err
	}
	s.bus.Append(fmt.Sprintf("info: subscription %s: %d servers, %d skipped", subHost(sub.URL), len(res.Servers), res.Skipped))
	s.emitState()

	if autoChanged || (switchActive && s.state.ActiveAuto == "") {
		return s.reconnectLocked()
	}
	return nil
}

// sameSessions reports whether a live balanced session on a still fits b. The
// order matters: AutoStatus maps outbound proxy-<i> to the i-th server.
func sameSessions(a, b []*vless.ServerConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameConfig(sessionKey(a[i]), sessionKey(b[i])) {
			return false
		}
	}
	return true
}

// sessionKey drops what a refresh changes without making the running outbound
// stale: panels put the remaining traffic into the name, and 3x-ui picks a
// random sid/sni out of the server's list on every request.
// ponytail: a sid or sni really revoked on the server is not noticed until the
// next connect; restart on a failed health check if that ever happens.
func sessionKey(sv *vless.ServerConfig) *vless.ServerConfig {
	k := *sv
	k.Name = ""
	if k.Security == vless.SecurityReality {
		k.SNI, k.ShortID, k.SpiderX = "", "", ""
	}
	return &k
}

func (s *Service) findSub(id string) *store.Subscription {
	for _, sub := range s.state.Subscriptions {
		if sub.ID == id {
			return sub
		}
	}
	return nil
}

// activeServer returns the selected server or nil. Caller holds s.mu.
func (s *Service) activeServer() *vless.ServerConfig {
	i := s.state.ActiveServer
	if i < 0 || i >= len(s.state.Servers) {
		return nil
	}
	return s.state.Servers[i]
}

func indexOf(servers []*vless.ServerConfig, target *vless.ServerConfig) int {
	for i, sv := range servers {
		if sv == target {
			return i
		}
	}
	return -1
}

// matchServer finds target in a refreshed list: an identical config first
// (panels emit variants sharing Host+Port+UUID that differ in SNI/transport),
// else the same endpoint and identity. nil if none.
func matchServer(list []*vless.ServerConfig, target *vless.ServerConfig) *vless.ServerConfig {
	for _, sv := range list {
		if sameConfig(sv, target) {
			return sv
		}
	}
	for _, sv := range list {
		if sv.Host == target.Host && sv.Port == target.Port && sv.UUID == target.UUID {
			return sv
		}
	}
	return nil
}

func sameConfig(a, b *vless.ServerConfig) bool {
	x, y := *a, *b
	x.SubID, y.SubID = "", ""
	return reflect.DeepEqual(x, y)
}
