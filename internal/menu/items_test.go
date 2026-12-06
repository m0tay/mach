package menu

import (
	"reflect"
	"testing"
)

func TestItems(t *testing.T) {
	tests := []struct {
		name     string
		snapshot Snapshot
		want     []string
	}{
		{
			name: "controller unreachable",
			want: []string{"Controller: unknown", "Quit Mach"},
		},
		{
			name:     "no VMs",
			snapshot: Snapshot{ControllerState: "running"},
			want:     []string{"Controller: running", "Quit Mach"},
		},
		{
			name:     "Docker running",
			snapshot: Snapshot{ControllerState: "running", Engines: []Engine{{Name: "docker", State: "running"}}},
			want:     []string{"Controller: running", "Docker: running", "Quit Mach"},
		},
		{
			name: "machines and Docker",
			snapshot: Snapshot{
				ControllerState: "running",
				Machines: []Machine{
					{Name: "dev", State: "running", IsDefault: true},
					{Name: "test", State: "stopped"},
					{Name: "mach-system", State: "running", IsSystem: true},
				},
				Engines: []Engine{{Name: "docker", State: "stopped"}},
			},
			want: []string{
				"Controller: running", "dev (default): running", "Stop dev", "Restart dev",
				"test: stopped", "Start test", "Docker: stopped", "Quit Mach",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotItems := Items(tt.snapshot)
			got := make([]string, len(gotItems))
			for i, item := range gotItems {
				got[i] = item.Title
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("titles = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestItemsActions(t *testing.T) {
	items := Items(Snapshot{Machines: []Machine{{Name: "dev", State: "running"}, {Name: "test", State: "stopped"}}})
	got := []Item{items[2], items[3], items[5], items[6]}
	want := []Item{
		{Title: "Stop dev", Enabled: true, Action: "stop", Machine: "dev"},
		{Title: "Restart dev", Enabled: true, Action: "restart", Machine: "dev"},
		{Title: "Start test", Enabled: true, Action: "start", Machine: "test"},
		{Title: "Quit Mach", Enabled: true, Action: "quit"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actions = %#v, want %#v", got, want)
	}
}
