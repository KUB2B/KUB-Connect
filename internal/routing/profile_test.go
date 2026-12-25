package routing

import (
	"slices"
	"testing"
)

func TestRulesWhitelistDefault(t *testing.T) {
	p := Profile{
		Telegram:           true,
		ForceRUDirect:      true,
		CustomProxyDomains: []string{"openai.com"},
		CustomProxyIPs:     []string{"1.2.3.4/32"},
	}
	rules := p.Rules()

	// RU-direct is a full-tunnel option: in whitelist it would only override
	// proxy matches (RU-hosted presets such as Mango Office never reach the VPN).
	for _, r := range rules {
		if contains(r.Domains, "geosite:category-ru") || contains(r.IPs, "geoip:ru") {
			t.Fatalf("whitelist must ignore ForceRUDirect, got %+v", r)
		}
	}

	last := rules[len(rules)-1]
	if last.Outbound != OutboundDirect || last.Network != "tcp,udp" {
		t.Errorf("last rule = %+v, want catch-all direct tcp,udp", last)
	}

	if !hasProxyDomain(rules, "geosite:telegram") {
		t.Error("expected geosite:telegram -> proxy")
	}
	if !hasProxyDomain(rules, "domain:openai.com") {
		t.Error("expected openai.com -> proxy")
	}
}

func TestRulesTelegramOff(t *testing.T) {
	p := Profile{Telegram: false, ForceRUDirect: true}
	if hasProxyDomain(p.Rules(), "geosite:telegram") {
		t.Error("telegram off: must not route telegram to proxy")
	}
}

