package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTextPaneWrapScrollAndFollow(t *testing.T) {
	p := newTextPane("logs")
	p.setText("one two three four\nfive\nsix")
	area := rect{Width: 8, Height: 3}
	lines := p.render(area, NewTheme(Capabilities{}), true)
	if len(lines) != 3 || !strings.HasPrefix(ansi.Strip(lines[0]), "logs") {
		t.Fatalf("initial render = %#v", lines)
	}
	p.bottom()
	lines = p.render(area, NewTheme(Capabilities{}), false)
	if !strings.Contains(ansi.Strip(lines[2]), "six") {
		t.Fatalf("follow did not show tail: %#v", lines)
	}
	p.scroll(-1, area.Width, area.Height)
	p.appendText("\nseven")
	lines = p.render(area, NewTheme(Capabilities{}), false)
	if strings.Contains(strings.Join(lines, "\n"), "seven") {
		t.Fatalf("manual scrolling should leave follow mode: %#v", lines)
	}
	p.setFollow(true)
	lines = p.render(area, NewTheme(Capabilities{}), false)
	if !strings.Contains(strings.Join(lines, "\n"), "seven") {
		t.Fatalf("follow should resume at tail: %#v", lines)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > area.Width {
			t.Fatalf("line too wide: %q", line)
		}
	}
}

func TestTextPaneNoWrapTruncatesANSI(t *testing.T) {
	p := newTextPane("inspect")
	p.setWrap(false)
	p.setText("\x1b[31m界界界\x1b[0m")
	lines := p.render(rect{Width: 4, Height: 2}, NewTheme(Capabilities{}), false)
	if got := ansi.StringWidth(lines[1]); got > 4 {
		t.Fatalf("ANSI width = %d: %q", got, lines[1])
	}
}
