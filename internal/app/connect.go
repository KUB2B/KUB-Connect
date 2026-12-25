package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/zki/vless-client/internal/logbus"
	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/store"
	"github.com/zki/vless-client/internal/vless"
	"github.com/zki/vless-client/internal/xrayconf"
)

// tunRouteCIDRs is the set of whitelisted destination IP CIDRs: Telegram's
// published ranges (when enabled) plus the user's custom proxy IPs. Under the
// legacy selective host-route model these are the routes steered into the TUN
// (domain-based rules cannot be host-routed there); under full capture they
// only feed the kill-switch firewall.
//
// IPv6 ranges are deliberately excluded. Each proxied connection becomes its own
// Reality+Vision handshake to the server (Vision is incompatible with mux, so
// there is no connection reuse). Telegram opens dozens of sockets in parallel
// and, via Happy Eyeballs, races an IPv4 and an IPv6 connection to every data
// center at once — doubling that burst. The resulting storm of simultaneous
// handshakes overwhelms the path to the server (NAT table / rate limiting /
// DPI), so most dials time out and retry, collapsing throughput (media stalls
// while text trickles through). Routing only IPv4 into the TUN halves the burst
// and lets Happy Eyeballs fall back to the IPv4 path; the IPv6 attempts leave
// the TUN and fail fast on the host instead of piling onto the tunnel.
func tunRouteCIDRs(p routing.Profile) []string {
	var cidrs []string
	if p.Telegram {
		cidrs = append(cidrs, routing.TelegramCIDRs...)
	}
	cidrs = append(cidrs, p.CustomProxyIPs...)
	return normalizeIPv4Routes(cidrs)
}

// normalizeIPv4Routes drops IPv6, converts bare IPs to /32 routes and removes
// exact duplicates after network normalization. netsh requires an explicit
// prefix, and duplicate routes make an otherwise valid TUN startup fail.
func normalizeIPv4Routes(entries []string) []string {
	out := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		var route string
		if ip := net.ParseIP(entry); ip != nil {
			if ip4 := ip.To4(); ip4 != nil {
				route = ip4.String() + "/32"
			}
		} else if ip, network, err := net.ParseCIDR(entry); err == nil && ip.To4() != nil {
			route = network.String()
		}
		if route == "" {
			continue
		}
		if _, exists := seen[route]; exists {
			continue
		}
		seen[route] = struct{}{}
		out = append(out, route)
	}
	return out
}

// killSwitchSupported reports whether the kill switch can run on this OS. A nil
// dep is treated as supported so unit tests need not wire it.
func (s *Service) killSwitchSupported() bool {
	return s.deps.KillSwitchSupported == nil || s.deps.KillSwitchSupported()
}

// tunSupported reports whether TUN routing can run on this OS. A nil dep is
// treated as supported so tests need not set it.
func (s *Service) tunSupported() bool {
	return s.deps.TUNSupported == nil || s.deps.TUNSupported()
}

// elevated reports whether the process has admin/root privileges. A nil dep is
// treated as elevated so unit tests need not set it (mirrors tunSupported).
func (s *Service) elevated() bool {
	return s.deps.Elevated == nil || s.deps.Elevated()
}

// bindInterface returns the physical default-route interface name, or "" when
// discovery is unsupported or fails (logged; the caller falls back to the
// legacy capture model).
func (s *Service) bindInterface() string {
	if s.deps.DefaultInterface == nil {
		return ""
	}
	name, err := s.deps.DefaultInterface()
	if err != nil {
		s.bus.Append("warning: default interface discovery: " + err.Error())
		return ""
	}
	return name
}

// xrayLogPath is where xray writes its error log, tailed into the log bus.
func (s *Service) xrayLogPath() string {
	return filepath.Join(s.deps.LogDir, "xray.log")
}

// setConn updates state + lastError and emits. Caller must hold s.mu.
func (s *Service) setConn(c ConnState, errMsg string) {
	s.conn = c
	s.lastError = errMsg
	s.emitState()
	s.notifyConn()
}

