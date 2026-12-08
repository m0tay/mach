package tui

import "testing"

func TestLayoutBreakpoints(t *testing.T) {
	tests := []struct {
		name          string
		width, height int
		wide, compact bool
		nav, list, in rect
		status, help  rect
	}{
		{"wide", 144, 32, true, false, rect{0, 1, 20, 29}, rect{21, 1, 74, 29}, rect{96, 1, 48, 29}, rect{0, 30, 144, 1}, rect{0, 31, 144, 1}},
		{"wide minimum", 120, 24, true, false, rect{0, 1, 20, 21}, rect{21, 1, 58, 21}, rect{80, 1, 40, 21}, rect{0, 22, 120, 1}, rect{0, 23, 120, 1}},
		{"two pane", 80, 24, false, false, rect{0, 1, 80, 1}, rect{0, 2, 49, 20}, rect{50, 2, 30, 20}, rect{0, 22, 80, 1}, rect{0, 23, 80, 1}},
		{"one pane", 71, 17, false, true, rect{}, rect{0, 1, 71, 14}, rect{0, 1, 71, 14}, rect{0, 15, 71, 1}, rect{0, 16, 71, 1}},
		{"survival", 39, 9, false, true, rect{}, rect{0, 1, 39, 6}, rect{0, 1, 39, 6}, rect{0, 7, 39, 1}, rect{0, 8, 39, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := layoutFor(tt.width, tt.height)
			if got.Wide != tt.wide || got.Compact != tt.compact || got.Navigation != tt.nav || got.List != tt.list || got.Inspector != tt.in || got.Status != tt.status || got.Help != tt.help {
				t.Fatalf("layoutFor(%d, %d) = %#v", tt.width, tt.height, got)
			}
			if got.List.X+got.List.Width > tt.width || got.List.Y+got.List.Height > tt.height || got.Inspector.X+got.Inspector.Width > tt.width || got.Inspector.Y+got.Inspector.Height > tt.height {
				t.Fatal("pane exceeds terminal")
			}
		})
	}
}
