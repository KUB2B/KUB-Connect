package tgproxy

import (
	"bufio"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const handshakeTimeout = 30 * time.Second

// ConnectedGrace is how long Connected stays true after the last connection:
// Telegram reconnects now and then.
const ConnectedGrace = time.Minute

// Config describes one listening proxy.
type Config struct {
	Port     int                  // on 127.0.0.1; 0 = any free one
	Secret   []byte               // 16 bytes; never log it
	Dial     DialFunc             // nil = direct
	Logf     func(string, ...any) // nil = silent
	OnChange func()               // the first client came or the last one left
}

// Proxy is a running proxy.
type Proxy struct {
	cfg    Config
	ln     net.Listener
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	active   int
	lastSeen time.Time
}

// NewSecret makes a random proxy secret.
func NewSecret() []byte {
	b := make([]byte, 16)
	rand.Read(b)
	return b
}

// Link is the link that sets the proxy up in Telegram. It holds the secret.
// The dd prefix asks Telegram for randomly padded packets.
func Link(port int, secret []byte) string {
	return fmt.Sprintf("tg://proxy?server=127.0.0.1&port=%d&secret=dd%s", port, hex.EncodeToString(secret))
}

// Start begins listening.
func Start(cfg Config) (*Proxy, error) {
	if len(cfg.Secret) != 16 {
		return nil, errors.New("the proxy secret must be 16 bytes")
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.OnChange == nil {
		cfg.OnChange = func() {}
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cfg.Port))
	if err != nil {
		return nil, err
	}
	p := &Proxy{cfg: cfg, ln: ln}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.wg.Add(1)
	go p.accept()
	return p, nil
}

// Port is the port the proxy listens on.
func (p *Proxy) Port() int { return p.ln.Addr().(*net.TCPAddr).Port }

// Connected reports whether Telegram uses the proxy now or did within the last
// minute.
func (p *Proxy) Connected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active > 0 || !p.lastSeen.IsZero() && time.Since(p.lastSeen) < ConnectedGrace
}

// Stop closes the listener and every connection and waits for them. It must not
// be called from OnChange.
func (p *Proxy) Stop() {
	p.cancel()
	p.ln.Close()
	p.wg.Wait()
}

func (p *Proxy) accept() {
	defer p.wg.Done()
	for {
		c, err := p.ln.Accept()
		if err != nil {
			if p.ctx.Err() != nil {
				return
			}
			p.cfg.Logf("telegram: accept: %v", err)
			select { // e.g. out of file descriptors: do not spin
			case <-p.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			defer c.Close()
			defer context.AfterFunc(p.ctx, func() { c.Close() })()
			if err := p.serve(c); err != nil && p.ctx.Err() == nil {
				p.cfg.Logf("telegram: %v", err)
			}
		}()
	}
}

// seen counts clients that know the secret.
func (p *Proxy) seen(delta int) {
	p.mu.Lock()
	p.active += delta
	p.lastSeen = time.Now()
	edge := p.active == 0 || p.active == 1 && delta > 0
	p.mu.Unlock()
	if edge {
		p.cfg.OnChange()
	}
}

func (p *Proxy) serve(c net.Conn) error {
	c.SetReadDeadline(time.Now().Add(handshakeTimeout))
	init := make([]byte, initLen)
	if _, err := io.ReadFull(c, init); err != nil {
		return nil // a port check or an unused spare connection
	}
	c.SetReadDeadline(time.Time{})
	tag, idx, fromClient, toClient, err := parseInit(init, p.cfg.Secret)
	if err != nil {
		return err
	}
	p.seen(1)
	defer p.seen(-1)
	served, finish := context.WithCancel(context.Background())
	defer finish()

	dc, media := int(idx), idx < 0
	if media {
		dc = -dc
	}
	// Stop must not wait for a stalled network: closing the TCP connection ends a
	// blocked handshake or upload at once.
	base := p.cfg.Dial
	if base == nil {
		base = (&net.Dialer{}).DialContext
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		up, err := base(ctx, network, addr)
		if err == nil {
			unhook := context.AfterFunc(p.ctx, func() { up.Close() })
			context.AfterFunc(served, func() { unhook() })
		}
		return up, err
	}
	ws, err := dialWeb(p.ctx, dial, dc, media)
	if err != nil {
		return fmt.Errorf("DC%d: %w", dc, err)
	}
	defer ws.Close()

	upInit, toTG, fromTG := newInit(tag, idx, nil)
	if err := send(ws, upInit); err != nil {
		return fmt.Errorf("DC%d: %w", dc, err)
	}

	// Either direction ending closes both sockets, which ends the other one.
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.Close()
		defer ws.Close()
		w := cipher.StreamWriter{S: toClient, W: c}
		buf := make([]byte, 32<<10)
		for {
			_, r, err := ws.NextReader()
			if err != nil {
				return
			}
			if _, err := io.CopyBuffer(w, cipher.StreamReader{S: fromTG, R: r}, buf); err != nil {
				return
			}
		}
	}()
	// The endpoint expects one transport packet per WebSocket frame.
	r := bufio.NewReaderSize(cipher.StreamReader{S: fromClient, R: c}, 64<<10)
	for {
		pkt, err := readPacket(r, tag)
		if err != nil {
			break
		}
		toTG.XORKeyStream(pkt, pkt)
		if err := send(ws, pkt); err != nil {
			break
		}
	}
	ws.Close()
	c.Close()
	<-done
	return nil
}

func send(ws *websocket.Conn, b []byte) error {
	ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return ws.WriteMessage(websocket.BinaryMessage, b)
}
