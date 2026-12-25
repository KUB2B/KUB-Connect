package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zki/vless-client/internal/store"
)

// telegramService is an unprivileged service in Telegram mode with no servers.
// The returned counter counts direct connections to Telegram.
func telegramService(t *testing.T) (*Service, *fakeConnector, *atomic.Int32) {
	t.Helper()
	tgDefaultPort = 0 // never touch the machine's real 1443
	t.Cleanup(func() { tgDefaultPort = 1443 })
	svc, _, fc, _ := testDepsElevation(t, false)
	direct := new(atomic.Int32)
	svc.deps.TelegramDial = func(context.Context, string, string) (net.Conn, error) {
		direct.Add(1)
		return nil, errors.New("test: no network")
	}
	if err := svc.SetAppMode("telegram"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Disconnect() })
	return svc, fc, direct
}

// telegramClient opens a connection the way Telegram does after its user
// followed the link.
func telegramClient(t *testing.T, svc *Service) net.Conn {
	t.Helper()
	u, err := url.Parse(svc.TelegramLink())
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := hex.DecodeString(strings.TrimPrefix(u.Query().Get("secret"), "dd"))
	init := make([]byte, 64)
	rand.Read(init)
	init[0] = 1
	key := sha256.Sum256(append(append([]byte{}, init[8:40]...), secret...))
	b, _ := aes.NewCipher(key[:])
	plain := append([]byte{}, init...)
	copy(plain[56:], []byte{0xdd, 0xdd, 0xdd, 0xdd, 2, 0})
	enc := make([]byte, 64)
	cipher.NewCTR(b, init[40:56]).XORKeyStream(enc, plain)
	copy(init[56:], enc[56:])
	c, err := net.Dial("tcp", "127.0.0.1:"+u.Query().Get("port"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.Write(init)
	return c
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func listening(port int) bool {
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err == nil {
		c.Close()
	}
	return err == nil
}

// link sets Telegram up and turns the mode off again.
func link(t *testing.T, svc *Service) {
	t.Helper()
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	telegramClient(t, svc)
	eventually(t, "Telegram linked", func() bool { return svc.GetState().Telegram.Connected })
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
}

// toVPN switches to a VPN session in proxy mode.
func toVPN(t *testing.T, svc *Service) {
	t.Helper()
	if err := svc.SetAppMode("vpn"); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, svc, sampleLink)
	if err := svc.UpdateSettings(SettingsDTO{Mode: "proxy"}); err != nil {
		t.Fatal(err)
	}
}

func TestTelegramNeedsNoServerOrAdmin(t *testing.T) {
	svc, fc, direct := telegramService(t)
	svc.deps.TelegramCheck = func() (time.Duration, error) { return 40 * time.Millisecond, nil }
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if h := waitHealth(t, svc, "ok"); h.DelayMs != 40 {
		t.Errorf("health = %+v", h)
	}
	if st := svc.GetState(); st.Conn != "connected" || st.Telegram.Connected || fc.started {
		t.Errorf("state = %+v, vpn started = %v", st.Telegram, fc.started)
	}
	telegramClient(t, svc)
	eventually(t, "connected", func() bool { return svc.GetState().Telegram.Connected && direct.Load() > 0 })
	port := svc.GetState().Telegram.Port
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	st := svc.GetState()
	if listening(port) || st.Telegram.Connected || !st.Telegram.WasConnected || st.Health.State != "" {
		t.Errorf("after disconnect: listening=%v %+v", listening(port), st)
	}
}

func TestVPNModeNeverDialsDirect(t *testing.T) {
	svc, _, direct := telegramService(t)
	link(t, svc)
	port := svc.GetState().Telegram.Port
	toVPN(t, svc)
	before := direct.Load()

	var captured ConnConfig
	factory := svc.deps.Factory
	svc.deps.Factory = func(c ConnConfig) (Connector, error) { captured = c; return factory(c) }
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if !listening(port) {
		t.Fatal("a linked Telegram must keep working over the VPN")
	}
	// Nothing answers on the SOCKS port: the VPN is dead.
	c := telegramClient(t, svc)
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a dead VPN must drop the connection, got %v", err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", captured.SocksPort))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	telegramClient(t, svc)
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	if up, err := ln.Accept(); err != nil {
		t.Errorf("Telegram did not go through the session's SOCKS inbound: %v", err)
	} else {
		up.Close()
	}
	if direct.Load() != before {
		t.Error("Telegram went around the VPN")
	}
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if listening(port) {
		t.Error("the proxy outlived the VPN session")
	}
}

