package tgproxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/gorilla/websocket"
)

// webIP serves the WebSocket endpoints of every data center (checked for DC 1–5
// on 2026-12-25). It is tried first so that a poisoned DNS does not matter.
const webIP = "149.154.167.220"

const (
	connectTimeout = 6 * time.Second // per address, TLS and upgrade included
	writeTimeout   = 30 * time.Second
)

// rootCAs is nil (system roots) outside tests.
var rootCAs *x509.CertPool

// DialFunc opens a TCP connection; addr may hold a host name.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// webHost names the endpoint of a data center.
func webHost(dc int, media bool) (string, error) {
	if dc == 203 { // the media CDN is served by DC 2
		dc = 2
	}
	if dc < 1 || dc > 5 {
		return "", fmt.Errorf("unknown data center %d", dc)
	}
	if media {
		return fmt.Sprintf("kws%d-1.web.telegram.org", dc), nil
	}
	return fmt.Sprintf("kws%d.web.telegram.org", dc), nil
}

func dialWeb(ctx context.Context, dial DialFunc, dc int, media bool) (*websocket.Conn, error) {
	host, err := webHost(dc, media)
	if err != nil {
		return nil, err
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	var errs []error
	for _, addr := range []string{webIP, host} {
		d := websocket.Dialer{
			HandshakeTimeout: connectTimeout,
			ReadBufferSize:   32 << 10,
			Subprotocols:     []string{"binary"},
			TLSClientConfig:  &tls.Config{ServerName: host, RootCAs: rootCAs},
			NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dial(ctx, network, net.JoinHostPort(addr, "443"))
			},
		}
		ws, resp, err := d.DialContext(ctx, "wss://"+host+"/apiws", nil)
		if err == nil {
			return ws, nil
		}
		if resp != nil {
			err = fmt.Errorf("%w (HTTP %d)", err, resp.StatusCode)
		}
		errs = append(errs, fmt.Errorf("%s: %w", addr, err))
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.Join(errs...)
}

// Probe asks a data center for a key-exchange challenge, the first step of any
// MTProto session, and returns the round trip including the connection setup.
func Probe(ctx context.Context, dial DialFunc, dc int, media bool) (time.Duration, error) {
	start := time.Now()
	ws, err := dialWeb(ctx, dial, dc, media)
	if err != nil {
		return 0, err
	}
	defer ws.Close()
	init, out, in := newInit(tagIntermediate, dcIndex(dc, media), nil)
	req, nonce := reqPQ()
	out.XORKeyStream(req, req)
	ws.SetWriteDeadline(time.Now().Add(connectTimeout))
	ws.SetReadDeadline(time.Now().Add(connectTimeout))
	if err := ws.WriteMessage(websocket.BinaryMessage, init); err != nil {
		return 0, err
	}
	if err := ws.WriteMessage(websocket.BinaryMessage, req); err != nil {
		return 0, err
	}
	_, resp, err := ws.ReadMessage()
	if err != nil {
		return 0, err
	}
	in.XORKeyStream(resp, resp)
	if !isResPQ(resp, nonce) {
		return 0, errors.New("unexpected answer from the data center")
	}
	return time.Since(start), nil
}

func dcIndex(dc int, media bool) int16 {
	if media {
		return int16(-dc)
	}
	return int16(dc)
}

// reqPQ builds req_pq_multi#be7e8ef1 as an intermediate-framed plain message:
// length, auth_key_id=0, msg_id, body length, constructor, nonce.
func reqPQ() (packet, nonce []byte) {
	b := make([]byte, 44)
	binary.LittleEndian.PutUint32(b, 40)
	binary.LittleEndian.PutUint64(b[12:], uint64(time.Now().Unix())<<32)
	binary.LittleEndian.PutUint32(b[20:], 20)
	binary.LittleEndian.PutUint32(b[24:], 0xbe7e8ef1)
	rand.Read(b[28:])
	return b, bytes.Clone(b[28:])
}

// isResPQ checks for resPQ#05162463 answering nonce.
func isResPQ(b, nonce []byte) bool {
	return len(b) >= 44 && binary.LittleEndian.Uint32(b[24:]) == 0x05162463 && bytes.Equal(b[28:44], nonce)
}
