package xrayconf

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
)

// Options holds runtime knobs for the generated config.
type Options struct {
	SocksPort int // local SOCKS inbound port (e.g. 10808)
	// ProbePort adds a local SOCKS inbound whose traffic always goes to the
	// proxy (health checks must not leak direct in whitelist mode). 0 = none.
	ProbePort int
	// SocksPassword / ProbePassword protect the two local inbounds: any program
	// on the computer could otherwise use them to learn the server's IP. Proxy
	// mode leaves SocksPassword empty: the system proxy cannot carry one.
	SocksPassword string
	ProbePassword string
	LogFile       string // optional path for xray's error log (empty = stdout/default)
	// LogLevel is xray's log.loglevel (error/warning/debug). Empty defaults to
	// warning.
	LogLevel string
	// Mux multiplexes many proxied streams over a few real connections to the
	// server. Telegram opens dozens of sockets in parallel; without mux each is a
	// separate Reality handshake to the server, and the burst gets dropped (DPI /
	// rate limiting), collapsing throughput. Mux is incompatible with the
	// xtls-rprx-vision flow, so enabling it drops the vision flow from the
	// outbound — the server's client must be configured with no flow (Reality
	// still applies) for the handshake to match.
	Mux bool
	// BindInterface binds the proxy and direct outbounds' sockets to the named
	// physical network interface (xray sockopt.interface: SO_BINDTODEVICE on
	// Linux, IP_UNICAST_IF on Windows). In TUN mode this is what keeps
	// direct-tagged traffic (and the encrypted server connection) from being
	// routed back into the TUN by the split-default routes and looping. Empty
	// leaves the sockets unbound.
	BindInterface string
	// BlockIPv6 blackholes every IPv6 destination. Set in TUN mode whenever
	// IPv6 is captured into the TUN (netcfg BlockIPv6): the tunnel path is
	// IPv4-only, so a captured IPv6 connection is refused quickly and the
	// application falls back to IPv4, where the routing rules apply. Without
	// the capture an IPv6-enabled host would send whitelisted services straight
	// out over IPv6, bypassing the VPN.
	BlockIPv6 bool
}

type xrayConfig struct {
	Log         logConf          `json:"log"`
	DNS         dnsConf          `json:"dns"`
	Inbounds    []inbound        `json:"inbounds"`
	Outbounds   []outbound       `json:"outbounds"`
	Routing     routingConf      `json:"routing"`
	Observatory *observatoryConf `json:"observatory,omitempty"`
	Stats       struct{}         `json:"stats"`
	Policy      policyConf       `json:"policy"`
}

// ProbeInboundTag tags the health-check inbound (Options.ProbePort).
const ProbeInboundTag = "probe-in"

// Outbound traffic counters feed the live speed display (core.Traffic).
type policyConf struct {
	System struct {
		StatsOutboundUplink   bool `json:"statsOutboundUplink"`
		StatsOutboundDownlink bool `json:"statsOutboundDownlink"`
	} `json:"system"`
}

// Balancing (several servers of one subscription): every server becomes
// outbound "proxy-<i>", the observatory probes them, and a leastPing balancer
// tagged "proxy" takes over the rules that used to name outbound "proxy".
// leastPing reads the classic observatory, not burstObservatory.
const (
	BalancerTag    = "proxy"
	balancedPrefix = "proxy-"
	probeInterval  = "2m"
)

// ProbeURL is what balanced servers are checked against (var for tests).
var ProbeURL = "https://www.gstatic.com/generate_204"

// Probe is the observatory's latest result for one balanced outbound.
type Probe struct {
	Tag     string
	Alive   bool
	DelayMs int64
}

type observatoryConf struct {
	SubjectSelector   []string `json:"subjectSelector"`
	ProbeURL          string   `json:"probeURL"`
	ProbeInterval     string   `json:"probeInterval"`
	EnableConcurrency bool     `json:"enableConcurrency"`
}

type balancerConf struct {
	Tag         string       `json:"tag"`
	Selector    []string     `json:"selector"`
	Strategy    strategyConf `json:"strategy"`
	FallbackTag string       `json:"fallbackTag"`
}

type strategyConf struct {
	Type string `json:"type"`
}

