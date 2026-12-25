package core

import (
	"fmt"
	"time"

	xlog "github.com/xtls/xray-core/common/log"
	"github.com/xtls/xray-core/features/routing"
	"github.com/zki/vless-client/internal/xrayconf"
)

// leastPing has no hysteresis: with two servers a few ms apart it flips on
// every observatory round, and each new UDP flow (SIP, RTP) leaves through a
// different server socket, so SIP registrations break. stickyLoop pins the
// balancer via the router's override and moves only when the pinned server
// dies or another one is clearly faster.
const stickyCheck = 10 * time.Second

// pickSticky returns the outbound tag to pin. It keeps cur while cur is alive
// and not beaten by more than 100 ms and 30%. No alive data: keeps cur.
func pickSticky(cur string, probes []xrayconf.Probe) string {
	var best, current *xrayconf.Probe
	for k := range probes {
		p := &probes[k]
		if !p.Alive {
			continue
		}
		if best == nil || p.DelayMs < best.DelayMs {
			best = p
		}
		if p.Tag == cur {
			current = p
		}
	}
	if best == nil {
		return cur
	}
	if current == nil || current.DelayMs-best.DelayMs > max(100, current.DelayMs*3/10) {
		return best.Tag
	}
	return cur
}

// stickyLoop runs for a balanced session until done is closed.
func (i *Instance) stickyLoop(done <-chan struct{}) {
	r, ok := i.inner.GetFeature(routing.RouterType()).(routing.BalancerOverrider)
	if !ok {
		return
	}
	t := time.NewTicker(stickyCheck)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		probes, err := i.Probes()
		if err != nil || len(probes) == 0 {
			continue
		}
		cur := i.pinned.Load()
		next := pickSticky(*cur, probes)
		if next == *cur {
			continue
		}
		if err := r.SetOverrideTarget(xrayconf.BalancerTag, next); err != nil {
			continue
		}
		i.pinned.Store(&next)
		xlog.Record(&xlog.GeneralMessage{Severity: xlog.Severity_Info,
			Content: fmt.Sprintf("balancer: %q -> %q", *cur, next)})
	}
}

// Pinned is the balanced outbound currently carrying traffic ("" until the
// first observatory round).
func (i *Instance) Pinned() string {
	if p := i.pinned.Load(); p != nil {
		return *p
	}
	return ""
}
