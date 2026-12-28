package relay

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHost puts stand-ins for the server's system tools into s.bin. They log
// every systemctl call to calls and keep unit state as files in dir/state.
type fakeHost struct {
	units, calls string
}

const fakeSystemctl = `#!/bin/sh
echo "$*" >>"$FAKE/calls"
[ "$1" != start ] || [ -z "$FAKE_SLOW" ] || sleep 1
case "$1" in
is-active)
	for u; do :; done
	[ "$u" = kub-relay.service ] && [ -n "$FAKE_BAD" ] && grep -qF "$FAKE_BAD" "$FAKE_UNITS/kub-relay.service" 2>/dev/null && exit 3
	[ -e "$FAKE/state/$u" ] || exit 3 ;;
start) shift; for u; do : >"$FAKE/state/$u"; done ;;
stop|disable) for u; do rm -f "$FAKE/state/$u"; done ;;
esac
exit 0
`

func newFakeHost(t *testing.T, s *testServer) *fakeHost {
	t.Helper()
	dir := t.TempDir()
	h := &fakeHost{units: filepath.Join(dir, "units"), calls: filepath.Join(dir, "calls")}
	os.Mkdir(h.units, 0o755)
	os.Mkdir(filepath.Join(dir, "state"), 0o755)
	for name, body := range map[string]string{
		"systemctl": fakeSystemctl,
		"ss":        "#!/bin/sh\n[ -z \"$FAKE_BUSY\" ] || echo LISTEN\n",
		"timeout":   "#!/bin/sh\n[ -z \"$FAKE_NOTARGET\" ]\n",
		"id":        "#!/bin/sh\necho \"${FAKE_UID:-0}\"\n",
		"sudo":      "#!/bin/sh\n[ -z \"$FAKE_NOSUDO\" ] || exit 1\nshift\nexec \"$@\"\n",
		"proxyd":    "#!/bin/sh\n",
	} {
		if err := os.WriteFile(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldDir, oldProxyd, oldSettle := unitDir, proxydPaths, settle
	unitDir, proxydPaths, settle = h.units, filepath.Join(s.bin, "proxyd"), 0
	t.Cleanup(func() { unitDir, proxydPaths, settle = oldDir, oldProxyd, oldSettle })
	s.env = []string{"FAKE=" + dir, "FAKE_UNITS=" + h.units}
	return h
}

func (h *fakeHost) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.units, name))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func forward(port int, target string) Forward {
	return Forward{ListenPort: port, Target: netip.MustParseAddrPort(target)}
}

func TestApplyFresh(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	if err := s.login(t).apply(t.Context(), forward(443, "198.51.100.7:8443")); err != nil {
		t.Fatal(err)
	}
	sock, svc := h.read(t, unitSocket), h.read(t, unitService)
	for _, want := range []string{unitMark + "\n", "\nListenStream=443\n", "\nNoDelay=true\n", "\nKeepAlive=true\n", "\nWantedBy=sockets.target\n"} {
		if !strings.Contains(sock, want) {
			t.Errorf("socket lacks %q:\n%s", want, sock)
		}
	}
	for _, want := range []string{unitMark + "\n", "/proxyd --connections-max=4096 198.51.100.7:8443\n", "\nLimitNOFILE=32768\n", "\nDynamicUser=yes\n"} {
		if !strings.Contains(svc, want) {
			t.Errorf("service lacks %q:\n%s", want, svc)
		}
	}
	b, _ := os.ReadFile(h.calls)
	calls := string(b)
	if !strings.Contains(calls, "enable kub-relay.socket\n") {
		t.Errorf("socket not enabled:\n%s", calls)
	}
	if r := strings.Index(calls, "daemon-reload\n"); r < 0 || r > strings.Index(calls, "start kub-relay.socket\n") {
		t.Errorf("started before daemon-reload:\n%s", calls)
	}
}

func TestApplyIPv6(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	c := s.login(t)
	f := forward(443, "[2001:db8::1]:443")
	if err := c.apply(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	if svc := h.read(t, unitService); !strings.Contains(svc, " [2001:db8::1]:443\n") {
		t.Error(svc)
	}
	if st, err := c.status(t.Context()); err != nil || !st.Forward.equal(f) {
		t.Errorf("status = %+v, %v", st, err)
	}
}

func TestApplyRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		env   string
		setup func(h *fakeHost)
		want  error
	}{
		"target": {env: "FAKE_NOTARGET=1", want: ErrTargetUnreachable},
		"port":   {env: "FAKE_BUSY=1", want: ErrPortBusy},
		"proxyd": {setup: func(*fakeHost) { proxydPaths = "/nonexistent" }, want: ErrNoProxyd},
		"foreign": {setup: func(h *fakeHost) {
			os.WriteFile(filepath.Join(h.units, unitService), []byte("[Unit]\n"), 0o644)
		}, want: ErrForeignUnits},
	} {
		t.Run(name, func(t *testing.T) {
			s := startServer(t)
			h := newFakeHost(t, s)
			if tc.setup != nil {
				tc.setup(h)
			}
			s.env = append(s.env, tc.env)
			before := h.read(t, unitService)
			err := s.login(t).apply(t.Context(), forward(443, "198.51.100.7:443"))
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if h.read(t, unitService) != before || h.read(t, unitSocket) != "" {
				t.Error("units changed")
			}
		})
	}
}

