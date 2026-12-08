package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// textPane is a scrollable inspector, log, or command-output pane. Its input
// is plain text (ANSI is preserved when present); rendering is deterministic.
type textPane struct {
	title  string
	text   string
	offset int
	follow bool
	wrap   bool
}

func newTextPane(title string) *textPane { return &textPane{title: title, wrap: true} }

func (p *textPane) setTitle(title string) { p.title = title }

func (p *textPane) setText(text string) {
	p.text = text
	if p.follow {
		p.offset = -1
	} else {
		p.offset = max(0, p.offset)
	}
}

func (p *textPane) appendText(text string) {
	p.text += text
	if p.follow {
		p.offset = -1
	}
}

func (p *textPane) setFollow(follow bool) {
	p.follow = follow
	if follow {
		p.offset = -1
	}
}

func (p *textPane) setWrap(wrap bool) { p.wrap = wrap }

func (p *textPane) top() {
	p.follow = false
	p.offset = 0
}

func (p *textPane) bottom() {
	p.follow = true
	p.offset = -1
}

// scroll moves through visual lines. Any manual scroll intentionally leaves
// follow mode, so an arriving log line never steals the reader's place.
func (p *textPane) scroll(delta, width, height int) {
	contentHeight := max(1, height-1)
	lines := p.lines(width)
	maxOffset := max(0, len(lines)-contentHeight)
	current := p.resolvedOffset(maxOffset)
	p.follow = false
	p.offset = min(max(0, current+delta), maxOffset)
}

func (p *textPane) page(delta, width, height int) {
	p.scroll(delta*max(1, height-1), width, height)
}

func (p *textPane) resolvedOffset(maxOffset int) int {
	if p.follow || p.offset < 0 {
		return maxOffset
	}
	return min(max(0, p.offset), maxOffset)
}

func (p *textPane) lines(width int) []string {
	width = max(1, width)
	raw := strings.Split(p.text, "\n")
	if len(raw) == 0 {
		return nil
	}
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		if !p.wrap {
			lines = append(lines, ansi.Truncate(line, width, ""))
			continue
		}
		wrapped := ansi.Wrap(line, width, " ")
		if wrapped == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, strings.Split(wrapped, "\n")...)
	}
	return lines
}

// render fills area exactly, with a textual focus marker in the pane title.
func (p *textPane) render(area rect, theme Theme, focused bool) []string {
	if area.empty() {
		return nil
	}
	focus := ""
	if focused {
		focus = " [focus]"
	}
	lines := []string{truncate(theme.Bold(p.title)+theme.Accent(focus), area.Width)}
	if area.Height == 1 {
		return lines
	}
	content := p.lines(area.Width)
	visible := area.Height - 1
	maxOffset := max(0, len(content)-visible)
	offset := p.resolvedOffset(maxOffset)
	for _, line := range content[offset:min(len(content), offset+visible)] {
		lines = append(lines, truncate(line, area.Width))
	}
	return padRect(lines, area.Width, area.Height)
}
