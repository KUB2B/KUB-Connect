package vless

// Security is the streamSettings security type.
type Security string

const (
	SecurityNone    Security = "none"
	SecurityTLS     Security = "tls"
	SecurityReality Security = "reality"
)

// Network is the transport type.
type Network string

const (
	NetworkTCP   Network = "tcp"
	NetworkWS    Network = "ws"
	NetworkGRPC  Network = "grpc"
	NetworkXHTTP Network = "xhttp"
)

// Protocol is the proxy protocol of a server.
type Protocol string

const (
	ProtocolVLESS     Protocol = "vless"
	ProtocolHysteria2 Protocol = "hysteria2"
)

// ServerConfig is a parsed share link (vless:// or hysteria2://).
// ponytail: one server type for every protocol lives in package vless; rename
// the package if a third protocol arrives.
type ServerConfig struct {
	// Protocol is "" for VLESS (state files written before hysteria2 support).
	Protocol Protocol `json:",omitempty"`
	Name     string
	Host     string
	Port     int
	UUID     string
	Flow     string
	// Encryption is VLESS post-quantum encryption; "" = none.
	Encryption string `json:",omitempty"`
	Security   Security
	Network    Network

	// TLS / Reality
	SNI         string
	Fingerprint string
	ALPN        []string

	// Reality only
	PublicKey string
	ShortID   string
	SpiderX   string
	PQV       string `json:",omitempty"` // ML-DSA-65 verify key

	// ws, xhttp
	Path   string
	WsHost string // Host header

	// xhttp
	Mode  string `json:",omitempty"` // auto | packet-up | stream-up | stream-one
	Extra string `json:",omitempty"` // raw JSON object of advanced xhttp settings

	// grpc
	ServiceName string

	// hysteria2
	Password     string `json:",omitempty"` // auth
	Obfs         string `json:",omitempty"` // "" | "salamander"
	ObfsPassword string `json:",omitempty"`
	Insecure     bool   `json:",omitempty"`
	PinSHA256    string `json:",omitempty"` // server cert SHA-256 (hex, ':' allowed); xray's only way to trust a self-signed cert
	HopPorts     string `json:",omitempty"` // port-hopping list, e.g. "20000-30000"; "" = none

	// SubID is the owning store.Subscription ID; "" = added by hand.
	// ponytail: storage metadata on the parser type; move into a wrapper when a second protocol lands.
	SubID string `json:",omitempty"`
}

// IsHysteria2 reports whether the server speaks Hysteria2.
func (c *ServerConfig) IsHysteria2() bool { return c.Protocol == ProtocolHysteria2 }
