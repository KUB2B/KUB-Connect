package sysproxy

import (
	"net"
	"strings"
	"time"
)

// ClearStale turns off a GNOME proxy left pointing at our local SOCKS port by a
// run that died without cleanup. Like the Windows version it only touches a
// loopback proxy whose port nobody listens on, and does not restore the proxy
// the user had before.
func ClearStale() (bool, error) {
	s, err := readLinuxProxyState()
	if err != nil {
		return false, err
	}
	if s.mode != "'manual'" || s.host != "'127.0.0.1'" {
		return false, nil
	}
	addr, ok := localSocksAddr(staleSocksPrefix + strings.TrimSpace(s.port))
	if !ok {
		return false, nil
	}
	if c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
		c.Close()
		return false, nil
	}
	return true, runAll([][]string{{"gsettings", "set", "org.gnome.system.proxy", "mode", "none"}})
}
