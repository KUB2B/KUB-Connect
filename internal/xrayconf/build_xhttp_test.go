package xrayconf

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/xtls/xray-core/infra/conf/serial"

	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
)

func xhttpServer() *vless.ServerConfig {
	s := sampleServer()
	s.PublicKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	s.Network = vless.NetworkXHTTP
	s.Path = "/xh"
	s.WsHost = "cdn.example.com"
	s.Mode = "packet-up"
	s.Extra = `{"xPaddingBytes":"100-1000"}`
	return s
}

func TestBuildXHTTP(t *testing.T) {
	out := proxyOutbound(t, xhttpServer(), Options{})
	ss := out["streamSettings"].(map[string]any)
	xs, _ := ss["xhttpSettings"].(map[string]any)
	if ss["network"] != "xhttp" || xs["path"] != "/xh" || xs["host"] != "cdn.example.com" || xs["mode"] != "packet-up" {
		t.Fatalf("stream = %v", ss)
	}
	if extra, _ := xs["extra"].(map[string]any); extra["xPaddingBytes"] != "100-1000" {
		t.Fatalf("extra = %v", xs["extra"])
	}
}

// Vision needs a raw TCP stream; on grpc/ws/xhttp every connection would fail
// with "XTLS only supports TLS and REALITY directly".
func TestBuildDropsVisionOffTCP(t *testing.T) {
	for _, n := range []vless.Network{vless.NetworkGRPC, vless.NetworkWS, vless.NetworkXHTTP} {
		s := xhttpServer()
		s.Network = n
		s.Flow = "xtls-rprx-vision"
		raw, err := Build(s, routing.Default(), Options{})
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Outbounds []struct {
				Settings struct {
					Vnext []struct {
						Users []struct {
							Flow string `json:"flow"`
						} `json:"users"`
					} `json:"vnext"`
				} `json:"settings"`
			} `json:"outbounds"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if f := cfg.Outbounds[0].Settings.Vnext[0].Users[0].Flow; f != "" {
			t.Errorf("%s: flow = %q", n, f)
		}
	}
	// TCP keeps it.
	s := sampleServer()
	raw, _ := Build(s, routing.Default(), Options{})
	if !bytes.Contains(raw, []byte(`"flow":"xtls-rprx-vision"`)) {
		t.Fatal("tcp must keep vision")
	}
}

func TestBuildXHTTPLoadsInXray(t *testing.T) {
	t.Setenv("XRAY_LOCATION_ASSET", "../../data")
	raw, err := Build(xhttpServer(), routing.Default(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serial.LoadJSONConfig(bytes.NewReader(raw)); err != nil {
		t.Fatalf("xray rejected config: %v", err)
	}
}
