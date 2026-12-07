//go:build e2e

package e2e

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/m0tay/mach/tests/e2e/harness"
)

type e4ExcludedCommand struct {
	command string
	reason  string
}

var e4ExcludedCommands = []e4ExcludedCommand{
	{command: "dns enable", reason: "changes the host resolver"},
	{command: "dns disable", reason: "changes the host resolver"},
	{command: "system start", reason: "controls the real launchd labels"},
	{command: "system stop", reason: "controls the real launchd labels"},
	{command: "system restart", reason: "controls the real launchd labels"},
	{command: "system install", reason: "controls the real launchd labels"},
	{command: "system uninstall", reason: "controls the real launchd labels"},
	{command: "container setup", reason: "runs the privileged service installer"},
	{command: "container dns", reason: "changes the system-wide container DNS"},
	{command: "container start", reason: "controls the system-wide Apple service"},
	{command: "container stop", reason: "controls the system-wide Apple service"},
}

func TestE4CommandCoverage(t *testing.T) {
	e := harness.Start(t)
	help := e.MustMachctl("help").Stdout
	fromHelp := e4CommandsFromHelp(t, help)
	fromCompletion := e4CommandsFromCompletion(t, e)
	if len(fromHelp) == 0 || len(fromCompletion) == 0 {
		t.Fatal("machctl advertised no public commands")
	}
	if !e4EqualCommands(fromHelp, fromCompletion) {
		t.Fatalf("help and __complete disagree\nhelp=%v\ncomplete=%v", fromHelp, fromCompletion)
	}

	covered := e4CoveredCommands(t)
	excluded := make(map[string]string, len(e4ExcludedCommands))
	for _, item := range e4ExcludedCommands {
		if _, duplicate := excluded[item.command]; duplicate || item.reason == "" {
			t.Fatalf("invalid command exclusion %q", item.command)
		}
		excluded[item.command] = item.reason
	}
	var missing []string
	for command := range fromHelp {
		if _, ok := covered[command]; ok {
			continue
		}
		if reason, ok := excluded[command]; ok {
			t.Logf("excluded %s: %s", command, reason)
			continue
		}
		missing = append(missing, command)
	}
	if len(missing) != 0 {
		t.Fatalf("public commands without e2e coverage: %s", strings.Join(missing, ", "))
	}
	for command := range excluded {
		if _, public := fromHelp[command]; !public {
			t.Fatalf("exclusion is not a public command: %s", command)
		}
	}

	e4CheckForbiddenPatterns(t)
}

func e4CommandsFromHelp(t *testing.T, output string) map[string]struct{} {
	t.Helper()
	commands := make(map[string]struct{})
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		// Only the indented command table counts; the usage preamble
		// ("machctl help GROUP …", "machctl with no command …") is prose.
		line := scanner.Text()
		if !strings.HasPrefix(line, "  machctl ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// A verb is lower-case words joined by "|"; anything else (flags,
		// placeholders, the description) means a verb-less group like version.
		if len(fields) == 2 || !e4IsVerb(fields[2]) {
			commands[fields[1]] = struct{}{}
			continue
		}
		for _, verb := range strings.Split(fields[2], "|") {
			commands[fields[1]+" "+verb] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return commands
}

func e4CommandsFromCompletion(t *testing.T, e interface {
	Machctl(...string) harness.Result
}) map[string]struct{} {
	t.Helper()
	commands := make(map[string]struct{})
	top := e.Machctl("__complete")
	if top.Code != 0 {
		t.Fatalf("top-level completion: %+v", top)
	}
	for _, group := range e4CompletionValues(top.Stdout) {
		if group == "help" || strings.HasPrefix(group, "-") {
			continue
		}
		if group == "version" {
			commands[group] = struct{}{}
			continue
		}
		verbs := e.Machctl("__complete", group, "")
		if verbs.Code != 0 {
			t.Fatalf("completion for %s: %+v", group, verbs)
		}
		for _, verb := range e4CompletionValues(verbs.Stdout) {
			commands[group+" "+verb] = struct{}{}
		}
	}
	return commands
}

func e4CompletionValues(output string) []string {
	var values []string
	for _, line := range strings.Split(output, "\n") {
		if line == "" {
			continue
		}
		values = append(values, strings.SplitN(line, "\t", 2)[0])
	}
	return values
}

func e4EqualCommands(left, right map[string]struct{}) bool {
	if len(left) != len(right) {
		return false
	}
	for command := range left {
		if _, ok := right[command]; !ok {
			return false
		}
	}
	return true
}

func e4CoveredCommands(t *testing.T) map[string]struct{} {
	t.Helper()
	root := filepath.Dir(e4ThisFile(t))
	covered := make(map[string]struct{})
	set := token.NewFileSet()
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "harness" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		file, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Covers" {
				return true
			}
			for _, argument := range call.Args {
				literal, ok := argument.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					continue
				}
				value, err := strconv.Unquote(literal.Value)
				if err == nil {
					covered[value] = struct{}{}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return covered
}

func e4ThisFile(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not locate commands_test.go")
	}
	return file
}

func e4CheckForbiddenPatterns(t *testing.T) {
	t.Helper()
	patterns := []string{"su" + "do", "launch" + "ctl", "kill" + "all", "pk" + "ill", "brew" + " ", "/etc/" + "resolver", "~/" + ".mach"}
	root := filepath.Dir(e4ThisFile(t))
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "harness" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, pattern := range patterns {
			if strings.Contains(string(data), pattern) {
				return &e4ForbiddenPatternError{path: path, pattern: pattern}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type e4ForbiddenPatternError struct {
	path, pattern string
}

func (e *e4ForbiddenPatternError) Error() string {
	return "forbidden host pattern " + e.pattern + " in " + e.path
}

func e4IsVerb(word string) bool {
	for _, r := range word {
		if (r < 'a' || r > 'z') && r != '|' {
			return false
		}
	}
	return word != ""
}
