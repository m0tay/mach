package tui

import (
	"context"
	"testing"
	"time"
)

func TestP14TUIEdges(t *testing.T) {
	m := NewModel(context.Background(), nil, "v")
	for _, state := range []string{"running", "starting", "error", "stopped", "unknown"} {
		if got := m.stateStyle(state); got == "" {
			t.Fatalf("empty style for %s", state)
		}
	}
	m.mode = modeCommand
	if got := m.bottomLines(); len(got) == 0 {
		t.Fatalf("command bottom=%v", got)
	}
	m.mode = modeList
	m.status, m.statusError = "failed", true
	if got := m.bottomLines(); len(got) != 1 {
		t.Fatalf("status bottom=%v", got)
	}
	m.status = ""
	m.jobs[1] = &commandJob{id: 1, args: []string{"version"}, running: true}
	m.width = 100
	if got := m.bottomLines(); len(got) != 1 {
		t.Fatalf("job bottom=%v", got)
	}
	if got := m.cachedCompletions("'"); got != nil {
		t.Fatalf("invalid completion=%v", got)
	}
	m.completionCache["unknown"] = completionCacheEntry{at: time.Now()}
	m.command = "unknown"
	if got, index := m.completePrompt("unknown", false); got != "unknown" || index != -1 {
		t.Fatalf("completion=%q,%d", got, index)
	}
	if got := tick()(); got == nil {
		t.Fatal("tick produced nil")
	}
}
