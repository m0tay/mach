package main

import (
	"context"
	"github.com/m0tay/mach/internal/distro"
	"os"
	"path/filepath"
	"strings"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/tui"
	"google.golang.org/grpc"
)

type completionMachine struct {
	Name, State string
	System      bool
}

type completionConfigEntry struct {
	Key, Value string
}

type completionSource interface {
	Machines(context.Context) ([]completionMachine, error)
	Config(context.Context) ([]completionConfigEntry, error)
}

type networkCompletionSource interface {
	Networks(context.Context) ([]string, error)
}

type controllerCompletionSource struct{ conn *grpc.ClientConn }

func (s controllerCompletionSource) Machines(ctx context.Context) ([]completionMachine, error) {
	request, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	response, err := api.NewMachineServiceClient(s.conn).ListMachines(request, &api.ListMachinesRequest{IncludeSystem: true})
	if err != nil {
		return nil, err
	}
	machines := make([]completionMachine, 0, len(response.GetMachines()))
	for _, machine := range response.GetMachines() {
		machines = append(machines, completionMachine{Name: machine.GetName(), State: machine.GetState(), System: machine.GetSystem()})
	}
	return machines, nil
}

func (s controllerCompletionSource) Config(ctx context.Context) ([]completionConfigEntry, error) {
	request, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	response, err := api.NewSystemServiceClient(s.conn).GetConfig(request, &api.GetConfigRequest{})
	if err != nil {
		return nil, err
	}
	entries := make([]completionConfigEntry, 0, len(response.GetEntries()))
	for _, entry := range response.GetEntries() {
		entries = append(entries, completionConfigEntry{Key: entry.GetKey(), Value: entry.GetValue()})
	}
	return entries, nil
}

func (s controllerCompletionSource) Networks(ctx context.Context) ([]string, error) {
	request, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	response, err := api.NewMachineServiceClient(s.conn).ListNetworks(request, &api.ListNetworksRequest{})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(response.GetNetworks()))
	for _, network := range response.GetNetworks() {
		names = append(names, network.GetName())
	}
	return names, nil
}

var completionFlagDescriptions = map[string]string{
	"--name": "VM name", "--network": "named network", "--cpus": "virtual CPUs", "--memory": "memory in MiB", "--disk": "disk size in GiB",
	"--image": "local image file or HTTPS URL", "--image-sha256": "HTTPS image checksum", "--isolated": "no share or stable NAT MAC", "--no-wait": "return before the VM is ready", "--force": "even if running or changed", "--system": "include system VMs",
	"--json": "JSON output", "--follow": "keep streaming", "--console": "guest console log", "--previous": "previous boot",
	"--lines": "line count", "--rollback": "undo the last migration", "--share-users": "share host /Users", "--share": "share a host directory (PATH or PATH:ro)", "--package": "package file",
	"--file": "log file to read", "--level": "minimum log level", "--request": "request ID", "--since": "only recent logs",
	"--verify-only": "only verify the service", "--help": "show help",
}

type completionFlag struct {
	value, arg, pair string
}

func completeMachctl(ctx context.Context, src completionSource, args []string) []tui.Completion {
	if len(args) == 0 {
		args = []string{""}
	}
	partial := args[len(args)-1]
	if len(args) == 1 {
		return filterCompletions(partial, topLevelCompletions())
	}
	if args[0] == "help" {
		if len(args) == 2 {
			return filterCompletions(partial, groupCompletions())
		}
		return nil
	}
	metadata, ok := commandMetadata(args[:min(2, len(args))])
	if !ok {
		if len(args) == 2 {
			return filterCompletions(partial, verbCompletions(args[0]))
		}
		return nil
	}
	if len(args) == 2 {
		return filterCompletions(partial, verbCompletions(args[0]))
	}

	flags := usageFlags(metadata)
	if strings.HasPrefix(partial, "-") {
		used := usedFlags(args[2:])
		candidates := make([]tui.Completion, 0, len(flags)+2)
		for _, flag := range flags {
			if _, ok := used[flag.value]; ok {
				continue
			}
			if other := flag.pair; other != "" {
				if _, ok := used[other]; ok {
					continue
				}
			}
			candidates = append(candidates, tui.Completion{Value: flag.value, Args: flag.arg, Desc: completionFlagDescriptions[flag.value]})
		}
		return filterCompletions(partial, candidates)
	}
	if len(args) >= 3 && takesValue(metadata, args[len(args)-2]) {
		if args[len(args)-2] == "--network" {
			return networkCompletions(ctx, src, partial)
		}
		return valueCompletions(metadata, args[len(args)-2], partial)
	}
	position := positionalIndex(metadata, args[2:len(args)-1])
	placeholder := positionalPlaceholder(metadata, position)
	return positionalCompletions(ctx, src, placeholder, partial)
}

