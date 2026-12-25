package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// A panel that is unreachable directly is fetched through the VPN.
func TestSubscriptionFallsBackToVPN(t *testing.T) {
	svc, _, _ := proxyService(t)
	const panel = "http://panel.invalid/sub/token"
	if err := svc.AddServer(panel); err == nil {
		t.Fatal("must fail without a VPN")
	}
	var asked string
	vpn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.String()
		w.Write([]byte(sampleLink))
	}))
	defer vpn.Close()
	svc.vpnProxy = vpn.URL
	if err := svc.AddServer(panel); err != nil {
		t.Fatal(err)
	}
	if asked != panel || len(svc.GetState().Servers) != 1 {
		t.Errorf("asked %q, servers %d", asked, len(svc.GetState().Servers))
	}
	if log := strings.Join(svc.Logs(), "\n"); strings.Contains(log, "token") {
		t.Errorf("subscription token leaked into the log: %s", log)
	}
}

func TestVPNProxyOnlyWhileConnected(t *testing.T) {
	svc, _, _ := proxyService(t)
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if svc.VPNProxy() == "" {
		t.Error("no VPN proxy while connected")
	}
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if p := svc.VPNProxy(); p != "" {
		t.Errorf("VPN proxy after disconnect: %q", p)
	}
}

func TestUpdateProfileChecksOnlyNewDomains(t *testing.T) {
	svc, _, _ := proxyService(t)
	var checked []string
	svc.deps.CheckDomains = func(r []string) error {
		checked = append(checked, r...)
		if slices.Contains(r, "geosite:typo") {
			return errors.New("no such category")
		}
		return nil
	}
	svc.state.Profile.CustomProxyDomains = []string{"geosite:typo"} // saved by an older version
	p := svc.GetState().Profile
	p.Telegram = false
	if err := svc.UpdateProfile(p); err != nil {
		t.Errorf("an old bad entry must not block other settings: %v", err)
	}
	p.CustomProxyDomains = append(p.CustomProxyDomains, "geosite:google", "a.com")
	if err := svc.UpdateProfile(p); err != nil {
		t.Error(err)
	}
	if !slices.Equal(checked, []string{"geosite:google"}) {
		t.Errorf("checked = %v", checked)
	}
	p.CustomProxyDomains = nil
	_ = svc.UpdateProfile(p)
	p.CustomDirectDomains = []string{"geosite:typo"}
	if err := svc.UpdateProfile(p); err == nil || !strings.Contains(err.Error(), "geosite:typo") {
		t.Errorf("new bad entry: %v", err)
	}
}
