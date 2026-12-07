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

func balancedServers() []*vless.ServerConfig {
	a, b := sampleServer(), sampleServer()
	b.Host = "b.example.com"
	b.Flow = ""
	// xray validates the Reality key length at load time.
	a.PublicKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	b.PublicKey = a.PublicKey
	return []*vless.ServerConfig{a, b, hy2Server()}
}

type balancedCfg struct {
	Outbounds   []map[string]any `json:"outbounds"`
	Observatory map[string]any   `json:"observatory"`
	Routing     struct {
		Balancers []map[string]any `json:"balancers"`
		Rules     []map[string]any `json:"rules"`
	} `json:"routing"`
}

func buildBalanced(t *testing.T, opts Options) balancedCfg {
	t.Helper()
	raw, err := BuildMulti(balancedServers(), routing.Default(), opts)
	if err != nil {
		t.Fatalf("BuildMulti: %v", err)
	}
	var cfg balancedCfg
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestBuildMultiSingleEqualsBuild(t *testing.T) {
	one, err := Build(sampleServer(), routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatal(err)
	}
	multi, err := BuildMulti([]*vless.ServerConfig{sampleServer()}, routing.Default(), Options{SocksPort: 10808})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(one, multi) {
		t.Fatalf("single-server BuildMulti differs from Build:\n%s\n%s", one, multi)
	}
}

func TestBuildBalanced(t *testing.T) {
	cfg := buildBalanced(t, Options{})
	var tags []string
	for _, o := range cfg.Outbounds {
		tags = append(tags, o["tag"].(string))
	}
	if strings.Join(tags, ",") != "proxy-0,proxy-1,proxy-2,direct,block" {
		t.Fatalf("outbound tags = %v", tags)
	}
	if cfg.Outbounds[2]["protocol"] != "hysteria" {
		t.Errorf("proxy-2 protocol = %v", cfg.Outbounds[2]["protocol"])
	}
	if sel, _ := cfg.Observatory["subjectSelector"].([]any); len(sel) != 1 || sel[0] != "proxy-" {
		t.Errorf("observatory.subjectSelector = %v", cfg.Observatory["subjectSelector"])
	}
	if cfg.Observatory["probeURL"] != "https://www.gstatic.com/generate_204" || cfg.Observatory["probeInterval"] != "2m" || cfg.Observatory["enableConcurrency"] != true {
		t.Errorf("observatory = %v", cfg.Observatory)
	}
	if len(cfg.Routing.Balancers) != 1 {
		t.Fatalf("balancers = %v", cfg.Routing.Balancers)
	}
	b := cfg.Routing.Balancers[0]
	if b["tag"] != "proxy" || b["fallbackTag"] != "proxy-0" || path(b, "strategy", "type") != "leastPing" {
		t.Errorf("balancer = %v", b)
	}
	if sel, _ := b["selector"].([]any); len(sel) != 1 || sel[0] != "proxy-" {
		t.Errorf("balancer.selector = %v", b["selector"])
	}
	balanced := 0
	for _, r := range cfg.Routing.Rules {
		if r["outboundTag"] == "proxy" {
			t.Errorf("rule still targets outbound proxy: %v", r)
		}
		if r["balancerTag"] == "proxy" {
			balanced++
			if r["outboundTag"] != nil {
				t.Errorf("balancer rule has outboundTag: %v", r)
			}
		}
	}
	if balanced == 0 {
		t.Error("no rule routes to the balancer")
	}
}

func TestBuildBalancedBindAndMux(t *testing.T) {
	cfg := buildBalanced(t, Options{BindInterface: "eth0", Mux: true})
	for i, o := range cfg.Outbounds[:3] {
		if path(o, "streamSettings", "sockopt", "interface") != "eth0" {
			t.Errorf("proxy-%d lacks sockopt.interface", i)
		}
	}
	if cfg.Outbounds[0]["mux"] == nil || cfg.Outbounds[1]["mux"] == nil {
		t.Error("vless outbounds must keep mux")
	}
	if cfg.Outbounds[2]["mux"] != nil {
		t.Error("hy2 outbound must not have mux")
	}
}

func TestBuildBalancedLoadsInXray(t *testing.T) {
	t.Setenv("XRAY_LOCATION_ASSET", "../../data")
	raw, err := BuildMulti(balancedServers(), routing.Default(), Options{BindInterface: "eth0", Mux: true, BlockIPv6: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serial.LoadJSONConfig(bytes.NewReader(raw)); err != nil {
		t.Fatalf("xray rejected config: %v", err)
	}
}

func TestBuildMultiEmpty(t *testing.T) {
	if _, err := BuildMulti(nil, routing.Default(), Options{}); err == nil {
		t.Fatal("want error")
	}
}
