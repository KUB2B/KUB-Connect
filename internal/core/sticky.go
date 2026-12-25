package core

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	xlog "github.com/xtls/xray-core/common/log"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/session"
	xcore "github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/routing"
	"github.com/zki/vless-client/internal/xrayconf"
)

// leastPing has no hysteresis: with two servers a few ms apart it flips on
// every observatory round, and each new UDP flow (SIP, RTP) leaves through a
// different server socket, so SIP registrations break. stickyLoop pins the
// balancer via the router's override and moves only when the pinned server
// dies or another one is clearly faster.
var stickyCheck = 15 * time.Second

const (
	// deadAfter failed checks in a row make the pinned server dead. The
	// observatory alone needs up to two minutes to notice.
	deadAfter = 2
	// downFor covers a full observatory round, so its older "alive" result
	// cannot bring a server back that has just failed here.
	downFor = 150 * time.Second
)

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

// failover returns the fastest live server other than cur that passes check,
// or cur if none does (then the computer itself is most likely offline).
func failover(cur string, probes []xrayconf.Probe, check func(tag string) bool) string {
	var alive []xrayconf.Probe
	for _, p := range probes {
		if p.Alive && p.Tag != cur {
			alive = append(alive, p)
		}
	}
	slices.SortFunc(alive, func(a, b xrayconf.Probe) int { return cmp.Compare(a.DelayMs, b.DelayMs) })
	for _, p := range alive[:min(3, len(alive))] {
		if check(p.Tag) {
			return p.Tag
		}
	}
	return cur
}

// reachable makes one request through the given outbound.
func (i *Instance) reachable(tag string) bool {
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				dest, err := xnet.ParseDestination("tcp:" + addr)
				if err != nil {
					return nil, err
				}
				ctx = session.ContextWithContent(ctx, &session.Content{SkipDNSResolve: true})
				return xcore.Dial(session.SetForcedOutboundTagToContext(ctx, tag), i.inner, dest)
			},
		},
	}
	resp, err := client.Get(xrayconf.ProbeURL)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// stickyLoop runs for a balanced session until done is closed.
func (i *Instance) stickyLoop(done <-chan struct{}) {
	r, ok := i.inner.GetFeature(routing.RouterType()).(routing.BalancerOverrider)
	if !ok {
		return
	}
	t := time.NewTicker(stickyCheck)
	defer t.Stop()
	failures, lastDown := 0, int64(0)
	down := map[string]time.Time{}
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
		for k := range probes {
			if time.Since(down[probes[k].Tag]) < downFor {
				probes[k].Alive = false
			}
		}
		cur := *i.pinned.Load()
		next := pickSticky(cur, probes)
		if next == cur && cur != "" {
			// Received bytes prove the server is alive without a request.
			_, received := i.outboundTraffic(cur)
			if received != lastDown || i.reachable(cur) {
				failures = 0
			} else if failures++; failures >= deadAfter {
				next = failover(cur, probes, i.reachable)
			}
			_, lastDown = i.outboundTraffic(cur)
		}
		if next == cur {
			continue
		}
		if err := r.SetOverrideTarget(xrayconf.BalancerTag, next); err != nil {
			continue
		}
		if failures >= deadAfter {
			down[cur] = time.Now()
		}
		failures = 0
		_, lastDown = i.outboundTraffic(next)
		i.pinned.Store(&next)
		xlog.Record(&xlog.GeneralMessage{Severity: xlog.Severity_Info,
			Content: fmt.Sprintf("balancer: %q -> %q", cur, next)})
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