// Connect builds the config from the active server + profile and starts the
// capture session.
func (s *Service) Connect() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connectLocked()
}

// connectLocked is Connect for callers that already hold s.mu.
func (s *Service) connectLocked() error {
	if s.conn == ConnConnected || s.conn == ConnConnecting {
		return fmt.Errorf("already %s", s.conn)
	}
	// A previous Stop may have failed while restoring OS proxy/routes. Keep the
	// connector around in that case and retry cleanup before a new session can
	// overwrite the only object that knows the saved system state.
	if s.connector != nil {
		if err := s.connector.Stop(); err != nil {
			s.setConn(ConnError, err.Error())
			return fmt.Errorf("cleanup previous connection: %w", err)
		}
		s.connector = nil
		s.stopTailing()
		s.stopNetWatch()
	}
	s.tgSeen, s.tgPortBusy = false, false
	if s.state.AppMode == store.AppTelegram {
		return s.connectTelegramLocked()
	}
	servers := s.sessionServers()
	if len(servers) == 0 {
		return fmt.Errorf("no active server selected")
	}
	mode := s.state.Settings.Mode
	if mode == store.ModeTUN && !s.elevated() {
		return fmt.Errorf("TUN mode requires administrator/root privileges")
	}

	if len(servers) == 1 {
		srv := servers[0]
		s.bus.Append(fmt.Sprintf("connecting to %s (%s:%d)", srv.Name, srv.Host, srv.Port))
	} else {
		s.bus.Append(fmt.Sprintf("connecting: auto, best of %d servers", len(servers)))
	}
	for _, sv := range s.state.Servers {
		if s.state.ActiveAuto != "" && sv.SubID == s.state.ActiveAuto {
			if err := xrayconf.Check(sv); err != nil {
				s.bus.Append(fmt.Sprintf("warning: auto skips %s: %v", sv.Name, err))
			}
		}
	}
	s.setConn(ConnConnecting, "")

	// The default local port is shared with other VLESS clients and can be
	// reserved by Windows, so fall back to a free one instead of failing to bind.
	port, err := freeSocksPort(socksPort)
	if err != nil {
		s.setConn(ConnError, err.Error())
		s.bus.Append("error: " + err.Error())
		return err
	}
	if port != socksPort {
		s.bus.Append(fmt.Sprintf("note: local port %d is busy — using %d instead", socksPort, port))
	}
	// The health-check inbound is a helper: without a port the session runs
	// without health checks rather than failing.
	probe, err := probePort()
	if err != nil {
		probe = 0
		s.bus.Append("warning: no port for the health check, skipping it: " + err.Error())
	}

	probePassword, socksPassword := rand.Text(), ""
	if mode == store.ModeTUN { // only our own tun2socks connects there
		socksPassword = rand.Text()
	}

	// TUN mode binds xray's outbound sockets to the physical interface so
	// direct-tagged traffic exits via the NIC instead of looping back into the
	// TUN under the split-default routes. Discovered before Build because the
	// xray config carries the binding.
	bindIface := ""
	if mode == store.ModeTUN {
		bindIface = s.bindInterface()
	}

	// IPv6 is captured (and blackholed by xray) whenever the TUN takes the
	// default route: the tunnel is IPv4-only, and leaving IPv6 on the physical
	// path would let whitelisted services bypass the VPN on IPv6-enabled
	// networks. The legacy selective host-route model leaves IPv6 alone.
	blockIPv6 := mode == store.ModeTUN && (bindIface != "" || s.state.Profile.Full)

	cfgJSON, err := xrayconf.BuildMulti(servers, s.state.Profile, xrayconf.Options{
		SocksPort:     port,
		ProbePort:     probe,
		SocksPassword: socksPassword,
		ProbePassword: probePassword,
		LogFile:       s.xrayLogPath(),
		LogLevel:      s.state.Settings.LogLevel,
		// Mux tames the Telegram connection storm. It drops the xtls-rprx-vision
		// flow, so it only works when the server's client is configured with no
		// flow. User-gated to avoid breaking vision-only servers.
		Mux:           s.state.Settings.Mux,
		BindInterface: bindIface,
		BlockIPv6:     blockIPv6,
	})
	if err != nil {
		s.setConn(ConnError, err.Error())
		s.bus.Append("error: build config: " + err.Error())
		return fmt.Errorf("build config: %w", err)
	}

	cc := ConnConfig{
		XrayJSON:      cfgJSON,
		SocksHost:     "127.0.0.1",
		SocksPort:     port,
		SocksPassword: socksPassword,
		Mode:          mode,
		LogLevel:      s.state.Settings.LogLevel,
	}
	if mode == store.ModeTUN {
		cc.Device = tunDevice
		cc.TunIP = tunIP
		cc.TunPrefix = tunPrefix
		cc.RouteCIDRs = tunRouteCIDRs(s.state.Profile)
		hosts := make([]string, len(servers))
		for i, sv := range servers {
			hosts[i] = sv.Host
		}
		cc.ServerIPs = resolveServersIPv4(hosts)
		cc.BlockIPv6 = blockIPv6
		switch {
		case bindIface != "":
			// Full-capture model: split-default routes steer all IPv4 into the
			// TUN and xray's rules decide proxy vs direct. Safe because the
			// outbounds are bound to bindIface. Domain-based rules (geosite,
			// presets, custom domains) work in both routing modes.
			cc.FullTunnel = true
			if len(cc.ServerIPs) == 0 {
				s.bus.Append("warning: could not resolve server IP for bypass route")
			}
		case s.state.Profile.Full:
			// Legacy full tunnel without a bound interface: direct exceptions
			// (RU напрямую, свои исключения) would loop — warn loudly.
			cc.FullTunnel = true
			cc.RouteCIDRs = nil
			s.bus.Append("warning: physical interface unknown — direct exceptions may loop; disable 'RU напрямую' if browsing breaks")
			if len(cc.ServerIPs) == 0 {
				s.bus.Append("warning: could not resolve server IP for bypass; full-tunnel may loop")
			}
		default:
			// Legacy selective host-route model: only whitelisted IPs enter the
			// TUN, so domain rules cannot capture traffic.
			cc.ServerIPs = nil
			s.bus.Append("note: physical interface unknown — TUN routes whitelisted IPs only; domains/presets are not captured")
		}
		if s.state.Settings.KillSwitch {
			if s.state.Profile.Full {
				s.bus.Append("note: kill switch is available only for selective routing — continuing without it")
			} else if s.killSwitchSupported() {
				cc.KillSwitch = true
				s.bus.Append("note: kill switch active — whitelisted IPs are blocked if they leave the TUN")
			} else {
				s.bus.Append("note: kill switch not supported on this OS — continuing without it")
			}
		}
	}

	// xray appends to its log file and the tailer reads it from the start, so
	// without this every connect would replay all earlier sessions into the log
	// view and the file would grow without bound.
	if err := os.Truncate(s.xrayLogPath(), 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.bus.Append("warning: truncate xray log: " + err.Error())
	}

	conn, err := s.deps.Factory(cc)
	if err != nil {
		s.setConn(ConnError, err.Error())
		s.bus.Append("error: " + err.Error())
		return err
	}
	// Retain the connector while Start runs. If startup only partially mutates
	// OS state, Stop gets another chance to clean it and a failed cleanup remains
	// reachable for the next Connect/Disconnect attempt.
	s.connector = conn
	if err := conn.Start(); err != nil {
		if cleanupErr := conn.Stop(); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("cleanup failed connection: %w", cleanupErr))
		} else {
			s.connector = nil
		}
		s.setConn(ConnError, err.Error())
		s.bus.Append("error: start: " + err.Error())
		return err
	}

	s.startTailing()
	if bindIface != "" {
		s.startNetWatch(bindIface)
	}
	s.bus.Append("connected")
	go s.RefreshStale(time.Now()) // fresh server list; may reconnect if it changed
	if probe > 0 {
		u := url.URL{Scheme: "socks5", User: url.UserPassword(xrayconf.SocksUser, probePassword), Host: fmt.Sprintf("127.0.0.1:%d", probe)}
		s.vpnProxy = u.String()
		s.startHealth(s.deps.HealthCheck, s.vpnProxy)
	}
	s.startTelegramViaVPN(cc)
	s.connectedAt = time.Now()
	s.setConn(ConnConnected, "")
	return nil
}

