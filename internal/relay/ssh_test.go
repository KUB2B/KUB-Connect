package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const testPassword = "s3cret-passw0rd"

// testServer is a real SSH server whose exec requests run in the local sh, with
// HOME and PATH pointing into a temp dir.
type testServer struct {
	Endpoint
	key           ssh.PublicKey
	home, bin     string
	env           []string // extra environment for commands
	passwordCalls atomic.Int32
	noPassword    bool   // offer keyboard-interactive only
	noKeys        bool   // refuse public keys
	banner        string // printed by the login shell before every command
}

func startServer(t *testing.T, opts ...func(*testServer)) *testServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	dir := t.TempDir()
	s := &testServer{home: filepath.Join(dir, "home"), bin: filepath.Join(dir, "bin")}
	for _, d := range []string{s.home, s.bin} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range opts {
		o(s)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s.key = signer.PublicKey()
	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			a, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil || len(a) != 1 || a[0] != testPassword {
				return nil, errors.New("denied")
			}
			return nil, nil
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			data, _ := os.ReadFile(filepath.Join(s.home, ".ssh", "authorized_keys"))
			for !s.noKeys && len(data) > 0 {
				pk, _, _, rest, err := ssh.ParseAuthorizedKey(data)
				if err != nil {
					break
				}
				if bytes.Equal(pk.Marshal(), k.Marshal()) {
					return nil, nil
				}
				data = rest
			}
			return nil, errors.New("denied")
		},
	}
	if !s.noPassword {
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			s.passwordCalls.Add(1)
			if string(p) != testPassword {
				return nil, errors.New("denied")
			}
			return nil, nil
		}
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.Endpoint = Endpoint{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "root"}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c, cfg)
		}
	}()
	return s
}

func (s *testServer) serve(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			for r := range reqs {
				if r.Type != "exec" {
					r.Reply(false, nil)
					continue
				}
				n := binary.BigEndian.Uint32(r.Payload)
				r.Reply(true, nil)
				go s.exec(ch, string(r.Payload[4:4+n]), closed)
			}
		}()
	}
}

func (s *testServer) exec(ch ssh.Channel, command string, closed <-chan struct{}) {
	defer ch.Close()
	cmd := exec.Command("sh", "-c", "exec "+strings.TrimPrefix(command, "exec ")) // one process, so SIGHUP reaches the script
	cmd.Env = append([]string{"HOME=" + s.home, "PATH=" + s.bin + ":" + os.Getenv("PATH")}, s.env...)
	cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	go func() { io.Copy(in, ch); in.Close() }()
	code := uint32(0)
	io.WriteString(ch, s.banner)
	if err := cmd.Start(); err != nil {
		return
	}
	go func() { <-closed; cmd.Process.Signal(syscall.SIGHUP) }() // the client went away
	if err := cmd.Wait(); err != nil {
		code = 255
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = uint32(ee.ExitCode())
		}
	}
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
}

func (s *testServer) login(t *testing.T) *client {
	t.Helper()
	c, err := dial(t.Context(), s.Endpoint, s.key, passwordAuth(testPassword)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestFetchHostKey(t *testing.T) {
	s := startServer(t)
	k, err := FetchHostKey(t.Context(), s.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(k.Marshal(), s.key.Marshal()) {
		t.Error("wrong host key")
	}
	if n := s.passwordCalls.Load(); n != 0 {
		t.Errorf("password callback called %d times", n)
	}
}

func TestDialHostKeyChanged(t *testing.T) {
	s, other := startServer(t), startServer(t)
	_, err := dial(t.Context(), s.Endpoint, other.key, passwordAuth(testPassword)...)
	if !errors.Is(err, ErrHostKeyChanged) {
		t.Errorf("err = %v", err)
	}
	if n := s.passwordCalls.Load(); n != 0 {
		t.Error("password was sent to a server with another key")
	}
}

func TestDialWrongPassword(t *testing.T) {
	s := startServer(t)
	_, err := dial(t.Context(), s.Endpoint, s.key, passwordAuth("wrong-one")...)
	if !errors.Is(err, ErrAuth) || strings.Contains(err.Error(), "wrong-one") {
		t.Errorf("err = %v", err)
	}
}

func TestDialKeyboardInteractive(t *testing.T) {
	startServer(t, func(s *testServer) { s.noPassword = true }).login(t)
}

func TestDialSilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = FetchHostKey(ctx, Endpoint{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port})
	if !errors.Is(err, ErrUnreachable) || time.Since(start) > 2*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

func TestRunCancel(t *testing.T) {
	c := startServer(t).login(t)
	if out, err := c.run(t.Context(), "cat", "hello"); err != nil || out != "hello" {
		t.Fatalf("run = %q, %v", out, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.run(ctx, "exec sleep 5", ""); err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}
