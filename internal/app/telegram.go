package app

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"github.com/zki/vless-client/internal/store"
	"github.com/zki/vless-client/internal/tgproxy"
	"github.com/zki/vless-client/internal/xrayconf"
)

// tgDefaultPort is tried first when the proxy is set up. A var for tests.
var tgDefaultPort = 1443

// telegramSession is the Connector of the Telegram mode. The proxy itself lives
// in Service.tg, because a VPN session runs it too.
type telegramSession struct{}

func (telegramSession) Start() error { return nil }
func (telegramSession) Stop() error  { return nil }

// vpnInUse reports whether a VPN session holds the active server. Caller holds
// s.mu.
func (s *Service) vpnInUse() bool {
	_, telegram := s.connector.(telegramSession)
	return s.connector != nil && !telegram
}

// connectTelegramLocked turns the Telegram mode on. Caller holds s.mu.
func (s *Service) connectTelegramLocked() error {
	s.setConn(ConnConnecting, "")
	if err := s.startTelegram(s.deps.TelegramDial); err != nil {
		if s.tgPortBusy {
			err = fmt.Errorf("Порт %d недоступен", s.state.Telegram.Port)
		}
		s.setConn(ConnError, err.Error())
		return err
	}
	s.connector = telegramSession{}
	s.bus.Append("connected: Telegram without VPN")
	if check := s.deps.TelegramCheck; check != nil {
		s.startHealth(func(string) (time.Duration, error) { return check() }, "")
	}
	s.connectedAt = time.Now()
	s.setConn(ConnConnected, "")
	return nil
}

// startTelegramViaVPN keeps a Telegram that was set up in Telegram mode working
// during a VPN session: its traffic enters the session's SOCKS inbound, where
// the user's routing rules apply. It never dials directly. Failing is not fatal
// for the VPN. Caller holds s.mu.
func (s *Service) startTelegramViaVPN(cc ConnConfig) {
	if !s.state.Telegram.Linked {
		return
	}
	var auth *proxy.Auth
	if cc.SocksPassword != "" {
		auth = &proxy.Auth{User: xrayconf.SocksUser, Password: cc.SocksPassword}
	}
	d, err := proxy.SOCKS5("tcp", fmt.Sprintf("%s:%d", cc.SocksHost, cc.SocksPort), auth, &net.Dialer{})
	if err == nil {
		err = s.startTelegram(d.(proxy.ContextDialer).DialContext)
	}
	if err != nil {
		s.bus.Append("warning: Telegram proxy is off: " + oneLine(err))
	}
}

// startTelegram opens the proxy, choosing its secret and port on first use.
// Caller holds s.mu.
func (s *Service) startTelegram(dial tgproxy.DialFunc) error {
	saved := &s.state.Telegram
	prev := *saved
	secret, err := hex.DecodeString(saved.Secret)
	if err != nil || len(secret) != 16 {
		secret = tgproxy.NewSecret()
		saved.Secret = hex.EncodeToString(secret)
	}
	if saved.Port < 0 || saved.Port > 65535 {
		saved.Port = 0
	}

	var p *tgproxy.Proxy
	cfg := tgproxy.Config{
		Port:   saved.Port,
		Secret: secret,
		Dial:   dial,
		Logf: func(format string, args ...any) {
			s.bus.Append("warning: " + strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", "; "))
		},
		// On its own goroutine: stopTelegram waits for the proxy under s.mu.
		OnChange: func() { go s.telegramChanged(&p) },
	}
	first := saved.Port == 0
	if first {
		cfg.Port = tgDefaultPort
	}
	p, err = tgproxy.Start(cfg)
	if err != nil && first {
		cfg.Port = 0
		p, err = tgproxy.Start(cfg)
	}
	if err != nil {
		*saved = prev
		s.tgPortBusy = true
		s.bus.Append("error: Telegram proxy: " + err.Error())
		return err
	}
	saved.Port = p.Port()
	if *saved != prev {
		if err := s.persist(); err != nil {
			*saved = prev
			p.Stop()
			return fmt.Errorf("сохранение настроек: %w", err)
		}
	}
	s.tg = p
	return nil
}

// stopTelegram closes the proxy. Caller holds s.mu.
func (s *Service) stopTelegram() {
	if s.tg != nil {
		s.tg.Stop()
		s.tg = nil
	}
}

// telegramChanged runs when Telegram connects to or leaves the proxy. p is only
// read under s.mu, which startTelegram's caller holds until it is set.
func (s *Service) telegramChanged(p **tgproxy.Proxy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if *p == nil || s.tg != *p {
		return // an earlier session
	}
	s.tgSeen = true
	if !s.state.Telegram.Linked {
		s.state.Telegram.Linked = true
		if err := s.persist(); err != nil {
			s.bus.Append("error: save state: " + err.Error())
		}
	}
	s.emitState()
	// Connected() turns false only some time after the last client left.
	time.AfterFunc(tgproxy.ConnectedGrace+time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.tg == *p {
			s.emitState()
		}
	})
}

