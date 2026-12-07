package main

import (
	"fmt"
	"strings"
	"text/tabwriter"
)

// adminUsage is the overview: one verb per line, grouped by noun, under 80
// columns. 'machctl help GROUP' has the full flag lists.
var adminUsage = adminUsageFor(styler{})

func adminUsageFor(style styler) string {
	var out strings.Builder
	out.WriteString("Usage: machctl GROUP COMMAND [ARGS]\n")
	out.WriteString("       machctl with no command opens the interactive dashboard\n")
	out.WriteString("       machctl help GROUP     all flags for one group\n")
	var group []adminCommandMetadata
	flush := func() {
		if len(group) != 0 {
			out.WriteString("\n" + style.Bold(group[0].group) + "\n" + formatUsageFor(group, true, style))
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
	out.WriteString("\n--json: status, doctor, ls, inspect, list and get commands.\n")
	out.WriteString("Exit status: 0 ok, 1 error, 2 usage, 3 not found, 4 conflict, 5 unavailable")
	return out.String()
}

// formatUsage aligns descriptions after the usage column. The overview uses
// each command's short form.
func formatUsage(commands []adminCommandMetadata, overview bool) string {
	return formatUsageFor(commands, overview, styler{})
}

func formatUsageFor(commands []adminCommandMetadata, overview bool, style styler) string {
	if len(commands) == 0 {
		return ""
	}
	var out strings.Builder
	table := tabwriter.NewWriter(&out, 0, 8, 2, ' ', 0)
	for _, command := range commands {
		usage := command.usage
		if overview && command.short != "" {
			usage = command.short
		}
		fmt.Fprintf(table, "  machctl %s\t%s\n", usage, command.desc)
	}
	table.Flush()
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
		usage := commands[i].usage
		if overview && commands[i].short != "" {
			usage = commands[i].short
		}
		lines[i] = strings.Replace(lines[i], "machctl "+usage, style.Cyan("machctl "+usage), 1)
	}
	return strings.Join(lines, "\n") + "\n"
}

func adminCommandHelp(args []string) (string, bool) {
	return adminCommandHelpFor(args, styler{})
}

func adminCommandHelpFor(args []string, style styler) (string, bool) {
	var group, verb string
	switch {
	case len(args) == 1 && args[0] == "help":
		return adminUsageFor(style), true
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
	return style.Bold("Usage:") + "\n" + strings.TrimRight(formatUsageFor(selected, false, style), "\n"), true
}

// adminArgsProblem names what is wrong with rejected arguments as one line
// that ends with the command to run next.
func adminArgsProblem(args []string) string {
	if len(args) == 0 {
		return "machctl: run 'machctl help'"
	}
	var known []adminCommandMetadata
	for _, command := range publicAdminCommands {
		if command.group == args[0] {
			known = append(known, command)
		}
	}
	switch {
	case len(known) == 0:
		return fmt.Sprintf("machctl: unknown command %q; run 'machctl help'", args[0])
	case known[0].verb == "":
		return "machctl " + args[0] + ": takes no arguments; run 'machctl help'"
	case len(args) == 1:
		return fmt.Sprintf("machctl %s: expected a command; run 'machctl help %s'", args[0], args[0])
	}
	for _, command := range known {
		if command.verb == args[1] {
			expected := strings.TrimSpace(strings.TrimPrefix(command.usage, args[0]+" "+args[1]))
			if expected == "" {
				expected = "no arguments"
			}
			return fmt.Sprintf("machctl %s %s: expected %s; run 'machctl help %s'", args[0], args[1], expected, args[0])
		}
	}
	return fmt.Sprintf("machctl %s: unknown command %q; run 'machctl help %s'", args[0], args[1], args[0])
}
