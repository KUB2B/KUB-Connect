package core

import (
	"testing"

	xrouting "github.com/xtls/xray-core/features/routing"
	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
	"github.com/zki/vless-client/internal/xrayconf"
)

func TestPickSticky(t *testing.T) {
	p := func(tag string, alive bool, ms int64) xrayconf.Probe {
		return xrayconf.Probe{Tag: tag, Alive: alive, DelayMs: ms}
	}
	cases := []struct {
		name, cur, want string
		probes          []xrayconf.Probe
	}{
		{"first pin takes fastest", "", "proxy-1", []xrayconf.Probe{p("proxy-0", true, 1083), p("proxy-1", true, 1042)}},
		{"close delays keep current (the Mango flap)", "proxy-1", "proxy-1", []xrayconf.Probe{p("proxy-0", true, 1042), p("proxy-1", true, 1083)}},
		{"30% but under 100ms keeps", "proxy-0", "proxy-0", []xrayconf.Probe{p("proxy-0", true, 200), p("proxy-1", true, 120)}},
		{"100ms but under 30% keeps", "proxy-0", "proxy-0", []xrayconf.Probe{p("proxy-0", true, 1000), p("proxy-1", true, 850)}},
		{"clearly faster switches", "proxy-0", "proxy-1", []xrayconf.Probe{p("proxy-0", true, 900), p("proxy-1", true, 300)}},
		{"dead current switches", "proxy-0", "proxy-1", []xrayconf.Probe{p("proxy-0", false, 0), p("proxy-1", true, 2000)}},
		{"all dead keeps", "proxy-0", "proxy-0", []xrayconf.Probe{p("proxy-0", false, 0), p("proxy-1", false, 0)}},
		{"no data yet stays unpinned", "", "", nil},
	}
	for _, c := range cases {
		if got := pickSticky(c.cur, c.probes); got != c.want {
			t.Errorf("%s: pickSticky(%q) = %q, want %q", c.name, c.cur, got, c.want)
		}
	}
}

// TestStickyLoopWiring: a balanced session starts the loop and xray's router
// accepts our pin on the "proxy" balancer.
func TestStickyLoopWiring(t *testing.T) {
	srv := func(port int) *vless.ServerConfig {
		return &vless.ServerConfig{
			Name: "t", Host: "127.0.0.1", Port: port,
			UUID: "b831381d-6324-4d53-ad4f-8cda48b30811", Flow: "xtls-rprx-vision",
			Security: vless.SecurityReality, Network: vless.NetworkTCP,
			SNI: "www.microsoft.com", PublicKey: "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", ShortID: "00", SpiderX: "/",
		}
	}
	cfg, err := xrayconf.BuildMulti([]*vless.ServerConfig{srv(1), srv(2)}, routing.Default(), xrayconf.Options{SocksPort: 38083})
	if err != nil {
		t.Fatalf("BuildMulti: %v", err)
	}
	inst, err := Start(cfg)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer inst.Stop()
	if inst.done == nil {
		t.Fatal("balanced session must start stickyLoop")
	}
	r, ok := inst.inner.GetFeature(xrouting.RouterType()).(xrouting.BalancerOverrider)
	if !ok {
		t.Fatal("router is not a BalancerOverrider")
	}
	if err := r.SetOverrideTarget(xrayconf.BalancerTag, "proxy-1"); err != nil {
		t.Fatalf("SetOverrideTarget: %v", err)
	}
	if got, _ := r.GetOverrideTarget(xrayconf.BalancerTag); got != "proxy-1" {
		t.Errorf("override = %q, want proxy-1", got)
	}
}