func TestRulesRUOff(t *testing.T) {
	p := Profile{Telegram: true, ForceRUDirect: false}
	rules := p.Rules()
	for _, r := range rules {
		if contains(r.Domains, "geosite:category-ru") {
			t.Error("ForceRUDirect off: must not emit category-ru rule")
		}
	}
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func hasProxyDomain(rules []Rule, domain string) bool {
	for _, r := range rules {
		if r.Outbound == OutboundProxy && contains(r.Domains, domain) {
			return true
		}
	}
	return false
}

func TestRulesFullTunnel(t *testing.T) {
	p := Profile{Full: true, Telegram: true, ForceRUDirect: true,
		CustomProxyDomains: []string{"example.com"}}
	rules := p.Rules()

	// Last rule is the catch-all and must now go to proxy.
	last := rules[len(rules)-1]
	if last.Outbound != OutboundProxy || !contains(last.IPs, "0.0.0.0/0") {
		t.Fatalf("full catch-all = %+v, want proxy 0.0.0.0/0", last)
	}

	// Telegram and custom-proxy rules are subsumed and must NOT appear.
	for _, r := range rules {
		for _, d := range r.Domains {
			if d == "geosite:telegram" || d == "example.com" {
				t.Errorf("full mode should omit whitelist proxy rule: %+v", r)
			}
		}
	}

	// RU-Direct and private direct exceptions are kept, before the catch-all.
	var sawRU, sawPrivate, sawV6Block bool
	for _, r := range rules {
		if r.Outbound == OutboundDirect {
			for _, ip := range r.IPs {
				if ip == "geoip:ru" {
					sawRU = true
				}
				if ip == "geoip:private" {
					sawPrivate = true
				}
			}
		}
		if r.Outbound == OutboundBlock {
			for _, ip := range r.IPs {
				if ip == "::/0" {
					sawV6Block = true
				}
			}
		}
	}
	if !sawRU || !sawPrivate || !sawV6Block {
		t.Errorf("full mode missing exception/block rules: ru=%v private=%v v6block=%v",
			sawRU, sawPrivate, sawV6Block)
	}
}

func TestRulesWhitelistUnchanged(t *testing.T) {
	// Regression guard: default (whitelist) catch-all stays direct.
	p := Default()
	rules := p.Rules()
	last := rules[len(rules)-1]
	if last.Outbound != OutboundDirect || last.Network != "tcp,udp" {
		t.Fatalf("whitelist catch-all = %+v, want direct tcp,udp", last)
	}
}

func TestRulesPresetsAndDirectExceptions(t *testing.T) {
	p := Profile{
		Telegram:            true,
		ProxyPresets:        []string{"youtube", "bogus"},
		CustomDirectDomains: []string{"sberbank.ru"},
		CustomDirectIPs:     []string{"77.88.8.8"},
	}
	rules := p.Rules()

	if !hasProxyDomain(rules, "geosite:youtube") {
		t.Error("selected preset must emit its geosite domains -> proxy")
	}
	for _, r := range rules {
		if contains(r.Domains, "bogus") {
			t.Error("unknown preset key must be skipped, not emitted")
		}
	}
	// Direct exceptions come first so they beat any proxy match.
	if rules[0].Outbound != OutboundDirect || !contains(rules[0].Domains, "domain:sberbank.ru") {
		t.Errorf("rule[0] = %+v, want direct sberbank.ru", rules[0])
	}
	if rules[1].Outbound != OutboundDirect || !contains(rules[1].IPs, "77.88.8.8") {
		t.Errorf("rule[1] = %+v, want direct 77.88.8.8", rules[1])
	}
}

func TestRulesPresetIPs(t *testing.T) {
	rules := Profile{ProxyPresets: []string{"whatsapp"}}.Rules()
	for _, r := range rules {
		if r.Outbound == OutboundProxy && contains(r.IPs, "geoip:facebook") {
			return
		}
	}
	t.Error("whatsapp preset must emit geoip:facebook -> proxy (calls go to bare IPs)")
}

func TestFullRulesDirectExceptionsFirst(t *testing.T) {
	p := Profile{Full: true, CustomDirectDomains: []string{"gosuslugi.ru"}}
	rules := p.Rules()
	if rules[0].Outbound != OutboundDirect || !contains(rules[0].Domains, "domain:gosuslugi.ru") {
		t.Errorf("rule[0] = %+v, want direct gosuslugi.ru", rules[0])
	}
	last := rules[len(rules)-1]
	if last.Outbound != OutboundProxy {
		t.Errorf("catch-all = %+v, want proxy", last)
	}
}

func TestPresetByKey_Anthropic(t *testing.T) {
	p, ok := PresetByKey("anthropic")
	if !ok {
		t.Fatal("expected \"anthropic\" preset to exist")
	}
	if p.Title != "Claude (Anthropic)" {
		t.Errorf("Title = %q, want %q", p.Title, "Claude (Anthropic)")
	}
	if len(p.Domains) != 1 || p.Domains[0] != "geosite:anthropic" {
		t.Errorf("Domains = %v, want [\"geosite:anthropic\"]", p.Domains)
	}
}

// A bare domain is a plain substring match in xray ("x.com" would also catch
// netflix.com), so it must be emitted as a domain: rule.
func TestCustomDomainsMatchWholeDomain(t *testing.T) {
	in := []string{"x.com", "geosite:google", "full:a.com", "regexp:.*b$", "keyword:c", "domain:d.com", "intranet", "google."}
	want := []string{"domain:x.com", "geosite:google", "full:a.com", "regexp:.*b$", "keyword:c", "domain:d.com", "intranet", "google."}
	for _, full := range []bool{false, true} {
		p := Profile{Full: full, CustomDirectDomains: in}
		if got := p.Rules()[0].Domains; !slices.Equal(got, want) {
			t.Errorf("full=%v direct = %v, want %v", full, got, want)
		}
	}
	for _, r := range (Profile{CustomProxyDomains: in}).Rules() {
		if r.Outbound == OutboundProxy && !slices.Equal(r.Domains, want) {
			t.Errorf("proxy = %v, want %v", r.Domains, want)
		}
	}
}

// A corporate subnet the user lists explicitly beats the "LAN stays direct" rule.
func TestCustomProxyIPsBeatPrivate(t *testing.T) {
	custom, private := -1, -1
	for i, r := range (Profile{CustomProxyIPs: []string{"10.20.0.0/16"}}).Rules() {
		if r.Outbound == OutboundProxy && contains(r.IPs, "10.20.0.0/16") {
			custom = i
		}
		if contains(r.IPs, "geoip:private") {
			private = i
		}
	}
	if custom < 0 || private < custom {
		t.Errorf("custom rule at %d, geoip:private at %d: custom must come first", custom, private)
	}
}