func TestApplyRetarget(t *testing.T) {
	s := startServer(t)
	newFakeHost(t, s)
	c := s.login(t)
	if err := c.apply(t.Context(), forward(443, "198.51.100.7:443")); err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "FAKE_BUSY=1") // by our own socket now
	next := forward(443, "198.51.100.8:443")
	if err := c.apply(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	st, err := c.status(t.Context())
	if err != nil || !st.Installed || !st.Active || !st.TargetOK || !st.Forward.equal(next) {
		t.Errorf("status = %+v, %v", st, err)
	}
	if err := c.apply(t.Context(), forward(8443, "198.51.100.8:443")); !errors.Is(err, ErrPortBusy) {
		t.Errorf("another busy port: %v", err)
	}
}

func TestRetargetUnreachableKeepsOld(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	c := s.login(t)
	old := forward(443, "198.51.100.7:443")
	if err := c.apply(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	os.Remove(h.calls)
	s.env = append(s.env, "FAKE_NOTARGET=1")
	if err := c.apply(t.Context(), forward(443, "198.51.100.8:443")); !errors.Is(err, ErrTargetUnreachable) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(h.calls); strings.Contains(string(b), "stop") {
		t.Errorf("working relay was stopped:\n%s", b)
	}
	if st, err := c.status(t.Context()); err != nil || !st.Active || !st.Forward.equal(old) {
		t.Errorf("status = %+v, %v", st, err)
	}
}

func TestStatusIgnoresLoginShellOutput(t *testing.T) {
	s := startServer(t)
	newFakeHost(t, s)
	c := s.login(t)
	f := forward(443, "198.51.100.7:443")
	if err := c.apply(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	s.banner = "Welcome back!\n"
	if st, err := c.status(t.Context()); err != nil || !st.Forward.equal(f) {
		t.Errorf("status = %+v, %v", st, err)
	}
}

// A comment in a legacy encoding makes grep treat the file as binary.
func TestRemoveKeyKeepsNonUTF8(t *testing.T) {
	s := startServer(t)
	s.env = []string{"LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	c := s.login(t)
	const line = "restrict ssh-ed25519 AAAAmine kub-connect-relay"
	file := filepath.Join(s.home, ".ssh", "authorized_keys")
	os.Mkdir(filepath.Dir(file), 0o700)
	const others = "ssh-rsa AAA \xc2\xe0\xf1\xff\nssh-rsa BBB plain\n"
	os.WriteFile(file, []byte(others+line+"\n"), 0o600)
	if err := c.removeKey(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != others {
		t.Errorf("other keys damaged: %q", b)
	}
}

func TestApplyRollback(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	s.env = append(s.env, "FAKE_BAD=198.51.100.66")
	c := s.login(t)
	if err := c.apply(t.Context(), forward(443, "198.51.100.66:443")); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("err = %v", err)
	}
	if h.read(t, unitSocket)+h.read(t, unitService) != "" {
		t.Error("failed fresh install left units behind")
	}
	good := forward(443, "198.51.100.7:443")
	if err := c.apply(t.Context(), good); err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t.Context(), forward(8443, "198.51.100.66:443")); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("err = %v", err)
	}
	if st, err := c.status(t.Context()); err != nil || !st.Active || !st.Forward.equal(good) {
		t.Errorf("old relay not restored: %+v, %v", st, err)
	}
}

func TestStatusNotInstalled(t *testing.T) {
	s := startServer(t)
	newFakeHost(t, s)
	if st, err := s.login(t).status(t.Context()); err != nil || st.Installed || st.Active {
		t.Errorf("status = %+v, %v", st, err)
	}
}

func TestExtraPorts(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	c := s.login(t)
	f := forward(443, "[2001:db8::1]:8443")
	if err := c.apply(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	os.Remove(h.calls)
	f.Extra = []int{80, 2096}
	if err := c.apply(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	if svc := h.read(t, "kub-relay-2096.service"); !strings.Contains(svc, " [2001:db8::1]:2096\n") || !strings.Contains(svc, "\nRequires=kub-relay-2096.socket\n") {
		t.Error(svc)
	}
	// Users connected through the main port must not notice.
	if b, _ := os.ReadFile(h.calls); strings.Contains(string(b), "stop kub-relay.") {
		t.Errorf("main relay restarted:\n%s", b)
	}
	st, err := c.status(t.Context())
	if err != nil || !st.Forward.equal(f) || !st.ExtraOK[80] || !st.ExtraOK[2096] {
		t.Errorf("status = %+v, %v", st, err)
	}

	f.Target, f.Extra = netip.MustParseAddrPort("198.51.100.8:443"), []int{2096}
	if err := c.apply(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	if h.read(t, "kub-relay-80.socket")+h.read(t, "kub-relay-80.service") != "" {
		t.Error("removed port left units")
	}
	if b, _ := os.ReadFile(h.calls); !strings.Contains(string(b), "disable kub-relay-80.socket\n") {
		t.Errorf("removed port not disabled:\n%s", b)
	}
	if st, err := c.status(t.Context()); err != nil || !st.Forward.equal(f) {
		t.Errorf("status = %+v, %v", st, err)
	}
	if err := c.uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if l, _ := os.ReadDir(h.units); len(l) != 0 {
		t.Errorf("left: %v", l)
	}
}

func TestExtraPortsRollback(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	c := s.login(t)
	old := forward(443, "198.51.100.7:443")
	old.Extra = []int{80}
	if err := c.apply(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "FAKE_BAD=198.51.100.66")
	bad := forward(443, "198.51.100.66:443")
	bad.Extra = []int{2096}
	if err := c.apply(t.Context(), bad); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("err = %v", err)
	}
	if st, err := c.status(t.Context()); err != nil || !st.Active || !st.Forward.equal(old) || !st.ExtraOK[80] {
		t.Errorf("not restored: %+v, %v", st, err)
	}
	if h.read(t, "kub-relay-2096.socket") != "" {
		t.Error("new port left behind")
	}
}

func TestExtraPortForeignUnit(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	os.WriteFile(filepath.Join(h.units, "kub-relay-80.socket"), []byte("[Unit]\n"), 0o644)
	f := forward(443, "198.51.100.7:443")
	f.Extra = []int{80}
	if err := s.login(t).apply(t.Context(), f); !errors.Is(err, ErrForeignUnits) || h.read(t, "kub-relay-80.socket") != "[Unit]\n" {
		t.Errorf("err = %v", err)
	}
}

func TestUninstall(t *testing.T) {
	s := startServer(t)
	h := newFakeHost(t, s)
	c := s.login(t)
	if err := c.uninstall(t.Context()); err != nil {
		t.Errorf("nothing installed: %v", err)
	}
	if err := c.apply(t.Context(), forward(443, "198.51.100.7:443")); err != nil {
		t.Fatal(err)
	}
	if err := c.uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h.read(t, unitSocket)+h.read(t, unitService) != "" {
		t.Error("units left")
	}
	os.WriteFile(filepath.Join(h.units, unitSocket), []byte("[Unit]\n"), 0o644)
	if err := c.uninstall(t.Context()); !errors.Is(err, ErrForeignUnits) || h.read(t, unitSocket) == "" {
		t.Errorf("foreign unit: %v", err)
	}
}

func TestKeys(t *testing.T) {
	s := startServer(t)
	c := s.login(t)
	file := filepath.Join(s.home, ".ssh", "authorized_keys")
	const line = "restrict ssh-ed25519 AAAAmine kub-connect-relay"

	if err := c.addKey(t.Context(), line); err != nil { // no ~/.ssh yet
		t.Fatal(err)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("new file: %v, %v", fi, err)
	}
	if err := c.removeKey(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(file); err != nil || len(b) != 0 {
		t.Errorf("after removing the only key: %q, %v", b, err)
	}

	const other = "ssh-rsa AAA other" // no trailing newline
	os.WriteFile(file, []byte(other), 0o600)
	for range 2 {
		if err := c.addKey(t.Context(), line); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(file); string(b) != other+"\n"+line+"\n" {
		t.Errorf("after add: %q", b)
	}
	if err := c.removeKey(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != other+"\n" {
		t.Errorf("after remove: %q", b)
	}
}

func TestCheckRoot(t *testing.T) {
	s := startServer(t)
	newFakeHost(t, s)
	c := s.login(t)
	base := s.env
	if err := c.checkRoot(t.Context()); err != nil {
		t.Errorf("root: %v", err)
	}
	s.env = append(base[:len(base):len(base)], "FAKE_UID=1000")
	if err := c.checkRoot(t.Context()); err != nil {
		t.Errorf("sudo: %v", err)
	}
	s.env = append(s.env, "FAKE_NOSUDO=1")
	if err := c.checkRoot(t.Context()); !errors.Is(err, ErrNotRoot) {
		t.Errorf("no sudo: %v", err)
	}
}
