package app

import (
	"context"
	"time"

	"github.com/zki/vless-client/internal/store"
)

const healthInterval = 2 * time.Minute

// healthRetry: one failed check is retried this soon before "fail" is shown,
// so a transient timeout right after connecting is not a 2-minute false alarm.
var healthRetry = 15 * time.Second

// HealthDTO says whether the internet is reachable through the VPN, or Telegram
// without it in Telegram mode.
type HealthDTO struct {
	State   string `json:"state"` // "" (not connected) | "checking" | "ok" | "fail"
	DelayMs int64  `json:"delayMs"`
}

// startHealth runs check right away and every healthInterval until
// stopHealth. Caller holds s.mu.
func (s *Service) startHealth(check func(proxyURL string) (time.Duration, error), proxyURL string) {
	s.stopHealth()
	if check == nil {
		return
	}
	gen := s.session
	ctx, cancel := context.WithCancel(context.Background())
	kick := make(chan struct{}, 1)
	s.healthStop, s.healthKick = cancel, kick
	s.health = HealthDTO{State: "checking"}
	go func() {
		failures := 0
		for {
			d, err := check(proxyURL) // network I/O outside s.mu
			s.mu.Lock()
			if gen != s.session || ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			if s.conn != ConnConnected { // e.g. a failed Stop left the session in error
				s.health = HealthDTO{}
				s.mu.Unlock()
				return
			}
			prev := s.health.State
			wait := healthInterval
			switch {
			case err == nil:
				failures = 0
				s.health = HealthDTO{State: "ok", DelayMs: d.Milliseconds()}
			case failures == 0 && prev != "fail":
				failures = 1 // keep the current state, retry soon
				wait = healthRetry
			default:
				failures++
				s.health = HealthDTO{State: "fail"}
				if prev != "fail" {
					msg := "warning: VPN connected but no internet through the server: "
					if s.state.AppMode == store.AppTelegram {
						msg = "warning: Telegram's web addresses do not answer: "
					}
					s.bus.Append(msg + oneLine(err))
				}
			}
			s.emitState()
			s.mu.Unlock()
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			case <-kick:
				t.Stop()
			}
		}
	}()
}

// stopHealth ends the checks of the current session. Caller holds s.mu.
func (s *Service) stopHealth() {
	s.session++
	if s.healthStop != nil {
		s.healthStop()
		s.healthStop, s.healthKick = nil, nil
	}
	s.health = HealthDTO{}
}

// CheckHealth re-runs the check now (UI "Проверить снова").
func (s *Service) CheckHealth() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.healthKick == nil {
		return
	}
	s.health = HealthDTO{State: "checking"}
	s.emitState()
	select {
	case s.healthKick <- struct{}{}:
	default:
	}
}
