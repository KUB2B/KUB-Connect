package vless

import "testing"

func mustLink(t *testing.T, link string) *ServerConfig {
	t.Helper()
	c, err := ParseLink(link)
	if err != nil {
		t.Fatalf("ParseLink(%q): %v", link, err)
	}
	return c
}

func TestParseHy2Basic(t *testing.T) {
	c := mustLink(t, "hysteria2://pass@hy.example.com:443/?sni=cdn.example.com#HY")
	if !c.IsHysteria2() || c.Protocol != ProtocolHysteria2 {
		t.Fatalf("protocol = %q", c.Protocol)
	}
	if c.Host != "hy.example.com" || c.Port != 443 || c.Password != "pass" || c.SNI != "cdn.example.com" || c.Name != "HY" || c.HopPorts != "" {
		t.Fatalf("got %+v", c)
	}
}

func TestParseHy2ShortScheme(t *testing.T) {
	c := mustLink(t, "hy2://pass@h:8443")
	if c.Port != 8443 || c.SNI != "h" || !c.IsHysteria2() {
		t.Fatalf("got %+v", c)
	}
}

func TestParseHy2DefaultPort(t *testing.T) {
	if c := mustLink(t, "hy2://pass@h/"); c.Port != 443 {
		t.Fatalf("port = %d", c.Port)
	}
}

func TestParseHy2PortRange(t *testing.T) {
	cases := []struct {
		link, hop string
		port      int
	}{
		{"hy2://p@h:20000-30000", "20000-30000", 20000},
		{"hy2://p@h:443,5000-6000", "443,5000-6000", 443},
		{"hy2://p@h:443/?mport=7000-8000", "7000-8000", 443},
		{"hy2://p@[2001:db8::1]:1000-2000#v6", "1000-2000", 1000},
	}
	for _, tc := range cases {
		c := mustLink(t, tc.link)
		if c.Port != tc.port || c.HopPorts != tc.hop {
			t.Errorf("%s: port=%d hop=%q", tc.link, c.Port, c.HopPorts)
		}
	}
	if c := mustLink(t, "hy2://p@[2001:db8::1]:1000-2000#v6"); c.Host != "2001:db8::1" || c.Name != "v6" {
		t.Errorf("ipv6 host = %q name = %q", c.Host, c.Name)
	}
}

func TestParseHy2Obfs(t *testing.T) {
	c := mustLink(t, "hy2://p@h:443/?obfs=salamander&obfs-password=x")
	if c.Obfs != "salamander" || c.ObfsPassword != "x" {
		t.Fatalf("got %+v", c)
	}
	if _, err := ParseLink("hy2://p@h:443/?obfs=salamander"); err == nil {
		t.Error("salamander without password must fail")
	}
	if _, err := ParseLink("hy2://p@h:443/?obfs=other&obfs-password=x"); err == nil {
		t.Error("unknown obfs must fail")
	}
}

func TestParseHy2AuthEscaped(t *testing.T) {
	if c := mustLink(t, "hy2://us%40er:p%3Aw@h:443"); c.Password != "us@er:p:w" {
		t.Fatalf("password = %q", c.Password)
	}
	// Raw '@' inside the auth: the last '@' separates the host.
	if c := mustLink(t, "hy2://a@b@h:443"); c.Password != "a@b" || c.Host != "h" {
		t.Fatalf("got %+v", c)
	}
}

func TestParseHy2Pin(t *testing.T) {
	c := mustLink(t, "hy2://p@h:443/?insecure=1&pinSHA256=AB:CD")
	if !c.Insecure || c.PinSHA256 != "AB:CD" {
		t.Fatalf("got %+v", c)
	}
}

func TestParseHy2Insecure(t *testing.T) {
	if c := mustLink(t, "hy2://p@h:443/?insecure=1"); !c.Insecure {
		t.Error("insecure=1 → true")
	}
	if c := mustLink(t, "hy2://p@h:443"); c.Insecure {
		t.Error("default insecure must be false")
	}
}

func TestParseLinkDispatch(t *testing.T) {
	c := mustLink(t, "vless://b831381d-6324-4d53-ad4f-8cda48b30811@example.com:443?security=tls#v")
	if c.IsHysteria2() {
		t.Error("vless link parsed as hysteria2")
	}
	for _, bad := range []string{"vmess://x", "hy2://@h:443", "hy2://h:443", "hy2://p@:443", "hy2://p@h:99999"} {
		if _, err := ParseLink(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}
