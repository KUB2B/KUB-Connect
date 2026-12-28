//go:build wails

package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/options"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/zki/vless-client/internal/app"
	"github.com/zki/vless-client/internal/autostart"
	"github.com/zki/vless-client/internal/core"
	"github.com/zki/vless-client/internal/firewall"
	"github.com/zki/vless-client/internal/geoassets"
	"github.com/zki/vless-client/internal/logbus"
	"github.com/zki/vless-client/internal/netcfg"
	"github.com/zki/vless-client/internal/netping"
	"github.com/zki/vless-client/internal/privilege"
	"github.com/zki/vless-client/internal/relay"
	"github.com/zki/vless-client/internal/store"
	"github.com/zki/vless-client/internal/sysproxy"
	"github.com/zki/vless-client/internal/tun"
	"github.com/zki/vless-client/internal/updater"
)

// trayIconICO / trayIconPNG are the tray images. Windows uses the .ico; macOS
// uses the .png (energye/systray renders PNG on darwin).
//
//go:embed build/windows/icon.ico
var trayIconICO []byte

//go:embed build/appicon.png
var trayIconPNG []byte

// wailsEmitter implements app.Emitter via the Wails runtime.
type wailsEmitter struct{ ctx context.Context }

func (e wailsEmitter) Emit(event string, data any) {
	wruntime.EventsEmit(e.ctx, event, data)
}

// trayIcon returns the platform-appropriate tray image bytes.
func trayIcon() []byte {
	if runtime.GOOS == "darwin" {
		return trayIconPNG
	}
	return trayIconICO
}

// App is the Wails-bound application object.
type App struct {
	ctx          context.Context
	svc          *app.Service
	initErr      string
	statePath    string
	relays       *relay.Manager
	stateReady   chan struct{} // closed once persisted state has been loaded (or failed)
	startupReady chan struct{} // closed once geo assets and startup actions are ready
	trayStop     func()        // tears down the tray on shutdown
	// quitting marks an intentional quit (tray "Выход" or the modal "Выйти") so
	// beforeClose lets the close through instead of re-prompting. Wails routes
	// runtime.Quit through OnBeforeClose, so without this flag an always-veto
	// beforeClose would make the app impossible to quit. Atomic because it is set
	// from the systray goroutine and read on the main thread.
	quitting atomic.Bool
}

