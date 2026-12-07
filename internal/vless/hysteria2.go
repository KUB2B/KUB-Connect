package vless

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ParseLink parses any supported share link, dispatching on its scheme.
func ParseLink(link string) (*ServerConfig, error) {
	link = strings.TrimSpace(link)
	scheme, _, ok := strings.Cut(link, "://")
	if !ok {
		return nil, errors.New("неподдерживаемый тип ссылки")
	}
	switch strings.ToLower(scheme) {
	case "vless":
		return Parse(link)
	case "hysteria2", "hy2":
		return parseHysteria2(link)
	default:
		return nil, fmt.Errorf("неподдерживаемый тип ссылки: %s://", scheme)
	}
}

// parseHysteria2 decodes hysteria2://auth@host:port[,ports]/?sni=…#name.
// The authority is split by hand: a port-hopping list ("443,5000-6000") is not
// a valid URL port, so url.Parse would reject the whole link.
func parseHysteria2(link string) (*ServerConfig, error) {
	_, rest, _ := strings.Cut(link, "://")
	rest, frag, _ := strings.Cut(rest, "#")
	authority, query := rest, ""
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		authority, query = rest[:i], rest[i:]
	}

	at := strings.LastIndex(authority, "@")
	if at <= 0 {
		return nil, errors.New("hysteria2: нет пароля в ссылке")
	}
	auth, err := url.PathUnescape(authority[:at])
	if err != nil || auth == "" {
		return nil, errors.New("hysteria2: неверный пароль в ссылке")
	}
	host, ports := splitHostPorts(authority[at+1:])
	if host == "" {
		return nil, errors.New("missing host")
	}

	cfg := &ServerConfig{Protocol: ProtocolHysteria2, Host: host, Port: 443, Password: auth}
	if ports != "" {
		first := ports
		if i := strings.IndexAny(first, ",-"); i >= 0 {
			first = first[:i]
		}
		p, err := strconv.Atoi(first)
		if err != nil || p <= 0 || p > 65535 {
			return nil, fmt.Errorf("invalid port %q", ports)
		}
		cfg.Port = p
		if strings.ContainsAny(ports, ",-") {
			cfg.HopPorts = ports
		}
	}

	q, err := url.ParseQuery(strings.TrimPrefix(strings.TrimPrefix(query, "/"), "?"))
	if err != nil {
		return nil, fmt.Errorf("parse query: %w", err)
	}
	if name, err := url.PathUnescape(frag); err == nil {
		cfg.Name = name
	} else {
		cfg.Name = frag
	}
	cfg.SNI = orDefault(q.Get("sni"), host)
	cfg.Insecure = q.Get("insecure") == "1" || strings.EqualFold(q.Get("insecure"), "true")
	cfg.PinSHA256 = q.Get("pinSHA256")
	if m := q.Get("mport"); m != "" {
		cfg.HopPorts = m
	}
	if alpn := q.Get("alpn"); alpn != "" {
		cfg.ALPN = strings.Split(alpn, ",")
	}
	cfg.Obfs = q.Get("obfs")
	cfg.ObfsPassword = q.Get("obfs-password")
	switch cfg.Obfs {
	case "":
	case "salamander":
		if cfg.ObfsPassword == "" {
			return nil, errors.New("hysteria2: obfs=salamander без obfs-password")
		}
	default:
		return nil, fmt.Errorf("hysteria2: неподдерживаемый obfs %q", cfg.Obfs)
	}
	return cfg, nil
}

// splitHostPorts splits "host:ports", "[v6]:ports" or "host".
func splitHostPorts(hp string) (host, ports string) {
	if strings.HasPrefix(hp, "[") {
		end := strings.Index(hp, "]")
		if end < 0 {
			return "", ""
		}
		host, rest := hp[1:end], hp[end+1:]
		return host, strings.TrimPrefix(rest, ":")
	}
	if i := strings.LastIndex(hp, ":"); i >= 0 {
		return hp[:i], hp[i+1:]
	}
	return hp, ""
}
