package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func subLink(uuidPrefix, host, name string) string {
	return "vless://" + uuidPrefix + "831381d-6324-4d53-ad4f-8cda48b30811@" + host + ":443?security=tls&sni=" + host + "#" + name
}

var (
	linkA = subLink("a", "a.example.com", "A")
	linkB = subLink("b", "b.example.com", "B")
	linkC = subLink("c", "c.example.com", "C")
)

// fakeSub is a subscription endpoint whose body and status can change between
// requests.
type fakeSub struct {
	mu     sync.Mutex
	body   string
	status int
	hits   atomic.Int32
	srv    *httptest.Server
}

func newFakeSub(t *testing.T, links ...string) *fakeSub {
	f := &fakeSub{body: strings.Join(links, "\n"), status: 200}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("subscription-userinfo", "upload=1; download=2; total=10; expire=99")
		w.WriteHeader(f.status)
		w.Write([]byte(f.body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSub) set(status int, links ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body = status, strings.Join(links, "\n")
}

func (f *fakeSub) url() string { return f.srv.URL + "/sub/secret-token?x=1" }

// countFactory wraps the service factory and counts sessions started.
func countFactory(svc *Service) *atomic.Int32 {
	var n atomic.Int32
	inner := svc.deps.Factory
	svc.deps.Factory = func(c ConnConfig) (Connector, error) {
		n.Add(1)
		return inner(c)
	}
	return &n
}

func activeName(svc *Service) string {
	st := svc.GetState()
	if st.ActiveServer < 0 {
		return ""
	}
	return st.Servers[st.ActiveServer].Name
}

func onlySubID(t *testing.T, svc *Service) string {
	t.Helper()
	st := svc.GetState()
	if len(st.Subscriptions) != 1 {
		t.Fatalf("subscriptions = %d, want 1", len(st.Subscriptions))
	}
	return st.Subscriptions[0].ID
}

func TestAddSubscriptionViaAddServer(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	sub := newFakeSub(t, linkA, linkB, "vmess://x")
	if err := svc.AddServer(sub.url()); err != nil {
		t.Fatalf("AddServer: %v", err)
	}
	st := svc.GetState()
	if len(st.Servers) != 2 || st.ActiveServer != 0 {
		t.Fatalf("servers=%d active=%d", len(st.Servers), st.ActiveServer)
	}
	id := onlySubID(t, svc)
	if id == "" || st.Servers[0].SubID != id || st.Servers[1].SubID != id {
		t.Fatalf("SubIDs not set: %q %+v", id, st.Servers)
	}
	s := st.Subscriptions[0]
	if s.Skipped != 1 || s.Total != 10 || s.Expire != 99 || s.UpdatedAt == 0 {
		t.Fatalf("subscription DTO = %+v", s)
	}
}

func TestAddSubscriptionFailsKeepsNothing(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	sub := newFakeSub(t)
	sub.set(500)
	if err := svc.AddServer(sub.url()); err == nil {
		t.Fatal("want error")
	}
	st := svc.GetState()
	if len(st.Subscriptions) != 0 || len(st.Servers) != 0 {
		t.Fatalf("state changed: %+v", st)
	}
}

func TestRefreshKeepsActiveByIdentity(t *testing.T) {
	svc, _, _, _ := connectReadyService(t) // manual server at index 0
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	id := onlySubID(t, svc)
	if err := svc.SetActiveServer(2); err != nil { // B
		t.Fatal(err)
	}
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	sub.set(200, linkC, linkB)
	if err := svc.RefreshSubscription(id); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := activeName(svc); got != "B" {
		t.Fatalf("active = %q, want B", got)
	}
	if starts.Load() != 1 {
		t.Fatalf("sessions started = %d, want 1 (no reconnect)", starts.Load())
	}
	if svc.GetState().Servers[0].SubID != "" {
		t.Fatal("manual server must stay first and untouched")
	}
}

func TestRefreshActiveRemovedReconnects(t *testing.T) {
	svc, _, _, captured := testDeps(t)
	if err := svc.UpdateSettings(SettingsDTO{Mode: "proxy"}); err != nil {
		t.Fatal(err)
	}
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	id := onlySubID(t, svc)
	if err := svc.SetActiveServer(1); err != nil { // B
		t.Fatal(err)
	}
	starts := countFactory(svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	sub.set(200, linkC)
	if err := svc.RefreshSubscription(id); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := activeName(svc); got != "C" {
		t.Fatalf("active = %q, want C", got)
	}
	if starts.Load() != 2 {
		t.Fatalf("sessions started = %d, want 2 (reconnect)", starts.Load())
	}
	if !strings.Contains(string(captured.XrayJSON), "c.example.com") {
		t.Fatal("new session must use server C")
	}
	if svc.GetState().Conn != string(ConnConnected) {
		t.Fatalf("conn = %s", svc.GetState().Conn)
	}
}

func TestRefreshEmptyKeepsServers(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	id := onlySubID(t, svc)
	before := svc.GetState().Subscriptions[0].UpdatedAt
	sub.set(200, "vmess://only")
	if err := svc.RefreshSubscription(id); err == nil {
		t.Fatal("want error")
	}
	st := svc.GetState()
	if len(st.Servers) != 2 {
		t.Fatalf("servers = %d, want 2 kept", len(st.Servers))
	}
	if st.Subscriptions[0].LastError == "" || st.Subscriptions[0].UpdatedAt != before {
		t.Fatalf("subscription = %+v", st.Subscriptions[0])
	}
	// A later success clears the error.
	sub.set(200, linkA)
	if err := svc.RefreshSubscription(id); err != nil {
		t.Fatal(err)
	}
	if e := svc.GetState().Subscriptions[0].LastError; e != "" {
		t.Fatalf("LastError = %q, want cleared", e)
	}
}

func TestRemoveSubscriptionActiveConnectedRefused(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	if err := svc.UpdateSettings(SettingsDTO{Mode: "proxy"}); err != nil {
		t.Fatal(err)
	}
	sub := newFakeSub(t, linkA)
	mustAdd(t, svc, sub.url())
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	err := svc.RemoveSubscription(onlySubID(t, svc))
	if err == nil || !strings.Contains(err.Error(), "сначала отключитесь") {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoveSubscriptionDropsOnlyItsServers(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	mustAdd(t, svc, sampleLink)
	if err := svc.SetActiveServer(2); err != nil { // manual
		t.Fatal(err)
	}
	if err := svc.RemoveSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	st := svc.GetState()
	if len(st.Servers) != 1 || len(st.Subscriptions) != 0 || st.ActiveServer != 0 || st.Servers[0].SubID != "" {
		t.Fatalf("state = %+v", st)
	}
}

func TestRefreshStaleSkipsJustUpdated(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	sub := newFakeSub(t, linkA)
	mustAdd(t, svc, sub.url())
	hits := sub.hits.Load()
	svc.RefreshStale(time.Now().Add(30 * time.Second))
	if sub.hits.Load() != hits {
		t.Fatal("a subscription updated seconds ago must not be fetched again")
	}
	// The provider interval no longer delays refreshes: minutes are enough.
	svc.RefreshStale(time.Now().Add(2 * time.Minute))
	if sub.hits.Load() != hits+1 {
		t.Fatal("subscription must be fetched")
	}
}

func TestConnectRefreshesSubscriptions(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	if err := svc.UpdateSettings(SettingsDTO{Mode: "proxy"}); err != nil {
		t.Fatal(err)
	}
	sub := newFakeSub(t, linkA)
	mustAdd(t, svc, sub.url())
	svc.mu.Lock()
	svc.state.Subscriptions[0].UpdatedAt = time.Now().Add(-time.Hour)
	svc.mu.Unlock()
	hits := sub.hits.Load()
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for sub.hits.Load() == hits {
		if time.Now().After(deadline) {
			t.Fatal("connect must refresh subscriptions in the background")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSnapshotHidesSubscriptionToken(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	sub := newFakeSub(t, linkA)
	mustAdd(t, svc, sub.url())
	s := svc.GetState().Subscriptions[0]
	if strings.Contains(s.Host, "secret") || strings.Contains(s.Name, "secret") || strings.Contains(s.Host, "/") {
		t.Fatalf("token leaked: %+v", s)
	}
}

func TestRefreshPrefersExactMatchForActive(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	// Same Host+Port+UUID, different SNI/name: panels emit such variants.
	v1 := "vless://a831381d-6324-4d53-ad4f-8cda48b30811@a.example.com:443?security=tls&sni=one.com#V1"
	v2 := "vless://a831381d-6324-4d53-ad4f-8cda48b30811@a.example.com:443?security=tls&sni=two.com#V2"
	sub := newFakeSub(t, v1, v2)
	mustAdd(t, svc, sub.url())
	if err := svc.SetActiveServer(1); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshSubscription(onlySubID(t, svc)); err != nil {
		t.Fatal(err)
	}
	if got := activeName(svc); got != "V2" {
		t.Fatalf("active = %q, want V2", got)
	}
}

func TestApplyCopiesProviderInfo(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("support-url", "https://t.me/help")
		w.Header().Set("profile-web-page-url", "javascript:alert(1)")
		w.Header().Set("announce", "Привет")
		w.Write([]byte(linkA))
	}))
	defer srv.Close()
	mustAdd(t, svc, srv.URL+"/sub/x")
	s := svc.GetState().Subscriptions[0]
	if s.SupportURL != "https://t.me/help" || s.WebPageURL != "" || s.Announce != "Привет" {
		t.Fatalf("dto = %+v", s)
	}
}
