package tui

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type commandTestResource struct {
	name    string
	aliases []string
}

func TestSplitWords(t *testing.T) {
	got, err := splitWords(`vm create 'de bian' "--name" dev\ box`)
	if err != nil || strings.Join(got, "|") != "vm|create|de bian|--name|dev box" {
		t.Fatalf("split = %#v, %v", got, err)
	}
	if _, err := splitWords(`vm create "debian`); err == nil {
		t.Fatal("unclosed quote accepted")
	}
}

func TestShellPromptRouting(t *testing.T) {
	var got []string
	m := NewModel(context.Background(), nil, "test")
	r := commandTestResource{name: "containers", aliases: []string{"docker"}}
	m.resources = append(m.resources, r)
	m.views = append(m.views, viewState{resource: r, table: newTable(r.Name(), r.Columns())})
	m.shell = Shell{Groups: []string{"vm", "help", "version", "system"}, Command: func(args []string) *exec.Cmd {
		got = append([]string(nil), args...)
		return exec.Command("true")
	}}
	for _, test := range []struct {
		line, want string
	}{
		{"vm", ""}, {"vm ls", "vm ls"}, {"docker", ""}, {"help", "help"}, {"--help", "--help"}, {"pods kube", ""},
	} {
		got = nil
		m, _ = enterCommand(m, test.line)
		if strings.Join(got, " ") != test.want {
			t.Fatalf("%q routed to %#v, want %q", test.line, got, test.want)
		}
	}
}

func (r commandTestResource) Name() string                                  { return r.name }
func (r commandTestResource) Aliases() []string                             { return r.aliases }
func (r commandTestResource) Columns() []Column                             { return []Column{{Title: "NAME", Width: 10}} }
func (r commandTestResource) List(context.Context) ([]Row, error)           { return nil, nil }
func (r commandTestResource) Actions() []Action                             { return nil }
func (r commandTestResource) Describe(context.Context, Row) (string, error) { return "", nil }

func enterCommand(m Model, input string) (Model, tea.Cmd) {
	m, _ = update(m, key(":"))
	for _, r := range input {
		m, _ = update(m, key(string(r)))
	}
	return update(m, special(tea.KeyEnter))
}

func shellModel(calls *int) Model {
	m := NewModel(context.Background(), nil, "test")
	m.width, m.height = 80, 24
	m.shell = Shell{
		Groups: []string{"vm", "config", "help"},
		Complete: func(_ context.Context, args []string) []Completion {
			*calls++
			all := map[string][]Completion{
				"vm":        {{Value: "create", Args: "DISTRO [--name NAME]", Desc: "Create a VM"}, {Value: "ls", Args: "[--system]", Desc: "List VMs"}},
				"vm create": {{Value: "debian"}, {Value: "ubuntu"}},
				"config":    {{Value: "get", Args: "KEY", Desc: "One value"}, {Value: "list", Desc: "All"}, {Value: "set", Args: "KEY VALUE", Desc: "Change"}, {Value: "a1"}, {Value: "a2"}, {Value: "a3"}, {Value: "a4"}, {Value: "a5"}, {Value: "a6"}},
			}
			key := strings.Join(args[:len(args)-1], " ")
			var out []Completion
			for _, c := range all[key] {
				if strings.HasPrefix(c.Value, args[len(args)-1]) {
					out = append(out, c)
				}
			}
			return out
		},
		Usage: func(args []string) string {
			if len(args) >= 2 && args[0] == "vm" && args[1] == "create" {
				return "machctl vm create DISTRO [--name NAME]"
			}
			return ""
		},
		Command: func([]string) *exec.Cmd { return exec.Command("true") },
	}
	return m
}

func typeCommand(m Model, input string) Model {
	m, _ = update(m, key(":"))
	for _, r := range input {
		m, _ = update(m, key(string(r)))
	}
	return m
}

func TestPromptPopupAndUsage(t *testing.T) {
	calls := 0
	m := typeCommand(shellModel(&calls), "vm ")
	lines := strings.Split(ansi.Strip(m.view()), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, ":vm ") {
		t.Fatalf("prompt line = %q, want \":vm \" with no space after the colon", last)
	}
	create, ls := lines[len(lines)-3], lines[len(lines)-2]
	if !strings.HasPrefix(create, "create") || !strings.HasPrefix(ls, "ls") || strings.Index(create, "DISTRO") != strings.Index(ls, "[--system]") {
		t.Fatalf("popup columns not aligned:\n%s\n%s", create, ls)
	}
	if strings.Contains(create, "vm create") {
		t.Fatalf("popup repeats the command path: %q", create)
	}
	m = typeCommand(shellModel(&calls), "vm create ")
	lines = strings.Split(ansi.Strip(m.view()), "\n")
	if got := lines[len(lines)-2]; !strings.HasPrefix(got, "machctl vm create DISTRO") {
		t.Fatalf("usage line = %q", got)
	}
	m = typeCommand(shellModel(&calls), "config ")
	if !strings.Contains(ansi.Strip(m.view()), "more") {
		t.Fatal("popup with over 8 candidates has no \"more\" line")
	}
}

func TestCompleteCachedAndTab(t *testing.T) {
	calls := 0
	m := typeCommand(shellModel(&calls), "vm c")
	_ = m.view()
	before := calls
	for range 5 {
		_ = m.view()
	}
	if calls != before {
		t.Fatalf("Complete called %d more times across redraws, want cached", calls-before)
	}
	m, _ = update(m, special(tea.KeyTab))
	if m.command != "vm create " {
		t.Fatalf("unique completion = %q, want trailing space", m.command)
	}
	m = typeCommand(shellModel(&calls), "config ")
	m, _ = update(m, special(tea.KeyTab))
	m, _ = update(m, special(tea.KeyTab))
	if m.command != "config get " {
		t.Fatalf("cycling = %q, want \"config get \"", m.command)
	}
}
