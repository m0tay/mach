package tui

import (
	"strings"
)

// overlayKind identifies the topmost input owner. Overlay keys are handled by
// this stack before global bindings, so a form never accidentally navigates a
// table behind it.
type overlayKind uint8

const (
	overlayPalette overlayKind = iota + 1
	overlayHelp
	overlayForm
	overlayConfirm
)

type overlay interface {
	kind() overlayKind
	view(width, height int, theme Theme) string
}

// overlayStack is intentionally small: the root owns routing while this type
// owns only LIFO visibility and safe rendering.
type overlayStack struct{ entries []overlay }

func (s *overlayStack) push(item overlay) {
	if item != nil {
		s.entries = append(s.entries, item)
	}
}

func (s *overlayStack) pop() overlay {
	if len(s.entries) == 0 {
		return nil
	}
	last := len(s.entries) - 1
	item := s.entries[last]
	s.entries = s.entries[:last]
	return item
}

func (s overlayStack) top() overlay {
	if len(s.entries) == 0 {
		return nil
	}
	return s.entries[len(s.entries)-1]
}

func (s overlayStack) len() int { return len(s.entries) }

func (s overlayStack) view(width, height int, theme Theme) string {
	if top := s.top(); top != nil {
		return top.view(width, height, theme)
	}
	return ""
}

type actionChoice struct {
	action       Action
	availability Availability
}

// actionPalette is a compact searchable list of contextual actions. Disabled
// choices stay in the list, with their reason, so unavailable operations are
// still discoverable.
type actionPalette struct {
	choices  []actionChoice
	query    string
	selected int
}

func newActionPalette(actions []Action, row Row) *actionPalette {
	p := &actionPalette{}
	for _, action := range actions {
		p.choices = append(p.choices, actionChoice{action: action, availability: action.Available(row)})
	}
	p.clamp()
	return p
}

func (*actionPalette) kind() overlayKind { return overlayPalette }

func (p *actionPalette) setQuery(query string) {
	p.query, p.selected = query, 0
	p.clamp()
}

func (p *actionPalette) move(delta int) {
	items := p.visible()
	if len(items) == 0 {
		p.selected = 0
		return
	}
	p.selected = (p.selected + delta%len(items) + len(items)) % len(items)
}

func (p *actionPalette) selectedAction() (Action, Availability, bool) {
	items := p.visible()
	if len(items) == 0 {
		return Action{}, Availability{}, false
	}
	p.clamp()
	choice := items[p.selected]
	return choice.action, choice.availability, true
}

func (p *actionPalette) visible() []actionChoice {
	needle := strings.ToLower(strings.TrimSpace(p.query))
	if needle == "" {
		return append([]actionChoice(nil), p.choices...)
	}
	words := strings.Fields(needle)
	var out []actionChoice
	for _, choice := range p.choices {
		haystack := strings.ToLower(strings.Join([]string{choice.action.Key, choice.action.Label, choice.availability.Reason}, " "))
		match := true
		for _, word := range words {
			if !strings.Contains(haystack, word) {
				match = false
				break
			}
		}
		if match {
			out = append(out, choice)
		}
	}
	return out
}

func (p *actionPalette) clamp() {
	if n := len(p.visible()); n == 0 {
		p.selected = 0
	} else if p.selected >= n {
		p.selected = n - 1
	}
}

func (p *actionPalette) view(width, height int, theme Theme) string {
	lines := []string{theme.Bold("Actions"), "search: " + p.query}
	items := p.visible()
	if len(items) == 0 {
		lines = append(lines, "No matching actions")
	}
	for i, choice := range items {
		label := choice.action.Key + "  " + choice.action.Label
		if !choice.availability.Enabled {
			label += " — unavailable"
			if choice.availability.Reason != "" {
				label += ": " + choice.availability.Reason
			}
		}
		if i == p.selected {
			label = "> " + label
		} else {
			label = "  " + label
		}
		lines = append(lines, label)
	}
	lines = append(lines, "enter select  esc close")
	return overlayLines(lines, width, height)
}

func overlayLines(lines []string, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	for i := range lines {
		lines[i] = truncate(lines[i], width)
	}
	return strings.Join(lines, "\n")
}
