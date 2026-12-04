package machdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"

	"golang.org/x/net/dns/dnsmessage"
)

const probeName = "_mach-health.mach.local."

var nextProbeID atomic.Uint32

// Probe verifies that address serves Mach's authoritative DNS policy over UDP.
// It expects the guaranteed-unknown health name to receive NXDOMAIN.
func Probe(ctx context.Context, address string) error {
	name := dnsmessage.MustNewName(probeName)
	id := uint16(nextProbeID.Add(1))
	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id})
	if err := builder.StartQuestions(); err != nil {
		return err
	}
	question := dnsmessage.Question{Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	if err := builder.Question(question); err != nil {
		return err
	}
	query, err := builder.Finish()
	if err != nil {
		return err
	}
	if len(query) > MaxMessageSize {
		return errors.New("DNS health query exceeds the message limit")
	}

	connection, err := (&net.Dialer{}).DialContext(ctx, "udp", address)
	if err != nil {
		return fmt.Errorf("dial DNS health endpoint: %w", err)
	}
	defer connection.Close()
	stopCancellation := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopCancellation()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	}
	if _, err := connection.Write(query); err != nil {
		return fmt.Errorf("write DNS health query: %w", err)
	}
	response := make([]byte, MaxMessageSize+1)
	size, err := connection.Read(response)
	if err != nil {
		return fmt.Errorf("read DNS health response: %w", err)
	}
	if size > MaxMessageSize {
		return errors.New("DNS health response exceeds the message limit")
	}

	var parser dnsmessage.Parser
	header, err := parser.Start(response[:size])
	if err != nil {
		return fmt.Errorf("parse DNS health response: %w", err)
	}
	if header.ID != id || !header.Response || !header.Authoritative || header.RCode != dnsmessage.RCodeNameError {
		return fmt.Errorf("unexpected DNS health response header: %+v", header)
	}
	questions, err := parser.AllQuestions()
	if err != nil || len(questions) != 1 || questions[0] != question {
		return errors.New("DNS health response did not echo the exact question")
	}
	return nil
}
