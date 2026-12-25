package app

import (
	"strings"
	"testing"

	"github.com/zki/vless-client/internal/xrayconf"
)

func proxyService(t *testing.T) (*Service, *fakeConnector, *ConnConfig) {
	t.Helper()
	svc, _, fc, captured := testDeps(t)
	if err := svc.UpdateSettings(SettingsDTO{Mode: "proxy"}); err != nil {
		t.Fatal(err)
	}
	return svc, fc, captured
}

func TestAddSubscriptionEnablesAuto(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	if got := svc.GetState().ActiveAuto; got != onlySubID(t, svc) {
		t.Fatalf("ActiveAuto = %q", got)
	}

	one, _, _ := proxyService(t)
	mustAdd(t, one, newFakeSub(t, linkA).url())
	if got := one.GetState().ActiveAuto; got != "" {
		t.Fatalf("single server: ActiveAuto = %q", got)
	}
}

func TestAddSubscriptionAutoReconnectsWhenConnected(t *testing.T) {
	svc, _, captured := proxyService(t)
	mustAdd(t, svc, sampleLink)
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	if got := svc.GetState().ActiveAuto; got != onlySubID(t, svc) {
		t.Fatalf("ActiveAuto = %q", got)
	}
	if starts.Load() != 2 {
		t.Fatalf("sessions = %d, want 2", starts.Load())
	}
	if !strings.Contains(string(captured.XrayJSON), `"balancers"`) {
		t.Fatal("session must use the balancer")
	}
}

func TestConnectAutoBuildsBalancer(t *testing.T) {
	svc, _, captured := proxyService(t)
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	if err := svc.SetAuto(""); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetAuto(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	js := string(captured.XrayJSON)
	if !strings.Contains(js, `"balancers"`) || !strings.Contains(js, "proxy-1") {
		t.Fatalf("no balancer: %s", js)
	}
}

func TestConnectAutoServerIPsAll(t *testing.T) {
	svc, _, _, captured := testDeps(t) // elevated, TUN
	svc.deps.DefaultInterface = func() (string, error) { return "eth0", nil }
	mustAdd(t, svc, newFakeSub(t, subLink("a", "203.0.113.7", "A"), subLink("b", "203.0.113.8", "B")).url())
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	ips := strings.Join(captured.ServerIPs, ",")
	if !strings.Contains(ips, "203.0.113.7") || !strings.Contains(ips, "203.0.113.8") {
		t.Fatalf("ServerIPs = %v", captured.ServerIPs)
	}
}

func TestSetActiveServerClearsAuto(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetActiveServer(svc.GetState().ActiveServer); err != nil {
		t.Fatal(err)
	}
	if got := svc.GetState().ActiveAuto; got != "" {
		t.Fatalf("ActiveAuto = %q", got)
	}
	if starts.Load() != 2 {
		t.Fatalf("leaving auto must reconnect: sessions = %d", starts.Load())
	}
}

func TestSetAutoRejectsSingleServer(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, newFakeSub(t, linkA).url())
	err := svc.SetAuto(onlySubID(t, svc))
	if err == nil || !strings.Contains(err.Error(), "Авто доступно для подписки с несколькими серверами") {
		t.Fatalf("err = %v", err)
	}
	if err := svc.SetAuto("nope"); err == nil {
		t.Fatal("unknown subscription: want error")
	}
}

func TestRefreshAutoChangedReconnects(t *testing.T) {
	svc, _, captured := proxyService(t)
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	sub.set(200, linkA, linkC)
	if err := svc.RefreshSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 {
		t.Fatalf("sessions = %d, want 2", starts.Load())
	}
	if !strings.Contains(string(captured.XrayJSON), "c.example.com") {
		t.Fatal("new session must include C")
	}
}

func TestRefreshAutoSameNoReconnect(t *testing.T) {
	svc, _, _ := proxyService(t)
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("sessions = %d, want 1", starts.Load())
	}
}

func TestRemoveAutoSubscriptionConnectedRefused(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink)
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveSubscription(onlySubID(t, svc)); err == nil || !strings.Contains(err.Error(), "сначала отключитесь") {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoveAutoSubscriptionClearsAuto(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink)
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	if err := svc.RemoveSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if st := svc.GetState(); st.ActiveAuto != "" || len(st.Servers) != 1 {
		t.Fatalf("state = %+v", st)
	}
}

type probingConnector struct {
	fakeConnector
	probes []xrayconf.Probe
}

func (p *probingConnector) Probes() ([]xrayconf.Probe, error) { return p.probes, nil }

