// Package relay sets up and manages a TCP relay in front of a VPN server: a
// machine the client can reach that forwards bytes to one it cannot. Everything
// is done over SSH. The package never logs: addresses and credentials belong to
// the administrator.
package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var (
	ErrUnreachable    = errors.New("Не удалось подключиться по SSH: сервер не отвечает")
	ErrAuth           = errors.New("Сервер не принял логин или пароль")
	ErrHostKeyChanged = errors.New("Отпечаток сервера изменился. Если вы не переустанавливали сервер, не продолжайте.")
)

const (
	dialTimeout = 10 * time.Second
	runTimeout  = 30 * time.Second
)

// Endpoint is an SSH login.
type Endpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user"`
}

type client struct{ ssh *ssh.Client }

func (c *client) Close() error { return c.ssh.Close() }

func handshake(ctx context.Context, e Endpoint, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	addr := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// ClientConfig.Timeout covers only the TCP dial, not a server that then stays silent.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		stop()
		conn.Close()
		return nil, err
	}
	if !stop() {
		c.Close()
		return nil, ctx.Err()
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// FetchHostKey returns the server's host key without authenticating.
func FetchHostKey(ctx context.Context, e Endpoint) (ssh.PublicKey, error) {
	var key ssh.PublicKey
	c, err := handshake(ctx, e, &ssh.ClientConfig{
		User: "root", // never sent: the handshake stops at the host key
		// ed25519 first, like OpenSSH, so the fingerprint is the one it prints.
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384,
			ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			key = k
			return errors.New("stop")
		},
	})
	if c != nil {
		c.Close()
	}
	if key == nil {
		return nil, fmt.Errorf("%w (%v)", ErrUnreachable, err)
	}
	return key, nil
}

// dial logs in only if the server presents exactly hostKey.
func dial(ctx context.Context, e Endpoint, hostKey ssh.PublicKey, auth ...ssh.AuthMethod) (*client, error) {
	algos := []string{hostKey.Type()} // otherwise the server may present another of its keys
	if hostKey.Type() == ssh.KeyAlgoRSA {
		algos = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	changed := false
	c, err := handshake(ctx, e, &ssh.ClientConfig{
		User:              e.User,
		Auth:              auth,
		HostKeyAlgorithms: algos,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if !bytes.Equal(k.Marshal(), hostKey.Marshal()) {
				changed = true
				return ErrHostKeyChanged
			}
			return nil
		},
	})
	var noAlgo *ssh.AlgorithmNegotiationError
	switch {
	case err == nil:
		return &client{ssh: c}, nil
	case changed, errors.As(err, &noAlgo) && strings.Contains(err.Error(), "host key"):
		return nil, ErrHostKeyChanged
	// x/crypto has no typed error for a refused login.
	case strings.Contains(err.Error(), "unable to authenticate"), strings.Contains(err.Error(), "oo many authentication"):
		return nil, ErrAuth
	}
	return nil, fmt.Errorf("%w (%v)", ErrUnreachable, err)
}

func passwordAuth(password string) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.Password(password),
		ssh.KeyboardInteractive(func(_, _ string, questions []string, echos []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range questions {
				if !echos[i] {
					answers[i] = password
				}
			}
			return answers, nil
		}),
	}
}

// run executes cmd with stdin. A non-zero exit is returned as *ssh.ExitError
// (wrapped together with stderr).
func (c *client) run(ctx context.Context, cmd, stdin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		s, err := c.ssh.NewSession()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer s.Close()
		stop := context.AfterFunc(ctx, func() { s.Close() })
		defer stop()
		var out, errOut bytes.Buffer
		s.Stdin, s.Stdout, s.Stderr = strings.NewReader(stdin), &out, &errOut
		if err = s.Run(cmd); err != nil {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(errOut.String()))
		}
		done <- result{out.String(), err}
	}()
	select {
	case r := <-done:
		return r.out, r.err
	case <-ctx.Done():
	}
	// Closing the session is enough on a live link and keeps the connection for
	// cleanup; on a dead one nothing answers, so drop the connection.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		c.Close()
	}
	return "", ctx.Err()
}
