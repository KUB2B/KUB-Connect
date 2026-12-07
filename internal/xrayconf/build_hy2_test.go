package xrayconf

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xtls/xray-core/infra/conf/serial"

	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
)

const pin = "6a:3b:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd"

func hy2Server() *vless.ServerConfig {
	return &vless.ServerConfig{
		Protocol: vless.ProtocolHysteria2, Name: "hy", Host: "hy.example.com", Port: 443,
		Password: "secret", SNI: "cdn.example.com",
	}
}

// proxyOutbound builds the config and returns outbound[0] as generic JSON.
func proxyOutbound(t *testing.T, s *vless.ServerConfig, opts Options) map[string]any {
	t.Helper()
	raw, err := Build(s, routing.Default(), opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Outbounds[0]
}

func path(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func TestBuildHy2Outbound(t *testing.T) {
	out := proxyOutbound(t, hy2Server(), Options{})
	checks := map[string][2]any{
		"protocol":   {out["protocol"], "hysteria"},
		"version":    {path(out, "settings", "version"), float64(2)},
		"address":    {path(out, "settings", "address"), "hy.example.com"},
		"port":       {path(out, "settings", "port"), float64(443)},
		"network":    {path(out, "streamSettings", "network"), "hysteria"},
		"security":   {path(out, "streamSettings", "security"), "tls"},
		"auth":       {path(out, "streamSettings", "hysteriaSettings", "auth"), "secret"},
		"hy version": {path(out, "streamSettings", "hysteriaSettings", "version"), float64(2)},
		"sni":        {path(out, "streamSettings", "tlsSettings", "serverName"), "cdn.example.com"},
	}
	for name, c := range checks {
		if c[0] != c[1] {
			t.Errorf("%s = %v, want %v", name, c[0], c[1])
		}
	}
	if alpn, _ := path(out, "streamSettings", "tlsSettings", "alpn").([]any); len(alpn) != 1 || alpn[0] != "h3" {
		t.Errorf("alpn = %v, want [h3]", alpn)
	}
	if path(out, "streamSettings", "finalmask") != nil {
		t.Error("finalmask must be absent without obfs/hop")
	}
}

func TestBuildHy2Salamander(t *testing.T) {
	s := hy2Server()
	s.Obfs, s.ObfsPassword = "salamander", "obfspw"
	out := proxyOutbound(t, s, Options{})
	udp, _ := path(out, "streamSettings", "finalmask", "udp").([]any)
	if len(udp) != 1 {
		t.Fatalf("finalmask.udp = %v", udp)
	}
	m := udp[0].(map[string]any)
	if m["type"] != "salamander" || path(m, "settings", "password") != "obfspw" {
		t.Fatalf("mask = %v", m)
	}
}

func TestBuildHy2PortHop(t *testing.T) {
	s := hy2Server()
	s.HopPorts = "20000-30000"
	out := proxyOutbound(t, s, Options{})
	if got := path(out, "streamSettings", "finalmask", "quicParams", "udpHop", "ports"); got != "20000-30000" {
		t.Fatalf("udpHop.ports = %v", got)
	}
}

func TestBuildHy2NoMux(t *testing.T) {
	if out := proxyOutbound(t, hy2Server(), Options{Mux: true}); out["mux"] != nil {
		t.Fatalf("hy2 outbound must not have mux: %v", out["mux"])
	}
}

func TestBuildHy2InsecureWithoutPinFails(t *testing.T) {
	s := hy2Server()
	s.Insecure = true
	_, err := Build(s, routing.Default(), Options{})
	if err == nil || !strings.Contains(err.Error(), "pinSHA256") {
		t.Fatalf("err = %v, want a pinSHA256 hint", err)
	}
}

func TestBuildHy2Pin(t *testing.T) {
	s := hy2Server()
	s.Insecure, s.PinSHA256 = true, pin
	out := proxyOutbound(t, s, Options{})
	if got := path(out, "streamSettings", "tlsSettings", "pinnedPeerCertSha256"); got != pin {
		t.Fatalf("pinnedPeerCertSha256 = %v", got)
	}
	if got := path(out, "streamSettings", "tlsSettings", "allowInsecure"); got != nil {
		t.Fatalf("allowInsecure must never be emitted, got %v", got)
	}
}

func TestBuildHy2BindInterface(t *testing.T) {
	out := proxyOutbound(t, hy2Server(), Options{BindInterface: "eth0"})
	if got := path(out, "streamSettings", "sockopt", "interface"); got != "eth0" {
		t.Fatalf("sockopt.interface = %v", got)
	}
}

func TestBuildHy2LoadsInXray(t *testing.T) {
	t.Setenv("XRAY_LOCATION_ASSET", "../../data") // geosite/geoip for the routing rules
	s := hy2Server()
	s.Obfs, s.ObfsPassword, s.HopPorts, s.PinSHA256 = "salamander", "obfspw", "20000-30000", pin
	raw, err := Build(s, routing.Default(), Options{BindInterface: "eth0"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serial.LoadJSONConfig(bytes.NewReader(raw)); err != nil {
		t.Fatalf("xray rejected config: %v\n%s", err, raw)
	}
}