// sessionServers is what a session connects to: in auto mode the
// subscription's servers in list order, otherwise the active server alone.
// Caller holds s.mu.
func (s *Service) sessionServers() []*vless.ServerConfig {
	var out []*vless.ServerConfig
	if s.state.ActiveAuto != "" {
		var all []*vless.ServerConfig
		for _, sv := range s.state.Servers {
			if sv.SubID == s.state.ActiveAuto {
				all = append(all, sv)
				// One unusable link must not break the whole balancer.
				if xrayconf.Check(sv) == nil {
					out = append(out, sv)
				}
			}
		}
		if len(out) == 0 {
			out = all // let Build report the error
		}
	}
	if len(out) == 0 {
		if a := s.activeServer(); a != nil {
			out = append(out, a)
		}
	}
	return out
}

// reconnectLocked restarts a live session so it picks up a new server set.
// Caller holds s.mu.
func (s *Service) reconnectLocked() error {
	if s.conn != ConnConnected || s.state.AppMode == store.AppTelegram {
		return nil // the Telegram mode uses no servers
	}
	if err := s.disconnectLocked(); err != nil {
		return err
	}
	return s.connectLocked()
}

// Disconnect stops the capture session.
func (s *Service) Disconnect() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.disconnectLocked()
}

// disconnectLocked is Disconnect for callers that already hold s.mu.
func (s *Service) disconnectLocked() error {
	if s.connector == nil {
		s.setConn(ConnDisconnected, "")
		return nil
	}
	s.setConn(ConnDisconnecting, "")
	s.stopTelegram()
	err := s.connector.Stop()
	if err != nil {
		s.setConn(ConnError, err.Error())
		s.bus.Append("error: stop: " + err.Error())
		return err
	}
	s.connector = nil
	s.stopTailing()
	s.stopNetWatch()
	s.stopHealth()
	s.connectedAt = time.Time{}
	s.vpnProxy = ""
	s.bus.Append("disconnected")
	s.setConn(ConnDisconnected, "")
	return nil
}

