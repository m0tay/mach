// Package machdns implements the bounded authoritative DNS protocol used for
// Mach-owned domains. It owns no listeners or host resolver configuration.
package machdns

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// MaxMessageSize bounds both datagrams and length-prefixed TCP messages.
	MaxMessageSize = 4096
	answerTTL      = 2
)

// Lookup returns the IPv4 address for an exact, normalized FQDN. The name is
// lowercase and ends in a dot. A true result must contain a valid IPv4 address.
type Lookup func(name string) (netip.Addr, bool)

// Handler answers for one authoritative suffix without owning a transport.
type Handler struct {
	suffix string
	lookup Lookup
}

// New constructs a handler for suffix. Names outside the suffix are answered
// with NXDOMAIN without invoking lookup.
func New(suffix string, lookup Lookup) (*Handler, error) {
	normalized, err := NormalizeFQDN(suffix)
	if err != nil {
		return nil, fmt.Errorf("normalize authoritative suffix: %w", err)
	}
	if lookup == nil {
		return nil, errors.New("DNS lookup callback is required")
	}
	return &Handler{suffix: normalized, lookup: lookup}, nil
}

// NewMap constructs a handler from immutable exact-name A records.
func NewMap(suffix string, records map[string]netip.Addr) (*Handler, error) {
	normalizedSuffix, err := NormalizeFQDN(suffix)
	if err != nil {
		return nil, fmt.Errorf("normalize authoritative suffix: %w", err)
	}
	owned := make(map[string]netip.Addr, len(records))
	for name, address := range records {
		normalized, err := NormalizeFQDN(name)
		if err != nil {
			return nil, fmt.Errorf("normalize DNS record %q: %w", name, err)
		}
		if !withinSuffix(normalized, normalizedSuffix) {
			return nil, fmt.Errorf("DNS record %q is outside authoritative suffix %q", normalized, normalizedSuffix)
		}
		if !address.Is4() {
			return nil, fmt.Errorf("DNS record %q must contain an IPv4 address", normalized)
		}
		if _, exists := owned[normalized]; exists {
			return nil, fmt.Errorf("duplicate normalized DNS record %q", normalized)
		}
		owned[normalized] = address.Unmap()
	}
	return &Handler{suffix: normalizedSuffix, lookup: func(name string) (netip.Addr, bool) {
		address, ok := owned[name]
		return address, ok
	}}, nil
}

// NormalizeFQDN converts an ASCII DNS name to lowercase absolute form.
func NormalizeFQDN(name string) (string, error) {
	if name == "" || strings.TrimSpace(name) != name {
		return "", errors.New("DNS name must not be empty or surrounded by whitespace")
	}
	for _, value := range []byte(name) {
		if value >= 0x80 || value == 0 {
			return "", errors.New("DNS name must contain only ASCII bytes")
		}
	}
	if !strings.HasSuffix(name, ".") {
		name += "."
	}
	name = strings.ToLower(name)
	if name == "." {
		return "", errors.New("DNS root is not an authoritative Mach name")
	}
	if _, err := dnsmessage.NewName(name); err != nil {
		return "", fmt.Errorf("invalid DNS name: %w", err)
	}
	return name, nil
}

// HandleMessage answers one raw DNS message from either UDP or TCP. TCP
// callers remove and restore the two-byte length prefix with the helpers below.
func (h *Handler) HandleMessage(query []byte) ([]byte, error) {
	if h == nil || h.lookup == nil {
		return nil, errors.New("DNS handler is not configured")
	}
	if len(query) < 12 || len(query) > MaxMessageSize {
		return nil, fmt.Errorf("DNS message size %d is outside 12..%d", len(query), MaxMessageSize)
	}
	var parser dnsmessage.Parser
	header, err := parser.Start(query)
	if err != nil {
		return nil, fmt.Errorf("parse DNS header: %w", err)
	}
	if header.Response || header.Truncated {
		return nil, errors.New("expected a complete DNS query")
	}
	questions, err := parser.AllQuestions()
	if err != nil || len(questions) != 1 {
		return nil, fmt.Errorf("DNS query must contain exactly one complete question")
	}
	question := questions[0]
	name, nameErr := NormalizeFQDN(question.Name.String())
	rcode := dnsmessage.RCodeSuccess
	var address netip.Addr
	known := false
	switch {
	case header.OpCode != 0 || question.Class != dnsmessage.ClassINET:
		rcode = dnsmessage.RCodeNotImplemented
	case nameErr != nil || !withinSuffix(name, h.suffix):
		rcode = dnsmessage.RCodeNameError
	default:
		address, known = h.lookup(name)
		if !known {
			rcode = dnsmessage.RCodeNameError
		} else if !address.Is4() {
			rcode = dnsmessage.RCodeServerFailure
		}
	}

	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID: header.ID, Response: true, Authoritative: true,
		RecursionDesired: header.RecursionDesired, RCode: rcode,
	})
	builder.EnableCompression()
	if err := builder.StartQuestions(); err != nil {
		return nil, err
	}
	if err := builder.Question(question); err != nil {
		return nil, err
	}
	if err := builder.StartAnswers(); err != nil {
		return nil, err
	}
	if rcode == dnsmessage.RCodeSuccess && known && question.Type == dnsmessage.TypeA {
		if err := builder.AResource(dnsmessage.ResourceHeader{
			Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: answerTTL,
		}, dnsmessage.AResource{A: address.As4()}); err != nil {
			return nil, err
		}
	}
	response, err := builder.Finish()
	if err != nil {
		return nil, err
	}
	if len(response) > MaxMessageSize {
		return nil, errors.New("DNS response exceeds the message limit")
	}
	return response, nil
}

func withinSuffix(name, suffix string) bool {
	return name == suffix || strings.HasSuffix(name, "."+suffix)
}

// ReadTCPMessage reads one RFC 1035 length-prefixed message.
func ReadTCPMessage(reader io.Reader) ([]byte, error) {
	var prefix [2]byte
	if _, err := io.ReadFull(reader, prefix[:]); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint16(prefix[:]))
	if size < 12 || size > MaxMessageSize {
		return nil, fmt.Errorf("DNS TCP message size %d is outside 12..%d", size, MaxMessageSize)
	}
	message := make([]byte, size)
	_, err := io.ReadFull(reader, message)
	return message, err
}

// WriteTCPMessage writes one RFC 1035 length-prefixed message.
func WriteTCPMessage(writer io.Writer, message []byte) error {
	if len(message) < 12 || len(message) > MaxMessageSize {
		return fmt.Errorf("DNS TCP message size %d is outside 12..%d", len(message), MaxMessageSize)
	}
	framed := make([]byte, len(message)+2)
	binary.BigEndian.PutUint16(framed[:2], uint16(len(message)))
	copy(framed[2:], message)
	_, err := io.Copy(writer, bytes.NewReader(framed))
	return err
}
