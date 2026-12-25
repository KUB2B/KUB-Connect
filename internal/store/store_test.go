package store

import (
	"github.com/zki/vless-client/internal/privilege"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/vless"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")

	in := &State{
		Servers: []*vless.ServerConfig{
			{Name: "a", Host: "h1", Port: 443, UUID: "u1", Security: vless.SecurityReality, Network: vless.NetworkTCP, PublicKey: "k"},
		},
		ActiveServer: 0,
		Profile:      routing.Default(),
		Settings:     Settings{Mode: ModeTUN, AutoStart: true, AutoConnect: false, KillSwitch: true},
	}
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}

	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(out.Servers) != 1 || out.Servers[0].Host != "h1" {
		t.Errorf("servers round-trip failed: %+v", out.Servers)
	}
	if out.Profile.Telegram != true {
		t.Errorf("profile round-trip failed: %+v", out.Profile)
	}
	if out.Settings.Mode != ModeTUN || !out.Settings.KillSwitch {
		t.Errorf("settings round-trip failed: %+v", out.Settings)
	}
}

func TestNormalizeLogLevel(t *testing.T) {
	cases := map[string]string{
		"error":   "error",
		"warning": "warning",
		"debug":   "debug",
		"":        "warning",
		"bogus":   "warning",
		"info":    "warning",
	}
	for in, want := range cases {
		if got := NormalizeLogLevel(in); got != want {
			t.Errorf("NormalizeLogLevel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadMigratesMissingLogLevel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(`{"settings":{"mode":"tun"}}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.Settings.LogLevel != LogNormal {
		t.Errorf("LogLevel = %q, want %q", s.Settings.LogLevel, LogNormal)
	}
}

func TestDefaultStateLogLevel(t *testing.T) {
	if got := DefaultState().Settings.LogLevel; got != LogNormal {
		t.Errorf("default LogLevel = %q, want %q", got, LogNormal)
	}
}

func TestLoadMissingReturnsDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.json")
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing should not error, got %v", err)
	}
	if out.Settings.Mode != defaultMode() {
		t.Errorf("default Mode = %q, want %q", out.Settings.Mode, defaultMode())
	}
	if !out.Profile.Telegram {
		t.Errorf("default profile should have Telegram on")
	}
}

func TestLoadCorruptBacksUpAndReturnsDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(`{"servers":`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load corrupt: %v", err)
	}
	if out.ActiveServer != -1 || out.Settings.Mode != defaultMode() {
		t.Fatalf("Load corrupt returned non-default state: %+v", out)
	}
	backups, err := filepath.Glob(path + ".corrupt-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("corrupt backup = %v, err %v", backups, err)
	}
}

func TestSaveLoadRoundTripPendingConnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	in := &State{
		ActiveServer:   -1,
		Profile:        routing.Default(),
		Settings:       Settings{Mode: ModeTUN, LogLevel: LogNormal},
		PendingConnect: true,
	}
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !out.PendingConnect {
		t.Error("PendingConnect should survive round-trip")
	}
}

func TestDefaultStatePendingConnectFalse(t *testing.T) {
	if DefaultState().PendingConnect {
		t.Error("DefaultState PendingConnect should be false")
	}
}

func TestLoadCorruptReportsBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.RecoveredFrom == "" {
		t.Fatal("RecoveredFrom should name the preserved copy")
	}
	if _, err := os.Stat(s.RecoveredFrom); err != nil {
		t.Errorf("backup %s missing: %v", s.RecoveredFrom, err)
	}
}

func TestLoadDropsNullServers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"servers":[null],"activeServer":0,"settings":{"mode":"proxy"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(s.Servers) != 0 || s.ActiveServer != -1 {
		t.Errorf("servers=%d active=%d, want 0 / -1", len(s.Servers), s.ActiveServer)
	}
}

func TestLoadMigratesWhatsAppOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	// Old file (no profileVersion): WhatsApp gets switched on, other presets kept.
	if err := os.WriteFile(path, []byte(`{"profile":{"ProxyPresets":["youtube"]}}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := s.Profile.ProxyPresets; len(got) != 2 || got[0] != "youtube" || got[1] != "whatsapp" {
		t.Fatalf("ProxyPresets = %v, want [youtube whatsapp]", got)
	}

	// User unticks WhatsApp after the migration: it must stay off.
	s.Profile.ProxyPresets = []string{"youtube"}
	if err := Save(path, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	s, err = Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := s.Profile.ProxyPresets; len(got) != 1 || got[0] != "youtube" {
		t.Errorf("ProxyPresets = %v, want [youtube] (migration must not repeat)", got)
	}
}

func TestLoadLegacyWithoutSubscriptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	legacy := `{"servers":[{"Name":"a","Host":"h","Port":443,"UUID":"u","Security":"tls","Network":"tcp"}],"activeServer":0}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.Subscriptions != nil {
		t.Fatalf("Subscriptions = %v, want nil", st.Subscriptions)
	}
	if len(st.Servers) != 1 || st.Servers[0].SubID != "" {
		t.Fatalf("servers = %+v", st.Servers)
	}
}

func TestSaveLoadSubscriptionRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	at := time.Date(2026, 12, 3, 9, 14, 0, 0, time.UTC)
	in := DefaultState()
	in.Subscriptions = []*Subscription{{ID: "abc", URL: "https://s/x", Name: "S", UpdatedAt: at, Skipped: 2, Total: 100, Expire: 7, IntervalHours: 12}}
	in.Servers = []*vless.ServerConfig{{Name: "a", Host: "h", Port: 443, UUID: "u", Security: vless.SecurityTLS, Network: vless.NetworkTCP, SubID: "abc"}}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := out.Subscriptions[0]
	if got.ID != "abc" || got.URL != "https://s/x" || !got.UpdatedAt.Equal(at) || got.Skipped != 2 || got.Total != 100 || got.Expire != 7 || got.IntervalHours != 12 {
		t.Fatalf("subscription = %+v", got)
	}
	if out.Servers[0].SubID != "abc" {
		t.Fatalf("SubID = %q", out.Servers[0].SubID)
	}
}

func TestLoadLegacyWithoutActiveAuto(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"activeServer":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.ActiveAuto != "" {
		t.Fatalf("ActiveAuto = %q", s.ActiveAuto)
	}
}

func TestDefaultModeIsUsableAtOnce(t *testing.T) {
	want := ModeProxy
	if runtime.GOOS == "windows" || privilege.IsElevated() {
		want = ModeTUN
	}
	if got := DefaultState().Settings.Mode; got != want {
		t.Errorf("default mode = %q, want %q", got, want)
	}
}
