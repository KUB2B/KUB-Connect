package app

import (
	"context"
	"time"
)

const healthInterval = 2 * time.Minute

// HealthDTO says whether the internet is reachable through the VPN.
type HealthDTO struct {
	State   string `json:"state"` // "" (not connected) | "checking" | "ok" | "fail"
	DelayMs int64  `json:"delayMs"`
}

// startHealth checks the tunnel right away and every healthInterval until
// stopHealth. Caller holds s.mu.
func (s *Service) startHealth(probePort int) {
	s.stopHealth()
	if s.deps.HealthCheck == nil {
		return
	}
	gen := s.session
	ctx, cancel := context.WithCancel(context.Background())
	kick := make(chan struct{}, 1)
	s.healthStop, s.healthKick = cancel, kick
	s.health = HealthDTO{State: "checking"}
	go func() {
		t := time.NewTicker(healthInterval)
		defer t.Stop()
		for {
			d, err := s.deps.HealthCheck(probePort) // network I/O outside s.mu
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
			if err != nil {
				s.health = HealthDTO{State: "fail"}
				if prev != "fail" {
					s.bus.Append("warning: VPN connected but no internet through the server: " + err.Error())
				}
			} else {
				s.health = HealthDTO{State: "ok", DelayMs: d.Milliseconds()}
			}
			s.emitState()
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			case <-kick:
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
