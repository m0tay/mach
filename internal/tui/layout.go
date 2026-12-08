package tui

// rect is a terminal rectangle. Coordinates are zero based and the right and
// bottom edges are exclusive.
type rect struct {
	X, Y          int
	Width, Height int
}

func (r rect) empty() bool { return r.Width <= 0 || r.Height <= 0 }

// layout is the stable set of areas used by the dashboard compositor. It has
// no rendering policy, which keeps breakpoint tests independent from chrome.
type layout struct {
	Header, Navigation      rect
	List, Inspector         rect
	Status, Help            rect
	Wide, Compact, Survival bool
	DetailOnly              bool
}

// layoutFor divides a terminal into dashboard panes. Header, status, and help
// are always reserved; callers choose whether List or Inspector is visible in
// DetailOnly mode.
func layoutFor(width, height int) layout {
	width, height = max(0, width), max(0, height)
	l := layout{
		Header: rect{Width: width, Height: min(1, height)},
		Status: rect{Y: max(0, height-2), Width: width, Height: min(1, height)},
		Help:   rect{Y: max(0, height-1), Width: width, Height: min(1, height)},
	}
	if height < 2 {
		l.Status, l.Help = rect{}, rect{}
	}
	bodyTop, bodyBottom := 1, max(1, height-2)
	if width < 40 || height < 10 {
		l.Survival, l.Compact, l.DetailOnly = true, true, true
		l.List = rect{Y: bodyTop, Width: width, Height: max(0, bodyBottom-bodyTop)}
		l.Inspector = l.List
		return l
	}
	if width < 72 || height < 18 {
		l.Compact, l.DetailOnly = true, true
		l.List = rect{Y: bodyTop, Width: width, Height: max(0, bodyBottom-bodyTop)}
		l.Inspector = l.List
		return l
	}
	if width >= 120 {
		l.Wide = true
		l.Navigation = rect{Y: bodyTop, Width: 20, Height: max(0, bodyBottom-bodyTop)}
		// The wide inspector has a useful fixed minimum while leaving the
		// list all available space on very wide terminals.
		inspectorWidth := max(34, width/3)
		l.List = rect{X: l.Navigation.Width + 1, Y: bodyTop, Width: max(0, width-l.Navigation.Width-inspectorWidth-2), Height: l.Navigation.Height}
		l.Inspector = rect{X: l.List.X + l.List.Width + 1, Y: bodyTop, Width: max(0, width-(l.List.X+l.List.Width+1)), Height: l.Navigation.Height}
		return l
	}

	// Mid-size terminals retain the primary switcher above the two panes.
	l.Navigation = rect{Y: 1, Width: width, Height: 1}
	bodyTop = 2
	l.List = rect{X: 0, Y: bodyTop, Width: min(49, width), Height: max(0, bodyBottom-bodyTop)}
	l.Inspector = rect{X: l.List.Width + 1, Y: bodyTop, Width: max(0, width-l.List.Width-1), Height: l.List.Height}
	return l
}
