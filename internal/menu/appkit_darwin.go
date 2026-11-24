//go:build darwin

package menu

import (
	"context"
	"fmt"
	"runtime"
	"time"
	"unicode"

	"github.com/ebitengine/purego"
)

const appKitFramework = "/System/Library/Frameworks/AppKit.framework/AppKit"

// RunAppKit creates a read-only status menu from a controller snapshot. AppKit
// owns the process event loop after setup; launchd stops the worker process.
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
	app.install(snapshot)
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
	return result, nil
}

func (a *appKit) text(value string) uintptr {
	return a.fromText(a.class("NSString"), a.sel("stringWithUTF8String:"), value)
}

func (a *appKit) install(snapshot Snapshot) {
	application := a.send(a.class("NSApplication"), a.sel("sharedApplication"))
	a.sendInt(application, a.sel("setActivationPolicy:"), 1)
	statusBar := a.send(a.class("NSStatusBar"), a.sel("systemStatusBar"))
	item := a.sendFloat(statusBar, a.sel("statusItemWithLength:"), -1)
	button := a.send(item, a.sel("button"))
	a.sendObject(button, a.sel("setTitle:"), a.text("Mach"))

	menu := a.send(a.send(a.class("NSMenu"), a.sel("alloc")), a.sel("init"))
	a.addLine(menu, "Controller: "+valueOrUnknown(snapshot.ControllerState))
	for _, machine := range snapshot.Machines {
		marker := ""
		if machine.IsDefault {
			marker = " (default)"
		}
		a.addLine(menu, machine.Name+marker+": "+valueOrUnknown(machine.State))
	}
	for _, engine := range snapshot.Engines {
		a.addLine(menu, titleCase(engine.Name)+": "+valueOrUnknown(engine.State))
	}
	a.sendObject(item, a.sel("setMenu:"), menu)
}

func titleCase(value string) string {
	if value == "" {
		return value
	}
	letters := []rune(value)
	letters[0] = unicode.ToUpper(letters[0])
	return string(letters)
}

func (a *appKit) addLine(menu uintptr, title string) {
	a.sendText(menu, a.sel("addItemWithTitle:action:keyEquivalent:"), a.text(title), 0, a.text(""))
}

func valueOrUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
