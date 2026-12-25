//go:build !race

// Not under -race: it turns on checkptr, which aborts on the unsafe field access
// xray's Vision uses, and xray's own observatory reads its status unlocked.

package core

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zki/vless-client/internal/netping"
	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
	"github.com/zki/vless-client/internal/xrayconf"
)

// These tests run a real xray server on loopback and connect to it with the
// config the app generates from a share link, so an xray upgrade that breaks
// a protocol or the certificate pin fails here instead of at the user's.

const e2eUUID = "b831381d-6324-4d53-ad4f-8cda48b30811"

// freePort returns a loopback port free for both TCP and UDP.
func freePort(t *testing.T) int {
	t.Helper()
	for range 20 {
		p, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := p.LocalAddr().(*net.UDPAddr).Port
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		p.Close()
		if err == nil {
			l.Close()
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

func startServer(t *testing.T, inbound map[string]any) {
	t.Helper()
	inbound["listen"] = "127.0.0.1"
	cfg, _ := json.Marshal(map[string]any{
		"log":      map[string]any{"loglevel": "error"},
		"inbounds": []any{inbound},
		"outbounds": []any{map[string]any{"protocol": "freedom", "settings": map[string]any{
			"finalRules": []any{map[string]any{"action": "allow"}}, // the target is on loopback
		}}},
	})
	srv, err := StartProbe(cfg)
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	t.Cleanup(func() { srv.Stop() })
}

// fetch connects with the app's config for link and requests target through it.
func fetch(t *testing.T, link, target string) error {
	t.Helper()
	sv, err := vless.ParseLink(link)
	if err != nil {
		t.Fatal(err)
	}
	probe := freePort(t)
	cfg, err := xrayconf.Build(sv, routing.Default(), xrayconf.Options{SocksPort: freePort(t), ProbePort: probe, ProbePassword: "pw", LogLevel: "error"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Stop()
	if _, err := netping.ViaProxy(fmt.Sprintf("socks5://127.0.0.1:%d", probe), target, 4*time.Second); err == nil {
		t.Error("the probe inbound must refuse a client without the password")
	}
	_, err = netping.ViaProxy(fmt.Sprintf("socks5://kub:pw@127.0.0.1:%d", probe), target, 4*time.Second)
	return err
}

func okHandler(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

func TestE2EReality(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(okHandler))
	defer target.Close()
	decoy := httptest.NewTLSServer(http.HandlerFunc(okHandler))
	defer decoy.Close()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	port := freePort(t)
	startServer(t, map[string]any{
		"port": port, "protocol": "vless",
		"settings": map[string]any{"decryption": "none", "clients": []any{map[string]any{"id": e2eUUID, "flow": "xtls-rprx-vision"}}},
		"streamSettings": map[string]any{"network": "tcp", "security": "reality", "realitySettings": map[string]any{
			"dest": decoy.Listener.Addr().String(), "serverNames": []string{"example.com"},
			"privateKey": b64(key.Bytes()), "shortIds": []string{"ab"},
		}},
	})
	link := fmt.Sprintf("vless://%s@127.0.0.1:%d?security=reality&flow=xtls-rprx-vision&sni=example.com&fp=chrome&sid=ab&pbk=%s",
		e2eUUID, port, b64(key.PublicKey().Bytes()))
	if err := fetch(t, link, target.URL); err != nil {
		t.Fatalf("request through reality: %v", err)
	}
}

func TestE2EHysteria2Pin(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(okHandler))
	defer target.Close()
	// httptest's certificate is self-signed: only the pin can make it trusted.
	certSrv := httptest.NewTLSServer(http.HandlerFunc(okHandler))
	defer certSrv.Close()
	cert := certSrv.TLS.Certificates[0]
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	lines := func(typ string, der []byte) []string {
		return strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}))), "\n")
	}
	port := freePort(t)
	startServer(t, map[string]any{
		"port": port, "protocol": "hysteria",
		"settings": map[string]any{"version": 2, "clients": []any{map[string]any{"auth": "secret"}}},
		"streamSettings": map[string]any{
			"network": "hysteria", "hysteriaSettings": map[string]any{"version": 2, "auth": "secret"},
			"security": "tls", "tlsSettings": map[string]any{"alpn": []string{"h3"}, "certificates": []any{map[string]any{
				"certificate": lines("CERTIFICATE", cert.Certificate[0]), "key": lines("PRIVATE KEY", keyDER),
			}}},
		},
	})
	sum := sha256.Sum256(cert.Certificate[0])
	link := func(pin string) string {
		return fmt.Sprintf("hy2://secret@127.0.0.1:%d/?sni=example.com&insecure=1&pinSHA256=%s", port, pin)
	}
	if err := fetch(t, link(hex.EncodeToString(sum[:])), target.URL); err != nil {
		t.Errorf("right pin: %v", err)
	}
	sum[0] ^= 1
	if err := fetch(t, link(hex.EncodeToString(sum[:])), target.URL); err == nil {
		t.Error("wrong pin must be refused")
	}
}

// The balancer must leave a dead server long before the observatory's next
// round (2 minutes), and must not move while the server works.
func TestStickyLeavesDeadServer(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer target.Close()
	prevURL, prevCheck := xrayconf.ProbeURL, stickyCheck
	xrayconf.ProbeURL, stickyCheck = target.URL, 200*time.Millisecond
	defer func() { xrayconf.ProbeURL, stickyCheck = prevURL, prevCheck }()

	servers := map[string]*Instance{}
	var list []*vless.ServerConfig
	for i := range 2 {
		port := freeTCPPort(t)
		srv, err := StartProbe([]byte(fmt.Sprintf(`{"log":{"loglevel":"none"},"inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":"vless",
			"settings":{"decryption":"none","clients":[{"id":%q}]}}],
			"outbounds":[{"protocol":"freedom","settings":{"finalRules":[{"action":"allow"}]}}]}`, port, e2eTestUUID)))
		if err != nil {
			t.Fatal(err)
		}
		defer srv.Stop()
		servers[fmt.Sprintf("proxy-%d", i)] = srv
		sv, err := vless.Parse(fmt.Sprintf("vless://%s@127.0.0.1:%d", e2eTestUUID, port))
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, sv)
	}
	cfg, err := xrayconf.BuildMulti(list, routing.Profile{}, xrayconf.Options{SocksPort: freeTCPPort(t), LogLevel: "error"})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Stop()

	waitPin := func(ok func(string) bool) string {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if p := inst.Pinned(); ok(p) {
				return p
			}
		}
		t.Fatalf("pinned = %q", inst.Pinned())
		return ""
	}
	first := waitPin(func(p string) bool { return p != "" })
	time.Sleep(5 * stickyCheck)
	if p := inst.Pinned(); p != first {
		t.Fatalf("moved %s -> %s although both work", first, p)
	}
	servers[first].Stop()
	second := waitPin(func(p string) bool { return p != first })
	time.Sleep(5 * stickyCheck) // the observatory still calls the dead one alive
	if p := inst.Pinned(); p != second {
		t.Fatalf("went back to the dead server: %s -> %s", second, p)
	}
}
