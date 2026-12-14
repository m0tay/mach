package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/m0tay/mach/skills"
)

// skillName is the installed directory name and the skill's frontmatter name.
const skillName = "machctl"

// skillConflict is an existing target that install will not overwrite.
type skillConflict string

func (c skillConflict) Error() string { return string(c) }

// runSkill handles 'machctl skill install claude|codex|DIR [--force]'. It
// writes the embedded skill without contacting the controller or touching
// Mach state; only files the skill ships are written, nothing is deleted
// except, with --force, a symlink at the target.
func runSkill(args []string, stdout, stderr io.Writer) int {
	var target string
	force := false
	ok := len(args) >= 3 && args[1] == "install"
	if ok {
		for _, arg := range args[2:] {
			switch {
			case arg == "--force" && !force:
				force = true
			case target == "" && arg != "" && arg[0] != '-':
				target = arg
			default:
				ok = false
			}
		}
	}
	if !ok || target == "" {
		printError(stderr, adminArgsProblem(args[:min(len(args), 2)]))
		return exitUsage
	}
	base, err := skillBase(target)
	if err != nil {
		printError(stderr, "machctl skill install: "+err.Error())
		return exitUsage
	}
	destination := filepath.Join(base, skillName)
	changed, err := installSkill(skills.FS, skillName, destination, force)
	switch {
	case errors.As(err, new(skillConflict)):
		printError(stderr, "machctl skill install: "+err.Error()+"; rerun with --force to replace it")
		return exitConflict
	case err != nil:
		printError(stderr, "machctl skill install: "+err.Error())
		return exitFailure
	}
	if !changed {
		fmt.Fprintln(stderr, "machctl skill install: already up to date")
	}
	fmt.Fprintln(stdout, destination)
	return 0
}

// skillBase returns the skills directory for an agent name or an absolute DIR.
func skillBase(target string) (string, error) {
	home := func(env, dir string) (string, error) {
		if value := os.Getenv(env); value != "" {
			return filepath.Join(value, "skills"), nil
		}
		user, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(user, dir, "skills"), nil
	}
	switch {
	case target == "claude":
		return home("CLAUDE_CONFIG_DIR", ".claude")
	case target == "codex":
		return home("CODEX_HOME", ".codex")
	case filepath.IsAbs(target):
		return filepath.Clean(target), nil
	}
	return "", fmt.Errorf("target must be claude, codex, or an absolute directory, not %q", target)
}

// installSkill copies root from source into destination. It reports whether
// anything changed. An existing different copy, or a symlink at destination,
// is a conflict unless force is set; a non-directory is always a conflict.
func installSkill(source fs.FS, root, destination string, force bool) (bool, error) {
	info, err := os.Lstat(destination)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, err
	case info.Mode()&os.ModeSymlink != 0:
		if !force {
			return false, skillConflict(destination + " is a symlink")
		}
		if err := os.Remove(destination); err != nil {
			return false, err
		}
	case !info.IsDir():
		return false, skillConflict(destination + " exists and is not a directory")
	default:
		same, err := skillMatches(source, root, destination)
		if err != nil {
			return false, err
		}
		if same {
			return false, nil
		}
		if !force {
			return false, skillConflict(destination + " holds a different version")
		}
	}
	return true, fs.WalkDir(source, root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(destination, filepath.FromSlash(relativeSkillPath(root, name)))
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		temporary, err := os.CreateTemp(filepath.Dir(target), ".machctl-skill-*")
		if err != nil {
			return err
		}
		defer os.Remove(temporary.Name())
		if _, err := temporary.Write(data); err != nil {
			temporary.Close()
			return err
		}
		if err := temporary.Chmod(0o644); err != nil {
			temporary.Close()
			return err
		}
		if err := temporary.Close(); err != nil {
			return err
		}
		return os.Rename(temporary.Name(), target)
	})
}

// skillMatches reports whether every file under root has identical content
// at destination. Extra files at destination are left alone and ignored.
func skillMatches(source fs.FS, root, destination string) (bool, error) {
	same := true
	err := fs.WalkDir(source, root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !same {
			return err
		}
		want, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		have, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(relativeSkillPath(root, name))))
		if errors.Is(err, os.ErrNotExist) {
			same = false
			return nil
		}
		if err != nil {
			return err
		}
		same = bytes.Equal(want, have)
		return nil
	})
	return same, err
}

func relativeSkillPath(root, name string) string {
	if name == root {
		return "."
	}
	return path.Clean(name[len(root)+1:])
}