func NewApp() *App {
	return &App{
		stateReady:   make(chan struct{}),
		startupReady: make(chan struct{}),
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	defer close(a.startupReady)

	// A previous run killed while connected in proxy mode (installer taskkill,
	// crash, OS shutdown) leaves the OS proxy aimed at a dead local port and
	// breaks browsing with ERR_PROXY_CONNECTION_FAILED. Nothing is connected
	// yet, so reset it before autoconnect may set it again.
	if cleared, err := sysproxy.ClearStale(); err != nil {
		log.Printf("clear stale proxy: %v", err)
	} else if cleared {
		log.Printf("cleared stale system proxy left by a previous run")
	}

	// Same idea for the kill switch: a crash in TUN mode leaves the firewall
	// table behind (routes die with the TUN device, the drop rule does not), so
	// whitelisted IPs stay blocked. Off is idempotent and a no-op where the kill
	// switch is unsupported. Removing the table needs root.
	if privilege.IsElevated() {
		if err := firewall.New().Off(); err != nil {
			log.Printf("clear stale kill switch: %v", err)
		}
	}

	// Geo databases are comparatively large. Prepare them in parallel with
	// loading state so the frontend can display saved servers immediately. Any
	// operation that starts xray waits for startupReady below.
	geoReady := make(chan struct{})
	go func() {
		defer close(geoReady)
		if os.Getenv("XRAY_LOCATION_ASSET") != "" {
			return
		}
		if dir, err := geoassets.DefaultDir(); err != nil {
			log.Printf("geo asset dir: %v", err)
		} else if err := geoassets.Sync(geoAssets, "data", dir, version, []string{"geoip.dat", "geosite.dat"}); err != nil {
			log.Printf("geo assets: %v", err)
		} else {
			_ = os.Setenv("XRAY_LOCATION_ASSET", dir)
		}
	}()

	statePath, err := store.DefaultPath()
	if err != nil {
		log.Printf("config path: %v", err)
		statePath = "state.json"
	}
	// Elevated under another account: keep using the settings of the user who
	// started the app.
	otherAccount := false
	if p := privilege.StatePath(os.Args[1:]); p != "" && p != statePath {
		statePath, otherAccount = p, true
	}
	a.statePath = statePath
	a.relays = relay.NewManager(filepath.Join(filepath.Dir(statePath), "relays.json"))
	logDir := filepath.Dir(statePath)
	_ = os.MkdirAll(logDir, 0o755)

	// Diagnostic: capture tun2socks engine logs (per-connection lines, device
	// read errors) to tun.log, since the GUI process has no usable stderr.
	if f, err := logbus.CreateCapped(filepath.Join(logDir, "tun.log")); err != nil {
		log.Printf("tun log: %v", err)
	} else {
		tun.SetLogWriter(f)
	}

	svc, err := app.New(app.Deps{
		StatePath:           statePath,
		LogDir:              logDir,
		Emitter:             wailsEmitter{ctx},
		Factory:             newConnector,
		Elevated:            privilege.IsElevated,
		KillSwitchSupported: firewall.Supported,
		TUNSupported:        netcfg.Supported,
		DefaultInterface:    netcfg.DefaultInterfaceName,
		Autostart:           autostart.New(),
		OS:                  runtime.GOOS,
		Version:             version,
		RealPing:            realPing,
		CheckDomains:        core.CheckDomains,
		TelegramCheck:       app.CheckTelegram,
		HealthCheck: func(proxyURL string) (time.Duration, error) {
			return netping.ViaProxy(proxyURL, "https://www.gstatic.com/generate_204", 8*time.Second)
		},
	})
	if err != nil {
		log.Printf("init service: %v", err)
		a.initErr = err.Error()
		close(a.stateReady)
		<-geoReady
		return
	}
	a.svc = svc
	a.svc.SubscribeLogs(func(line string) {
		wruntime.EventsEmit(a.ctx, "log", line)
	})
	// Publish the fully loaded state before waiting for geo asset extraction.
	// Binding calls synchronize on this close, so they never observe svc == nil
	// merely because Wails started the frontend and OnStartup concurrently.
	close(a.stateReady)
	<-geoReady
	// A pending-connect intent (set before an elevated restart) takes priority
	// over the normal AutoConnect setting; consume it once, else auto-connect.
	if !a.svc.ResumePendingConnect() {
		if a.svc.WantsElevatedAutoConnect() {
			// TUN auto-connect needs admin: relaunch elevated and connect once
			// there (Connect would otherwise fail the privilege check silently).
			// A declined UAC just leaves this instance unprivileged/disconnected.
			if err := a.RelaunchElevated(true); err != nil {
				log.Printf("autoconnect elevate: %v", err)
			}
		} else {
			a.svc.MaybeAutoConnect()
		}
	}
	// Fire-and-forget: refreshing the OS login entry may spawn launchctl on
	// macOS; keep it off the startup path so the window appears promptly.
	// Another account's login entry is not ours to write.
	if !otherAccount {
		go a.svc.ReconcileAutostart()
	}

	// Subscriptions: refresh now and every 30 min (also after each connect,
	// see Service.connectLocked) — there is no manual refresh button.
	go func() {
		a.svc.RefreshStale(time.Now())
		t := time.NewTicker(30 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				a.svc.RefreshStale(now)
			}
		}
	}()

	// Tray: show window, toggle connection, quit. Subscribe to connection
	// state so the toggle label stays in sync (fires once immediately).
	// cancel is intentionally not stored; the subscription lives for the app lifetime.
	_ = a.svc.SubscribeConn(func(c app.ConnState) {
		updateTrayConn(c == app.ConnConnected)
	})
	// Connect/Disconnect run on the systray message-pump goroutine and are
	// synchronous (Connect launches xray + sets the system proxy, ~1-3s), so run
	// them off the pump to keep the tray menu responsive during the transition.
	a.trayStop = startTray(trayIcon(), trayCallbacks{
		onShow: func() {
			wruntime.WindowShow(a.ctx)
			wruntime.WindowUnminimise(a.ctx)
		},
		onConnect:    func() { go a.trayConnect() },
		onDisconnect: func() { go func() { _ = a.svc.Disconnect() }() },
		onQuit:       func() { a.quit() },
	})
}