type logConf struct {
	LogLevel string `json:"loglevel"`
	Error    string `json:"error,omitempty"`
}

type dnsConf struct {
	Servers []any `json:"servers"`
	// UseIPv4: the tunnel is IPv4-only, and a resolved AAAA would match the
	// full-tunnel ::/0 block rule and cut off every dual-stack site.
	QueryStrategy string `json:"queryStrategy"`
}

type inbound struct {
	Tag      string        `json:"tag"`
	Listen   string        `json:"listen"`
	Port     int           `json:"port"`
	Protocol string        `json:"protocol"`
	Settings socksSettings `json:"settings"`
	Sniffing sniffing      `json:"sniffing"`
}

type socksSettings struct {
	Auth     string         `json:"auth"`
	Accounts []socksAccount `json:"accounts,omitempty"`
	UDP      bool           `json:"udp"`
}

type socksAccount struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

// SocksUser is the user name of the password-protected local inbounds.
const SocksUser = "kub"

func socksAuth(password string, udp bool) socksSettings {
	if password == "" {
		return socksSettings{Auth: "noauth", UDP: udp}
	}
	return socksSettings{Auth: "password", Accounts: []socksAccount{{SocksUser, password}}, UDP: udp}
}

type sniffing struct {
	Enabled      bool     `json:"enabled"`
	DestOverride []string `json:"destOverride"`
	// RouteOnly uses the sniffed domain for routing decisions only, keeping the
	// original destination address for the outbound connection. Without it,
	// sniffing overrides the destination with the sniffed domain, which breaks
	// Telegram's MTProto (its obfuscated/fake-TLS handshake yields a bogus SNI,
	// so the connection is redialed to garbage). Domain-based geosite rules
	// still work.
	RouteOnly bool `json:"routeOnly,omitempty"`
}

type outbound struct {
	Tag            string          `json:"tag"`
	Protocol       string          `json:"protocol"`
	Settings       json.RawMessage `json:"settings,omitempty"`
	StreamSettings *streamSettings `json:"streamSettings,omitempty"`
	Mux            *muxConf        `json:"mux,omitempty"`
}

type muxConf struct {
	Enabled     bool `json:"enabled"`
	Concurrency int  `json:"concurrency"`
}

type streamSettings struct {
	Network          string            `json:"network,omitempty"`
	Security         string            `json:"security,omitempty"`
	RealitySettings  *realitySettings  `json:"realitySettings,omitempty"`
	TLSSettings      *tlsSettings      `json:"tlsSettings,omitempty"`
	WSSettings       *wsSettings       `json:"wsSettings,omitempty"`
	GRPCSettings     *grpcSettings     `json:"grpcSettings,omitempty"`
	XHTTPSettings    *xhttpSettings    `json:"xhttpSettings,omitempty"`
	HysteriaSettings *hysteriaSettings `json:"hysteriaSettings,omitempty"`
	FinalMask        *finalMask        `json:"finalmask,omitempty"`
	Sockopt          *sockoptConf      `json:"sockopt,omitempty"`
}

type hysteriaSettings struct {
	Version int    `json:"version"`
	Auth    string `json:"auth"`
}

// finalMask carries hysteria2 obfuscation (salamander) and port hopping; xray
// moved both out of hysteriaSettings into streamSettings.finalmask.
type finalMask struct {
	UDP        []udpMask   `json:"udp,omitempty"`
	QuicParams *quicParams `json:"quicParams,omitempty"`
}

type udpMask struct {
	Type     string `json:"type"`
	Settings any    `json:"settings"`
}

type quicParams struct {
	UDPHop udpHop `json:"udpHop"`
}

type udpHop struct {
	Ports string `json:"ports"`
}

type sockoptConf struct {
	Interface string `json:"interface,omitempty"`
}

type realitySettings struct {
	ServerName    string `json:"serverName"`
	Fingerprint   string `json:"fingerprint"`
	PublicKey     string `json:"publicKey"`
	ShortID       string `json:"shortId"`
	SpiderX       string `json:"spiderX"`
	Mldsa65Verify string `json:"mldsa65Verify,omitempty"`
}