func (s *Service) telegramDTO() TelegramDTO {
	return TelegramDTO{
		Connected:    s.tg != nil && s.tg.Connected(),
		WasConnected: s.tgSeen,
		PortBusy:     s.tgPortBusy,
		Port:         s.state.Telegram.Port,
	}
}

// SetAppMode chooses what the power button turns on.
func (s *Service) SetAppMode(mode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != ConnDisconnected && s.conn != ConnError {
		return errors.New("Сначала отключитесь")
	}
	return s.setAppMode(store.AppMode(mode))
}

// setAppMode saves the mode of an idle service. Caller holds s.mu.
func (s *Service) setAppMode(mode store.AppMode) error {
	if mode != store.AppVPN && mode != store.AppTelegram {
		return fmt.Errorf("неизвестный режим: %q", mode)
	}
	if mode == s.state.AppMode {
		return nil
	}
	prev := s.state.AppMode
	s.state.AppMode = mode
	if err := s.persist(); err != nil {
		s.state.AppMode = prev
		return err
	}
	s.tgSeen, s.tgPortBusy = false, false
	if s.connector == nil { // else a failed cleanup: its error must stay visible
		s.setConn(ConnDisconnected, "")
	}
	s.emitState()
	return nil
}

// UseTelegram leaves a VPN that does not work for the Telegram mode. When the
// VPN cannot be taken down cleanly the mode stays as it was.
func (s *Service) UseTelegram() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.AppMode != store.AppTelegram {
		if err := s.disconnectLocked(); err != nil {
			return err
		}
		if err := s.setAppMode(store.AppTelegram); err != nil {
			return err
		}
	}
	if s.conn == ConnConnected {
		return nil
	}
	return s.connectLocked()
}

// ChangeTelegramPort moves the proxy to a free port and turns the mode on.
// Telegram has to be set up again with the new link.
func (s *Service) ChangeTelegramPort() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.AppMode != store.AppTelegram || s.conn == ConnConnected {
		return errors.New("Сначала отключитесь")
	}
	port, err := freeTCPPort()
	if err != nil {
		return err
	}
	prev := s.state.Telegram
	s.state.Telegram.Port, s.state.Telegram.Linked = port, false
	if err := s.persist(); err != nil {
		s.state.Telegram = prev
		return err
	}
	return s.connectLocked()
}

// TelegramLink returns the tg:// link that sets the proxy up, or "" before the
// first start. It holds the secret: do not log it.
func (s *Service) TelegramLink() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	secret, err := hex.DecodeString(s.state.Telegram.Secret)
	if err != nil || len(secret) != 16 || s.state.Telegram.Port == 0 {
		return ""
	}
	return tgproxy.Link(s.state.Telegram.Port, secret)
}

// CheckTelegram probes the data center that serves most accounts.
func CheckTelegram() (time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return tgproxy.Probe(ctx, nil, 2, false)
}

func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", "; ") }
