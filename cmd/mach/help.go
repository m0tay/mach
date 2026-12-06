package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
)

// adminUsage is the full reference: one verb per line, grouped by noun.
var adminUsage = func() string {
	var out strings.Builder
	out.WriteString("Usage: machctl GROUP COMMAND [ARGS]\n")
	var group []adminCommandMetadata
	flush := func() {
		if len(group) != 0 {
			out.WriteString("\n" + group[0].group + "\n" + formatUsage(group))
			group = nil
		}
	}
	for _, command := range publicAdminCommands {
		if command.usage == "" {
			continue
		}
		if len(group) != 0 && group[0].group != command.group {
			flush()
		}
		group = append(group, command)
	}
	flush()
	out.WriteString("\nRead commands accept --json. 'machctl help GROUP' shows one group.")
	return out.String()
}()

// formatUsage aligns descriptions after the usage column.
func formatUsage(commands []adminCommandMetadata) string {
	var out strings.Builder
	table := tabwriter.NewWriter(&out, 0, 8, 2, ' ', 0)
	for _, command := range commands {
		fmt.Fprintf(table, "  machctl %s\t%s\n", command.usage, command.desc)
	}
	table.Flush()
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n") + "\n"
}

func adminCommandHelp(args []string) (string, bool) {
	var group, verb string
	switch {
	case len(args) == 1 && args[0] == "help":
		return adminUsage, true
	case len(args) == 2 && args[0] == "help":
		group = args[1]
	case len(args) == 2 && args[1] == "--help":
		group = args[0]
	case len(args) == 3 && args[2] == "--help":
		group, verb = args[0], args[1]
	default:
		return "", false
	}
	var selected []adminCommandMetadata
	for _, command := range publicAdminCommands {
		if command.group == group && command.usage != "" && (verb == "" || command.verb == verb) {
			selected = append(selected, command)
		}
	}
	if len(selected) == 0 {
		return "", false
	}
	return "Usage:\n" + strings.TrimRight(formatUsage(selected), "\n"), true
}

// adminArgsProblem names what is wrong with arguments that were rejected, as
// one diagnostic line that ends with the command to run next.
func adminArgsProblem(args []string) string {
	if len(args) == 0 {
		return "run 'machctl help'"
	}
	var known []adminCommandMetadata
	for _, command := range publicAdminCommands {
		if command.group == args[0] {
			known = append(known, command)
		}
	}
	switch {
	case len(known) == 0:
		return fmt.Sprintf("unknown command %q; run 'machctl help'", args[0])
	case known[0].verb == "":
		return "invalid arguments; usage: machctl " + known[0].usage
	case len(args) == 1:
		return fmt.Sprintf("%s needs a command; run 'machctl help %s'", args[0], args[0])
	}
	for _, command := range known {
		if command.verb == args[1] {
			usage := command.usage
			if usage == "" {
				usage = args[0] + " " + args[1]
			}
			return "invalid arguments; usage: machctl " + usage
		}
	}
	return fmt.Sprintf("unknown %s command %q; run 'machctl help %s'", args[0], args[1], args[0])
}
