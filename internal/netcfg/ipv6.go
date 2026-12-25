package netcfg

import (
	"net"
	"slices"
)

// runUp is runAll for the full-capture commands, except that a failed IPv6
// command is ignored when the host has no IPv6: the routes cannot be added
// where IPv6 is switched off, and there is nothing to leak. With IPv6 present
// the failure stays fatal, since IPv6 traffic would bypass the VPN.
func runUp(cmds [][]string, hasIPv6 bool) error {
	for _, cmd := range cmds {
		if err := runCommand(cmd); err != nil && (hasIPv6 || !isIPv6Command(cmd)) {
			return err
		}
	}
	return nil
}

// isIPv6Command recognises "ip -6 ..." and "netsh interface ipv6 ...".
func isIPv6Command(cmd []string) bool {
	return slices.Contains(cmd, "-6") || slices.Contains(cmd, "ipv6")
}

// hostHasIPv6 reports whether any interface other than the TUN device has an
// IPv6 address that can reach beyond the link. Unknown counts as yes.
func hostHasIPv6(tunDevice string) bool {
	ifaces, err := net.Interfaces()
	if err != nil {
		return true
	}
	for _, i := range ifaces {
		if i.Name == tunDevice {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil || slices.ContainsFunc(addrs, routableIPv6) {
			return true
		}
	}
	return false
}

func routableIPv6(a net.Addr) bool {
	n, ok := a.(*net.IPNet)
	return ok && n.IP.To4() == nil && n.IP.IsGlobalUnicast()
}
