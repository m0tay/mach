// Package fdpass passes regular-file descriptors over Unix sockets.
package fdpass

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Registry holds received files until a token is redeemed or expires.
type Registry struct {
	mu      sync.Mutex
	entries map[string]entry
	ttl     time.Duration
	now     func() time.Time
}

type entry struct {
	file    *os.File
	expires time.Time
}

// NewRegistry creates a registry whose entries expire after ttl.
func NewRegistry(ttl time.Duration) *Registry {
	return &Registry{entries: make(map[string]entry), ttl: ttl, now: time.Now}
}

// Put stores f and returns its redemption token.
func (r *Registry) Put(f *os.File) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropExpired()

	var token string
	for {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			panic(fmt.Sprintf("fdpass: random token: %v", err))
		}
		token = hex.EncodeToString(b[:])
		if _, exists := r.entries[token]; !exists {
			break
		}
	}
	r.entries[token] = entry{file: f, expires: r.now().Add(r.ttl)}
	return token
}

// Take removes and returns the file for token.
func (r *Registry) Take(token string) (*os.File, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropExpired()
	e, ok := r.entries[token]
	if !ok {
		return nil, false
	}
	delete(r.entries, token)
	return e.file, true
}

// Close closes every file held by the registry.
func (r *Registry) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for token, e := range r.entries {
		_ = e.file.Close()
		delete(r.entries, token)
	}
}

func (r *Registry) dropExpired() {
	now := r.now()
	for token, e := range r.entries {
		if !e.expires.After(now) {
			_ = e.file.Close()
			delete(r.entries, token)
		}
	}
}

// Serve accepts Unix-socket connections until l is closed or an accept error occurs.
func Serve(l *net.UnixListener, r *Registry) error {
	return ServeListener(l, r)
}

// ServeListener accepts connections until l is closed or an accept error occurs.
func ServeListener(l net.Listener, r *Registry) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		unixConn, ok := conn.(*net.UnixConn)
		if !ok {
			_ = conn.Close()
			continue
		}
		go handle(unixConn, r)
	}
}

func handle(conn *net.UnixConn, r *Registry) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	payload := make([]byte, 2)
	oob := make([]byte, unix.CmsgSpace(4*16))
	n, oobn, flags, _, err := conn.ReadMsgUnix(payload, oob)
	if err != nil || n != 1 || payload[0] != 'F' || flags&unix.MSG_CTRUNC != 0 {
		return
	}

	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return
	}
	var fds []int
	valid := true
	for _, msg := range msgs {
		rights, err := unix.ParseUnixRights(&msg)
		if err != nil {
			valid = false
			continue
		}
		for _, fd := range rights {
			unix.CloseOnExec(fd)
			fds = append(fds, fd)
		}
	}
	if !valid || len(fds) != 1 {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
		return
	}

	fd := fds[0]
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return
	}
	file := os.NewFile(uintptr(fd), "fdpass")
	token := r.Put(file)
	if _, err := conn.Write([]byte(token + "\n")); err != nil {
		if file, ok := r.Take(token); ok {
			_ = file.Close()
		}
	}
}

// Send passes f to the Unix listener at path and returns its redemption token.
func Send(path string, f *os.File) (string, error) {
	if f == nil {
		return "", errors.New("fdpass: nil file")
	}
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "", err
	}
	if _, _, err := conn.WriteMsgUnix([]byte{'F'}, unix.UnixRights(int(f.Fd())), nil); err != nil {
		return "", err
	}
	token, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "", err
	}
	token = strings.TrimSuffix(token, "\n")
	if len(token) != 32 {
		return "", errors.New("fdpass: invalid token")
	}
	return token, nil
}
