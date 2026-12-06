// Package logx is Mach's logging: structured JSON lines (log/slog) written to
// size-rotated files under <state root>/logs, plus gRPC interceptors that
// carry a request ID from client to controller so one command's lines can be
// followed across processes.
//
// Files: machd.log (controller), client.log (machctl, mach and the
// dashboard), machd.stderr.log (controller stderr: Go panics and fatal
// runtime errors, set as launchd's StandardErrorPath).
//
// Level comes from MACH_LOG_LEVEL (debug, info, warn, error; default info).
// Logging must never break Mach: if the log file can't be opened, Setup
// falls back to discarding and the program carries on.
package logx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// File names under Dir(root).
const (
	ControllerFile = "machd.log"
	ClientFile     = "client.log"
	StderrFile     = "machd.stderr.log"
)

// Ms is d in milliseconds rounded to 0.1 ms, for duration_ms attributes.
func Ms(d time.Duration) float64 { return math.Round(float64(d)/1e5) / 10 }

// RequestIDKey is the gRPC metadata key carrying the request ID.
const RequestIDKey = "x-mach-request-id"

// Dir is <root>/logs.
func Dir(root string) string { return filepath.Join(root, "logs") }

// Setup opens Dir(root)/file (rotating at 10 MiB, keeping 5 old files),
// builds a JSON slog logger with component, pid and version attributes,
// installs it with slog.SetDefault, and returns it with a close function.
func Setup(root, file, component, version string) (*slog.Logger, func() error) {
	var w io.Writer = io.Discard
	var close func() error = func() error { return nil }
	if err := os.MkdirAll(Dir(root), 0o700); err == nil {
		_ = os.Chmod(Dir(root), 0o700)
		if rw, err := newRotatingWriter(filepath.Join(Dir(root), file)); err == nil {
			w, close = rw, rw.Close
		}
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: logLevel()})
	l := slog.New(h).With("component", component, "pid", os.Getpid(), "version", version)
	slog.SetDefault(l)
	return l, close
}

// WithRequestID returns ctx carrying id, generating a short random id when
// id is empty, and the id used.
func WithRequestID(ctx context.Context, id string) (context.Context, string) {
	if id == "" {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			id = strconv.FormatInt(time.Now().UnixNano(), 16)[len(strconv.FormatInt(time.Now().UnixNano(), 16))-8:]
		} else {
			id = hex.EncodeToString(b[:])
		}
	}
	return context.WithValue(ctx, requestIDKey{}, id), id
}

// RequestID returns the request ID in ctx, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// From returns slog.Default() with the ctx request ID attached, if any.
func From(ctx context.Context) *slog.Logger {
	if id := RequestID(ctx); id != "" {
		return slog.Default().With("request_id", id)
	}
	return slog.Default()
}

// Recover logs a panic with its stack under where, then re-panics. Use as
// "defer logx.Recover(where)" at goroutine and process entry points.
func Recover(where string) {
	if value := recover(); value != nil {
		slog.Error("panic", "where", where, "panic", value, "stack", string(debug.Stack()))
		panic(value)
	}
}

// Server and client interceptors log every RPC (method, request ID,
// duration, status code, error; debug for success, warn/error otherwise)
// using slog.Default(). Server interceptors read the request ID from incoming
// metadata into the handler's ctx and recover handler panics into Internal
// errors with the stack logged. Client interceptors add a request ID to
// outgoing metadata when ctx has none.
func UnaryServerInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
		ctx, id := incoming(ctx)
		start := time.Now()
		defer rpcLog(ctx, "server", info.FullMethod, id, start, &err)
		defer func() {
			if value := recover(); value != nil {
				slog.Error("panic", "where", info.FullMethod, "panic", value, "stack", string(debug.Stack()))
				resp = nil
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return next(ctx, req)
	}
}

func StreamServerInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) (err error) {
		ctx, id := incoming(stream.Context())
		start := time.Now()
		wrapped := &serverStream{ServerStream: stream, ctx: ctx}
		defer rpcLog(ctx, "server", info.FullMethod, id, start, &err)
		defer func() {
			if value := recover(); value != nil {
				slog.Error("panic", "where", info.FullMethod, "panic", value, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return next(srv, wrapped)
	}
}

func UnaryClientInterceptor() grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx, id := outgoing(ctx)
		start := time.Now()
		err := invoker(ctx, method, req, reply, cc, opts...)
		rpcLog(ctx, "client", method, id, start, &err)
		return err
	}
}

func StreamClientInterceptor() grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		ctx, id := outgoing(ctx)
		start := time.Now()
		stream, err := streamer(ctx, desc, cc, method, opts...)
		rpcLog(ctx, "client", method, id, start, &err)
		return stream, err
	}
}

type requestIDKey struct{}
type serverStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *serverStream) Context() context.Context { return s.ctx }

func incoming(ctx context.Context) (context.Context, string) {
	values := metadata.ValueFromIncomingContext(ctx, RequestIDKey)
	id := ""
	if len(values) != 0 {
		id = values[0]
	}
	return WithRequestID(ctx, id)
}
func outgoing(ctx context.Context) (context.Context, string) {
	ctx, id := WithRequestID(ctx, RequestID(ctx))
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	md.Set(RequestIDKey, id)
	return metadata.NewOutgoingContext(ctx, md), id
}
func rpcLog(ctx context.Context, side, method, id string, start time.Time, err *error) {
	attrs := []any{"rpc", side, "method", method, "duration_ms", Ms(time.Since(start))}
	if deadline, ok := ctx.Deadline(); ok {
		attrs = append(attrs, "deadline", deadline)
	}
	if *err != nil {
		attrs = append(attrs, "code", status.Code(*err), "error", (*err).Error())
		From(ctx).Warn("rpc failed", attrs...)
	} else {
		From(ctx).Debug("rpc succeeded", attrs...)
	}
}

func logLevel() slog.Level {
	switch strings.ToLower(os.Getenv("MACH_LOG_LEVEL")) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

const rotateAt int64 = 10 << 20

type rotatingWriter struct {
	mu   sync.Mutex
	path string
	file *os.File
}

func newRotatingWriter(path string) (*rotatingWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &rotatingWriter{path: path, file: f}, nil
}
func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if info, err := w.file.Stat(); err == nil && info.Size()+int64(len(p)) > rotateAt {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	return w.file.Write(p)
}
func (w *rotatingWriter) rotate() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	for i := 5; i >= 1; i-- {
		old, next := w.path+"."+strconv.Itoa(i), w.path+"."+strconv.Itoa(i+1)
		if i == 5 {
			_ = os.Remove(old)
		} else {
			_ = os.Rename(old, next)
		}
	}
	if err := os.Rename(w.path, w.path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	return nil
}
func (w *rotatingWriter) Close() error { w.mu.Lock(); defer w.mu.Unlock(); return w.file.Close() }