type tlsSettings struct {
	ServerName string `json:"serverName"`
	// PinnedPeerCertSha256 trusts a certificate by fingerprint. xray removed
	// allowInsecure (it now refuses configs that set it), so this is the only
	// way to reach a server with a self-signed certificate.
	PinnedPeerCertSha256 string   `json:"pinnedPeerCertSha256,omitempty"`
	Fingerprint          string   `json:"fingerprint,omitempty"`
	ALPN                 []string `json:"alpn,omitempty"`
}

type wsSettings struct {
	Path string `json:"path"`
	// Host is the WebSocket Host header. xray deprecated passing it through
	// "headers" in favour of this field.
	Host string `json:"host,omitempty"`
}

type xhttpSettings struct {
	Path  string          `json:"path"`
	Host  string          `json:"host,omitempty"`
	Mode  string          `json:"mode,omitempty"`
	Extra json.RawMessage `json:"extra,omitempty"` // validated JSON object from the link
}

type grpcSettings struct {
	ServiceName string `json:"serviceName"`
}

type routingConf struct {
	DomainStrategy string         `json:"domainStrategy"`
	Rules          []ruleJSON     `json:"rules"`
	Balancers      []balancerConf `json:"balancers,omitempty"`
}

type ruleJSON struct {
	Type        string   `json:"type"`
	InboundTag  []string `json:"inboundTag,omitempty"`
	OutboundTag string   `json:"outboundTag,omitempty"`
	BalancerTag string   `json:"balancerTag,omitempty"`
	Domain      []string `json:"domain,omitempty"`
	IP          []string `json:"ip,omitempty"`
	Network     string   `json:"network,omitempty"`
}

// Check reports whether s can be turned into an outbound (e.g. hysteria2
// insecure=1 without pinSHA256 cannot).
func Check(s *vless.ServerConfig) error {
	if s.PQV != "" && s.Security == vless.SecurityReality { // xray refuses the whole config over a malformed key
		if key, err := base64.RawURLEncoding.DecodeString(s.PQV); err != nil || len(key) != 1952 {
			return errors.New("invalid pqv (ML-DSA-65 key)")
		}
	}
	_, err := buildProxyOutbound(s, false)
	return err
}

// Build produces the xray JSON config bytes for one server.
func Build(s *vless.ServerConfig, p routing.Profile, opts Options) ([]byte, error) {
	if s == nil {
		return nil, fmt.Errorf("nil server config")
	}
	return BuildMulti([]*vless.ServerConfig{s}, p, opts)
}