// startTailing launches the xray log tailer. Caller must hold s.mu.
func (s *Service) startTailing() {
	if s.tailStop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.tailStop = cancel
	go logbus.TailFile(ctx, s.xrayLogPath(), s.bus, 500*time.Millisecond)
}

// stopTailing stops the tailer. Caller must hold s.mu.
func (s *Service) stopTailing() {
	if s.tailStop != nil {
		s.tailStop()
		s.tailStop = nil
	}
}

// Logs returns the buffered log lines for the initial UI paint.
func (s *Service) Logs() []string {
	return s.bus.Lines()
}

// SubscribeLogs forwards every new log line to fn until the returned cancel is
// called. The Wails layer uses this to emit "log" events.
func (s *Service) SubscribeLogs(fn func(string)) (cancel func()) {
	return s.bus.Subscribe(fn)
}

// SetPendingConnect sets the one-shot connect-after-restart intent. Called by
// the GUI before an elevated restart so the new instance connects once.
func (s *Service) SetPendingConnect(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.PendingConnect = v
}

// ResumePendingConnect connects once if a pending-connect intent was persisted
// (set before an elevated restart). The flag is cleared on disk regardless of
// the connection outcome. Returns true if the intent was present (so the caller
// can skip the normal AutoConnect path). A connection failure is non-fatal:
// it is recorded in state/logs via Connect.
func (s *Service) ResumePendingConnect() bool {
	s.mu.Lock()
	pending := s.state.PendingConnect
	if pending {
		s.state.PendingConnect = false
		if err := s.persist(); err != nil {
			s.bus.Append("error: clear pending-connect: " + err.Error())
		}
	}
	s.mu.Unlock()

	if !pending {
		return false
	}
	_ = s.Connect()
	return true
}
