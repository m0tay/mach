package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/m0tay/mach/internal/tui"
)

func TestTUIResourceShapes(t *testing.T) {
	resources := tuiWorkloadResources(t.TempDir(), nil)
	want := []string{"containers", "images", "pods", "deployments", "services", "nodes"}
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
	aliases := map[tui.Resource][]string{
		&dockerContainers{}: {"docker", "ctr", "ps"},
		&dockerImages{}:     {"img"},
		&kubePods{}:         {"k8s", "po"},
		&kubeDeployments{}:  {"deploy"},
		&kubeServices{}:     {"svc"},
		&kubeNodes{}:        {"no"},
	}
	for resource, want := range aliases {
		if got := resource.Aliases(); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s aliases = %v, want %v", resource.Name(), got, want)
		}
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
	if got := (&dockerContainers{}).Actions()[3].Danger; got != tui.DangerTypedTarget {
		t.Fatalf("container delete danger = %v", got)
	}
	if got := (&kubeDeployments{}).Actions()[0].Danger; got != tui.DangerConfirm {
		t.Fatalf("deployment restart danger = %v", got)
	}
}

func TestTUIWorkloadMetadata(t *testing.T) {
	resources := []tui.Resource{&dockerContainers{}, &dockerImages{}, &kubePods{}, &kubeDeployments{}, &kubeServices{}, &kubeNodes{}}
	for _, resource := range resources {
		refresh, ok := resource.(tui.RefreshingResource)
		if !ok || refresh.RefreshPolicy().VisibleEvery != 2*time.Second {
			t.Fatalf("%s refresh policy = %#v", resource.Name(), refresh)
		}
		empty, ok := resource.(tui.EmptyResource)
		if !ok || empty.EmptyState().Title == "" || empty.EmptyState().NextAction == "" {
			t.Fatalf("%s empty state = %#v", resource.Name(), empty)
		}
	}

	container := tui.Row{ID: "web", State: "running"}
	if got := findAction((&dockerContainers{}).Actions(), "container.start").Available(container); got.Enabled || got.Reason != "container is already running" {
		t.Fatalf("start availability = %#v", got)
	}
	if got := findAction((&dockerContainers{}).Actions(), "container.shell").Available(tui.Row{ID: "web", State: "exited"}); got.Enabled || got.Reason != "container is not running" {
		t.Fatalf("container shell availability = %#v", got)
	}
	if got := findAction((&kubePods{}).Actions(), "pod.shell").Available(tui.Row{ID: "pod", State: "Pending"}); got.Enabled || got.Reason != "pod is not running" {
		t.Fatalf("pod shell availability = %#v", got)
	}
	if !findAction((&dockerContainers{}).Actions(), "container.shell").Primary || !findAction((&kubePods{}).Actions(), "pod.shell").Primary {
		t.Fatal("workload shells are not primary actions")
	}
}

func TestTUIRichWorkloadActions(t *testing.T) {
	docker := &p2DockerFake{log: "container logs"}
	containers := &dockerContainers{client: docker}
	if result, err := findAction(containers.Actions(), "container.start").Execute(context.Background(), tui.Row{ID: "web", State: "exited"}, nil); err != nil || !result.Refresh {
		t.Fatalf("start result = %#v, %v", result, err)
	}
	if result, err := findAction(containers.Actions(), "container.logs").Execute(context.Background(), tui.Row{ID: "web"}, nil); err != nil || result.Text != "container logs" {
		t.Fatalf("logs result = %#v, %v", result, err)
	}
	if result, err := findAction(containers.Actions(), "container.remove").Execute(context.Background(), tui.Row{ID: "web"}, nil); err != nil || !result.Refresh {
		t.Fatalf("remove result = %#v, %v", result, err)
	}

	kube := p2Kube(t, &p2KubeFake{})
	pods := &kubePods{client: kube}
	if result, err := findAction(pods.Actions(), "pod.logs").Execute(context.Background(), tui.Row{ID: "default/web"}, nil); err != nil || result.Text != "pod logs" {
		t.Fatalf("pod logs result = %#v, %v", result, err)
	}
	if result, err := findAction((&kubeDeployments{client: kube}).Actions(), "deployment.restart").Execute(context.Background(), tui.Row{ID: "default/web"}, nil); err != nil || !result.Refresh {
		t.Fatalf("deployment restart result = %#v, %v", result, err)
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
	if _, err := a.Execute(context.Background(), tui.Row{}, nil); err == nil {
		t.Fatal("missing docker CLI rich action returned no error")
	}
}

func actionKeys(actions []tui.Action) []string {
	keys := make([]string, len(actions))
	for i, action := range actions {
		keys[i] = action.Key
	}
	return keys
}

func findAction(actions []tui.Action, id string) tui.Action {
	for _, action := range actions {
		if action.ID == id {
			return action
		}
	}
	panic("missing action " + id)
}