func TestVPNModeIgnoresUnlinkedTelegram(t *testing.T) {
	svc, _, _ := telegramService(t)
	if err := svc.Connect(); err != nil { // turned on, but never set up in Telegram
		t.Fatal(err)
	}
	port := svc.GetState().Telegram.Port
	_ = svc.Disconnect()
	toVPN(t, svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if listening(port) {
		t.Error("the proxy listens although Telegram never used it")
	}
}

func TestPortAndSecretSurviveRestart(t *testing.T) {
	svc, _, _ := telegramService(t)
	link(t, svc)
	want := svc.TelegramLink()
	again, err := New(svc.deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Disconnect() })
	if err := again.Connect(); err != nil {
		t.Fatal(err)
	}
	if got := again.TelegramLink(); got != want || want == "" {
		t.Error("the link changed after a restart")
	}
	if again.GetState().AppMode != "telegram" || !again.state.Telegram.Linked {
		t.Error("the mode was not kept")
	}
	secret := again.state.Telegram.Secret
	for _, l := range again.Logs() {
		if strings.Contains(l, secret) {
			t.Error("the secret got into the log")
		}
	}
}

func TestBusyPort(t *testing.T) {
	svc, _, _ := telegramService(t)
	link(t, svc)
	port := svc.GetState().Telegram.Port
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	if err := svc.Connect(); err == nil {
		t.Fatal("expected an error")
	}
	st := svc.GetState()
	if st.Conn != "error" || !st.Telegram.PortBusy || st.LastError != fmt.Sprintf("Порт %d недоступен", port) {
		t.Errorf("state = %s %q %+v", st.Conn, st.LastError, st.Telegram)
	}

	// The VPN itself does not depend on the port.
	toVPN(t, svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if st := svc.GetState(); st.Conn != "connected" || !st.Telegram.PortBusy {
		t.Errorf("vpn: %s %+v", st.Conn, st.Telegram)
	}
	_ = svc.Disconnect()

	if err := svc.SetAppMode("telegram"); err != nil {
		t.Fatal(err)
	}
	if err := svc.ChangeTelegramPort(); err != nil {
		t.Fatal(err)
	}
	st = svc.GetState()
	if st.Conn != "connected" || st.Telegram.Port == port || st.Telegram.PortBusy || svc.state.Telegram.Linked {
		t.Errorf("after the change: %s %+v", st.Conn, st.Telegram)
	}
}

func TestUseTelegram(t *testing.T) {
	svc, fc, _ := telegramService(t)
	toVPN(t, svc)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetAppMode("telegram"); err == nil {
		t.Error("the mode must be locked while connected")
	}

	fc.stopErr = errors.New("routes are stuck")
	if err := svc.UseTelegram(); err == nil {
		t.Fatal("expected the cleanup error")
	}
	if st := svc.GetState(); st.AppMode != "vpn" || st.Conn != "error" {
		t.Errorf("a failed disconnect changed the mode: %s %s", st.AppMode, st.Conn)
	}
	fc.stopErr = nil
	if err := svc.UseTelegram(); err != nil {
		t.Fatal(err)
	}
	if st := svc.GetState(); st.AppMode != "telegram" || st.Conn != "connected" || svc.VPNProxy() != "" {
		t.Errorf("state = %s %s", st.AppMode, st.Conn)
	}
}

func TestAutoConnectTelegram(t *testing.T) {
	svc, _, _ := telegramService(t)
	svc.state.Settings.Mode = store.ModeTUN
	svc.state.Settings.AutoConnect = true
	if svc.WantsElevatedAutoConnect() {
		t.Error("the Telegram mode needs no admin rights")
	}
	svc.MaybeAutoConnect()
	if svc.GetState().Conn != "connected" {
		t.Error("not connected at startup")
	}
}

// Servers may come, change and go: the Telegram mode does not use them.
func TestServersDoNotTouchTelegramSession(t *testing.T) {
	svc, fc, _ := telegramService(t)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	proxy := svc.tg
	sub := newFakeSub(t, linkA, linkB)
	mustAdd(t, svc, sub.url())
	mustAdd(t, svc, sampleLink)
	if err := svc.SetActiveServer(2); err != nil {
		t.Fatal(err)
	}
	if svc.AutoStatus().Active {
		t.Error("the balancer is reported although no VPN runs")
	}
	if err := svc.RemoveServer(2); err != nil {
		t.Errorf("an unused server cannot be removed: %v", err)
	}
	if err := svc.RemoveSubscription(onlySubID(t, svc)); err != nil {
		t.Errorf("an unused subscription cannot be removed: %v", err)
	}
	if svc.tg != proxy || svc.GetState().Conn != "connected" || fc.started {
		t.Error("the Telegram session was restarted")
	}
}

func TestOldStateLoadsAsVPN(t *testing.T) {
	svc, _, _, _ := testDeps(t)
	if err := os.WriteFile(svc.deps.StatePath, []byte(`{"settings":{"mode":"proxy"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := New(svc.deps)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.GetState().AppMode; got != "vpn" {
		t.Errorf("AppMode = %q", got)
	}
}