// trayConnect connects from the tray. The window may be hidden, so anything the
// user has to act on brings it up: the admin-rights prompt or the error.
func (a *App) trayConnect() {
	st := a.svc.GetState()
	if st.Conn == string(app.ConnConnected) || st.Conn == string(app.ConnConnecting) {
		return // the menu label lagged behind
	}
	event, msg := "elevation-needed", ""
	if st.AppMode == string(store.AppTelegram) || st.Settings.Mode != string(store.ModeTUN) || st.Caps.Elevated {
		err := a.svc.Connect()
		if err == nil {
			return
		}
		event, msg = "connect-failed", err.Error()
	}
	wruntime.WindowShow(a.ctx)
	wruntime.WindowUnminimise(a.ctx)
	wruntime.EventsEmit(a.ctx, event, msg)
}

// onSecondInstanceLaunch fires in the first (already-running) instance when the
// user launches the app again. Bring the existing window to the foreground —
// the second process detects the lock and exits on its own — so a relaunch
// surfaces the running app instead of starting a duplicate.
func (a *App) onSecondInstanceLaunch(options.SecondInstanceData) {
	wruntime.WindowShow(a.ctx)
	wruntime.WindowUnminimise(a.ctx)
}

// shutdown runs when the app is terminating (window closed or quit). It tears
// down an active connection so platform cleanup — notably clearing the system
// SOCKS proxy in proxy mode — runs. Without this, closing the window while
// connected leaves the OS proxy pointed at the dead local port, so browsers
// fail with ERR_PROXY_CONNECTION_FAILED. Disconnect is idempotent, so calling
// it when already disconnected is a no-op.
func (a *App) shutdown(ctx context.Context) {
	if a.trayStop != nil {
		a.trayStop()
	}
	svc, err := a.service()
	if err != nil {
		return
	}
	if err := svc.Disconnect(); err != nil {
		log.Printf("shutdown disconnect: %v", err)
	}
}

// beforeClose runs on every close attempt, including the window close button
// AND programmatic runtime.Quit. For an intentional quit (quitting set) it lets
// the close proceed. Otherwise (user clicked the window X) it cancels the native
// close and asks the frontend to show the minimize-or-quit choice; the frontend
// then calls HideToTray or QuitApp.
func (a *App) beforeClose(ctx context.Context) (preventClose bool) {
	if a.quitting.Load() {
		return false
	}
	wruntime.EventsEmit(a.ctx, "close-requested")
	return true
}

// HideToTray hides the window; the app keeps running and is reachable via the
// tray. Bound to the frontend.
func (a *App) HideToTray() {
	if runtime.GOOS == "linux" {
		// No tray on Linux (tray_stub.go): a hidden window could not be brought
		// back, so minimise instead.
		wruntime.WindowMinimise(a.ctx)
		return
	}
	wruntime.WindowHide(a.ctx)
}

// QuitApp quits the whole app (runs shutdown → Disconnect → proxy cleanup).
// Bound to the frontend.
func (a *App) QuitApp() { a.quit() }

// quit marks the quit intentional and asks Wails to terminate. Shared by the
// modal "Выйти" (QuitApp) and the tray "Выход".
func (a *App) quit() {
	a.quitting.Store(true)
	wruntime.Quit(a.ctx)
}

