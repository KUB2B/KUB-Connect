package tgproxy

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeDC is a WebSocket endpoint that decrypts like a data center.
type fakeDC struct {
	addr   string
	dials  atomic.Int32
	host   chan string
	inits  chan [2]int // tag, dc
	frames chan []byte // decrypted client packets
	reply  func(pkt []byte) []byte
}

func newFakeDC(t *testing.T, reply func([]byte) []byte) *fakeDC {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"*.web.telegram.org"},
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	rootCAs = x509.NewCertPool()
	rootCAs.AddCert(leaf)

	f := &fakeDC{host: make(chan string, 9), inits: make(chan [2]int, 9), frames: make(chan []byte, 99), reply: reply}
	up := websocket.Upgrader{Subprotocols: []string{"binary"}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apiws" {
			http.NotFound(w, r)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		f.host <- r.Host
		_, init, err := ws.ReadMessage()
		if err != nil || len(init) != initLen {
			return
		}
		tag, dc, in, out, err := parseInit(init, nil)
		if err != nil {
			t.Errorf("bad upstream init: %v", err)
			return
		}
		f.inits <- [2]int{int(tag), int(dc)}
		for {
			_, b, err := ws.ReadMessage()
			if err != nil {
				return
			}
			in.XORKeyStream(b, b)
			f.frames <- b
			resp := f.reply(b)
			out.XORKeyStream(resp, resp)
			ws.WriteMessage(websocket.BinaryMessage, resp)
		}
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	f.addr = srv.Listener.Addr().String()
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close(); rootCAs = nil })
	return f
}

func (f *fakeDC) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	f.dials.Add(1)
	return (&net.Dialer{}).DialContext(ctx, network, f.addr)
}

func echo(b []byte) []byte { return bytes.Clone(b) }

// connect acts as Telegram Desktop.
func connect(t *testing.T, p *Proxy, secret []byte, tag uint32, dc int16) (net.Conn, io.Writer, io.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", p.Port()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	init, out, in := newInit(tag, dc, secret)
	c.Write(init)
	return c, cipher.StreamWriter{S: out, W: c}, cipher.StreamReader{S: in, R: c}
}

func start(t *testing.T, cfg Config) *Proxy {
	t.Helper()
	p, err := Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	return p
}

func packet(tag uint32, size int) []byte {
	body := make([]byte, size)
	rand.Read(body)
	if tag != tagAbridged {
		return append(binary.LittleEndian.AppendUint32(nil, uint32(size)), body...)
	}
	if n := size / 4; n >= 0x7f {
		return append([]byte{0x7f, byte(n), byte(n >> 8), byte(n >> 16)}, body...)
	}
	return append([]byte{byte(size / 4)}, body...)
}

func TestRelay(t *testing.T) {
	for _, tc := range []struct {
		tag  uint32
		dc   int16
		host string
	}{
		{tagAbridged, 2, "kws2.web.telegram.org"},
		{tagIntermediate, -4, "kws4-1.web.telegram.org"},
		{tagPadded, 203, "kws2.web.telegram.org"},
	} {
		t.Run(fmt.Sprintf("%x", tc.tag), func(t *testing.T) {
			f := newFakeDC(t, echo)
			secret := NewSecret()
			p := start(t, Config{Secret: secret, Dial: f.dial})
			_, w, r := connect(t, p, secret, tc.tag, tc.dc)

			slow, a, b, big := packet(tc.tag, 40), packet(tc.tag, 8), packet(tc.tag, 508), packet(tc.tag, 700_000)
			quickAck := packet(tc.tag, 16)
			if tc.tag == tagAbridged {
				quickAck[0] |= 0x80
			} else {
				quickAck[3] |= 0x80
			}
			for i := range slow { // byte by byte
				w.Write(slow[i : i+1])
			}
			all := bytes.Join([][]byte{a, b, big, quickAck}, nil) // several at once
			go w.Write(all)

			if h := <-f.host; h != tc.host {
				t.Errorf("host = %s, want %s", h, tc.host)
			}
			if got := <-f.inits; got != [2]int{int(tc.tag), int(tc.dc)} {
				t.Errorf("upstream init = %x, want %x %d", got, tc.tag, tc.dc)
			}
			for i, want := range [][]byte{slow, a, b, big, quickAck} {
				if got := <-f.frames; !bytes.Equal(got, want) {
					t.Fatalf("frame %d: %d bytes, want packet of %d", i, len(got), len(want))
				}
			}
			got := make([]byte, len(slow)+len(all))
			if _, err := io.ReadFull(r, got); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, append(slow, all...)) {
				t.Error("answer was corrupted on the way to the client")
			}
		})
	}
}

