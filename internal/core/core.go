package core

import (
	"bytes"
	"context"
	"fmt"
	"sync/atomic"

	"github.com/xtls/xray-core/app/observatory"
	"github.com/xtls/xray-core/features/extension"
	"github.com/zki/vless-client/internal/xrayconf"

	applog "github.com/xtls/xray-core/app/log"
	xlog "github.com/xtls/xray-core/common/log"
	xcore "github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"
	_ "github.com/xtls/xray-core/main/distro/all" // registers all protocols/transports
)

// Instance is a running xray-core instance.
type Instance struct {
	inner *xcore.Instance
	probe bool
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
		return nil, fmt.Errorf("start instance: %w", err)
	}
	return &Instance{inner: inst}, nil
}

// Stop closes the instance and releases its resources.
func (i *Instance) Stop() error {
	if i == nil || i.inner == nil {
		return nil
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
