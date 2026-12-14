package tui

import (
	"os"
	"strings"

	"charm.land/lipgloss/v2"
)

// Capabilities are detected once at dashboard startup and never read from the
// environment during rendering.
type Capabilities struct {
	Color, Unicode, Motion bool
	Dumb                   bool
}

// DetectCapabilities reads the terminal environment once. Tests and callers
// that already know terminal properties should use NewTheme directly.
func DetectCapabilities() Capabilities {
	term := os.Getenv("TERM")
	dumb := term == "dumb"
	return Capabilities{
		Color:   !dumb && os.Getenv("NO_COLOR") == "",
		Unicode: !dumb,
		Motion:  !dumb && os.Getenv("MACH_TUI_REDUCE_MOTION") != "1",
		Dumb:    dumb,
	}
}

// Theme supplies cached semantic rendering decisions. Its methods are safe to
// use from pure View functions because it has no environment or clock access.
type Theme struct{ Capabilities Capabilities }

// NewTheme creates a cached theme from terminal capabilities.
func NewTheme(capabilities Capabilities) Theme { return Theme{Capabilities: capabilities} }

// Plain reports whether the theme must emit no ANSI styling.
func (t Theme) Plain() bool { return !t.Capabilities.Color }

// ASCII reports whether Unicode decorations must be avoided.
func (t Theme) ASCII() bool { return t.Capabilities.Dumb }

// Bold renders emphasis when styling is available.
func (t Theme) Bold(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Bold(true) })
}

// Dim renders secondary text when styling is available.
func (t Theme) Dim(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Faint(true) })
}

// Accent renders keyboard hints and focus labels.
func (t Theme) Accent(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("6")) })
}

// OK renders a successful state.
func (t Theme) OK(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("2")) })
}

// Pending renders an in-progress state.
func (t Theme) Pending(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("3")) })
}

// Error renders a failed state.
func (t Theme) Error(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Foreground(lipgloss.Color("1")) })
}

// Selected renders the focused table row.
func (t Theme) Selected(s string) string {
	return t.render(s, func(x lipgloss.Style) lipgloss.Style { return x.Reverse(true) })
}

func (t Theme) render(s string, style func(lipgloss.Style) lipgloss.Style) string {
	if t.Plain() {
		return s
	}
	return style(lipgloss.NewStyle()).Render(s)
}

// StateMarker returns a semantic marker that remains meaningful with color
// disabled. The marker is intentionally independent of the rendered label.
func (t Theme) StateMarker(state string) string {
	switch strings.ToLower(state) {
	case "running", "reachable", "ready", "healthy", "ok":
		if t.Plain() {
			return "[ok]"
		}
		return t.OK("●")
	case "starting", "stopping", "restarting", "pending", "queued":
		if t.Plain() {
			return "[~]"
		}
		return t.Pending("●")
	case "stopped", "disabled", "off", "unavailable":
		if t.Plain() {
			return "[off]"
		}
		return t.Dim("●")
	case "error", "failed", "unhealthy", "broken":
		if t.Plain() {
			return "[!]"
		}
		return t.Error("●")
	default:
		return "[?]"
	}
}

// State renders a state label with its semantic marker in plain themes and a
// state-appropriate colour in colour themes.
func (t Theme) State(state string) string {
	if t.Plain() {
		return t.StateMarker(state) + " " + state
	}
	switch strings.ToLower(state) {
	case "running", "reachable", "ready", "healthy", "ok":
		return t.OK(state)
	case "starting", "stopping", "restarting", "pending", "queued":
		return t.Pending(state)
	case "stopped", "disabled", "off", "unavailable":
		return t.Dim(state)
	case "error", "failed", "unhealthy", "broken":
		return t.Error(state)
	default:
		return state
	}
}
