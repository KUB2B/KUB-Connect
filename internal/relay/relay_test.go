package relay

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func request(s *testServer) AddRequest {
	return AddRequest{Host: s.Host, SSHPort: s.Port, User: "root", Password: testPassword,
		Fingerprint: ssh.FingerprintSHA256(s.key), ListenPort: 443, TargetIP: "198.51.100.7", TargetPort: 443}
}

func setup(t *testing.T, opts ...func(*testServer)) (*testServer, *fakeHost, *Manager) {
	t.Helper()
	s := startServer(t, opts...)
	return s, newFakeHost(t, s), NewManager(filepath.Join(t.TempDir(), "kub", "relays.json"))
}

func authorizedKeys(s *testServer) string {
	b, _ := os.ReadFile(filepath.Join(s.home, ".ssh", "authorized_keys"))
	return string(b)
}

func mustAdd(t *testing.T, m *Manager, r AddRequest) View {
	t.Helper()
	if err := m.Add(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	l, err := m.List()
	if err != nil || len(l) != 1 {
		t.Fatalf("List = %v, %v", l, err)
	}
	return l[0]
}

func listenPort(t *testing.T) (int, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port, ln
}

func TestAddAndReload(t *testing.T) {
	s, _, m := setup(t)
	if fp, err := m.Fingerprint(t.Context(), s.Host, s.Port); err != nil || fp != ssh.FingerprintSHA256(s.key) {
		t.Fatalf("Fingerprint = %q, %v", fp, err)
	}
	r := request(s)
	r.ListenPort, _ = listenPort(t)
	r.Domain = "127.0.0.1"
	v := mustAdd(t, m, r)
	if v.Target != "198.51.100.7:443" || v.Domain != "127.0.0.1" {
		t.Errorf("view = %+v", v)
	}
	calls := s.passwordCalls.Load()
	got := NewManager(m.path).Check(t.Context(), v.ID)
	if !got.SSH || !got.Installed || !got.Active || !got.PortOpen || !got.TargetOK || !got.DomainOK || got.Error != "" {
		t.Errorf("Check = %+v", got)
	}
	if s.passwordCalls.Load() != calls {
		t.Error("Check used the password")
	}
	b, err := os.ReadFile(m.path)
	if err != nil || strings.Contains(string(b), testPassword) {
		t.Errorf("file holds the password (%v)", err)
	}
	if fi, _ := os.Stat(m.path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode())
	}
	if err := m.Add(t.Context(), r); err == nil {
		t.Error("added the same server twice")
	}
}

func TestAddFingerprintMismatch(t *testing.T) {
	s, _, m := setup(t)
	r := request(s)
	r.Fingerprint = "SHA256:other"
	if err := m.Add(t.Context(), r); !errors.Is(err, ErrHostKeyChanged) {
		t.Errorf("err = %v", err)
	}
	if s.passwordCalls.Load() != 0 {
		t.Error("password sent")
	}
}

func TestAddFailureLeavesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		noKeys bool
		env    string
		want   error
	}{
		"key login disabled": {noKeys: true, want: ErrNoKeyLogin},
		"target unreachable": {env: "FAKE_NOTARGET=1", want: ErrTargetUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, m := setup(t, func(s *testServer) { s.noKeys = tc.noKeys })
			s.env = append(s.env, tc.env)
			if err := m.Add(t.Context(), request(s)); !errors.Is(err, tc.want) {
				t.Errorf("err = %v", err)
			}
			if k := authorizedKeys(s); k != "" {
				t.Errorf("key left: %q", k)
			}
			if l, err := m.List(); err != nil || len(l) != 0 {
				t.Errorf("List = %v, %v", l, err)
			}
		})
	}
}

