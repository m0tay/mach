//go:build darwin

package menu

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/ebitengine/purego"
)

const appKitFramework = "/System/Library/Frameworks/AppKit.framework/AppKit"

const menuRefreshInterval = 5 * time.Second

var activeRunner atomic.Pointer[menuRunner]

// RunAppKit creates a controller-backed status menu. AppKit owns the process
// event loop after setup; launchd stops the worker process.
func RunAppKit(ctx context.Context, source Source) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	query, cancel := context.WithTimeout(ctx, 3*time.Second)
	snapshot, err := source.Snapshot(query)
	cancel()
	if err != nil {
		return err
	}
	app, err := bindAppKit()
	if err != nil {
		return err
	}
	pool := app.pushPool()
	defer app.popPool(pool)
	runner, err := app.install(source, snapshot)
	if err != nil {
		return err
	}
	activeRunner.Store(runner)
	defer activeRunner.Store(nil)
	app.run(app.send(app.class("NSApplication"), app.sel("sharedApplication")), app.sel("run"))
	return nil
}

type appKit struct {
	class      func(string) uintptr
	sel        func(string) uintptr
	pushPool   func() uintptr
	popPool    func(uintptr)
	send       func(uintptr, uintptr) uintptr
	sendInt    func(uintptr, uintptr, int64) uintptr
	sendFloat  func(uintptr, uintptr, float64) uintptr
	sendObject func(uintptr, uintptr, uintptr)
	sendText   func(uintptr, uintptr, uintptr, uintptr, uintptr) uintptr
	fromText   func(uintptr, uintptr, string) uintptr
	run        func(uintptr, uintptr)
	allocate   func(uintptr, string, uintptr) uintptr
	register   func(uintptr)
	addMethod  func(uintptr, uintptr, uintptr, string) bool
	timer      func(uintptr, uintptr, float64, uintptr, uintptr, uintptr, bool) uintptr
}

func bindAppKit() (*appKit, error) {
	objc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("load Objective-C runtime: %w", err)
	}
	if _, err := purego.Dlopen(appKitFramework, purego.RTLD_NOW|purego.RTLD_LOCAL); err != nil {
		return nil, fmt.Errorf("load AppKit: %w", err)
	}
	result := &appKit{}
	purego.RegisterLibFunc(&result.class, objc, "objc_getClass")
	purego.RegisterLibFunc(&result.sel, objc, "sel_registerName")
	purego.RegisterLibFunc(&result.pushPool, objc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&result.popPool, objc, "objc_autoreleasePoolPop")
	purego.RegisterLibFunc(&result.allocate, objc, "objc_allocateClassPair")
	purego.RegisterLibFunc(&result.register, objc, "objc_registerClassPair")
	purego.RegisterLibFunc(&result.addMethod, objc, "class_addMethod")
	address, err := purego.Dlsym(objc, "objc_msgSend")
	if err != nil {
		return nil, fmt.Errorf("bind objc_msgSend: %w", err)
	}
	purego.RegisterFunc(&result.send, address)
	purego.RegisterFunc(&result.sendInt, address)
	purego.RegisterFunc(&result.sendFloat, address)
	purego.RegisterFunc(&result.sendObject, address)
	purego.RegisterFunc(&result.sendText, address)
	purego.RegisterFunc(&result.fromText, address)
	purego.RegisterFunc(&result.run, address)
	purego.RegisterFunc(&result.timer, address)
	return result, nil
}

func (a *appKit) text(value string) uintptr {
	return a.fromText(a.class("NSString"), a.sel("stringWithUTF8String:"), value)
}

type menuAction struct{ machine, action string }

type menuRefresh struct {
	generation uint64
	snapshot   *Snapshot
	message    string
	action     bool
}

type menuRunner struct {
	app      *appKit
	source   Source
	item     uintptr
	target   uintptr
	actions  map[uintptr]menuAction
	snapshot Snapshot

	mu         sync.Mutex
	generation uint64
	pending    *menuRefresh

	actionInFlight bool // AppKit main thread only.
}

func (a *appKit) install(source Source, snapshot Snapshot) (*menuRunner, error) {
	application := a.send(a.class("NSApplication"), a.sel("sharedApplication"))
	a.sendInt(application, a.sel("setActivationPolicy:"), 1)
	statusBar := a.send(a.class("NSStatusBar"), a.sel("systemStatusBar"))
	item := a.sendFloat(statusBar, a.sel("statusItemWithLength:"), -1)
	button := a.send(item, a.sel("button"))
	a.sendObject(button, a.sel("setTitle:"), a.text("Mach"))
	target, err := a.newTarget()
	if err != nil {
		return nil, err
	}
	runner := &menuRunner{app: a, source: source, item: item, target: target}
	runner.render(snapshot, "")
	a.timer(a.class("NSTimer"), a.sel("scheduledTimerWithTimeInterval:target:selector:userInfo:repeats:"),
		menuRefreshInterval.Seconds(), target, a.sel("tick:"), 0, true)
	return runner, nil
}

