//go:build darwin

package menu

import "testing"

func TestMenuRunnerDropsStaleRefresh(t *testing.T) {
	runner := &menuRunner{}
	stale := runner.reserveRefresh()
	runner.publishRefresh(menuRefresh{generation: stale, message: "obsolete result"})
	current := runner.reserveRefresh()
	if got := runner.takeRefresh(); got != nil {
		t.Fatalf("reserved refresh retained obsolete result: %#v", got)
	}
	want := Snapshot{ControllerState: "current"}
	runner.publishRefresh(menuRefresh{generation: current, snapshot: &want, message: "current result"})
	runner.publishRefresh(menuRefresh{generation: stale, message: "stale result"})

	got := runner.takeRefresh()
	if got == nil || got.snapshot != &want || got.message != "current result" {
		t.Fatalf("unexpected refresh: %#v", got)
	}
}

func TestMenuRunnerDebouncesActions(t *testing.T) {
	runner := &menuRunner{actions: map[uintptr]menuAction{
		1: {machine: "dev", action: "restart"},
	}}
	action, generation, ok := runner.claimAction(1)
	if !ok || action.machine != "dev" || generation == 0 {
		t.Fatalf("first action was not claimed: %#v, %d, %v", action, generation, ok)
	}
	if _, _, ok := runner.claimAction(1); ok {
		t.Fatal("concurrent action was accepted")
	}
}

func TestMenuRunnerReleasesOwnedMenu(t *testing.T) {
	const allocatedMenu, initializedMenu, releaseSelector = uintptr(10), uintptr(11), uintptr(3)
	var released []uintptr
	app := &appKit{
		class: func(string) uintptr { return 1 },
		sel: func(name string) uintptr {
			switch name {
			case "alloc":
				return 1
			case "init":
				return 2
			case "release":
				return releaseSelector
			default:
				return 4
			}
		},
		send: func(object, selector uintptr) uintptr {
			switch selector {
			case 1:
				return allocatedMenu
			case 2:
				return initializedMenu
			case releaseSelector:
				released = append(released, object)
			}
			return 0
		},
		sendObject: func(uintptr, uintptr, uintptr) {},
		sendInt:    func(uintptr, uintptr, int64) uintptr { return 0 },
		sendText:   func(uintptr, uintptr, uintptr, uintptr, uintptr) uintptr { return 20 },
		fromText:   func(uintptr, uintptr, string) uintptr { return 30 },
	}

	(&menuRunner{app: app}).render(Snapshot{}, "")
	if len(released) != 1 || released[0] != initializedMenu {
		t.Fatalf("released objects: %v", released)
	}
}

func TestMenuRunnerStopSchedulesMainThreadStop(t *testing.T) {
	const application, selector, stop = uintptr(1), uintptr(2), uintptr(3)
	var gotObject, gotSelector, gotStop uintptr
	var gotWait bool
	runner := &menuRunner{app: &appKit{
		class: func(string) uintptr { return application },
		sel: func(name string) uintptr {
			switch name {
			case "performSelectorOnMainThread:withObject:waitUntilDone:":
				return selector
			case "stop:":
				return stop
			}
			return 0
		},
		send: func(object, _ uintptr) uintptr { return object },
		sendObjectBool: func(object, calledSelector, stopSelector, _ uintptr, wait bool) {
			gotObject, gotSelector, gotStop, gotWait = object, calledSelector, stopSelector, wait
		},
	}}
	runner.stop()
	if gotObject != application || gotSelector != selector || gotStop != stop || gotWait {
		t.Fatalf("scheduled stop = (%d, %d, %d, %v)", gotObject, gotSelector, gotStop, gotWait)
	}
}
