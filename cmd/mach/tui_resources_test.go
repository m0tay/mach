package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/m0tay/mach/internal/tui"
)

func TestTUIResourceShapes(t *testing.T) {
	resources := tuiResources(context.Background(), nil, t.TempDir())
	want := []string{"containers", "images", "pods", "deployments", "services", "nodes", "network", "dns", "config", "system"}
	got := make([]string, len(resources))
	for i, resource := range resources {
		got[i] = resource.Name()
		if len(resource.Columns()) == 0 {
			t.Errorf("%s has no columns", resource.Name())
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resource names = %v, want %v", got, want)
	}
	if got := (&dockerContainers{}).Aliases(); !reflect.DeepEqual(got, []string{"docker", "ctr", "ps"}) {
		t.Fatalf("container aliases = %v", got)
	}
	if got := (&kubePods{}).Aliases(); !reflect.DeepEqual(got, []string{"k8s", "po"}) {
		t.Fatalf("pod aliases = %v", got)
	}
}

func TestTUIActions(t *testing.T) {
	if got := actionKeys((&dockerContainers{}).Actions()); !reflect.DeepEqual(got, []string{"s", "x", "r", "D", "l", "enter"}) {
		t.Fatalf("container actions = %v", got)
	}
	if got := actionKeys((&kubePods{}).Actions()); !reflect.DeepEqual(got, []string{"l", "D", "enter"}) {
		t.Fatalf("pod actions = %v", got)
	}
	if !(&dockerContainers{}).Actions()[3].Confirm || !(&kubePods{}).Actions()[1].Confirm {
		t.Fatal("destructive actions are not confirmed")
	}
}

func TestTUIMissingCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	a := dockerShellAction("docker", "docker", func(tui.Row) []string { return nil })
	if a.Run == nil || a.Interactive != nil {
		t.Fatal("missing docker CLI did not produce a Run action")
	}
	if _, err := a.Run(context.Background(), tui.Row{}); err == nil {
		t.Fatal("missing docker CLI returned no error")
	}
}

func actionKeys(actions []tui.Action) []string {
	keys := make([]string, len(actions))
	for i, action := range actions {
		keys[i] = action.Key
	}
	return keys
}
