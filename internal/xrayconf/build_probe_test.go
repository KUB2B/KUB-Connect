package xrayconf

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/xtls/xray-core/infra/conf/serial"

	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
)

type probeCfg struct {
	Inbounds []map[string]any `json:"inbounds"`
	Routing  struct {
		Rules []map[string]any `json:"rules"`
	} `json:"routing"`
	Stats  map[string]any `json:"stats"`
	Policy struct {
		System map[string]any `json:"system"`
	} `json:"policy"`
}

func buildProbe(t *testing.T, servers []*vless.ServerConfig, opts Options) probeCfg {
	t.Helper()
	raw, err := BuildMulti(servers, routing.Default(), opts)
	if err != nil {
		t.Fatal(err)
	}
	var c probeCfg
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func probeInbound(c probeCfg) map[string]any {
	for _, in := range c.Inbounds {
		if in["tag"] == ProbeInboundTag {
			return in
		}
	}
	return nil
}

func TestProbeInboundRoutesToProxy(t *testing.T) {
	c := buildProbe(t, []*vless.ServerConfig{sampleServer()}, Options{ProbePort: 20000})
	in := probeInbound(c)
	if in == nil || in["listen"] != "127.0.0.1" || in["port"] != float64(20000) || in["protocol"] != "socks" {
		t.Fatalf("probe inbound = %v", in)
	}
	r := c.Routing.Rules[0]
	tags, _ := r["inboundTag"].([]any)
	if len(tags) != 1 || tags[0] != ProbeInboundTag || r["outboundTag"] != "proxy" {
		t.Fatalf("rules[0] = %v", r)
	}
}

func TestProbeInboundBalanced(t *testing.T) {
	c := buildProbe(t, balancedServers(), Options{ProbePort: 20000})
	r := c.Routing.Rules[0]
	if r["balancerTag"] != "proxy" || r["outboundTag"] != nil {
		t.Fatalf("rules[0] = %v", r)
	}
}

func TestNoProbeInboundByDefault(t *testing.T) {
	c := buildProbe(t, []*vless.ServerConfig{sampleServer()}, Options{})
	if probeInbound(c) != nil || len(c.Inbounds) != 1 {
		t.Fatalf("inbounds = %v", c.Inbounds)
	}
	if _, ok := c.Routing.Rules[0]["inboundTag"]; ok {
		t.Fatalf("unexpected probe rule: %v", c.Routing.Rules[0])
	}
}

func TestStatsEnabled(t *testing.T) {
	c := buildProbe(t, []*vless.ServerConfig{sampleServer()}, Options{})
	if c.Stats == nil || c.Policy.System["statsOutboundUplink"] != true || c.Policy.System["statsOutboundDownlink"] != true {
		t.Fatalf("stats=%v policy=%v", c.Stats, c.Policy.System)
	}
}

func TestBuildProbeLoadsInXray(t *testing.T) {
	t.Setenv("XRAY_LOCATION_ASSET", "../../data")
	for _, servers := range [][]*vless.ServerConfig{balancedServers(), balancedServers()[:1]} {
		raw, err := BuildMulti(servers, routing.Default(), Options{ProbePort: 20000, BlockIPv6: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := serial.LoadJSONConfig(bytes.NewReader(raw)); err != nil {
			t.Fatalf("xray rejected config: %v", err)
		}
	}
}
