package tui

import (
	"context"
	"fmt"
	"strings"
)

// ViewName describes a resource name accepted by the command line.
type ViewName struct {
	Name    string
	Aliases []string
	Desc    string
}

// BuiltinKind identifies a command which is handled by the dashboard itself.
type BuiltinKind int

const (
	BuiltinNone BuiltinKind = iota
	BuiltinQuit
	BuiltinHelp
)

// Result is the parsed result of a command-line view switch.
type Result struct {
	Canonical string
	Filter    string
	Builtin   BuiltinKind
}

// Candidate is one completion or candidate-popup entry.
type Candidate struct {
	Text string
	Desc string
}

// resolve parses input as a view command and its optional row filter.
func resolve(input string, views []ViewName) (Result, error) {
	words := strings.Fields(input)
	if len(words) == 0 {
		return Result{}, fmt.Errorf("empty view name")
	}
	name := words[0]
	lower := strings.ToLower(name)
	result := Result{Filter: strings.Join(words[1:], " ")}
	switch lower {
	case "q", "quit":
		result.Builtin = BuiltinQuit
		return result, nil
	case "h", "help":
		result.Builtin = BuiltinHelp
		return result, nil
	}

	var exact []string
	var matches []string
	for _, view := range views {
		if strings.EqualFold(view.Name, name) {
			exact = append(exact, view.Name)
			continue
		}
		if strings.HasPrefix(strings.ToLower(view.Name), lower) {
			matches = append(matches, view.Name)
		}
		for _, alias := range view.Aliases {
			if strings.EqualFold(alias, name) || strings.HasPrefix(strings.ToLower(alias), lower) {
				matches = append(matches, view.Name)
				break
			}
		}
	}
	if len(exact) == 1 {
		result.Canonical = exact[0]
		return result, nil
	}
	if len(exact) > 1 {
		return Result{}, ambiguity(name, exact)
	}
	matches = uniqueStrings(matches)
	if len(matches) == 1 {
		result.Canonical = matches[0]
		return result, nil
	}
	if len(matches) > 1 {
		return Result{}, ambiguity(name, matches)
	}
	if hint := nearestView(name, views); hint != "" {
		return Result{}, fmt.Errorf("unknown view %q; did you mean %s?", name, hint)
	}
	return Result{}, fmt.Errorf("unknown view %q", name)
}

func ambiguity(name string, matches []string) error {
	return fmt.Errorf("ambiguous view %q: %s", name, strings.Join(matches, ", "))
}

// candidates returns entries for the first word of input. It returns no
// entries once a filter has started.
func candidates(input string, views []ViewName, commands ...[]Command) []Candidate {
	words := strings.Fields(input)
	if len(words) > 1 || (len(words) == 1 && strings.HasSuffix(input, " ")) {
		return nil
	}
	needle := ""
	if len(words) == 1 {
		needle = strings.ToLower(words[0])
	}
	var out []Candidate
	seen := map[string]bool{}
	for _, view := range views {
		if strings.HasPrefix(strings.ToLower(view.Name), needle) {
			out = append(out, Candidate{Text: view.Name, Desc: view.Desc})
			seen[strings.ToLower(view.Name)] = true
		}
	}
	for _, view := range views {
		for _, alias := range view.Aliases {
			if strings.HasPrefix(strings.ToLower(alias), needle) {
				out = append(out, Candidate{Text: alias + " → " + view.Name, Desc: view.Desc})
			}
		}
	}
	if len(commands) > 0 {
		for _, command := range commands[0] {
			if len(command.Path) == 0 || !strings.HasPrefix(strings.ToLower(command.Path[0]), needle) {
				continue
			}
			group := command.Path[0]
			if seen[strings.ToLower(group)] || viewWord(views, group) {
				continue
			}
			seen[strings.ToLower(group)] = true
			out = append(out, Candidate{Text: group, Desc: command.Desc})
		}
	}
	return out
}

func completionWords(input string, views []ViewName, commands ...[]Command) []string {
	fields := strings.Fields(input)
	word := ""
	if len(fields) > 0 {
		word = fields[len(fields)-1]
	}
	if strings.HasSuffix(input, " ") {
		word = ""
	}
	needle := strings.ToLower(word)
	var candidates []string
	trailing := strings.HasSuffix(input, " ")
	if len(fields) == 0 || (len(fields) == 1 && !trailing) {
		for _, view := range views {
			if strings.HasPrefix(strings.ToLower(view.Name), needle) {
				candidates = append(candidates, view.Name)
			}
		}
		for _, view := range views {
			for _, alias := range view.Aliases {
				if strings.HasPrefix(strings.ToLower(alias), needle) {
					candidates = append(candidates, alias)
				}
			}
		}
	}
	if len(commands) > 0 {
		fields := strings.Fields(input)
		if len(fields) == 0 || (len(fields) == 1 && !trailing) {
			for _, command := range commands[0] {
				if len(command.Path) > 0 && strings.HasPrefix(strings.ToLower(command.Path[0]), needle) && !containsFold(candidates, command.Path[0]) {
					candidates = append(candidates, command.Path[0])
				}
			}
		} else if len(fields) == 1 && trailing {
			for _, command := range commands[0] {
				if len(command.Path) > 1 && strings.EqualFold(fields[0], command.Path[0]) {
					candidates = append(candidates, command.Path[1])
				}
			}
		} else {
			for _, command := range commands[0] {
				if len(fields) < len(command.Path) || !equalWords(fields[:len(command.Path)], command.Path) || command.Args == nil {
					continue
				}
				argIndex := len(fields) - len(command.Path) - 1
				if trailing {
					argIndex++
				}
				for _, arg := range command.Args(context.Background(), argIndex) {
					if trailing || strings.HasPrefix(strings.ToLower(arg), needle) {
						candidates = append(candidates, arg)
					}
				}
			}
		}
	}
	return uniqueStrings(candidates)
}

