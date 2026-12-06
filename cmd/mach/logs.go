package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
	"golang.org/x/term"
	"google.golang.org/protobuf/encoding/protojson"
)

type fileLogLine struct {
	Time      time.Time `json:"time"`
	Level     string    `json:"level"`
	Component string    `json:"component"`
	RequestID string    `json:"request_id"`
	Message   string    `json:"msg"`
}

func runFileLogs(ctx context.Context, root string, args adminCommand, stdout, stderr io.Writer) int {
	if args.lines == 0 {
		args.lines = 200
	}
	previous := ""
	for {
		readArgs := args
		if args.follow {
			readArgs.lines = 0
		}
		text, err := readLogFiles(root, readArgs, outputIsTerminal(stdout))
		if err != nil {
			printError(stderr, err.Error())
			return exitFailure
		}
		if !args.follow {
			_, _ = io.WriteString(stdout, text)
			return 0
		}
		if previous == "" {
			_, _ = io.WriteString(stdout, trimLogLines(text, int(args.lines)))
		} else if strings.HasPrefix(text, previous) {
			_, _ = io.WriteString(stdout, text[len(previous):])
		} else {
			_, _ = io.WriteString(stdout, text)
		}
		previous = text
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func readLogFiles(root string, args adminCommand, color ...bool) (string, error) {
	paths := []string{filepath.Join(logx.Dir(root), fileName(args.file))}
	for i := 5; i >= 1; i-- {
		paths = append(paths, paths[0]+fmt.Sprintf(".%d", i))
	}
	var records []string
	paths = append(paths[1:], paths[0])
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		for _, line := range strings.SplitAfter(string(data), "\n") {
			if line != "" {
				records = append(records, line)
			}
		}
	}
	filtered := records[:0]
	minimum := parseSlogLevel(args.level)
	cutoff := time.Time{}
	if args.since > 0 {
		cutoff = time.Now().Add(-args.since)
	}
	for _, raw := range records {
		var line fileLogLine
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &line); err != nil {
			filtered = append(filtered, raw)
			continue
		}
		level := parseSlogLevel(line.Level)
		if args.level != "" && level < minimum || args.request != "" && line.RequestID != args.request || !cutoff.IsZero() && line.Time.Before(cutoff) {
			continue
		}
		if args.json {
			filtered = append(filtered, raw)
		} else {
			useColor := len(color) > 0 && color[0]
			filtered = append(filtered, formatLogLine(raw, line, useColor))
		}
	}
	if args.lines > 0 && len(filtered) > int(args.lines) {
		filtered = filtered[len(filtered)-int(args.lines):]
	}
	return strings.Join(filtered, ""), nil
}

func outputIsTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func trimLogLines(text string, lines int) string {
	if lines <= 0 {
		return text
	}
	parts := strings.SplitAfter(text, "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "")
}

func fileName(name string) string {
	switch name {
	case "client":
		return logx.ClientFile
	case "stderr":
		return logx.StderrFile
	default:
		return logx.ControllerFile
	}
}
func parseSlogLevel(level string) slog.Level {
	switch strings.ToLower(level) {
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
func slogLevelValid(level string) bool {
	switch level {
	case "debug", "info", "warn", "warning", "error":
		return true
	default:
		return false
	}
}
func formatLogLine(raw string, line fileLogLine, color bool) string {
	when := line.Time.Format("15:04:05.000")
	level := strings.ToUpper(line.Level)
	if level == "WARNING" {
		level = "WARN"
	}
	request := ""
	if line.RequestID != "" {
		request = " [" + line.RequestID + "]"
	}
	component := line.Component
	if component == "" {
		component = "-"
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(strings.TrimSpace(raw)), &fields)
	var extra []string
	for key, value := range fields {
		if key == "time" || key == "level" || key == "msg" || key == "component" || key == "request_id" || key == "pid" || key == "version" {
			continue
		}
		var text string
		if json.Unmarshal(value, &text) != nil {
			text = string(value)
		}
		extra = append(extra, key+"="+text)
	}
	sort.Strings(extra)
	if len(extra) > 0 {
		line.Message += " " + strings.Join(extra, " ")
	}
	if color {
		level = levelColor(level)
	}
	return fmt.Sprintf("%s %-5s %s%s %s\n", when, level, component, request, line.Message)
}

func levelColor(level string) string {
	code := "36"
	switch level {
	case "ERROR":
		code = "31"
	case "WARN":
		code = "33"
	case "INFO":
		code = "32"
	}
	return "\x1b[" + code + "m" + level + "\x1b[0m"
}

var bundleRunner = func(ctx context.Context, root, name string) ([]byte, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if name == "uname" {
		return exec.CommandContext(ctx, "uname", "-a").Output()
	}
	if name == "sw_vers" {
		return exec.CommandContext(ctx, "sw_vers").Output()
	}
	cmd := exec.CommandContext(ctx, self, strings.Fields(name)...)
	cmd.Args[0] = "machctl"
	cmd.Env = append(os.Environ(), "MACH_HOME="+root, "NO_COLOR=1")
	return cmd.CombinedOutput()
}

func runSystemBundle(ctx context.Context, root, destination string, stdout, stderr io.Writer) int {
	if destination == "" {
		destination = fmt.Sprintf("./mach-debug-%s.tar.gz", time.Now().Format("20060102-150405"))
	}
	f, err := os.Create(destination)
	if err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	add := func(name string, data []byte, mode int64) error {
		return tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: time.Now()})
	}
	addFile := func(name, path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := add(name, data, 0600); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	}
	err = filepath.WalkDir(logx.Dir(root), func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		return addFile(rel, path)
	})
	if err != nil && !os.IsNotExist(err) {
		printError(stderr, err.Error())
		return exitFailure
	}
	entries, _ := os.ReadDir(filepath.Join(root, "run"))
	type item struct {
		path string
		mod  time.Time
	}
	var runFiles []item
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".log") {
			info, e := entry.Info()
			if e == nil {
				runFiles = append(runFiles, item{filepath.Join(root, "run", entry.Name()), info.ModTime()})
			}
		}
	}
	sort.Slice(runFiles, func(i, j int) bool { return runFiles[i].mod.After(runFiles[j].mod) })
	if len(runFiles) > 5 {
		runFiles = runFiles[:5]
	}
	for _, item := range runFiles {
		_ = addFile(filepath.Join("run", filepath.Base(item.path)), item.path)
	}
	for _, path := range []string{"config.yaml"} {
		if info, e := os.Stat(filepath.Join(root, path)); e == nil && info.Mode().IsRegular() {
			_ = addFile(path, filepath.Join(root, path))
		}
	}
	outputs := map[string]string{"version.txt": "version", "system-status.json": "system status --json", "system-doctor.json": "system doctor --json", "vm-ls.json": "vm ls --system --json", "docker-status.json": "docker status --json", "k8s-status.json": "k8s status --json", "network-status.json": "network status --json", "uname.txt": "uname", "sw_vers.txt": "sw_vers"}
	for name, command := range outputs {
		data, e := bundleRunner(ctx, root, command)
		if e != nil && len(data) == 0 {
			data = []byte(e.Error() + "\n")
		}
		if err := add(name, data, 0600); err != nil {
			printError(stderr, err.Error())
			return exitFailure
		}
		if _, err := tw.Write(data); err != nil {
			printError(stderr, err.Error())
			return exitFailure
		}
	}
	if err := tw.Close(); err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	if err := gw.Close(); err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	info, err := f.Stat()
	if err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	_, _ = fmt.Fprintf(stdout, "%s (%d bytes)\n", destination, info.Size())
	return 0
}

func runMachineLogs(ctx context.Context, client api.MachineServiceClient, args adminCommand, stdout, stderr io.Writer) int {
	stream, err := client.StreamMachineLogs(ctx, &api.StreamMachineLogsRequest{Name: args.name, Console: args.console, Previous: args.previous, Follow: args.follow})
	if err != nil {
		return portalError(stderr, err)
	}
	for {
		chunk, err := stream.Recv()
		if err == io.EOF || (args.follow && ctx.Err() == context.Canceled) {
			return 0
		}
		if err != nil {
			return portalError(stderr, err)
		}
		data := chunk.GetData()
		if args.json {
			data, err = protojson.Marshal(chunk)
			if err == nil {
				data = append(data, '\n')
			}
		}
		if err == nil {
			_, err = stdout.Write(data)
		}
		if err != nil {
			printError(stderr, err.Error())
			return exitFailure
		}
	}
}

func runSystemLogs(ctx context.Context, client api.SystemServiceClient, args adminCommand, stdout, stderr io.Writer) int {
	stream, err := client.WatchEvents(ctx, &api.WatchEventsRequest{Snapshot: !args.follow})
	if err != nil {
		return portalError(stderr, err)
	}
	for {
		event, err := stream.Recv()
		if err == io.EOF || (args.follow && ctx.Err() == context.Canceled) {
			return 0
		}
		if err != nil {
			return portalError(stderr, err)
		}
		if args.json {
			var data []byte
			data, err = protojson.Marshal(event)
			if err == nil {
				_, err = fmt.Fprintln(stdout, string(data))
			}
		} else {
			_, err = fmt.Fprintf(stdout, "%d\t%s\t%s\t%s\t%s\n", event.GetSequence(),
				event.GetOccurredAt().AsTime().Format(time.RFC3339Nano), event.GetKind(), event.GetResource(), event.GetMessage())
		}
		if err != nil {
			printError(stderr, err.Error())
			return exitFailure
		}
	}
}