func TestWrongSecret(t *testing.T) {
	f := newFakeDC(t, echo)
	secret := NewSecret()
	changes := make(chan struct{}, 9)
	p := start(t, Config{Secret: secret, Dial: f.dial, OnChange: func() { changes <- struct{}{} }})

	c, _, _ := connect(t, p, NewSecret(), tagPadded, 2)
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("a stranger got an answer")
	}
	if p.Connected() || f.dials.Load() != 0 || len(changes) != 0 {
		t.Error("a stranger counted as Telegram")
	}

	_, w, r := connect(t, p, secret, tagPadded, 2)
	pkt := packet(tagPadded, 40)
	w.Write(pkt)
	if _, err := io.ReadFull(r, make([]byte, len(pkt))); err != nil {
		t.Fatalf("a valid client after a stranger: %v", err)
	}
	<-changes
	if !p.Connected() {
		t.Error("Telegram is connected but not reported")
	}
}

func TestFallsBackToDNS(t *testing.T) {
	f := newFakeDC(t, answerPQ)
	var tried []string
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		tried = append(tried, addr)
		if strings.HasPrefix(addr, webIP) {
			return nil, errors.New("blocked")
		}
		return f.dial(ctx, network, addr)
	}
	if _, err := Probe(t.Context(), dial, 2, false); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(tried) != "[149.154.167.220:443 kws2.web.telegram.org:443]" {
		t.Errorf("tried %v", tried)
	}
}

func answerPQ(req []byte) []byte {
	resp := bytes.Clone(req)
	binary.LittleEndian.PutUint32(resp[24:], 0x05162463)
	return resp
}

func TestProbe(t *testing.T) {
	f := newFakeDC(t, answerPQ)
	if _, err := Probe(t.Context(), f.dial, 5, true); err != nil {
		t.Error(err)
	}
	f = newFakeDC(t, func(b []byte) []byte { b = answerPQ(b); b[30]++; return b })
	if _, err := Probe(t.Context(), f.dial, 2, false); err == nil {
		t.Error("an answer to somebody else's request was accepted")
	}
}

func TestRejectsForeignCertificate(t *testing.T) {
	f := newFakeDC(t, answerPQ)
	rootCAs = x509.NewCertPool()
	var bad *tls.CertificateVerificationError
	if _, err := Probe(t.Context(), f.dial, 2, false); !errors.As(err, &bad) {
		t.Errorf("err = %v, want a certificate error", err)
	}
}

func TestStopClosesClients(t *testing.T) {
	f := newFakeDC(t, echo)
	secret := NewSecret()
	p, err := Start(Config{Secret: secret, Dial: f.dial})
	if err != nil {
		t.Fatal(err)
	}
	_, w, r := connect(t, p, secret, tagIntermediate, 1)
	w.Write(packet(tagIntermediate, 8))
	io.ReadFull(r, make([]byte, 12))
	idle, _ := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", p.Port())) // never says anything
	defer idle.Close()

	stopped := make(chan struct{})
	go func() { p.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop hangs")
	}
	if _, err := r.Read(make([]byte, 1)); err == nil {
		t.Error("the client is still connected")
	}
	again, err := Start(Config{Port: p.Port(), Secret: secret})
	if err != nil {
		t.Fatalf("the port was not released: %v", err)
	}
	again.Stop()
}

// Quitting must not wait for a network that stopped taking data.
func TestStopDuringStall(t *testing.T) {
	t.Run("handshake", func(t *testing.T) {
		silent, _ := net.Listen("tcp", "127.0.0.1:0")
		defer silent.Close()
		dialed := make(chan struct{})
		stopQuickly(t, dialed, func(ctx context.Context, network, _ string) (net.Conn, error) {
			defer close(dialed)
			return (&net.Dialer{}).DialContext(ctx, network, silent.Addr().String())
		})
	})
	t.Run("upload", func(t *testing.T) {
		f := newFakeDC(t, echo)
		stalled := make(chan struct{})
		stopQuickly(t, stalled, func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := f.dial(ctx, network, addr)
			return &stallingConn{Conn: c, stalled: stalled, closed: make(chan struct{})}, err
		})
	})
}

func stopQuickly(t *testing.T, stalled chan struct{}, dial DialFunc) {
	t.Helper()
	secret := NewSecret()
	p, err := Start(Config{Secret: secret, Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	_, w, _ := connect(t, p, secret, tagIntermediate, 2)
	go w.Write(packet(tagIntermediate, 1<<20))
	<-stalled
	begin := time.Now()
	p.Stop()
	if d := time.Since(begin); d > 2*time.Second {
		t.Errorf("Stop took %v", d)
	}
}

// stallingConn blocks big writes until it is closed, like a full send buffer.
type stallingConn struct {
	net.Conn
	sent            int
	stalled, closed chan struct{}
	full, once      sync.Once
}

func (c *stallingConn) Write(b []byte) (int, error) {
	if c.sent += len(b); c.sent > 64<<10 {
		c.full.Do(func() { close(c.stalled) })
		<-c.closed
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}

func (c *stallingConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}
