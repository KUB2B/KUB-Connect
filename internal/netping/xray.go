package netping

import (
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// ViaProxy measures a real round trip: an HTTP GET of target through the
// proxy at proxyURL (socks5://, a running xray). Used where a TCP dial says
// nothing, e.g. Hysteria2 servers that listen on UDP only. Any 2xx/3xx
// response counts as success.
func ViaProxy(proxyURL, target string, timeout time.Duration) (time.Duration, error) {
	proxy, err := url.Parse(proxyURL)
	if err != nil {
		return 0, err
	}
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:             http.ProxyURL(proxy),
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	start := time.Now()
	resp, err := client.Get(target)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return time.Since(start), nil
}