// The connection is lost while systemd is starting the relay: the script must
// finish on its own, and the app must keep the means to see and remove it.
func TestAddInterrupted(t *testing.T) {
	s, h, m := setup(t)
	s.env = append(s.env, "FAKE_SLOW=1") // two starts, 1 s each
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	if err := m.Add(ctx, request(s)); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("err = %v", err)
	}
	l, err := m.List()
	if err != nil || len(l) != 1 || authorizedKeys(s) == "" {
		t.Fatalf("List = %v, %v; keys %q", l, err, authorizedKeys(s))
	}
	time.Sleep(2 * time.Second)
	if b, _ := os.ReadFile(h.calls); !strings.Contains(string(b), "is-active --quiet kub-relay.service") {
		t.Errorf("script did not reach its last step:\n%s", b)
	}
	if got := m.Check(t.Context(), l[0].ID); !got.Installed || !got.Active {
		t.Errorf("Check = %+v", got)
	}
}

func TestAddSameServerByAnotherName(t *testing.T) {
	s, _, m := setup(t)
	mustAdd(t, m, request(s))
	r := request(s)
	r.Host = "localhost"
	if err := m.Add(t.Context(), r); err == nil {
		t.Error("added twice")
	}
	if l, _ := m.List(); len(l) != 1 {
		t.Errorf("List = %v", l)
	}
}

func TestSyncForwardKeepsNewer(t *testing.T) {
	s, _, m := setup(t)
	v := mustAdd(t, m, request(s))
	seen, newer := forward(443, "198.51.100.7:443"), forward(443, "198.51.100.8:443")
	m.setForward(v.ID, newer)
	m.syncForward(v.ID, seen, forward(443, "198.51.100.6:443")) // a check that began earlier
	if l, _ := m.List(); l[0].Target != newer.Target.String() {
		t.Errorf("overwritten: %+v", l[0])
	}
}

