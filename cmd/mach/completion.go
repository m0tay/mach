package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

var controllerCommands = []string{
	"config get", "config list", "config set",
	"container doctor", "container start", "container status", "container stop",
	"docker status", "k8s status", "network status",
	"system doctor", "system logs", "system migrate", "system status",
	"vm clone", "vm create", "vm default", "vm inspect", "vm logs", "vm ls",
	"vm restart", "vm rm", "vm start", "vm stop",
}

var standaloneAdminCommands = []string{
	"completion bash", "completion fish", "completion zsh",
	"container setup", "docker relay",
	"system install", "system restart", "system start", "system stop", "system uninstall",
	"vm download", "vm run", "vm upload",
}

func runCompletion(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || !slices.Contains([]string{"bash", "fish", "zsh"}, args[0]) {
		fmt.Fprintln(stderr, "Usage: machctl completion bash|fish|zsh")
		return exitUsage
	}
	if _, err := io.WriteString(stdout, completionScript(args[0])); err != nil {
		fmt.Fprintln(stderr, err)
		return exitFailure
	}
	return 0
}

func completionScript(shell string) string {
	groups := make(map[string][]string)
	for _, command := range slices.Concat(controllerCommands, standaloneAdminCommands) {
		group, verb, _ := strings.Cut(command, " ")
		groups[group] = append(groups[group], verb)
	}
	headings := make([]string, 0, len(groups)+1)
	for key := range groups {
		headings = append(headings, key)
		slices.Sort(groups[key])
	}
	headings = append(headings, "version")
	slices.Sort(headings)
	var script strings.Builder
	top := strings.Join(headings, " ")
	switch shell {
	case "bash":
		fmt.Fprintf(&script, `_machctl_complete() {
    local choices=
    case $COMP_CWORD in
        1) choices='%s' ;;
        2) case ${COMP_WORDS[1]} in
`, top)
		for _, group := range headings {
			if verbs := groups[group]; len(verbs) != 0 {
				fmt.Fprintf(&script, "             %s) choices='%s' ;;\n", group, strings.Join(verbs, " "))
			}
		}
		script.WriteString(`           esac ;;
    esac
    local candidate
    COMPREPLY=()
    for candidate in $choices; do
        if [[ $candidate == "${COMP_WORDS[COMP_CWORD]-}"* ]]; then
            COMPREPLY+=("$candidate")
        fi
    done
}
if type complete >/dev/null 2>&1; then
    complete -F _machctl_complete machctl
fi
`)
	case "zsh":
		fmt.Fprintf(&script, `_machctl() {
    local -a choices
    case $CURRENT in
        2) choices=(%s) ;;
        3) case $words[2] in
`, top)
		for _, group := range headings {
			if verbs := groups[group]; len(verbs) != 0 {
				fmt.Fprintf(&script, "             %s) choices=(%s) ;;\n", group, strings.Join(verbs, " "))
			}
		}
		script.WriteString(`           esac ;;
    esac
    (( #choices )) && compadd -- "${choices[@]}"
}
compdef _machctl machctl
`)
	case "fish":
		fmt.Fprintf(&script, "complete -c machctl -f -n '__fish_use_subcommand' -a '%s'\n", top)
		for _, group := range headings {
			if verbs := groups[group]; len(verbs) != 0 {
				fmt.Fprintf(&script, "complete -c machctl -f -n 'test (count (commandline -opc)) -eq 2; and __fish_seen_subcommand_from %s' -a '%s'\n",
					group, strings.Join(verbs, " "))
			}
		}
	}
	return script.String()
}
