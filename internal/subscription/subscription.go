// Package subscription fetches and decodes provider subscription URLs
// (Marzban / 3x-ui / Remnawave style): a base64 or plain-text list of share
// links, one per line, plus optional metadata headers.
package subscription

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zki/vless-client/internal/vless"
)

const (
	maxBody = 4 << 20
	timeout = 30 * time.Second
)

// client refuses an https→http redirect: the URL carries the access token.
var client = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("слишком много перенаправлений")
		}
		if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("подписка перенаправляет с https на http — отказано")
		}
		return nil
	},
}

// Info is the optional metadata a panel sends in response headers.
type Info struct {
	Title                   string
	Upload, Download, Total int64
	Expire                  int64         // unix seconds, 0 = none
	UpdateInterval          time.Duration // 0 = not set
	SupportURL              string        // support-url, only safe schemes
	WebPageURL              string        // profile-web-page-url, only safe schemes
	Announce                string        // provider message, ≤ maxAnnounce runes
}

const maxAnnounce = 200

// Result is a decoded subscription.
type Result struct {
	Servers []*vless.ServerConfig
	Skipped int // non-empty lines that are not a supported share link
	Info    Info
}

// Fetch downloads and decodes the subscription at rawURL. A response with no
// usable vless server is an error, so callers never replace a working list
// with an empty one. proxyURL is an optional SOCKS proxy ("" = system default).
func Fetch(ctx context.Context, rawURL, version, proxyURL string) (*Result, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("ссылка подписки должна начинаться с http:// или https://")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	// Panels pick the response format by User-Agent; v2rayN gets base64 links.
	req.Header.Set("User-Agent", "v2rayN/7.0 KUB-Connect/"+version)
	c := *client
	if proxyURL != "" {
		p, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		c.Transport = &http.Transport{Proxy: http.ProxyURL(p), DisableKeepAlives: true}
	}
	resp, err := c.Do(req)
	if err != nil {
		// Don't echo the URL: it carries the subscription token.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("запрос подписки: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("сервер подписки ответил %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("чтение подписки: %w", err)
	}
	if len(body) > maxBody {
		return nil, errors.New("ответ подписки слишком большой")
	}

	servers, skipped := Decode(body)
	if len(servers) == 0 {
		return nil, errors.New("в подписке нет поддерживаемых серверов (vless://, hysteria2://)")
	}
	res := &Result{Servers: servers, Skipped: skipped}
	res.Info.Title = decodeTitle(resp.Header.Get("profile-title"))
	res.Info.Upload, res.Info.Download, res.Info.Total, res.Info.Expire = parseUserInfo(resp.Header.Get("subscription-userinfo"))
	res.Info.SupportURL = safeLink(resp.Header.Get("support-url"))
	res.Info.WebPageURL = safeLink(resp.Header.Get("profile-web-page-url"))
	res.Info.Announce = cleanAnnounce(decodeTitle(resp.Header.Get("announce")))
	if h, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("profile-update-interval"))); err == nil && h > 0 {
		res.Info.UpdateInterval = time.Duration(h) * time.Hour
	}
	return res, nil
}

// Decode parses a subscription body: base64 (any variant) of a link list, or
// the list as plain text.
func Decode(body []byte) (servers []*vless.ServerConfig, skipped int) {
	text := string(body)
	compact := strings.Join(strings.Fields(text), "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(compact); err == nil {
			text = string(b)
			break
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if cfg, err := vless.ParseLink(line); err == nil {
			servers = append(servers, cfg)
		} else {
			skipped++
		}
	}
	return servers, skipped
}

// safeLink keeps a provider link only with a scheme that is safe to open
// from the UI (no javascript:, file:, …).
func safeLink(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
		if u.Host == "" {
			return ""
		}
	case "tg":
		if u.Host == "" && u.Opaque == "" {
			return ""
		}
	default:
		return ""
	}
	return raw
}

func cleanAnnounce(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxAnnounce {
		s = string(r[:maxAnnounce])
	}
	return s
}

func decodeTitle(h string) string {
	h = strings.TrimSpace(h)
	if rest, ok := strings.CutPrefix(h, "base64:"); ok {
		if b, err := base64.StdEncoding.DecodeString(rest); err == nil {
			return string(b)
		}
	}
	return h
}

// parseUserInfo reads "upload=N; download=N; total=N; expire=UNIX" in any
// order; unknown or malformed parts are ignored.
func parseUserInfo(h string) (up, down, total, expire int64) {
	for _, part := range strings.Split(h, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(k) {
		case "upload":
			up = n
		case "download":
			down = n
		case "total":
			total = n
		case "expire":
			expire = n
		}
	}
	return
}