// BuildMulti produces the config for one server (identical to Build) or, with
// several, for a leastPing balancer over all of them.
func BuildMulti(servers []*vless.ServerConfig, p routing.Profile, opts Options) ([]byte, error) {
	if len(servers) == 0 {
		return nil, fmt.Errorf("no servers")
	}
	if opts.SocksPort <= 0 {
		opts.SocksPort = 10808
	}
	balanced := len(servers) > 1

	var bind *sockoptConf
	if opts.BindInterface != "" {
		bind = &sockoptConf{Interface: opts.BindInterface}
	}
	var proxyOuts []outbound
	for i, s := range servers {
		if s == nil {
			return nil, fmt.Errorf("nil server config")
		}
		out, err := buildProxyOutbound(s, opts.Mux)
		if err != nil {
			return nil, err
		}
		if balanced {
			out.Tag = fmt.Sprintf("%s%d", balancedPrefix, i)
		}
		if bind != nil {
			out.StreamSettings.Sockopt = bind
		}
		proxyOuts = append(proxyOuts, out)
	}

	directOut := outbound{Tag: "direct", Protocol: "freedom"}
	if bind != nil {
		directOut.StreamSettings = &streamSettings{Sockopt: bind}
	}

	cfg := xrayConfig{
		Log: logConf{LogLevel: orDefault(opts.LogLevel, "warning"), Error: opts.LogFile},
		DNS: dnsConf{Servers: []any{"1.1.1.1", "localhost"}, QueryStrategy: "UseIPv4"},
		Inbounds: []inbound{{
			Tag:      "socks-in",
			Listen:   "127.0.0.1",
			Port:     opts.SocksPort,
			Protocol: "socks",
			Settings: socksAuth(opts.SocksPassword, true),
			Sniffing: sniffing{Enabled: true, DestOverride: []string{"http", "tls", "quic"}, RouteOnly: true},
		}},
		Outbounds: append(proxyOuts,
			directOut,
			outbound{Tag: "block", Protocol: "blackhole"},
		),
		Routing: routingConf{
			DomainStrategy: "IPIfNonMatch",
			Rules:          withGuards(toRuleJSON(p.Rules()), opts.BlockIPv6),
		},
	}
	cfg.Policy.System.StatsOutboundUplink = true
	cfg.Policy.System.StatsOutboundDownlink = true
	if opts.ProbePort > 0 {
		cfg.Inbounds = append(cfg.Inbounds, inbound{
			Tag:      ProbeInboundTag,
			Listen:   "127.0.0.1",
			Port:     opts.ProbePort,
			Protocol: "socks",
			Settings: socksAuth(opts.ProbePassword, false),
		})
		cfg.Routing.Rules = append([]ruleJSON{{
			Type:        "field",
			InboundTag:  []string{ProbeInboundTag},
			OutboundTag: routing.OutboundProxy,
		}}, cfg.Routing.Rules...)
	}
	if balanced {
		for i := range cfg.Routing.Rules {
			if cfg.Routing.Rules[i].OutboundTag == routing.OutboundProxy {
				cfg.Routing.Rules[i].OutboundTag = ""
				cfg.Routing.Rules[i].BalancerTag = BalancerTag
			}
		}
		cfg.Routing.Balancers = []balancerConf{{
			Tag:         BalancerTag,
			Selector:    []string{balancedPrefix},
			Strategy:    strategyConf{Type: "leastPing"},
			FallbackTag: balancedPrefix + "0",
		}}
		cfg.Observatory = &observatoryConf{
			SubjectSelector:   []string{balancedPrefix},
			ProbeURL:          ProbeURL,
			ProbeInterval:     probeInterval,
			EnableConcurrency: true,
		}
	}
	return json.Marshal(cfg)
}

func buildProxyOutbound(s *vless.ServerConfig, mux bool) (outbound, error) {
	if s.IsHysteria2() {
		return buildHysteria2Outbound(s)
	}
	// Mux is incompatible with the xtls-rprx-vision flow; xray refuses to start if
	// both are set. When mux is on, drop the flow (Reality alone still applies).
	// Vision needs a raw TCP stream: on ws/grpc/xhttp every connection fails
	// with "XTLS only supports TLS and REALITY directly" unless VLESS encryption
	// provides that stream.
	flow := s.Flow
	if mux || (s.Encryption == "" && s.Network != "" && s.Network != vless.NetworkTCP) {
		flow = ""
	}
	settings := map[string]any{
		"vnext": []any{map[string]any{
			"address": s.Host,
			"port":    s.Port,
			"users": []any{map[string]any{
				"id":         s.UUID,
				"encryption": orDefault(s.Encryption, "none"),
				"flow":       flow,
			}},
		}},
	}
	rawSettings, err := json.Marshal(settings)
	if err != nil {
		return outbound{}, err
	}

	stream := &streamSettings{
		Network:  string(s.Network),
		Security: string(s.Security),
	}
	switch s.Security {
	case vless.SecurityReality:
		stream.RealitySettings = &realitySettings{
			ServerName:    s.SNI,
			Fingerprint:   orDefault(s.Fingerprint, "chrome"),
			PublicKey:     s.PublicKey,
			ShortID:       s.ShortID,
			SpiderX:       s.SpiderX,
			Mldsa65Verify: s.PQV,
		}
	case vless.SecurityTLS:
		stream.TLSSettings = &tlsSettings{
			ServerName:  s.SNI,
			Fingerprint: s.Fingerprint,
			ALPN:        s.ALPN,
		}
	}
	switch s.Network {
	case vless.NetworkWS:
		stream.WSSettings = &wsSettings{Path: orDefault(s.Path, "/"), Host: s.WsHost}
	case vless.NetworkGRPC:
		stream.GRPCSettings = &grpcSettings{ServiceName: s.ServiceName}
	case vless.NetworkXHTTP:
		xs := &xhttpSettings{Path: orDefault(s.Path, "/"), Host: s.WsHost, Mode: s.Mode}
		if s.Extra != "" {
			xs.Extra = json.RawMessage(s.Extra)
		}
		stream.XHTTPSettings = xs
	}

	out := outbound{
		Tag:            "proxy",
		Protocol:       "vless",
		Settings:       rawSettings,
		StreamSettings: stream,
	}
	if mux {
		out.Mux = &muxConf{Enabled: true, Concurrency: 8}
	}
	return out, nil
}

