package app

// Trafficker is implemented by a Connector that counts VPN bytes.
type Trafficker interface {
	Traffic() (up, down int64)
}

// TrafficDTO is the live session's VPN traffic.
type TrafficDTO struct {
	Up        int64 `json:"up"` // bytes through the VPN this session
	Down      int64 `json:"down"`
	StartedAt int64 `json:"startedAt"` // unix ms when connected; 0 = not connected
}

// Traffic reports bytes sent through the VPN since connecting.
func (s *Service) Traffic() TrafficDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != ConnConnected || s.connectedAt.IsZero() {
		return TrafficDTO{}
	}
	tr := TrafficDTO{StartedAt: s.connectedAt.UnixMilli()}
	if c, ok := s.connector.(Trafficker); ok {
		tr.Up, tr.Down = c.Traffic()
	}
	return tr
}
