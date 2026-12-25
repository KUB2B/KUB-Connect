package logbus

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogsStayBounded(t *testing.T) {
	prev := maxLogSize
	maxLogSize = 100
	defer func() { maxLogSize = prev }()
	line := strings.Repeat("x", 39) + "\n"

	path := filepath.Join(t.TempDir(), "tun.log")
	w, err := CreateCapped(path)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != line {
		t.Errorf("capped file = %q, want one line", b)
	}

	// xray.log: another writer appends, the tailer truncates.
	path = filepath.Join(t.TempDir(), "xray.log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	bus := New(100)
	f.WriteString(line + line + line)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { TailFile(ctx, path, bus, 5*time.Millisecond); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if fi, _ := os.Stat(path); fi.Size() == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("xray.log was not truncated")
		}
	}
	f.WriteString("after\n")
	waitForLine(t, bus, "after")
}
