package app

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func waitHealth(t *testing.T, svc *Service, want string) HealthDTO {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		h := svc.GetState().Health
		if h.State == want {
			return h
		}
		if time.Now().After(deadline) {
			t.Fatalf("health = %+v, want %q", h, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHealthOkAfterConnect(t *testing.T) {
	svc, _, _ := proxyService(t)
	svc.deps.HealthCheck = func(proxyURL string) (time.Duration, error) {
		if !strings.HasPrefix(proxyURL, "socks5://kub:") {
			t.Errorf("proxy URL = %q", proxyURL)
		}
		return 50 * time.Millisecond, nil
	}
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if h := waitHealth(t, svc, "ok"); h.DelayMs != 50 {
		t.Fatalf("health = %+v", h)
	}
}

func TestHealthFail(t *testing.T) {
	prev := healthRetry
	healthRetry = 10 * time.Millisecond
	t.Cleanup(func() { healthRetry = prev })
	svc, _, _ := proxyService(t)
	svc.deps.HealthCheck = func(string) (time.Duration, error) { return 0, errors.New("timeout") }
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	waitHealth(t, svc, "fail")
}

func TestHealthStaleSessionIgnored(t *testing.T) {
	svc, _, _ := proxyService(t)
	release := make(chan struct{})
	calls := make(chan int, 4)
	n := 0
	svc.deps.HealthCheck = func(string) (time.Duration, error) {
		n++
		my := n
		calls <- my
		if my == 1 {
			<-release
			return 0, errors.New("old session result")
		}
		return 30 * time.Millisecond, nil
	}
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	<-calls
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	<-calls
	waitHealth(t, svc, "ok")
	close(release)
	time.Sleep(50 * time.Millisecond)
	if h := svc.GetState().Health; h.State != "ok" {
		t.Fatalf("stale result overwrote health: %+v", h)
	}
}

func TestHealthClearedOnDisconnect(t *testing.T) {
	svc, _, _ := proxyService(t)
	svc.deps.HealthCheck = func(string) (time.Duration, error) { return time.Millisecond, nil }
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	waitHealth(t, svc, "ok")
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if h := svc.GetState().Health; h.State != "" {
		t.Fatalf("health = %+v", h)
	}
}

func TestConnectSetsProbePort(t *testing.T) {
	svc, _, captured := proxyService(t)
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(captured.XrayJSON), `"probe-in"`) {
		t.Fatal("no probe inbound")
	}
}

// A single failed check is retried soon instead of showing "fail" for the
// whole healthInterval.
func TestHealthRetriesSoonAfterFail(t *testing.T) {
	prev := healthRetry
	healthRetry = 20 * time.Millisecond
	t.Cleanup(func() { healthRetry = prev })
	svc, _, _ := proxyService(t)
	calls := 0
	svc.deps.HealthCheck = func(string) (time.Duration, error) {
		calls++
		if calls == 1 {
			return 0, errors.New("transient")
		}
		return 40 * time.Millisecond, nil
	}
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatal(err)
	}
	waitHealth(t, svc, "ok")
}

// The probe is a helper: failing to find its port must not block connecting.
func TestProbePortFailureDoesNotBlockConnect(t *testing.T) {
	prev := probePort
	probePort = func() (int, error) { return 0, errors.New("no port") }
	t.Cleanup(func() { probePort = prev })
	svc, _, captured := proxyService(t)
	svc.deps.HealthCheck = func(string) (time.Duration, error) { return time.Millisecond, nil }
	mustAdd(t, svc, sampleLink)
	if err := svc.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if strings.Contains(string(captured.XrayJSON), `"probe-in"`) {
		t.Fatal("probe inbound without a port")
	}
	if h := svc.GetState().Health; h.State != "" {
		t.Fatalf("health = %+v", h)
	}
}
