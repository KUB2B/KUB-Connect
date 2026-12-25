package core

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/features/routing"
	rsession "github.com/xtls/xray-core/features/routing/session"

	approuting "github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
	"github.com/zki/vless-client/internal/xrayconf"
)

// TestFullTunnelRoutesDomainsByIP asks a real xray router where full-tunnel
// connections go. In proxy mode apps hand xray a domain, so the IP rules (LAN,
// geoip:ru, exceptions) only work if the domain gets resolved.
func TestFullTunnelRoutesDomainsByIP(t *testing.T) {
	sv, err := vless.Parse("vless://" + e2eTestUUID + "@127.0.0.1:1?security=none")
	if err != nil {
		t.Fatal(err)
	}
	for _, servers := range [][]*vless.ServerConfig{{sv}, {sv, sv}} { // single, balancer
		raw, err := xrayconf.BuildMulti(servers, approuting.Profile{Full: true, CustomDirectIPs: []string{"203.0.113.7"}},
			xrayconf.Options{SocksPort: freeTCPPort(t)})
		if err != nil {
			t.Fatal(err)
		}
		var cfg map[string]any
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		// Static hosts answer instead of the network.
		cfg["dns"].(map[string]any)["hosts"] = map[string]any{
			"lan.test": "192.168.1.5", "exception.test": "203.0.113.7",
			"site.test": []string{"8.8.8.8", "2001:db8::1"}, // dual-stack must not hit the IPv6 block
		}
		raw, _ = json.Marshal(cfg)
		inst, err := Start(raw)
		if err != nil {
			t.Fatal(err)
		}
		defer inst.Stop()
		r := inst.inner.GetFeature(routing.RouterType()).(routing.Router)

		pick := func(target string, sniffed string) string {
			ob := &session.Outbound{Target: net.TCPDestination(net.ParseAddress(target), 443)}
			if sniffed != "" {
				ob.RouteTarget = net.TCPDestination(net.DomainAddress(sniffed), 443)
			}
			ctx := session.ContextWithOutbounds(context.Background(), []*session.Outbound{ob})
			route, err := r.PickRoute(rsession.AsRoutingContext(ctx))
			if err != nil {
				return "default"
			}
			return route.GetOutboundTag()
		}
		proxy := "proxy"
		if len(servers) > 1 {
			proxy = "proxy-0" // fallback until the observatory has results
		}
		for _, c := range []struct{ target, sniffed, want string }{
			{"lan.test", "", "direct"},
			{"exception.test", "", "direct"},
			{"site.test", "", proxy},
			{"8.8.8.8", "", proxy},
			{"192.168.1.5", "", "direct"},
			{"2001:db8::1", "", "block"},
			// TUN: the packet's own address decides, not a lookup of the SNI.
			{"198.18.0.9", "site.test", "direct"},
			{"8.8.8.8", "lan.test", proxy},
		} {
			if got := pick(c.target, c.sniffed); got != c.want {
				t.Errorf("%d server(s): %s (sni %q) -> %s, want %s", len(servers), c.target, c.sniffed, got, c.want)
			}
		}
	}
}

const e2eTestUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"

func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