// RelaunchElevated persists state, launches an elevated instance of the app, and
// on success quits this (unprivileged) one via quit (so the close is not vetoed).
// Bound to the frontend; called when the user opts to restart for TUN mode.
// When connectAfter is true a one-shot intent is persisted so the elevated
// instance auto-connects once on startup. Returns the error (e.g.
// privilege.ErrElevationDeclined) so the frontend can revert.
func (a *App) RelaunchElevated(connectAfter bool) error {
	svc, svcErr := a.service()
	if svcErr == nil {
		svc.SetPendingConnect(connectAfter)
		if err := svc.Persist(); err != nil {
			svc.SetPendingConnect(false)
			return fmt.Errorf("сохранение перед перезапуском: %w", err)
		}
	}
	if err := privilege.RelaunchElevated(a.statePath); err != nil {
		if svcErr == nil {
			// Relaunch failed (e.g. UAC declined); this process keeps running, so
			// clear the intent to avoid a spurious auto-connect on the next start.
			svc.SetPendingConnect(false)
			if err := svc.Persist(); err != nil {
				log.Printf("clear pending-connect after declined elevation: %v", err)
			}
		}
		return err
	}
	a.quit()
	return nil
}

// latestRelease asks GitHub directly, then through the VPN when connected. It
// returns the proxy that worked ("" = direct).
func (a *App) latestRelease() (updater.Release, string, error) {
	rel, err := updater.CheckLatest("")
	if err == nil {
		return rel, "", nil
	}
	if svc, serr := a.service(); serr == nil {
		if proxy := svc.VPNProxy(); proxy != "" {
			if rel, verr := updater.CheckLatest(proxy); verr == nil {
				return rel, proxy, nil
			}
		}
	}
	return updater.Release{}, "", err
}

// UpdateInfo is returned by CheckUpdate. Bound to the frontend.
type UpdateInfo struct {
	Available bool   `json:"available"`
	Version   string `json:"version"`
	URL       string `json:"url"`
}

// CheckUpdate queries GitHub releases and reports whether a newer version is
// available. Safe to call concurrently; an error lets the frontend retry soon.
func (a *App) CheckUpdate() (UpdateInfo, error) {
	if runtime.GOOS != "windows" {
		return UpdateInfo{}, nil
	}
	rel, _, err := a.latestRelease()
	if err != nil {
		return UpdateInfo{}, err
	}
	return UpdateInfo{
		Available: updater.IsNewer(version, rel.TagName),
		Version:   rel.TagName,
		URL:       rel.HTMLURL,
	}, nil
}

// DownloadAndInstall fetches the latest Windows installer, streaming download
// progress to the frontend via "update-progress" events, launches it (UAC),
// then quits this instance so NSIS can overwrite the running exe. Returns an
// error (without quitting) if no installer asset exists, the download fails, or
// the user declines UAC, so the frontend can restore the banner.
func (a *App) DownloadAndInstall() error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("встроенное обновление поддерживается только на Windows")
	}
	rel, proxy, err := a.latestRelease()
	if err != nil {
		return fmt.Errorf("проверка обновления: %w", err)
	}
	asset, ok := updater.PickInstaller(rel, updater.LegacyWindows())
	if !ok {
		return fmt.Errorf("установщик не найден в релизе %s", rel.TagName)
	}

	// rel.TagName is external (GitHub API JSON); filepath.Base strips any path
	// separators so a hostile tag can't escape TempDir.
	safeTag := filepath.Base(rel.TagName)
	// A fresh private directory: a fixed name in %TEMP% could be pre-created or
	// swapped by another process before the elevated launch.
	dir, err := os.MkdirTemp("", "kub-connect-update-")
	if err != nil {
		return fmt.Errorf("временный каталог: %w", err)
	}
	dst := filepath.Join(dir, fmt.Sprintf("kub-connect-%s-installer.exe", safeTag))
	progress := func(done, total int64) {
		wruntime.EventsEmit(a.ctx, "update-progress", map[string]int64{"done": done, "total": total})
	}
	err = updater.Download(a.ctx, asset, dst, proxy, progress)
	if err != nil && proxy == "" && a.svc != nil { // GitHub's file host may be blocked separately
		if vpn := a.svc.VPNProxy(); vpn != "" {
			err = updater.Download(a.ctx, asset, dst, vpn, progress)
		}
	}
	if err != nil {
		return fmt.Errorf("скачивание: %w", err)
	}

	if err := privilege.RunElevated(dst); err != nil {
		return fmt.Errorf("запуск установщика: %w", err)
	}
	a.quit()
	return nil
}

