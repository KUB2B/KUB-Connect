package subscription

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	linkA = "vless://b831381d-6324-4d53-ad4f-8cda48b30811@a.example.com:443?security=reality&pbk=k&sni=x.com#A"
	linkB = "vless://c831381d-6324-4d53-ad4f-8cda48b30811@b.example.com:443?security=tls&sni=b.example.com#B"
)

var plain = linkA + "\r\nvmess://eyJhZGQiOiJ4In0=\n\n" + linkB + "\n"

func checkDecoded(t *testing.T, body string) {
	t.Helper()
	servers, skipped := Decode([]byte(body))
	if len(servers) != 2 || skipped != 1 {
		t.Fatalf("got %d servers, %d skipped; want 2, 1", len(servers), skipped)
	}
	if servers[0].Name != "A" || servers[1].Host != "b.example.com" {
		t.Fatalf("unexpected servers: %+v %+v", servers[0], servers[1])
	}
}

func TestDecodeBase64Std(t *testing.T) {
	checkDecoded(t, base64.StdEncoding.EncodeToString([]byte(plain))+"\n")
}

func TestDecodeBase64URLNoPad(t *testing.T) {
	checkDecoded(t, base64.RawURLEncoding.EncodeToString([]byte(plain)))
}

func TestDecodePlainText(t *testing.T) {
	checkDecoded(t, plain)
}

func TestParseUserInfo(t *testing.T) {
	up, down, total, exp := parseUserInfo("upload=1; download=2; total=10; expire=1700000000")
	if up != 1 || down != 2 || total != 10 || exp != 1700000000 {
		t.Fatalf("got %d %d %d %d", up, down, total, exp)
	}
	up, down, total, exp = parseUserInfo(" expire=5;total=7 ;download=3;upload=4")
	if up != 4 || down != 3 || total != 7 || exp != 5 {
		t.Fatalf("reordered: got %d %d %d %d", up, down, total, exp)
	}
	up, down, total, exp = parseUserInfo("garbage; upload=x")
	if up != 0 || down != 0 || total != 0 || exp != 0 {
		t.Fatalf("garbage: got %d %d %d %d", up, down, total, exp)
	}
}

func TestFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "v2rayN/") {
			t.Errorf("User-Agent = %q, want v2rayN/ prefix", r.Header.Get("User-Agent"))
		}
		w.Header().Set("profile-title", "base64:"+base64.StdEncoding.EncodeToString([]byte("Мой VPN")))
		w.Header().Set("profile-update-interval", "12")
		w.Header().Set("subscription-userinfo", "upload=1; download=2; total=3; expire=4")
		w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(plain))))
	}))
	defer srv.Close()

	res, err := Fetch(context.Background(), srv.URL+"/sub/token", "1.2.3", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Servers) != 2 || res.Skipped != 1 {
		t.Fatalf("got %d servers, %d skipped", len(res.Servers), res.Skipped)
	}
	if res.Info.Title != "Мой VPN" || res.Info.UpdateInterval != 12*time.Hour {
		t.Fatalf("info = %+v", res.Info)
	}
	if res.Info.Upload != 1 || res.Info.Download != 2 || res.Info.Total != 3 || res.Info.Expire != 4 {
		t.Fatalf("userinfo = %+v", res.Info)
	}
}

func TestFetchPlainTitle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("profile-title", "Plain")
		w.Write([]byte(plain))
	}))
	defer srv.Close()
	res, err := Fetch(context.Background(), srv.URL, "1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Info.Title != "Plain" || res.Info.UpdateInterval != 0 {
		t.Fatalf("info = %+v", res.Info)
	}
}

func TestFetchErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/500":
			http.Error(w, "boom", 500)
		case "/empty":
			w.Write([]byte("vmess://only\ntrojan://x@y:1\n"))
		case "/huge":
			w.Write([]byte(strings.Repeat("a", 5<<20)))
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	if _, err := Fetch(ctx, srv.URL+"/500", "1", ""); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500: err = %v", err)
	}
	if _, err := Fetch(ctx, srv.URL+"/empty", "1", ""); err == nil || !strings.Contains(err.Error(), "нет поддерживаемых серверов") {
		t.Fatalf("empty: err = %v", err)
	}
	if _, err := Fetch(ctx, "ftp://example.com/sub", "1", ""); err == nil {
		t.Fatal("ftp: want error")
	}
	if _, err := Fetch(ctx, srv.URL+"/huge", "1", ""); err == nil {
		t.Fatal("huge: want error")
	}
}

func TestFetchRefusesHTTPSDowngrade(t *testing.T) {
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(plain))
	}))
	defer plainSrv.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainSrv.URL+r.URL.Path, http.StatusFound)
	}))
	defer tlsSrv.Close()
	prev := client.Transport
	client.Transport = tlsSrv.Client().Transport // trust the test cert
	defer func() { client.Transport = prev }()

	if _, err := Fetch(context.Background(), tlsSrv.URL+"/sub/token", "1", ""); err == nil {
		t.Fatal("https→http redirect must be refused (token would leak in clear text)")
	}
}

func TestDecodeMixedVlessHy2(t *testing.T) {
	servers, skipped := Decode([]byte(linkA + "\nhy2://p@h:443#H\nvmess://x\n"))
	if len(servers) != 2 || skipped != 1 {
		t.Fatalf("got %d servers, %d skipped; want 2, 1", len(servers), skipped)
	}
	if !servers[1].IsHysteria2() {
		t.Fatal("second server must be hysteria2")
	}
}

func TestFetchProviderHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("support-url", "https://t.me/help")
		w.Header().Set("profile-web-page-url", "https://panel.example.com/me")
		w.Header().Set("announce", "base64:"+base64.StdEncoding.EncodeToString([]byte("DE на обслуживании")))
		w.Write([]byte(plain))
	}))
	defer srv.Close()
	res, err := Fetch(context.Background(), srv.URL, "1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Info.SupportURL != "https://t.me/help" || res.Info.WebPageURL != "https://panel.example.com/me" || res.Info.Announce != "DE на обслуживании" {
		t.Fatalf("info = %+v", res.Info)
	}
}

func TestSafeLink(t *testing.T) {
	for in, want := range map[string]string{
		"https://x.example":        "https://x.example",
		" http://x.example/p ":     "http://x.example/p",
		"tg://resolve?domain=help": "tg://resolve?domain=help",
		"javascript:alert(1)":      "",
		"file:///etc/passwd":       "",
		"https://":                 "",
		"":                         "",
	} {
		if got := safeLink(in); got != want {
			t.Errorf("safeLink(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnnounceTruncated(t *testing.T) {
	if got := []rune(cleanAnnounce(strings.Repeat("я", 300))); len(got) != 200 {
		t.Fatalf("len = %d", len(got))
	}
}