func viewWord(views []ViewName, word string) bool {
	for _, view := range views {
		if strings.EqualFold(view.Name, word) {
			return true
		}
		for _, alias := range view.Aliases {
			if strings.EqualFold(alias, word) {
				return true
			}
		}
	}
	return false
}
func containsFold(values []string, value string) bool {
	for _, v := range values {
		if strings.EqualFold(v, value) {
			return true
		}
	}
	return false
}

func equalWords(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// completer implements prefix completion followed by forward/backward cycling.
type completer struct {
	input  string
	output string
	words  []string
	index  int
	active bool
}

// complete handles one Tab press. backwards is true for Shift-Tab.
func (c *completer) complete(input string, views []ViewName, backwards bool, commands ...[]Command) (string, int) {
	words := completionWords(input, views, commands...)
	if !c.active || (input != c.input && input != c.output) {
		c.input, c.output, c.words, c.index, c.active = input, input, words, -1, true
		if len(words) == 0 {
			return input, -1
		}
		prefix := commonPrefix(words)
		c.output = replaceLastWord(input, prefix)
		return c.output, -1
	}
	if len(c.words) == 0 {
		return input, -1
	}
	if backwards {
		c.index = (c.index - 1 + len(c.words)) % len(c.words)
	} else {
		c.index = (c.index + 1) % len(c.words)
	}
	c.output = replaceLastWord(input, c.words[c.index])
	return c.output, c.index
}

func replaceLastWord(input, replacement string) string {
	if i := strings.LastIndexAny(input, " \t"); i >= 0 {
		return input[:i+1] + replacement
	}
	return replacement
}

// reset makes the next Tab a fresh completion.
func (c *completer) reset() { *c = completer{} }

// history stores the last 50 distinct-consecutive commands.
type history struct {
	entries []string
	pos     int
	draft   string
}

// add appends a command, ignoring a consecutive duplicate.
func (h *history) add(command string) {
	if command == "" || (len(h.entries) > 0 && h.entries[len(h.entries)-1] == command) {
		h.pos = len(h.entries)
		return
	}
	h.entries = append(h.entries, command)
	if len(h.entries) > 50 {
		h.entries = h.entries[len(h.entries)-50:]
	}
	h.pos = len(h.entries)
}

// up returns the previous command, saving draft on the first move.
func (h *history) up(draft string) string {
	if len(h.entries) == 0 {
		return draft
	}
	if h.pos == len(h.entries) {
		h.draft = draft
	}
	if h.pos > 0 {
		h.pos--
	}
	return h.entries[h.pos]
}

// down returns the next command, restoring the saved draft at the end.
func (h *history) down() string {
	if h.pos < len(h.entries)-1 {
		h.pos++
		return h.entries[h.pos]
	}
	h.pos = len(h.entries)
	return h.draft
}

func nearestView(input string, views []ViewName) string {
	best, distance := "", 1<<30
	for _, view := range views {
		for _, name := range append([]string{view.Name}, view.Aliases...) {
			d := editDistance(strings.ToLower(input), strings.ToLower(name))
			if d < distance || (d == distance && (best == "" || name < best)) {
				best, distance = view.Name, d
			}
		}
	}
	if distance <= max(2, len(input)/3) {
		return best
	}
	return ""
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i, ra := range a {
		prev := row[0]
		row[0] = i + 1
		for j, rb := range b {
			old := row[j+1]
			cost := 0
			if ra != rb {
				cost = 1
			}
			row[j+1] = min(row[j+1]+1, row[j]+1, prev+cost)
			prev = old
		}
	}
	return row[len(b)]
}

func commonPrefix(words []string) string {
	if len(words) == 0 {
		return ""
	}
	prefix := words[0]
	for _, word := range words[1:] {
		for !strings.HasPrefix(strings.ToLower(word), strings.ToLower(prefix)) {
			prefix = prefix[:len(prefix)-1]
			if prefix == "" {
				return ""
			}
		}
	}
	return prefix
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := values[:0]
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