func (a *App) GetState() app.StateDTO {
	svc, err := a.service()
	if err != nil {
		msg := a.initErr
		if msg == "" {
			msg = "сервис не готов"
		}
		return app.StateDTO{
			Servers:      []app.ServerDTO{},
			ActiveServer: -1,
			Settings:     app.SettingsDTO{Mode: string(store.ModeProxy), LogLevel: store.LogNormal},
			Conn:         string(app.ConnError),
			LastError:    "Ошибка инициализации: " + msg,
			Caps:         app.CapsDTO{OS: runtime.GOOS, Version: version},
		}
	}
	return svc.GetState()
}

// service waits until persisted state has been loaded. Wails invokes OnStartup
// concurrently with frontend JavaScript, so a direct nil check here would turn
// normal startup latency into a false empty/error state.
func (a *App) service() (*app.Service, error) {
	<-a.stateReady
	if a.svc != nil {
		return a.svc, nil
	}
	if a.initErr != "" {
		return nil, fmt.Errorf("сервис не готов: %s", a.initErr)
	}
	return nil, fmt.Errorf("сервис не готов")
}

func (a *App) AddServer(link string) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.AddServer(link)
}

// realPing runs a throwaway xray from cfg and times a request through it
// (app.Deps.RealPing; used for Hysteria2, which has no TCP port to dial).
func realPing(cfg []byte, socksPort int) (time.Duration, error) {
	inst, err := core.StartProbe(cfg) // hands the log back to a running session on Stop
	if err != nil {
		return 0, err
	}
	defer inst.Stop()
	return netping.ViaProxy(fmt.Sprintf("socks5://127.0.0.1:%d", socksPort), "https://www.gstatic.com/generate_204", 8*time.Second)
}

func (a *App) RefreshSubscription(id string) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.RefreshSubscription(id)
}
func (a *App) RemoveSubscription(id string) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.RemoveSubscription(id)
}
func (a *App) RemoveServer(index int) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.RemoveServer(index)
}

// CheckHealth re-checks internet access through the VPN now.
func (a *App) CheckHealth() {
	if svc, err := a.service(); err == nil {
		svc.CheckHealth()
	}
}

// Traffic reports the live session's VPN bytes.
func (a *App) Traffic() app.TrafficDTO {
	svc, err := a.service()
	if err != nil {
		return app.TrafficDTO{}
	}
	return svc.Traffic()
}

// SetAuto balances over a subscription's servers ("" = off).
func (a *App) SetAuto(subID string) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.SetAuto(subID)
}

// AutoStatus reports the balancer's live health checks.
func (a *App) AutoStatus() app.AutoStatusDTO {
	svc, err := a.service()
	if err != nil {
		return app.AutoStatusDTO{Current: -1}
	}
	return svc.AutoStatus()
}

func (a *App) SetActiveServer(index int) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.SetActiveServer(index)
}
func (a *App) UpdateProfile(p app.ProfileDTO) error {
	<-a.startupReady // new geosite: entries are checked against the geo databases
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.UpdateProfile(p)
}
func (a *App) Presets() []app.PresetDTO {
	svc, err := a.service()
	if err != nil {
		return nil
	}
	return svc.Presets()
}
func (a *App) UpdateSettings(s app.SettingsDTO) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.UpdateSettings(s)
}
func (a *App) Connect() error {
	// xray needs the geo databases prepared by the remainder of startup.
	<-a.startupReady
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.Connect()
}
func (a *App) Disconnect() error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.Disconnect()
}

