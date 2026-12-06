package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
)

const kubeContextName = "mach"

// table writes a header and rows aligned in columns. Empty cells become "-".
func table(out io.Writer, header []string, rows [][]string) error {
	return tableFor(out, header, rows, styleFor(out, false))
}

func tableFor(out io.Writer, header []string, rows [][]string, style styler) error {
	var plain strings.Builder
	w := tabwriter.NewWriter(&plain, 0, 8, 3, ' ', 0)
	write := func(cells []string) {
		for i, cell := range cells {
			if cell == "" {
				cell = "-"
			}
			if i == len(cells)-1 {
				fmt.Fprintln(w, cell)
			} else {
				fmt.Fprint(w, cell+"\t")
			}
		}
	}
	write(header)
	for _, row := range rows {
		write(row)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	lines := strings.SplitAfter(plain.String(), "\n")
	for i, row := range rows {
		lines[i+1] = styleTableRow(lines[i+1], header, row, style)
	}
	_, err := io.WriteString(out, strings.Join(lines, ""))
	return err
}

func styleTableRow(line string, header, row []string, style styler) string {
	for column, name := range header {
		if column >= len(row) {
			continue
		}
		value := row[column]
		if value == "" {
			value = "-"
		}
		styled := value
		switch name {
		case "STATE":
			styled = styleState(value, style)
		case "RESULT":
			styled = styleResult(value, style)
		}
		if styled == value {
			continue
		}
		start := 0
		for previous := 0; previous < column; previous++ {
			prior := row[previous]
			if prior == "" {
				prior = "-"
			}
			found := strings.Index(line[start:], prior)
			if found < 0 {
				return line
			}
			start += found + len(prior)
		}
		found := strings.Index(line[start:], value)
		if found < 0 {
			return line
		}
		start += found
		return line[:start] + styled + line[start+len(value):]
	}
	return line
}

func styleState(value string, style styler) string {
	switch value {
	case "running", "reachable":
		return style.Green(value)
	case "stopped", "disabled", "off":
		return style.Dim(value)
	case "starting", "stopping", "pending":
		return style.Yellow(value)
	case "failed", "unavailable", "down":
		return style.Red(value)
	default:
		return value
	}
}

func styleResult(value string, style styler) string {
	switch value {
	case "ok":
		return style.Green(value)
	case "warn":
		return style.Yellow(value)
	case "fail":
		return style.Red(value)
	case "off":
		return style.Dim(value)
	default:
		return value
	}
}

type field struct{ key, value string }

// block writes aligned "key: value" lines. Empty values are skipped.
func block(out io.Writer, fields ...field) error {
	return blockFor(out, styleFor(out, false), fields...)
}

func blockFor(out io.Writer, style styler, fields ...field) error {
	width := 0
	for _, f := range fields {
		if f.value != "" && len(f.key) > width {
			width = len(f.key)
		}
	}
	for _, f := range fields {
		if f.value == "" {
			continue
		}
		key := f.key + ":"
		if _, err := fmt.Fprintf(out, "%s%s %s\n", style.Dim(key), strings.Repeat(" ", width+1-len(key)), f.value); err != nil {
			return err
		}
	}
	return nil
}

// humanBytes formats a byte count with binary units: 2 GiB, 512 MiB, 1.5 GiB.
func humanBytes(n uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value, unit := float64(n), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	text := strconv.FormatFloat(value, 'f', 1, 64)
	return strings.TrimSuffix(text, ".0") + " " + units[unit]
}

func humanMiB(mib uint64) string { return humanBytes(mib << 20) }
func humanGiB(gib uint64) string { return humanBytes(gib << 30) }

// humanDuration formats an elapsed time as 3d4h, 5h12m, 7m3s, or 42s.
func humanDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%dh", d/(24*time.Hour), d%(24*time.Hour)/time.Hour)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%dm", d/time.Hour, d%time.Hour/time.Minute)
	case d >= time.Minute:
		return fmt.Sprintf("%dm%ds", d/time.Minute, d%time.Minute/time.Second)
	default:
		return fmt.Sprintf("%ds", d/time.Second)
	}
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

// dialUnixHTTP issues a GET against a Docker-style unix socket.
func unixGet(ctx context.Context, socket, path string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return err
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("docker API %s: %s", path, response.Status)
	}
	return json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(into)
}

func dockerSocket(root string) string { return filepath.Join(root, "run", "docker.sock") }

// systemVM finds the protected infrastructure VM, if the controller lists one.
func systemVM(ctx context.Context, conn *grpc.ClientConn) *api.Machine {
	response, err := api.NewMachineServiceClient(conn).ListMachines(ctx, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return nil
	}
	for _, m := range response.GetMachines() {
		if m.GetSystem() {
			return m
		}
	}
	return nil
}

func engineVMText(m *api.Machine) string {
	if m == nil {
		return ""
	}
	text := m.GetName() + " (" + m.GetState()
	if m.GetIpAddress() != "" {
		text += ", " + m.GetIpAddress()
	}
	return text + ")"
}