// buildHysteria2Outbound builds a Hysteria2 (QUIC) outbound. Mux never
// applies: hysteria2 multiplexes streams over QUIC itself.
func buildHysteria2Outbound(s *vless.ServerConfig) (outbound, error) {
	if s.Insecure && s.PinSHA256 == "" {
		return outbound{}, fmt.Errorf("hysteria2: сервер с самоподписанным сертификатом (insecure=1) требует pinSHA256 в ссылке — xray больше не разрешает отключать проверку сертификата")
	}
	rawSettings, err := json.Marshal(map[string]any{
		"version": 2,
		"address": s.Host,
		"port":    s.Port,
	})
	if err != nil {
		return outbound{}, err
	}
	alpn := s.ALPN
	if len(alpn) == 0 {
		alpn = []string{"h3"}
	}
	stream := &streamSettings{
		Network:  "hysteria",
		Security: "tls",
		TLSSettings: &tlsSettings{
			ServerName:           orDefault(s.SNI, s.Host),
			PinnedPeerCertSha256: s.PinSHA256,
			ALPN:                 alpn,
		},
		HysteriaSettings: &hysteriaSettings{Version: 2, Auth: s.Password},
	}
	if s.Obfs == "salamander" || s.HopPorts != "" {
		fm := &finalMask{}
		if s.Obfs == "salamander" {
			fm.UDP = []udpMask{{Type: "salamander", Settings: map[string]string{"password": s.ObfsPassword}}}
		}
		if s.HopPorts != "" {
			fm.QuicParams = &quicParams{UDPHop: udpHop{Ports: s.HopPorts}}
		}
		stream.FinalMask = fm
	}
	return outbound{Tag: "proxy", Protocol: "hysteria", Settings: rawSettings, StreamSettings: stream}, nil
}

// withLoopGuard prepends a rule that blackholes the TUN adapter's reserved
// subnet. In TUN mode the OS routes the whole on-link TUN subnet into the TUN
// device; without this guard a packet addressed to that subnet is forwarded to
// xray, matched by the catch-all direct rule, dialed back out by the OS into
// the TUN, and re-forwarded — an amplifying loop that exhausts memory and
// ephemeral ports. Placed first so it wins over the catch-all. Harmless in
// proxy mode: the range carries no real traffic. Right after it, the fake-IP
// pool goes direct (see routing.FakeIPCIDR).
func withLoopGuard(rules []ruleJSON) []ruleJSON {
	guard := ruleJSON{
		Type:        "field",
		OutboundTag: routing.OutboundBlock,
		IP:          []string{routing.TUNReservedCIDR},
	}
	fakeIP := ruleJSON{
		Type:        "field",
		OutboundTag: routing.OutboundDirect,
		IP:          []string{routing.FakeIPCIDR},
	}
	return append([]ruleJSON{guard, fakeIP}, rules...)
}

// withGuards prepends the unconditional guard rules: the TUN loop guard and,
// when blockIPv6 is set, an IPv6 blackhole (see Options.BlockIPv6).
func withGuards(rules []ruleJSON, blockIPv6 bool) []ruleJSON {
	if blockIPv6 {
		rules = append([]ruleJSON{{
			Type:        "field",
			OutboundTag: routing.OutboundBlock,
			IP:          []string{"::/0"},
		}}, rules...)
	}
	return withLoopGuard(rules)
}

func toRuleJSON(rules []routing.Rule) []ruleJSON {
	out := make([]ruleJSON, 0, len(rules))
	for _, r := range rules {
		out = append(out, ruleJSON{
			Type:        "field",
			OutboundTag: r.Outbound,
			Domain:      r.Domains,
			IP:          r.IPs,
			Network:     r.Network,
		})
	}
	return out
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
