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
	"log/slog"

	"google.golang.org/grpc"
)

// File names under Dir(root).
const (
	ControllerFile = "machd.log"
	ClientFile     = "client.log"
	StderrFile     = "machd.stderr.log"
)

// RequestIDKey is the gRPC metadata key carrying the request ID.
const RequestIDKey = "x-mach-request-id"

// Dir is <root>/logs.
func Dir(root string) string { panic("logx: not implemented") }

// Setup opens Dir(root)/file (rotating at 10 MiB, keeping 5 old files),
// builds a JSON slog logger with component, pid and version attributes,
// installs it with slog.SetDefault, and returns it with a close function.
func Setup(root, file, component, version string) (*slog.Logger, func() error) {
	panic("logx: not implemented")
}

// WithRequestID returns ctx carrying id, generating a short random id when
// id is empty, and the id used.
func WithRequestID(ctx context.Context, id string) (context.Context, string) {
	panic("logx: not implemented")
}

// RequestID returns the request ID in ctx, or "".
func RequestID(ctx context.Context) string { panic("logx: not implemented") }

// From returns slog.Default() with the ctx request ID attached, if any.
func From(ctx context.Context) *slog.Logger { panic("logx: not implemented") }

// Recover logs a panic with its stack under where, then re-panics. Use as
// "defer logx.Recover(where)" at goroutine and process entry points.
func Recover(where string) { panic("logx: not implemented") }

// Server and client interceptors log every RPC (method, request ID,
// duration, status code, error; debug for success, warn/error otherwise)
// using slog.Default(). Server interceptors read the request ID from incoming
// metadata into the handler's ctx and recover handler panics into Internal
// errors with the stack logged. Client interceptors add a request ID to
// outgoing metadata when ctx has none.
func UnaryServerInterceptor() grpc.UnaryServerInterceptor   { panic("logx: not implemented") }
func StreamServerInterceptor() grpc.StreamServerInterceptor { panic("logx: not implemented") }
func UnaryClientInterceptor() grpc.UnaryClientInterceptor   { panic("logx: not implemented") }
func StreamClientInterceptor() grpc.StreamClientInterceptor { panic("logx: not implemented") }
