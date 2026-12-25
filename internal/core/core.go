package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/xtls/xray-core/app/observatory"
	"github.com/xtls/xray-core/features/extension"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/features/stats"
	"github.com/zki/vless-client/internal/xrayconf"

	applog "github.com/xtls/xray-core/app/log"
	xlog "github.com/xtls/xray-core/common/log"
	xcore "github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"
	_ "github.com/xtls/xray-core/main/distro/all" // registers all protocols/transports
)

// Instance is a running xray-core instance.
type Instance struct {
	inner  *xcore.Instance
	probe  bool
	pinned atomic.Pointer[string]
	done   chan struct{} // stops stickyLoop; nil without a balancer
}

// primary is the session instance. xray's log handler is process-global and
// every new instance takes it over, so a short-lived probe instance must hand
// it back to primary when it stops.
var primary atomic.Pointer[xcore.Instance]

// Start loads the JSON config and starts the session's xray-core instance.
func Start(jsonConfig []byte) (*Instance, error) {
	i, err := start(jsonConfig)
	if err != nil {
		return nil, err
	}
	primary.Store(i.inner)
	if _, ok := i.inner.GetFeature(extension.ObservatoryType()).(extension.Observatory); ok {
		empty := ""
		i.pinned.Store(&empty)
		i.done = make(chan struct{})
		go i.stickyLoop(i.done)
	}
	return i, nil
}

// StartProbe starts a short-lived instance (e.g. a real-delay ping) alongside
// a running session. Its Stop returns the log handler to the session.
// ponytail: while a probe runs (≤ ping timeout) the session's log lines go to
// the probe's handler; a shared in-process probe outbound avoids that if it matters.
func StartProbe(jsonConfig []byte) (*Instance, error) {
	i, err := start(jsonConfig)
	if err != nil {
		restorePrimaryLog()
		return nil, err
	}
	i.probe = true
	return i, nil
}

func restorePrimaryLog() {
	p := primary.Load()
	if p == nil {
		return
	}
	if l, ok := p.GetFeature((*applog.Instance)(nil)).(*applog.Instance); ok {
		xlog.RegisterHandler(l)
	}
}

func start(jsonConfig []byte) (*Instance, error) {
	pbConfig, err := serial.LoadJSONConfig(bytes.NewReader(jsonConfig))
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	inst, err := xcore.New(pbConfig)
	if err != nil {
		return nil, fmt.Errorf("new instance: %w", err)
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close() // a partial start keeps the ports it already bound
		return nil, fmt.Errorf("start instance: %w", err)
	}
	return &Instance{inner: inst}, nil
}

// Stop closes the instance and releases its resources.
func (i *Instance) Stop() error {
	if i == nil || i.inner == nil {
		return nil
	}
	if i.done != nil {
		close(i.done)
		i.done = nil
	}
	err := i.inner.Close()
	if i.probe {
		restorePrimaryLog()
	} else {
		primary.CompareAndSwap(i.inner, nil)
	}
	return err
}

// Probes returns the observatory's results (balanced sessions only; nil
// without an observatory).
func (i *Instance) Probes() ([]xrayconf.Probe, error) {
	obs, ok := i.inner.GetFeature(extension.ObservatoryType()).(extension.Observatory)
	if !ok || obs == nil {
		return nil, nil
	}
	msg, err := obs.GetObservation(context.Background())
	if err != nil {
		return nil, err
	}
	res, ok := msg.(*observatory.ObservationResult)
	if !ok {
		return nil, fmt.Errorf("unexpected observation %T", msg)
	}
	out := make([]xrayconf.Probe, 0, len(res.GetStatus()))
	for _, st := range res.GetStatus() {
		out = append(out, xrayconf.Probe{Tag: st.GetOutboundTag(), Alive: st.GetAlive(), DelayMs: st.GetDelay()})
	}
	return out, nil
}

// Traffic sums the proxy outbounds' byte counters: "proxy", or "proxy-0",
// "proxy-1", … for a balanced session. 0, 0 without the stats feature.
func (i *Instance) Traffic() (up, down int64) {
	up, down = i.outboundTraffic("proxy")
	for n := range len(i.inner.GetFeature(outbound.ManagerType()).(outbound.Manager).ListHandlers(context.Background())) {
		u, d := i.outboundTraffic(fmt.Sprintf("proxy-%d", n))
		up, down = up+u, down+d
	}
	return up, down
}

// outboundTraffic returns one outbound's byte counters.
func (i *Instance) outboundTraffic(tag string) (up, down int64) {
	m, ok := i.inner.GetFeature(stats.ManagerType()).(stats.Manager)
	if !ok || m == nil {
		return 0, 0
	}
	if c := m.GetCounter("outbound>>>" + tag + ">>>traffic>>>uplink"); c != nil {
		up = c.Value()
	}
	if c := m.GetCounter("outbound>>>" + tag + ">>>traffic>>>downlink"); c != nil {
		down = c.Value()
	}
	return up, down
}

// CheckDomains reports whether xray accepts the domain rules: an unknown
// geosite category or a broken regexp would make every connect fail.
func CheckDomains(rules []string) error {
	cfg, err := json.Marshal(map[string]any{
		"log":       map[string]any{"loglevel": "none"},
		"outbounds": []any{map[string]any{"tag": "direct", "protocol": "freedom"}},
		"routing": map[string]any{"rules": []any{
			map[string]any{"type": "field", "outboundTag": "direct", "domain": rules}}},
	})
	if err != nil {
		return err
	}
	i, err := StartProbe(cfg)
	if err != nil {
		return err
	}
	return i.Stop()
}
