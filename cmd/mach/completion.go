package main

import (
	"io"
	"strings"
)

func runCompletion(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || !strings.Contains(" bash fish zsh ", " "+args[0]+" ") {
		printError(stderr, "Usage: machctl completion bash|fish|zsh")
		return exitUsage
	}
	if _, err := io.WriteString(stdout, completionScript(args[0])); err != nil {
		printError(stderr, err.Error())
		return exitFailure
	}
	return 0
}

func completionScript(shell string) string {
	switch shell {
	case "bash":
		return `_machctl_complete() {
    local words=("${COMP_WORDS[@]:0:COMP_CWORD+1}") out candidate
    out=$(machctl __complete "${words[@]:1}") || return
    COMPREPLY=()
    while IFS=$'\t' read -r candidate _; do [[ $candidate == "${COMP_WORDS[COMP_CWORD]-}"* ]] && COMPREPLY+=("$candidate"); done <<< "$out"
}
complete -F _machctl_complete machctl
`
	case "zsh":
		return `_machctl() {
    local -a values descriptions
    local value desc
    while IFS=$'\t' read -r value desc; do values+=("$value"); descriptions+=("$desc"); done < <(machctl __complete "${words[@]:1}")
    compadd -d descriptions -- "${values[@]}"
}
compdef _machctl machctl
`
	default:
		return `complete -c machctl -f -a '(machctl __complete (commandline -opc)[2..] (commandline -ct))'
`
	}
}
