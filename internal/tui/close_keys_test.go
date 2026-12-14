package tui

import "testing"

// closers are the key sequences that must close any view: Escape, C-[ (sent
// as "ctrl+[" by terminals with the kitty keyboard protocol), ctrl+c, and
// ":q" from the command line. q is checked separately where it is not text.
var closers = map[string][]string{
	"esc":    {"esc"},
	"ctrl+[": {"ctrl+["},
	"ctrl+c": {"ctrl+c"},
}

func TestCtrlBracketIsEscape(t *testing.T) {
	if got := normalizeKey(dashKey("ctrl+[").Key().String()); got != "esc" {
		t.Fatalf("ctrl+[ normalized to %q", got)
	}
}

func TestEveryOverlayClosesWithEscCtrlBracketAndCtrlC(t *testing.T) {
	open := map[string][]string{
		"help":    {"?"},
		"palette": {"a"},
		"form":    {"c"},
		"confirm": {"j", "D"},
	}
	for view, keys := range open {
		for name, closer := range closers {
			t.Run(view+"/"+name, func(t *testing.T) {
				d := readyDash(t, defaultDashFake(), Options{})
				d.press(keys...)
				if d.m.overlays.len() != 1 {
					t.Fatalf("%s did not open", view)
				}
				d.press(closer...)
				if d.m.overlays.len() != 0 || d.quit {
					t.Fatalf("%s: %s left overlays=%d quit=%v", view, name, d.m.overlays.len(), d.quit)
				}
				if d.m.pending.action.ID != "" {
					t.Fatalf("%s: %s kept a pending action", view, name)
				}
			})
		}
	}
}

func TestHelpClosesWithQAndColonQ(t *testing.T) {
	d := readyDash(t, defaultDashFake(), Options{})
	d.press("?", "q")
	if d.m.overlays.len() != 0 || d.quit {
		t.Fatal("q closes help without quitting")
	}
	d.press("?", ":")
	d.typeText("q")
	d.press("enter")
	if d.m.overlays.len() != 0 || d.quit {
		t.Fatal(":q closes help without quitting")
	}
}

func TestFilterCancelsWithEveryCloser(t *testing.T) {
	for name, closer := range closers {
		t.Run(name, func(t *testing.T) {
			d := readyDash(t, defaultDashFake(), Options{})
			d.press("/")
			d.typeText("nab")
			d.press(closer...)
			if d.m.filtering || d.m.filter != "" || d.quit {
				t.Fatalf("%s: filtering=%v filter=%q quit=%v", name, d.m.filtering, d.m.filter, d.quit)
			}
		})
	}
}

func TestCommandLineCancelsWithEveryCloser(t *testing.T) {
	for name, closer := range closers {
		t.Run(name, func(t *testing.T) {
			d := readyDash(t, defaultDashFake(), Options{})
			d.press(":")
			d.typeText("vm")
			d.press(closer...)
			if d.m.command || d.quit {
				t.Fatalf("%s: command=%v quit=%v", name, d.m.command, d.quit)
			}
		})
	}
}

func TestOutputPaneClosesWithEveryKey(t *testing.T) {
	sequences := map[string][]string{"esc": {"esc"}, "ctrl+[": {"ctrl+["}, "ctrl+c": {"ctrl+c"}, "q": {"q"}, ":q": {":", "q", "enter"}}
	for name, keys := range sequences {
		t.Run(name, func(t *testing.T) {
			d := readyDash(t, defaultDashFake(), Options{})
			d.m.outputVisible = true
			d.press(keys...)
			if d.m.outputVisible || d.quit {
				t.Fatalf("%s: output visible=%v quit=%v", name, d.m.outputVisible, d.quit)
			}
		})
	}
}

func TestFullScreenInspectorBacksOutBeforeQuitting(t *testing.T) {
	sequences := map[string][]string{"esc": {"esc"}, "ctrl+[": {"ctrl+["}, "ctrl+c": {"ctrl+c"}, "q": {"q"}, ":q": {":", "q", "enter"}}
	for name, keys := range sequences {
		t.Run(name, func(t *testing.T) {
			d := readyDash(t, defaultDashFake(), Options{})
			d.m.detailOnly, d.m.focus = true, dashboardInspector
			d.press(keys...)
			if d.m.detailOnly || d.quit {
				t.Fatalf("%s: detailOnly=%v quit=%v", name, d.m.detailOnly, d.quit)
			}
		})
	}
}

func TestBaseDashboardQuitsWithQColonQAndCtrlC(t *testing.T) {
	for name, keys := range map[string][]string{"q": {"q"}, ":q": {":", "q", "enter"}, "ctrl+c": {"ctrl+c"}} {
		t.Run(name, func(t *testing.T) {
			d := readyDash(t, defaultDashFake(), Options{})
			d.press(keys...)
			if !d.quit {
				t.Fatalf("%s did not quit", name)
			}
		})
	}
}
