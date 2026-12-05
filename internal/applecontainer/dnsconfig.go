package applecontainer

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ErrForeignDomain reports a [dns] domain other than Mach's.
var ErrForeignDomain = errors.New("Apple container default DNS domain is not Mach's")

var (
	tableHeader = regexp.MustCompile(`^\s*\[\[?\s*([^\[\]]*?)\s*\]\]?\s*(#.*)?$`)
	domainKey   = regexp.MustCompile(`^(\s*)domain\s*=\s*(.*)$`)
	dnsRootKey  = regexp.MustCompile(`^\s*"?dns"?\s*[.=]`)
)

type dnsConfigLocation struct {
	domain     string // current value; valid when keyLine >= 0
	keyLine    int    // index of the domain key inside [dns], or -1
	headerLine int    // index of the [dns] header, or -1
}

// locateDNSDomain finds the [dns] table and its domain key without
// interpreting any other part of the file.
func locateDNSDomain(lines []string) (dnsConfigLocation, error) {
	found := dnsConfigLocation{keyLine: -1, headerLine: -1}
	inDNS, seenTable := false, false
	for index, line := range lines {
		if match := tableHeader.FindStringSubmatch(line); match != nil {
			seenTable = true
			inDNS = match[1] == "dns" && !strings.HasPrefix(strings.TrimSpace(line), "[[")
			if inDNS && found.headerLine < 0 {
				found.headerLine = index
			} else {
				inDNS = false
			}
			continue
		}
		if !seenTable && dnsRootKey.MatchString(line) {
			return found, errors.New("config.toml defines dns outside a [dns] table; edit it by hand")
		}
		if !inDNS || found.keyLine >= 0 {
			continue
		}
		if match := domainKey.FindStringSubmatch(line); match != nil {
			value, err := parseDomainValue(match[2])
			if err != nil {
				return found, fmt.Errorf("config.toml [dns] domain: %w", err)
			}
			found.domain, found.keyLine = value, index
		}
	}
	return found, nil
}

func parseDomainValue(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	var value, rest string
	switch {
	case strings.HasPrefix(raw, `"`):
		end := 1
		for end < len(raw) && raw[end] != '"' {
			if raw[end] == '\\' {
				end++
			}
			end++
		}
		if end >= len(raw) {
			return "", errors.New("unterminated string")
		}
		unquoted, err := strconv.Unquote(raw[:end+1])
		if err != nil {
			return "", err
		}
		value, rest = unquoted, raw[end+1:]
	case strings.HasPrefix(raw, "'"):
		end := strings.IndexByte(raw[1:], '\'')
		if end < 0 {
			return "", errors.New("unterminated string")
		}
		value, rest = raw[1:1+end], raw[end+2:]
	default:
		return "", errors.New("value is not a string")
	}
	if rest = strings.TrimSpace(rest); rest != "" && !strings.HasPrefix(rest, "#") {
		return "", errors.New("unexpected text after the string")
	}
	return value, nil
}

// ReadDefaultDomain returns the [dns] domain in config.toml data.
func ReadDefaultDomain(data []byte) (string, error) {
	found, err := locateDNSDomain(strings.Split(string(data), "\n"))
	return found.domain, err
}

// SetDefaultDomain returns data with [dns] domain set to domain, leaving every
// other key and comment unchanged. A different existing domain is replaced
// only when force is set; otherwise ErrForeignDomain is returned.
func SetDefaultDomain(data []byte, domain string, force bool) ([]byte, bool, error) {
	lines := strings.Split(string(data), "\n")
	found, err := locateDNSDomain(lines)
	if err != nil {
		return nil, false, err
	}
	entry := "domain = " + strconv.Quote(domain)
	switch {
	case found.keyLine >= 0 && found.domain == domain:
		return data, false, nil
	case found.keyLine >= 0:
		if !force {
			return nil, false, fmt.Errorf("%w: it is %q; use --force to replace it", ErrForeignDomain, found.domain)
		}
		line := lines[found.keyLine]
		suffix := ""
		if strings.HasSuffix(line, "\r") {
			suffix = "\r"
		}
		lines[found.keyLine] = domainKey.FindStringSubmatch(line)[1] + entry + suffix
	case found.headerLine >= 0:
		suffix := ""
		if strings.HasSuffix(lines[found.headerLine], "\r") {
			suffix = "\r"
		}
		lines = append(lines[:found.headerLine+1], append([]string{entry + suffix}, lines[found.headerLine+1:]...)...)
	default:
		text := string(data)
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		if text != "" {
			text += "\n"
		}
		return []byte(text + "[dns]\n" + entry + "\n"), true, nil
	}
	return []byte(strings.Join(lines, "\n")), true, nil
}

// ClearDefaultDomain returns data without the [dns] domain key when it names
// domain. A different domain is removed only with force.
func ClearDefaultDomain(data []byte, domain string, force bool) ([]byte, bool, error) {
	lines := strings.Split(string(data), "\n")
	found, err := locateDNSDomain(lines)
	if err != nil {
		return nil, false, err
	}
	if found.keyLine < 0 {
		return data, false, nil
	}
	if found.domain != domain && !force {
		return nil, false, fmt.Errorf("%w: it is %q; use --force to remove it", ErrForeignDomain, found.domain)
	}
	lines = append(lines[:found.keyLine], lines[found.keyLine+1:]...)
	return []byte(strings.Join(lines, "\n")), true, nil
}
