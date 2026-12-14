// Package skills embeds the agent skills that ship with Mach, so
// `machctl skill install` always installs the copy matching the binary.
package skills

import "embed"

// FS holds machctl/: the skill for agents that use mach and machctl.
//
//go:embed machctl
var FS embed.FS
