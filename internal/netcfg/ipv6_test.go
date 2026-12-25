package netcfg

import (
	"net"
	"testing"
)

func TestRunUpToleratesIPv6FailureOnlyWithoutIPv6(t *testing.T) {
	v4fail := []string{"go", "no-such-subcommand"}
	v6fail := []string{"go", "no-such-subcommand", "-6"}
	if err := runUp([][]string{v6fail}, false); err != nil {
		t.Errorf("host without IPv6: %v", err)
	}
	if err := runUp([][]string{v6fail}, true); err == nil {
		t.Error("host with IPv6: a failed capture would leak, want error")
	}
	if err := runUp([][]string{v4fail}, false); err == nil {
		t.Error("IPv4 failure must stay fatal")
	}
}

func TestIsIPv6Command(t *testing.T) {
	c := fullCfg()
	c.BlockIPv6 = true
	for name, cmds := range map[string][][]string{
		"linux": linuxFullUpCommands(c, "192.168.1.1", "eth0"),
		"win":   winFullUpCommands(c, "192.168.1.1", "7"),
	} {
		n := 0
		for _, cmd := range cmds {
			if isIPv6Command(cmd) {
				n++
			}
		}
		if n != 2 {
			t.Errorf("%s: %d IPv6 commands, want 2", name, n)
		}
	}
}

func TestRoutableIPv6(t *testing.T) {
	for s, want := range map[string]bool{
		"2001:db8::1/64": true, "fd00::1/64": true, "fe80::1/64": false, "::1/128": false, "192.168.1.2/24": false,
	} {
		ip, n, _ := net.ParseCIDR(s)
		n.IP = ip
		if got := routableIPv6(n); got != want {
			t.Errorf("%s = %v, want %v", s, got, want)
		}
	}
}