func TestAutoStatusMapsProbes(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink) // global index 0, not in the subscription
	mustAdd(t, svc, newFakeSub(t, linkA, linkB, linkC).url())
	pc := &probingConnector{probes: []xrayconf.Probe{
		{Tag: "proxy-0", Alive: true, DelayMs: 80},
		{Tag: "proxy-1", Alive: true, DelayMs: 40},
		{Tag: "proxy-2", Alive: false},
	}}
	svc.deps.Factory = func(ConnConfig) (Connector, error) { return pc, nil }
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	st := svc.AutoStatus()
	if !st.Active || st.Current != 2 || len(st.Servers) != 3 {
		t.Fatalf("status = %+v", st)
	}
	for i, s := range st.Servers {
		if s.Index != i+1 || !s.Checked {
			t.Fatalf("server %d = %+v", i, s)
		}
	}
	if st.Servers[2].Alive || st.Servers[1].DelayMs != 40 {
		t.Fatalf("servers = %+v", st.Servers)
	}
}

func TestAutoStatusNotAuto(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if st := svc.AutoStatus(); st.Active {
		t.Fatalf("status = %+v", st)
	}
}

// I1: one unbuildable server must not break the whole auto session.
func TestAutoSkipsUnbuildableServer(t *testing.T) {
	svc, _, captured := proxyService(t)
	mustAdd(t, svc, newFakeSub(t, linkA, "hy2://p@bad.example.com:443/?insecure=1#BAD", linkB).url())
	if err := svc.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	js := string(captured.XrayJSON)
	if strings.Contains(js, "bad.example.com") || !strings.Contains(js, "b.example.com") || !strings.Contains(js, `"balancers"`) {
		t.Fatalf("config: %s", js)
	}
}

// I2: a subscription that shrinks to one server leaves auto mode.
func TestRefreshShrinkToOneClearsAuto(t *testing.T) {
	svc, _, _ := proxyService(t)
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	sub.set(200, linkC)
	if err := svc.RefreshSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if st := svc.GetState(); st.ActiveAuto != "" || activeName(svc) != "C" {
		t.Fatalf("auto=%q active=%q", st.ActiveAuto, activeName(svc))
	}
}

// I3: in auto mode a manual server is not in use and can be removed.
func TestRemoveManualServerWhileAutoConnected(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink) // index 0
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	if err := svc.SetActiveServer(0); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetAuto(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveServer(0); err != nil {
		t.Fatalf("RemoveServer: %v", err)
	}
}

// 3x-ui picks a random sid/sni per request and panels put the remaining
// traffic into the name: none of that may drop a live session.
func TestRefreshAutoCosmeticChangeNoReconnect(t *testing.T) {
	link := func(host, pbk, sni, sid, spx, name string) string {
		return "vless://b831381d-6324-4d53-ad4f-8cda48b30811@" + host + ":443?security=reality&pbk=" + pbk +
			"&sni=" + sni + "&sid=" + sid + "&spx=" + spx + "#" + name
	}
	svc, _, _ := proxyService(t)
	sub := newFakeSub(t, link("a.example.com", "k", "s1", "aa", "x", "A-10GB"), linkB)
	mustAdd(t, svc, sub.url())
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	sub.set(200, link("a.example.com", "k", "s2", "bb", "y", "A-9GB"), linkB)
	if err := svc.RefreshSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("cosmetic change: sessions = %d, want 1", starts.Load())
	}
	sub.set(200, link("a.example.com", "k2", "s2", "bb", "y", "A-9GB"), linkB)
	if err := svc.RefreshSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 {
		t.Fatalf("new public key: sessions = %d, want 2", starts.Load())
	}
}

type pinnedConnector struct{ probingConnector }

func (*pinnedConnector) Pinned() string { return "proxy-0" }

// xray reports 99999999 ms for a dead server; it must not reach the UI.
func TestAutoStatusDeadPinnedHasNoDelay(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, newFakeSub(t, linkA, linkB).url())
	pc := &pinnedConnector{}
	pc.probes = []xrayconf.Probe{{Tag: "proxy-0", DelayMs: 99999999}, {Tag: "proxy-1", DelayMs: 99999999}}
	svc.deps.Factory = func(ConnConfig) (Connector, error) { return pc, nil }
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	st := svc.AutoStatus()
	if st.Current != st.Servers[0].Index {
		t.Errorf("Current = %d, want the pinned server", st.Current)
	}
	for _, s := range st.Servers {
		if s.DelayMs != 0 || s.Alive {
			t.Errorf("dead server: %+v", s)
		}
	}
}
