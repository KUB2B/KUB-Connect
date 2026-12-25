package xrayconf

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
)

func sampleServer() *vless.ServerConfig {
	return &vless.ServerConfig{
		Name: "srv", Host: "example.com", Port: 443,
		UUID:     "b831381d-6324-4d53-ad4f-8cda48b30811",
		Flow:     "xtls-rprx-vision",
		Security: vless.SecurityReality,
		Network:  vless.NetworkTCP,
		SNI:      "www.microsoft.com", Fingerprint: "chrome",
		PublicKey: "ABCpublicKey", ShortID: "0123abcd", SpiderX: "/",
	}
}

func TestBuildGolden(t *testing.T) {
	got, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	var pretty []byte
	pretty, err = json.MarshalIndent(json.RawMessage(got), "", "  ")
	if err != nil {
		t.Fatalf("indent: %v", err)
	}
	pretty = append(pretty, '\n')

	goldenPath := filepath.Join("testdata", "reality_default.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, pretty, 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden (run with UPDATE_GOLDEN=1 first): %v", err)
	}
	if string(pretty) != string(want) {
		t.Errorf("config mismatch.\n--- got ---\n%s\n--- want ---\n%s", pretty, want)
	}
}

func TestBuildLoopGuardBlocksTUNSubnetFirst(t *testing.T) {
	got, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var cfg struct {
		Routing struct {
			Rules []ruleJSON `json:"rules"`
		} `json:"routing"`
	}
	if err := json.Unmarshal(got, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(cfg.Routing.Rules) == 0 {
		t.Fatal("no routing rules")
	}
	first := cfg.Routing.Rules[0]
	if first.OutboundTag != routing.OutboundBlock {
		t.Errorf("first rule outbound = %q, want %q (loop guard must win)", first.OutboundTag, routing.OutboundBlock)
	}
	found := false
	for _, ip := range first.IP {
		if ip == routing.TUNReservedCIDR {
			found = true
		}
	}
	if !found {
		t.Errorf("first rule IPs = %v, want to include %q", first.IP, routing.TUNReservedCIDR)
	}
}

func TestBuildMuxDropsVisionFlowAndEnablesMux(t *testing.T) {
	got, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808, Mux: true})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var cfg struct {
		Outbounds []struct {
			Tag string `json:"tag"`
			Mux *struct {
				Enabled     bool `json:"enabled"`
				Concurrency int  `json:"concurrency"`
			} `json:"mux"`
			Settings struct {
				Vnext []struct {
					Users []struct {
						Flow string `json:"flow"`
					} `json:"users"`
				} `json:"vnext"`
			} `json:"settings"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(got, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var proxy *struct {
		Tag string `json:"tag"`
		Mux *struct {
			Enabled     bool `json:"enabled"`
			Concurrency int  `json:"concurrency"`
		} `json:"mux"`
		Settings struct {
			Vnext []struct {
				Users []struct {
					Flow string `json:"flow"`
				} `json:"users"`
			} `json:"vnext"`
		} `json:"settings"`
	}
	for i := range cfg.Outbounds {
		if cfg.Outbounds[i].Tag == "proxy" {
			proxy = &cfg.Outbounds[i]
		}
	}
	if proxy == nil {
		t.Fatal("no proxy outbound")
	}
	if proxy.Mux == nil || !proxy.Mux.Enabled || proxy.Mux.Concurrency <= 0 {
		t.Errorf("mux not enabled with positive concurrency: %+v", proxy.Mux)
	}
	if got := proxy.Settings.Vnext[0].Users[0].Flow; got != "" {
		t.Errorf("vision flow must be dropped when mux is on, got %q", got)
	}
}

func TestBuildUsesLogLevel(t *testing.T) {
	got, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808, LogLevel: "debug"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var cfg struct {
		Log struct {
			LogLevel string `json:"loglevel"`
		} `json:"log"`
	}
	if err := json.Unmarshal(got, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.Log.LogLevel != "debug" {
		t.Errorf("loglevel = %q, want debug", cfg.Log.LogLevel)
	}
}

func TestBuildDefaultsLogLevelToWarning(t *testing.T) {
	got, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var cfg struct {
		Log struct {
			LogLevel string `json:"loglevel"`
		} `json:"log"`
	}
	if err := json.Unmarshal(got, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if cfg.Log.LogLevel != "warning" {
		t.Errorf("loglevel = %q, want warning", cfg.Log.LogLevel)
	}
}

func TestBuildLoadsIntoXray(t *testing.T) {
	got, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !json.Valid(got) {
		t.Fatal("Build produced invalid JSON")
	}
}

func TestBuildSetsErrorLogFile(t *testing.T) {
	s := &vless.ServerConfig{
		Name: "x", Host: "h", Port: 443, UUID: "u",
		Security: vless.SecurityReality, Network: vless.NetworkTCP,
		SNI: "www.example.com", PublicKey: "pbk", ShortID: "sid",
	}
	out, err := Build(s, routing.Default(), Options{SocksPort: 10808, LogFile: "/tmp/xray.log"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var parsed struct {
		Log struct {
			LogLevel string `json:"loglevel"`
			Error    string `json:"error"`
		} `json:"log"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if parsed.Log.Error != "/tmp/xray.log" {
		t.Errorf("log.error = %q, want /tmp/xray.log", parsed.Log.Error)
	}
}

func TestBuildOmitsErrorLogWhenUnset(t *testing.T) {
	s := &vless.ServerConfig{
		Name: "x", Host: "h", Port: 443, UUID: "u",
		Security: vless.SecurityReality, Network: vless.NetworkTCP,
		SNI: "www.example.com", PublicKey: "pbk", ShortID: "sid",
	}
	out, err := Build(s, routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if strings.Contains(string(out), `"error"`) {
		t.Errorf("expected no log.error key when LogFile unset; got %s", out)
	}
}

func TestBuildFullTunnelRouting(t *testing.T) {
	srv := sampleServer()
	p := routing.Profile{Full: true, ForceRUDirect: true}
	out, err := Build(srv, p, Options{SocksPort: 10808})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, `"outboundTag":"proxy"`) {
		t.Errorf("full-mode config should route the catch-all to proxy; got %s", s)
	}
	if !strings.Contains(s, `"::/0"`) {
		t.Error("full-mode config should contain the IPv6 block rule")
	}
}

func TestBuildBindInterface(t *testing.T) {
	srv := sampleServer()
	data, err := Build(srv, routing.Default(), Options{BindInterface: "Ethernet 2"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	outs := cfg["outbounds"].([]any)
	for i, want := range []string{"proxy", "direct"} {
		out := outs[i].(map[string]any)
		if out["tag"] != want {
			t.Fatalf("outbound[%d] tag = %v, want %s", i, out["tag"], want)
		}
		ss, _ := out["streamSettings"].(map[string]any)
		if ss == nil {
			t.Fatalf("%s outbound missing streamSettings", want)
		}
		so, _ := ss["sockopt"].(map[string]any)
		if so == nil || so["interface"] != "Ethernet 2" {
			t.Errorf("%s outbound sockopt = %v, want interface Ethernet 2", want, ss["sockopt"])
		}
	}

	// Without the option no sockopt (and no empty streamSettings on direct).
	data, err = Build(srv, routing.Default(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sockopt") {
		t.Error("sockopt must be absent when BindInterface is empty")
	}
}

func TestBuildBlockIPv6(t *testing.T) {
	rulesOf := func(opts Options) []any {
		t.Helper()
		data, err := Build(sampleServer(), routing.Profile{Telegram: true}, opts)
		if err != nil {
			t.Fatal(err)
		}
		var cfg map[string]any
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg["routing"].(map[string]any)["rules"].([]any)
	}

	// Whitelist rules carry no IPv6 block of their own.
	if s := fmt.Sprint(rulesOf(Options{})); strings.Contains(s, "::/0") {
		t.Errorf("whitelist config without BlockIPv6 must not block IPv6: %s", s)
	}

	// With the option: loop guard, fake-IP direct (IPv4 only), then the IPv6
	// block, before any other direct rule.
	rules := rulesOf(Options{BlockIPv6: true})
	third := rules[2].(map[string]any)
	if third["outboundTag"] != "block" || fmt.Sprint(third["ip"]) != "[::/0]" {
		t.Errorf("rule[2] = %v, want block ::/0", third)
	}
}

func TestBuildWebSocketHost(t *testing.T) {
	srv := sampleServer()
	srv.Network = vless.NetworkWS
	srv.Security = vless.SecurityTLS
	srv.Flow = ""
	srv.Path = "/ws"
	srv.WsHost = "cdn.example.com"
	data, err := Build(srv, routing.Default(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, `"wsSettings":{"path":"/ws","host":"cdn.example.com"}`) {
		t.Errorf("ws host must be the dedicated field, not a header: %s", s)
	}
	if strings.Contains(s, `"headers"`) {
		t.Errorf("ws config must not use headers for Host (deprecated in xray): %s", s)
	}
}

// A LAN resolver in fake-IP mode (Clash/Mihomo/sing-box on the router) answers
// with 198.18.0.0/15 addresses. They must reach that router directly — never
// the blackhole, and never the VPN server, which cannot know them — in both
// routing models.
func TestBuildFakeIPGoesDirect(t *testing.T) {
	for _, full := range []bool{false, true} {
		p := routing.Default()
		p.Full = full
		got, err := Build(sampleServer(), p, Options{SocksPort: 10808, BlockIPv6: true})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		var cfg struct {
			Routing struct {
				Rules []ruleJSON `json:"rules"`
			} `json:"routing"`
		}
		if err := json.Unmarshal(got, &cfg); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		// First rule with an IP list that covers the fake-IP pool decides.
		var tag string
		for _, r := range cfg.Routing.Rules {
			for _, ip := range r.IP {
				if ip == routing.FakeIPCIDR || ip == "198.18.0.0/15" {
					tag = r.OutboundTag
				}
			}
			if tag != "" {
				break
			}
		}
		if tag != routing.OutboundDirect {
			t.Errorf("full=%v: fake-IP pool -> %q, want direct", full, tag)
		}
	}
}

func TestBuildPostQuantum(t *testing.T) {
	s := sampleServer()
	s.Security, s.Network, s.Flow = vless.SecurityReality, vless.NetworkXHTTP, "xtls-rprx-vision"
	s.Encryption, s.PQV = "mlkem768x25519plus.native.0rtt.KEY", "VERIFY"
	out, err := buildProxyOutbound(s, false)
	if err != nil {
		t.Fatal(err)
	}
	// Vision over a non-raw transport is valid once VLESS encryption is on.
	for _, want := range []string{`"encryption":"mlkem768x25519plus.native.0rtt.KEY"`, `"flow":"xtls-rprx-vision"`} {
		if !strings.Contains(string(out.Settings), want) {
			t.Errorf("settings %s lack %s", out.Settings, want)
		}
	}
	if out.StreamSettings.RealitySettings.Mldsa65Verify != "VERIFY" {
		t.Errorf("mldsa65Verify not passed: %+v", out.StreamSettings.RealitySettings)
	}
}

// "Авто" skips servers that fail Check; one bad link must not stop the rest.
func TestCheckRejectsBadPQV(t *testing.T) {
	s := &vless.ServerConfig{UUID: "b831381d-6324-4d53-ad4f-8cda48b30811", Host: "h.com", Port: 443, Security: vless.SecurityReality, PublicKey: "k", PQV: "junk"}
	if Check(s) == nil {
		t.Error("a malformed pqv passed")
	}
	s.PQV = strings.Repeat("A", 2603) // 1952 bytes in raw base64
	if err := Check(s); err != nil {
		t.Error(err)
	}
}