func (a *appKit) newTarget() (uintptr, error) {
	class := a.class("MachGoMenuTarget")
	if class == 0 {
		class = a.allocate(a.class("NSObject"), "MachGoMenuTarget", 0)
		if class == 0 || !a.addMethod(class, a.sel("tick:"), purego.NewCallback(menuTick), "v@:@") ||
			!a.addMethod(class, a.sel("act:"), purego.NewCallback(menuAct), "v@:@") {
			return 0, fmt.Errorf("register AppKit menu action target")
		}
		a.register(class)
	}
	return a.send(a.send(class, a.sel("alloc")), a.sel("init")), nil
}

func menuTick(_, _, _ uintptr) {
	if runner := activeRunner.Load(); runner != nil {
		pool := runner.app.pushPool()
		defer runner.app.popPool(pool)
		runner.tick()
	}
}

func menuAct(_, _, sender uintptr) {
	if runner := activeRunner.Load(); runner != nil {
		runner.act(sender)
	}
}

func (r *menuRunner) tick() {
	pending := r.takeRefresh()
	if pending != nil {
		if pending.action {
			r.actionInFlight = false
		}
		if pending.snapshot != nil {
			r.render(*pending.snapshot, pending.message)
		} else if pending.message != "" {
			r.render(r.snapshot, pending.message)
		}
	}
	if !r.actionInFlight {
		generation := r.reserveRefresh()
		go r.fetch(generation, "", false)
	}
}

func (r *menuRunner) reserveRefresh() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.generation++
	r.pending = nil
	return r.generation
}

func (r *menuRunner) publishRefresh(refresh menuRefresh) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if refresh.generation == r.generation {
		r.pending = &refresh
	}
}

func (r *menuRunner) takeRefresh() *menuRefresh {
	r.mu.Lock()
	defer r.mu.Unlock()
	pending := r.pending
	r.pending = nil
	return pending
}

func (r *menuRunner) fetch(generation uint64, message string, action bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	snapshot, err := r.source.Snapshot(ctx)
	cancel()
	if err != nil {
		if message == "" {
			message = err.Error()
		}
		r.publishRefresh(menuRefresh{generation: generation, message: message, action: action})
		return
	}
	r.publishRefresh(menuRefresh{generation: generation, snapshot: &snapshot, message: message, action: action})
}

func (r *menuRunner) act(sender uintptr) {
	action, generation, ok := r.claimAction(sender)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := r.source.ChangeMachine(ctx, action.machine, action.action)
		cancel()
		message := ""
		if err != nil {
			message = err.Error()
		}
		r.fetch(generation, message, true)
	}()
}

func (r *menuRunner) claimAction(sender uintptr) (menuAction, uint64, bool) {
	action, ok := r.actions[sender]
	if !ok || r.actionInFlight {
		return menuAction{}, 0, false
	}
	r.actionInFlight = true
	return action, r.reserveRefresh(), true
}

func (r *menuRunner) render(snapshot Snapshot, message string) {
	a := r.app
	r.snapshot = snapshot
	r.actions = make(map[uintptr]menuAction)

	menu := a.send(a.send(a.class("NSMenu"), a.sel("alloc")), a.sel("init"))
	a.addLine(menu, "Controller: "+valueOrUnknown(snapshot.ControllerState))
	if message != "" {
		a.addLine(menu, "Last action: "+message)
	}
	for _, machine := range snapshot.Machines {
		marker := ""
		if machine.IsDefault {
			marker = " (default)"
		}
		a.addLine(menu, machine.Name+marker+": "+valueOrUnknown(machine.State))
		if machine.IsSystem {
			continue
		}
		switch machine.State {
		case "running":
			r.addAction(menu, "Stop "+machine.Name, machine.Name, "stop")
			r.addAction(menu, "Restart "+machine.Name, machine.Name, "restart")
		case "stopped":
			r.addAction(menu, "Start "+machine.Name, machine.Name, "start")
		}
	}
	for _, engine := range snapshot.Engines {
		a.addLine(menu, titleCase(engine.Name)+": "+valueOrUnknown(engine.State))
	}
	a.sendObject(r.item, a.sel("setMenu:"), menu)
	a.send(menu, a.sel("release"))
}

func (r *menuRunner) addAction(menu uintptr, title, machine, action string) {
	item := r.app.addLine(menu, title)
	r.app.sendObject(item, r.app.sel("setTarget:"), r.target)
	r.app.sendObject(item, r.app.sel("setAction:"), r.app.sel("act:"))
	r.actions[item] = menuAction{machine: machine, action: action}
}

func titleCase(value string) string {
	if value == "" {
		return value
	}
	letters := []rune(value)
	letters[0] = unicode.ToUpper(letters[0])
	return string(letters)
}

func (a *appKit) addLine(menu uintptr, title string) uintptr {
	return a.sendText(menu, a.sel("addItemWithTitle:action:keyEquivalent:"), a.text(title), 0, a.text(""))
}

func valueOrUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