func networkCompletions(ctx context.Context, src completionSource, partial string) []tui.Completion {
	networks, ok := src.(networkCompletionSource)
	if !ok {
		return nil
	}
	names, err := networks.Networks(ctx)
	if err != nil {
		return nil
	}
	result := make([]tui.Completion, 0, len(names))
	for _, name := range names {
		result = append(result, tui.Completion{Value: name})
	}
	return filterCompletions(partial, result)
}

func topLevelCompletions() []tui.Completion {
	result := groupCompletions()
	result = append(result, tui.Completion{Value: "help", Desc: "Show commands or a group's flags"}, tui.Completion{Value: "--help", Desc: "show help"})
	return result
}

func groupCompletions() []tui.Completion {
	result := make([]tui.Completion, 0)
	seen := make(map[string]bool)
	for _, command := range publicAdminCommands {
		if seen[command.group] {
			continue
		}
		seen[command.group] = true
		var verbs []string
		for _, candidate := range publicAdminCommands {
			if candidate.group == command.group && candidate.verb != "" {
				verbs = append(verbs, candidate.verb)
			}
		}
		desc := strings.Join(verbs, ", ")
		if desc == "" {
			desc = command.desc
		}
		if len(desc) > 40 {
			desc = desc[:37] + "..."
		}
		result = append(result, tui.Completion{Value: command.group, Desc: desc})
	}
	return result
}

func verbCompletions(group string) []tui.Completion {
	result := make([]tui.Completion, 0)
	for _, command := range publicAdminCommands {
		if command.group != group || command.verb == "" {
			continue
		}
		args := strings.TrimSpace(strings.TrimPrefix(command.usage, group+" "+command.verb))
		result = append(result, tui.Completion{Value: command.verb, Args: args, Desc: command.desc})
	}
	return result
}

func commandMetadata(words []string) (adminCommandMetadata, bool) {
	if len(words) < 2 {
		return adminCommandMetadata{}, false
	}
	for _, command := range publicAdminCommands {
		if command.group == words[0] && command.verb == words[1] {
			return command, true
		}
	}
	return adminCommandMetadata{}, false
}

func usageFlags(command adminCommandMetadata) []completionFlag {
	fields := strings.Fields(command.usage)
	flags := make([]completionFlag, 0)
	for i := 2; i < len(fields); i++ {
		field := strings.Trim(fields[i], "[]")
		if field == "|" || !strings.HasPrefix(field, "-") {
			continue
		}
		flag := completionFlag{value: field}
		if i+1 < len(fields) && !strings.HasPrefix(strings.Trim(fields[i+1], "[]"), "-") && fields[i+1] != "|" {
			flag.arg = strings.Trim(fields[i+1], "[]")
		}
		if i+2 < len(fields) && fields[i+1] == "|" {
			flag.pair = strings.Trim(fields[i+2], "[]")
		}
		flags = append(flags, flag)
	}
	if acceptsJSON(command.group + " " + command.verb) {
		flags = append(flags, completionFlag{value: "--json"})
	}
	flags = append(flags, completionFlag{value: "--help"})
	return flags
}

func acceptsJSON(command string) bool {
	return command != "system migrate" && command != "container start" && command != "container stop" && !isDockerMutation(command) && !isBuilderMutation(command) && !isDNSMutation(command) && command != "docker import" && command != "vm start" && command != "vm stop" && command != "vm restart"
}

func usedFlags(args []string) map[string]struct{} {
	used := make(map[string]struct{})
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			used[arg] = struct{}{}
		}
	}
	return used
}

func takesValue(command adminCommandMetadata, value string) bool {
	for _, flag := range usageFlags(command) {
		if flag.value == value {
			return flag.arg != ""
		}
	}
	return false
}

func positionalIndex(command adminCommandMetadata, args []string) int {
	index := 0
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			return index
		}
		if strings.HasPrefix(args[i], "-") {
			if takesValue(command, args[i]) {
				i++
			}
			continue
		}
		index++
	}
	return index
}

