package app

import (
	"fmt"

	"github.com/zki/vless-client/internal/xrayconf"
)

// Prober is implemented by a Connector that can report balancer health.
type Prober interface {
	Probes() ([]xrayconf.Probe, error)
}

// AutoStatusDTO is the live state of the "Авто" balancer.
type AutoStatusDTO struct {
	Active  bool            `json:"active"`  // auto mode and connected
	Current int             `json:"current"` // global index of the fastest alive server; -1 = no data yet
	Servers []AutoServerDTO `json:"servers"`
}

// AutoServerDTO is one balanced server's last health check.
type AutoServerDTO struct {
	Index   int   `json:"index"` // global server index
	Alive   bool  `json:"alive"`
	DelayMs int64 `json:"delayMs"`
	Checked bool  `json:"checked"`
}

// AutoStatus maps the observatory's outbound tags proxy-<i> back to servers.
// ponytail: "current" = lowest delay among alive servers, the same rule as
// leastPing; ask xray's router API for its actual pick if they ever disagree.
func (s *Service) AutoStatus() AutoStatusDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := AutoStatusDTO{Current: -1}
	if s.state.ActiveAuto == "" || s.conn != ConnConnected {
		return st
	}
	servers := s.sessionServers()
	if len(servers) < 2 {
		return st
	}
	st.Active = true
	byTag := map[string]xrayconf.Probe{}
	if p, ok := s.connector.(Prober); ok {
		if probes, err := p.Probes(); err == nil {
			for _, pr := range probes {
				byTag[pr.Tag] = pr
			}
		}
	}
	best := int64(-1)
	for i, sv := range servers {
		pr, checked := byTag[fmt.Sprintf("proxy-%d", i)]
		dto := AutoServerDTO{Index: indexOf(s.state.Servers, sv), Alive: pr.Alive, DelayMs: pr.DelayMs, Checked: checked}
		if pr.Alive && (best < 0 || pr.DelayMs < best) {
			best, st.Current = pr.DelayMs, dto.Index
		}
		st.Servers = append(st.Servers, dto)
	}
	return st
}
