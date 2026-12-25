package sysproxy

import (
	"net"
	"os/exec"
	"strconv"
	"testing"
)

func TestClearStaleLinux(t *testing.T) {
	// A throwaway keyfile backend: the developer's own settings stay untouched.
	t.Setenv("GSETTINGS_BACKEND", "keyfile")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := exec.LookPath("gsettings"); err != nil {
		t.Skip("no gsettings")
	}
	if _, err := getSetting("org.gnome.system.proxy", "mode"); err != nil {
		t.Skip("no GNOME proxy schema")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	check := func(name, host string, wantCleared bool, wantMode string) {
		t.Helper()
		if err := runAll(setCommands(host, port)); err != nil {
			t.Fatal(err)
		}
		cleared, err := ClearStale()
		mode, _ := getSetting("org.gnome.system.proxy", "mode")
		if err != nil || cleared != wantCleared || mode != wantMode {
			t.Errorf("%s (port %s): cleared=%v mode=%s err=%v", name, strconv.Itoa(port), cleared, mode, err)
		}
	}
	check("live proxy", "127.0.0.1", false, "'manual'")
	l.Close()
	check("remote proxy", "10.0.0.1", false, "'manual'")
	check("dead local proxy", "127.0.0.1", true, "'none'")
	if cleared, err := ClearStale(); cleared || err != nil {
		t.Errorf("already off: cleared=%v err=%v", cleared, err)
	}
}