// SetAppMode chooses what the power button turns on: "vpn" or "telegram".
func (a *App) SetAppMode(mode string) error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.SetAppMode(mode)
}

// UseTelegram switches from a VPN that does not work to the Telegram mode.
func (a *App) UseTelegram() error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.UseTelegram()
}

// ChangeTelegramPort moves the Telegram proxy to a free port and turns it on.
func (a *App) ChangeTelegramPort() error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return svc.ChangeTelegramPort()
}

// OpenTelegram asks Telegram to add the local proxy.
func (a *App) OpenTelegram() {
	if svc, err := a.service(); err == nil {
		if link := svc.TelegramLink(); link != "" {
			wruntime.BrowserOpenURL(a.ctx, link)
		}
	}
}

// CopyTelegramLink puts the proxy link on the clipboard. The link holds the
// secret, so it does not travel through the frontend.
func (a *App) CopyTelegramLink() error {
	svc, err := a.service()
	if err != nil {
		return err
	}
	return wruntime.ClipboardSetText(a.ctx, svc.TelegramLink())
}

// The methods below back the administrator's relay section; see internal/relay.

func (a *App) relayManager() (*relay.Manager, error) {
	<-a.stateReady // set during startup
	if a.relays == nil {
		return nil, errors.New("Приложение ещё не готово")
	}
	return a.relays, nil
}

// Relays lists the saved relay servers.
func (a *App) Relays() ([]relay.View, error) {
	m, err := a.relayManager()
	if err != nil {
		return nil, err
	}
	return m.List()
}

// RelayFingerprint returns the SSH host key fingerprint for the user to confirm.
func (a *App) RelayFingerprint(host string, port int) (string, error) {
	m, err := a.relayManager()
	if err != nil {
		return "", err
	}
	return m.Fingerprint(a.ctx, host, port)
}

// AddRelay installs a relay on a server whose fingerprint was confirmed.
func (a *App) AddRelay(r relay.AddRequest) error {
	m, err := a.relayManager()
	if err != nil {
		return err
	}
	return m.Add(a.ctx, r)
}

// CheckRelay tests each link of the chain.
func (a *App) CheckRelay(id string) relay.CheckResult {
	m, err := a.relayManager()
	if err != nil {
		return relay.CheckResult{Error: err.Error()}
	}
	return m.Check(a.ctx, id)
}

// RetargetRelay points the relay at another VPN server.
func (a *App) RetargetRelay(id, ip string, port int) error {
	m, err := a.relayManager()
	if err != nil {
		return err
	}
	return m.Retarget(a.ctx, id, ip, port)
}

// SetRelayPorts replaces the extra ports the relay forwards.
func (a *App) SetRelayPorts(id string, ports []int) error {
	m, err := a.relayManager()
	if err != nil {
		return err
	}
	return m.SetExtra(a.ctx, id, ports)
}

// RemoveRelay removes the relay from the server and from the app.
func (a *App) RemoveRelay(id string) error {
	m, err := a.relayManager()
	if err != nil {
		return err
	}
	return m.Remove(a.ctx, id)
}

// ForgetRelay removes the relay from the app only.
func (a *App) ForgetRelay(id string) error {
	m, err := a.relayManager()
	if err != nil {
		return err
	}
	return m.Forget(id)
}

func (a *App) Logs() []string {
	svc, err := a.service()
	if err != nil {
		return nil
	}
	return svc.Logs()
}

// Ping measures TCP connect latency to the server at index. Bound to the frontend.
func (a *App) Ping(index int) app.PingResultDTO {
	svc, err := a.service()
	if err != nil {
		return app.PingResultDTO{Error: err.Error()}
	}
	return svc.Ping(index)
}
