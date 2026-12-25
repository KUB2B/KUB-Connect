package logbus

import (
	"io"
	"os"
	"sync"
)

// maxLogSize bounds xray.log and tun.log: at the debug level a long session
// would otherwise fill the disk. Past it the file starts over.
var maxLogSize int64 = 10 << 20

type cappedFile struct {
	mu   sync.Mutex
	f    *os.File
	size int64
}

// CreateCapped truncates path and returns a writer that never lets it grow
// past maxLogSize.
func CreateCapped(path string) (io.Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	return &cappedFile{f: f}, nil
}

func (c *cappedFile) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.size > 0 && c.size+int64(len(p)) > maxLogSize {
		if err := c.f.Truncate(0); err != nil {
			return 0, err
		}
		if _, err := c.f.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		c.size = 0
	}
	n, err := c.f.Write(p)
	c.size += int64(n)
	return n, err
}
