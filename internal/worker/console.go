package worker

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
)

const (
	// ConsoleLogName is the per-machine guest serial console log.
	ConsoleLogName = "console.log"
	// consoleLogLimit bounds one boot's console log so a chatty guest cannot
	// fill the disk. The head is kept because boot failures show up early.
	consoleLogLimit  = 4 << 20
	consoleTruncated = "\n[mach: console log limit reached; further output dropped]\n"
	consoleTailLines = 40
	consoleTailBytes = 64 << 10
)

// rotateConsoleLog keeps the previous boot's console as path+".1".
func rotateConsoleLog(path string) error {
	err := os.Rename(path, path+".1")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// boundedLog writes at most limit bytes and then discards the rest. Write
// never fails so the guest-facing pipe keeps draining.
type boundedLog struct {
	mu      sync.Mutex
	w       io.Writer
	limit   int64
	written int64
	full    bool
}

func (b *boundedLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.full {
		return len(p), nil
	}
	room := b.limit - b.written
	chunk := p
	if int64(len(chunk)) > room {
		chunk = chunk[:room]
	}
	n, err := b.w.Write(chunk)
	b.written += int64(n)
	if err != nil || int64(len(p)) > room {
		b.full = true
		if err == nil {
			_, _ = io.WriteString(b.w, consoleTruncated)
		}
	}
	return len(p), nil
}

// tailLines returns the last n lines of the file (best effort, bounded read).
func tailLines(path string, n int) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	offset := max(info.Size()-consoleTailBytes, 0)
	data := make([]byte, info.Size()-offset)
	read, _ := file.ReadAt(data, offset)
	data = bytes.TrimRight(data[:read], "\r\n")
	lines := strings.Split(string(data), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// withConsoleTail appends the console tail to err for failures that need it.
func withConsoleTail(err error, path string) error {
	if err == nil || path == "" {
		return err
	}
	tail := tailLines(path, consoleTailLines)
	if tail == "" {
		return err
	}
	return errors.Join(err, errors.New("last guest console output:\n"+tail))
}