func positionalPlaceholder(command adminCommandMetadata, index int) string {
	fields := strings.Fields(command.usage)
	positionals := make([]string, 0)
	for i := 2; i < len(fields); i++ {
		field := strings.Trim(fields[i], "[]")
		if strings.HasPrefix(field, "-") || field == "|" || (i > 2 && fields[i-1] == "|") {
			continue
		}
		if strings.Contains(field, "|") || field == "COMMAND" || field == "DISTRO" || field == "MACHINE" || field == "NAME" || field == "OLD" || field == "SOURCE" || field == "RAW_DISK" || field == "DIR" || field == "KEY" || field == "VALUE" || field == "NEW_NAME" || field == "GUEST_PATH" {
			positionals = append(positionals, field)
		}
	}
	if index >= len(positionals) {
		return ""
	}
	return positionals[index]
}

func valueCompletions(command adminCommandMetadata, flag, partial string) []tui.Completion {
	for _, candidate := range usageFlags(command) {
		if candidate.value == flag && (candidate.arg == "PATH" || candidate.arg == "PATH|URL" || candidate.arg == "DIR" || candidate.arg == "RAW_DISK") {
			return pathCompletions(partial)
		}
	}
	return nil
}

func positionalCompletions(ctx context.Context, src completionSource, placeholder, partial string) []tui.Completion {
	switch placeholder {
	case "DISTRO":
		var distros []tui.Completion
		for _, entry := range distro.All() {
			distros = append(distros, tui.Completion{Value: entry.Name})
		}
		return filterCompletions(partial, distros)
	case "MACHINE", "OLD", "SOURCE":
		if src == nil {
			return nil
		}
		machines, err := src.Machines(ctx)
		if err != nil {
			return nil
		}
		result := make([]tui.Completion, 0, len(machines))
		for _, machine := range machines {
			if !machine.System {
				result = append(result, tui.Completion{Value: machine.Name, Desc: machine.State})
			}
		}
		return filterCompletions(partial, result)
	case "NAME":
		return networkCompletions(ctx, src, partial)
	case "KEY":
		if src == nil {
			return nil
		}
		entries, err := src.Config(ctx)
		if err != nil {
			return nil
		}
		result := make([]tui.Completion, 0, len(entries))
		for _, entry := range entries {
			result = append(result, tui.Completion{Value: entry.Key, Desc: entry.Value})
		}
		return filterCompletions(partial, result)
	case "RAW_DISK", "DIR", "PATH":
		return pathCompletions(partial)
	case "claude|codex|DIR":
		if strings.HasPrefix(partial, "/") {
			return pathCompletions(partial)
		}
		return filterCompletions(partial, []tui.Completion{{Value: "claude", Desc: "~/.claude/skills"}, {Value: "codex", Desc: "~/.codex/skills"}})
	default:
		if strings.Contains(placeholder, "|") {
			result := make([]tui.Completion, 0)
			for _, value := range strings.Split(placeholder, "|") {
				result = append(result, tui.Completion{Value: value})
			}
			return filterCompletions(partial, result)
		}
	}
	return nil
}

func pathCompletions(partial string) []tui.Completion {
	dir, base := filepath.Split(partial)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	result := make([]tui.Completion, 0)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), base) {
			continue
		}
		value := filepath.Join(dir, entry.Name())
		if dir == "." {
			value = entry.Name()
		}
		if entry.IsDir() {
			value += string(filepath.Separator)
		}
		result = append(result, tui.Completion{Value: value})
	}
	return result
}

func filterCompletions(prefix string, candidates []tui.Completion) []tui.Completion {
	result := candidates[:0]
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate.Value, prefix) {
			result = append(result, candidate)
		}
	}
	return result
}

func machctlUsage(args []string) string {
	// Only once the verb is complete (a word follows it): while the group or
	// verb is still being typed, the popup already lists the choices.
	if len(args) < 3 {
		return ""
	}
	if command, ok := commandMetadata(args[:2]); ok {
		return "machctl " + command.usage
	}
	return ""
}

func completionNeedsSource(args []string) bool {
	if len(args) < 3 {
		return false
	}
	command, ok := commandMetadata(args[:2])
	if !ok {
		return false
	}
	partial := args[len(args)-1]
	if strings.HasPrefix(partial, "-") {
		return false
	}
	if len(args) >= 3 && takesValue(command, args[len(args)-2]) {
		return args[len(args)-2] == "--network"
	}
	switch positionalPlaceholder(command, positionalIndex(command, args[2:len(args)-1])) {
	case "MACHINE", "OLD", "SOURCE", "KEY", "NAME":
		return true
	}
	return false
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
