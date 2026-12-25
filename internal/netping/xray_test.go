package netping

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zki/vless-client/internal/core"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestViaProxy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()

	port := freePort(t)
	cfg := fmt.Sprintf(`{"inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":"socks","settings":{"auth":"noauth"}}],"outbounds":[{"protocol":"freedom"}]}`, port)
	inst, err := core.Start([]byte(cfg))
	if err != nil {
		t.Fatalf("core.Start: %v", err)
	}
	defer inst.Stop()

	socks := fmt.Sprintf("socks5://127.0.0.1:%d", port)
	d, err := ViaProxy(socks, target.URL, 5*time.Second)
	if err != nil || d <= 0 {
		t.Fatalf("ViaProxy = %v, %v", d, err)
	}

	closed := freePort(t)
	if _, err := ViaProxy(socks, fmt.Sprintf("http://127.0.0.1:%d/", closed), 2*time.Second); err == nil {
		t.Fatal("unreachable target must fail")
	}
}
