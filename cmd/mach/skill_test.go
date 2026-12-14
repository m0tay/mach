package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/m0tay/mach/skills"
)

func runSkillCommand(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), "machctl", append([]string{"skill"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSkillInstallWritesEmbeddedSkill(t *testing.T) {
	dir := t.TempDir()
	code, stdout, stderr := runSkillCommand(t, "install", dir)
	destination := filepath.Join(dir, "machctl")
	if code != 0 || strings.TrimSpace(stdout) != destination || stderr != "" {
		t.Fatalf("install: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	err := fs.WalkDir(skills.FS, "machctl", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		want, _ := fs.ReadFile(skills.FS, name)
		have, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(want, have) {
			t.Errorf("%s not installed verbatim: %v", name, err)
		}
		source, err := os.ReadFile(filepath.Join("..", "..", "skills", name))
		if err != nil || !bytes.Equal(want, source) {
			t.Errorf("%s: embedded copy differs from skills/: %v", name, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(destination, "SKILL.md")); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr = runSkillCommand(t, "install", dir)
	if code != 0 || strings.TrimSpace(stdout) != destination || !strings.Contains(stderr, "already up to date") {
		t.Fatalf("reinstall: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestSkillInstallConflicts(t *testing.T) {
	dir := t.TempDir()
	destination := filepath.Join(dir, "machctl")
	if code, _, _ := runSkillCommand(t, "install", dir); code != 0 {
		t.Fatal("install failed")
	}
	manifest := filepath.Join(destination, "SKILL.md")
	extra := filepath.Join(destination, "notes.md")
	for name, data := range map[string]string{manifest: "edited", extra: "mine"} {
		if err := os.WriteFile(name, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code, stdout, stderr := runSkillCommand(t, "install", dir); code != exitConflict || stdout != "" || !strings.Contains(stderr, "--force") {
		t.Fatalf("changed copy: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if code, _, stderr := runSkillCommand(t, "install", "--force", dir); code != 0 {
		t.Fatalf("force: code=%d stderr=%q", code, stderr)
	}
	if data, _ := os.ReadFile(manifest); string(data) == "edited" {
		t.Fatal("--force kept the edited SKILL.md")
	}
	if data, _ := os.ReadFile(extra); string(data) != "mine" {
		t.Fatal("--force removed a file the skill does not ship")
	}

	linked := t.TempDir()
	if err := os.Symlink(destination, filepath.Join(linked, "machctl")); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runSkillCommand(t, "install", linked); code != exitConflict {
		t.Fatalf("symlink without --force: code=%d", code)
	}
	if code, _, _ := runSkillCommand(t, "install", linked, "--force"); code != 0 {
		t.Fatalf("symlink with --force: code=%d", code)
	}
	if info, err := os.Lstat(filepath.Join(linked, "machctl")); err != nil || !info.IsDir() {
		t.Fatalf("symlink was not replaced by a directory: %v", err)
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Fatal("replacing the symlink touched its target")
	}

	file := t.TempDir()
	if err := os.WriteFile(filepath.Join(file, "machctl"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runSkillCommand(t, "install", file, "--force"); code != exitConflict {
		t.Fatalf("regular file at target: code=%d", code)
	}
}

func TestSkillInstallTargets(t *testing.T) {
	claude, codex := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", codex)
	for agent, root := range map[string]string{"claude": claude, "codex": codex} {
		code, stdout, _ := runSkillCommand(t, "install", agent)
		if want := filepath.Join(root, "skills", "machctl"); code != 0 || strings.TrimSpace(stdout) != want {
			t.Fatalf("%s: code=%d stdout=%q want %s", agent, code, stdout, want)
		}
	}
	for _, args := range [][]string{{}, {"install"}, {"remove", claude}, {"install", "relative"}, {"install", claude, codex}, {"install", "--bogus", claude}} {
		if code, _, stderr := runSkillCommand(t, args...); code != exitUsage || stderr == "" {
			t.Errorf("%q: code=%d stderr=%q", args, code, stderr)
		}
	}
}
