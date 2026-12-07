package app

import (
	"fmt"
	"net"
)

// freeSocksPort returns preferred when it can be bound on loopback, otherwise a
// free port assigned by the OS. The fixed default (10808) is shared with other
// VLESS clients (v2rayN, Nekoray, Hiddify) and can also fall inside a Windows
// reserved port block (Hyper-V/WSL/Docker excluded ranges). In both cases the
// xray socks inbound fails to start with "bind: address already in use"
// ("Only one usage of each socket address ..." on Windows), which used to abort
// the whole connection.
//
// ponytail: the probe binds and releases, so there is a small window before
// xray binds for real; a retry of Connect covers it.
func freeSocksPort(preferred int) (int, error) {
	if preferred > 0 && portFree(preferred) {
		return preferred, nil
	}
	// Take the port from a UDP bind, then check TCP on it: Windows hosts with
	// Hyper-V/WSL exclude UDP port ranges, so a port handed out for TCP is
	// often forbidden for UDP ("access permissions"), never the other way here.
	var last error
	for i := 0; i < 10; i++ {
		port, err := freeUDPPort()
		if err != nil {
			return 0, err
		}
		if last = portCheck(port); last == nil {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free local SOCKS port available: %w", last)
}

// probePort picks the health-check inbound's port. It is TCP-only (no UDP
// relay), so a free TCP port is enough. A var for tests.
var probePort = freeTCPPort

// freeTCPPort asks the OS for a free loopback TCP port.
func freeTCPPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find free local port: %w", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// freeUDPPort asks the OS for a free loopback UDP port.
func freeUDPPort() (int, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find free local port: %w", err)
	}
	defer pc.Close()
	return pc.LocalAddr().(*net.UDPAddr).Port, nil
}

func portFree(port int) bool { return portCheck(port) == nil }

// portCheck reports why the loopback sockets for port are unavailable (nil =
// free). The socks inbound has UDP enabled, so xray binds TCP and UDP alike.
func portCheck(port int) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	l.Close()
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		return err
	}
	pc.Close()
	return nil
}
