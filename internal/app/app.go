package app

import (
	"sync"
	"time"

	"github.com/zki/vless-client/internal/logbus"
	"github.com/zki/vless-client/internal/store"
	"github.com/zki/vless-client/internal/tgproxy"
)

// Service is the GUI-facing application service.
type Service struct {
	deps Deps
	bus  *logbus.Bus

	mu        sync.Mutex
	state     *store.State
	conn      ConnState
	lastError string
	connector Connector
	tailStop  func() // cancels the log tailer goroutine; nil when not tailing

	netWatchStop     func()        // cancels the network-change watcher; nil when idle
	netWatchInterval time.Duration // poll period; zero means defaultNetWatchInterval

	health      HealthDTO
	vpnProxy    string        // SOCKS URL that always exits through the VPN; "" = none
	connectedAt time.Time     // zero when not connected
	session     uint64        // bumped by stopHealth; stale check results are dropped
	healthStop  func()        // nil when no checks run
	healthKick  chan struct{} // CheckHealth wakes the checker

	tg         *tgproxy.Proxy // local Telegram proxy; nil when not listening
	tgSeen     bool           // Telegram connected during the last session
	tgPortBusy bool           // the saved port could not be opened

	connSubs   map[int]func(ConnState) // conn-state fan-out (tray)
	connNextID int
}

// New constructs the service, loading persisted state (or defaults).
func New(d Deps) (*Service, error) {
	st, err := store.Load(d.StatePath)
	if err != nil {
		return nil, err
	}
	// Coerce an unsupported TUN mode to proxy. Not written here, but the next
	// settings save persists it.
	if st.Settings.Mode == store.ModeTUN && d.TUNSupported != nil && !d.TUNSupported() {
		st.Settings.Mode = store.ModeProxy
	}
	s := &Service{
		deps:     d,
		bus:      logbus.New(2000),
		state:    st,
		conn:     ConnDisconnected,
		connSubs: map[int]func(ConnState){},
	}
	if st.RecoveredFrom != "" {
		// Otherwise the servers just "disappear" with no explanation.
		s.lastError = "Файл настроек был повреждён и сброшен. Копия сохранена: " + st.RecoveredFrom
		s.bus.Append("warning: state file was corrupt and has been reset; backup: " + st.RecoveredFrom)
	}
	return s, nil
}

// snapshot builds a StateDTO. Caller must hold s.mu.
func (s *Service) snapshot() StateDTO {
	servers := make([]ServerDTO, 0, len(s.state.Servers))
	for _, sv := range s.state.Servers {
		servers = append(servers, serverDTO(sv))
	}
	subs := make([]SubscriptionDTO, 0, len(s.state.Subscriptions))
	for _, sub := range s.state.Subscriptions {
		subs = append(subs, subscriptionDTO(sub))
	}
	return StateDTO{
		Servers:       servers,
		Subscriptions: subs,
		ActiveServer:  s.state.ActiveServer,
		ActiveAuto:    s.state.ActiveAuto,
		Profile:       profileDTO(s.state.Profile),
		Settings:      settingsDTO(s.state.Settings),
		AppMode:       string(s.state.AppMode),
		Telegram:      s.telegramDTO(),
		Conn:          string(s.conn),
		LastError:     s.lastError,
		Health:        s.health,
		Caps: CapsDTO{
			OS:                  s.deps.OS,
			Version:             s.deps.Version,
			TUNSupported:        s.tunSupported(),
			KillSwitchSupported: s.killSwitchSupported(),
			Elevated:            s.elevated(),
			AutostartSupported:  s.autostartSupported(),
		},
	}
}

// GetState returns the current state snapshot.
func (s *Service) GetState() StateDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot()
}

// VPNProxy returns a local SOCKS URL whose traffic always goes through the VPN,
// or "" when not connected. It carries a password: do not log it.
func (s *Service) VPNProxy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.vpnProxy
}

// emitState pushes the current snapshot to the frontend. Caller must hold s.mu.
func (s *Service) emitState() {
	if s.deps.Emitter != nil {
		s.deps.Emitter.Emit("state", s.snapshot())
	}
}

// persist writes state to disk. Caller must hold s.mu.
func (s *Service) persist() error {
	return store.Save(s.deps.StatePath, s.state)
}

// Persist writes the current state to disk, acquiring the lock itself. Used by
// the GUI before an elevated restart so the new instance loads the latest state.
func (s *Service) Persist() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persist()
}

// SubscribeConn registers fn to receive connection-state changes. fn is called
// once immediately with the current state (without s.mu held), then on every
// subsequent change while s.mu is held. The returned function unsubscribes.
// Because change delivery happens under s.mu, fn must not block or call back
// into the Service.
func (s *Service) SubscribeConn(fn func(ConnState)) (cancel func()) {
	s.mu.Lock()
	id := s.connNextID
	s.connNextID++
	s.connSubs[id] = fn
	cur := s.conn
	s.mu.Unlock()
	fn(cur)
	return func() {
		s.mu.Lock()
		delete(s.connSubs, id)
		s.mu.Unlock()
	}
}

// notifyConn delivers the current state to conn subscribers. Caller must hold s.mu.
func (s *Service) notifyConn() {
	for _, fn := range s.connSubs {
		fn(s.conn)
	}
}
