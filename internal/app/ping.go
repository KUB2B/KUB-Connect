package app

import (
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/zki/vless-client/internal/netping"
	"github.com/zki/vless-client/internal/routing"
	"github.com/zki/vless-client/internal/store"
	"github.com/zki/vless-client/internal/vless"
	"github.com/zki/vless-client/internal/xrayconf"
)

const pingTimeout = 5 * time.Second

var realPingMu sync.Mutex

// Ping measures TCP connect latency to the server at the given index. The dial
// runs outside the lock so concurrent pings don't block other operations.
func (s *Service) Ping(index int) PingResultDTO {
	s.mu.Lock()
	if index < 0 || index >= len(s.state.Servers) {
		s.mu.Unlock()
		return PingResultDTO{Error: "неверный сервер"}
	}
	srv := s.state.Servers[index]
	addr := net.JoinHostPort(srv.Host, strconv.Itoa(srv.Port))
	s.mu.Unlock()

	if srv.IsHysteria2() {
		return s.realPing(srv)
	}

	d, err := netping.Ping(addr, pingTimeout)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return PingResultDTO{Error: "таймаут"}
		}
		return PingResultDTO{Error: "недоступен"}
	}
	return PingResultDTO{OK: true, LatencyMs: int(d.Milliseconds())}
}

// realPing measures a Hysteria2 server through a throwaway xray instance: the
// server listens on UDP only, so a TCP dial would always fail.
func (s *Service) realPing(srv *vless.ServerConfig) PingResultDTO {
	if s.deps.RealPing == nil {
		return PingResultDTO{Error: "пинг недоступен"}
	}
	// One probe at a time: freeSocksPort only checks the port, so two probes
	// would pick the same one and the second xray would fail to bind.
	realPingMu.Lock()
	defer realPingMu.Unlock()
	port, err := freeSocksPort(socksPort + 1)
	if err != nil {
		return PingResultDTO{Error: "нет свободного порта"}
	}
	cfg, err := xrayconf.Build(srv, routing.Profile{Full: true}, xrayconf.Options{SocksPort: port, LogLevel: store.LogQuiet})
	if err != nil {
		return PingResultDTO{Error: err.Error()}
	}
	d, err := s.deps.RealPing(cfg, port)
	if err != nil {
		return PingResultDTO{Error: "не отвечает"}
	}
	return PingResultDTO{OK: true, LatencyMs: int(d.Milliseconds())}
}