func TestAddValidation(t *testing.T) {
	s, _, m := setup(t)
	for name, change := range map[string]func(*AddRequest){
		"domain target":  func(r *AddRequest) { r.TargetIP = "vpn.example.ru" },
		"unspecified":    func(r *AddRequest) { r.TargetIP = "0.0.0.0" },
		"loopback":       func(r *AddRequest) { r.TargetIP = "127.0.0.1" },
		"zone":           func(r *AddRequest) { r.TargetIP = "2001:db8::1%eth0" },
		"relay itself":   func(r *AddRequest) { r.Host, r.TargetIP = "203.0.113.10", "203.0.113.10" },
		"relay itself 6": func(r *AddRequest) { r.Host, r.TargetIP = "203.0.113.10", "::ffff:203.0.113.10" },
		"port 0":         func(r *AddRequest) { r.ListenPort = 0 },
		"port 65536":     func(r *AddRequest) { r.TargetPort = 65536 },
		"ssh port":       func(r *AddRequest) { r.SSHPort = -1 },
		"listen on ssh":  func(r *AddRequest) { r.ListenPort = r.SSHPort },
		"no user":        func(r *AddRequest) { r.User = "" },
		"bad host":       func(r *AddRequest) { r.Host = "a b" },
	} {
		r := request(s)
		change(&r)
		if err := m.Add(t.Context(), r); err == nil || errors.Is(err, ErrUnreachable) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if s.passwordCalls.Load() != 0 {
		t.Error("connected before validating")
	}
}

func TestCheckStates(t *testing.T) {
	s, _, m := setup(t)
	r := request(s)
	port, ln := listenPort(t)
	r.ListenPort, r.Domain = port, "203.0.113.99"
	v := mustAdd(t, m, r)
	if got := m.Check(t.Context(), v.ID); got.DomainOK || len(got.DomainIPs) != 1 || !got.PortOpen {
		t.Errorf("foreign domain: %+v", got)
	}
	ln.Close()
	if got := m.Check(t.Context(), v.ID); got.PortOpen || !got.Active {
		t.Errorf("closed port: %+v", got)
	}
	s.env = append(s.env, "FAKE_NOTARGET=1")
	if got := m.Check(t.Context(), v.ID); got.TargetOK || !got.Active || !got.SSH {
		t.Errorf("dead target: %+v", got)
	}
}

func TestRetarget(t *testing.T) {
	_, h, m := setup(t)
	s := startServer(t) // another login to the same fake host
	s.bin, s.env = filepath.Dir(proxydPaths), []string{"FAKE=" + filepath.Dir(h.units), "FAKE_UNITS=" + h.units}
	v := mustAdd(t, m, request(s))
	if err := m.Retarget(t.Context(), v.ID, "198.51.100.8", 8443); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.List(); l[0].Target != "198.51.100.8:8443" {
		t.Errorf("view = %+v", l[0])
	}
	if err := m.Retarget(t.Context(), v.ID, "vpn.example.ru", 443); err == nil {
		t.Error("domain accepted")
	}
	// Changed from another computer: the server is the source of truth.
	if err := s.login(t).apply(t.Context(), forward(8443, "198.51.100.9:443")); err != nil {
		t.Fatal(err)
	}
	m.Check(t.Context(), v.ID)
	if l, _ := m.List(); l[0].Target != "198.51.100.9:443" || l[0].ListenPort != 8443 {
		t.Errorf("not refreshed: %+v", l[0])
	}
}

func TestSetExtra(t *testing.T) {
	s, _, m := setup(t)
	r := request(s)
	r.ListenPort, _ = listenPort(t)
	v := mustAdd(t, m, r)
	open, _ := listenPort(t)
	closed, ln := listenPort(t)
	ln.Close()
	if err := m.SetExtra(t.Context(), v.ID, []int{closed, open}); err != nil {
		t.Fatal(err)
	}
	want := []int{open, closed}
	slices.Sort(want)
	if l, _ := m.List(); !slices.Equal(l[0].Extra, want) {
		t.Errorf("view = %+v", l[0])
	}
	got := m.Check(t.Context(), v.ID)
	if len(got.Extra) != 2 || !got.PortOpen {
		t.Fatalf("Check = %+v", got)
	}
	for _, e := range got.Extra {
		if e.Open != (e.Port == open) || !e.TargetOK {
			t.Errorf("extra = %+v", e)
		}
	}
	for name, bad := range map[string][]int{
		"main port": {r.ListenPort}, "ssh port": {s.Port}, "twice": {80, 80}, "range": {70000},
		"too many": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
	} {
		if err := m.SetExtra(t.Context(), v.ID, bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Both changing the address and adding the server again keep the ports.
	if err := m.Retarget(t.Context(), v.ID, "198.51.100.8", 443); err != nil {
		t.Fatal(err)
	}
	if err := m.Forget(v.ID); err != nil {
		t.Fatal(err)
	}
	if v = mustAdd(t, m, r); !slices.Equal(v.Extra, want) {
		t.Errorf("after adding again: %+v", v)
	}
	if err := m.SetExtra(t.Context(), v.ID, nil); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.List(); len(l[0].Extra) != 0 {
		t.Errorf("view = %+v", l[0])
	}
}

func TestRemove(t *testing.T) {
	s, h, m := setup(t)
	v := mustAdd(t, m, request(s))
	if err := m.Remove(t.Context(), v.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.List(); len(l) != 0 || authorizedKeys(s) != "" || h.read(t, unitSocket) != "" {
		t.Errorf("left: %v, keys %q", l, authorizedKeys(s))
	}
}

func TestRemoveUnreachable(t *testing.T) {
	s, _, m := setup(t)
	v := mustAdd(t, m, request(s))
	s.noKeys = true
	if err := m.Remove(t.Context(), v.ID); err == nil {
		t.Fatal("removed without a login")
	}
	if l, _ := m.List(); len(l) != 1 {
		t.Fatal("record lost")
	}
	if err := m.Forget(v.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.List(); len(l) != 0 {
		t.Error("not forgotten")
	}
}

func TestCorruptFile(t *testing.T) {
	s, _, m := setup(t)
	os.MkdirAll(filepath.Dir(m.path), 0o755)
	os.WriteFile(m.path, []byte("{broken"), 0o600)
	if _, err := m.List(); err == nil {
		t.Error("List hid the error")
	}
	if err := m.Add(t.Context(), request(s)); err == nil {
		t.Error("Add succeeded")
	}
	if b, _ := os.ReadFile(m.path); string(b) != "{broken" {
		t.Errorf("file overwritten: %q", b)
	}
}
