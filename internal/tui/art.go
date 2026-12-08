package tui

import "time"

const machSplashLogo = " __  __    _    ____ _   _\n|  \\/  |  / \\  / ___| | | |\n| |\\/| | / _ \\| |   | |_| |\n| |  | |/ ___ \\ |___|  _  |\n|_|  |_|/_/   \\_\\____|_| |_|"

const vmEmptyArt = "   .------.\n  /  VM  /|\n +------+ |\n | off  |/\n +------+"

const splashLifetime = 650 * time.Millisecond

func splashDots() []string { return []string{".  ", ".. ", "..."} }

func unicodeSpinner() []string {
	return []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
}
func asciiSpinner() []string { return []string{"|", "/", "-", "\\"} }

func operationBar() []string {
	return []string{"[>.....]", "[=>....]", "[.=>...]", "[..=>..]", "[...=>.]", "[....=>]", "[....<=]", "[...<=.]", "[..<=..]", "[.<=...]", "[<=....]"}
}

// spinnerFrames selects the only operation spinner appropriate for the cached
// terminal capabilities. Reduced motion intentionally freezes on one marker.
func spinnerFrames(theme Theme) []string {
	if theme.ASCII() {
		return asciiSpinner()
	}
	if !theme.Capabilities.Motion {
		return []string{"*"}
	}
	return unicodeSpinner()
}

func operationBars(theme Theme) []string {
	if !theme.Capabilities.Motion {
		return []string{"[busy..]"}
	}
	return operationBar()
}

func showSplash(theme Theme, width, height int) bool {
	return theme.Capabilities.Motion && !theme.Capabilities.Dumb && width >= 64 && height >= 20
}

func showVMEmptyArt(theme Theme, width, height int) bool {
	return !theme.Capabilities.Dumb && width >= 60 && height >= 16
}

// splashModel has no goroutine or global clock: callers schedule next through
// nextTick and advance it with the delivered time.
type splashModel struct {
	clock     Clock
	theme     Theme
	width     int
	height    int
	started   time.Time
	frame     int
	dismissed bool
}

func newSplash(clock Clock, theme Theme, width, height int) splashModel {
	if clock == nil {
		clock = RealClock{}
	}
	return splashModel{clock: clock, theme: theme, width: width, height: height, started: clock.Now()}
}

func (s splashModel) visible() bool {
	return !s.dismissed && showSplash(s.theme, s.width, s.height) && s.clock.Now().Sub(s.started) < splashLifetime
}

func (s *splashModel) dismiss() { s.dismissed = true }

func (s *splashModel) update(now time.Time) {
	if now.Sub(s.started) >= splashLifetime {
		s.dismiss()
		return
	}
	s.frame = (s.frame + 1) % len(splashDots())
}

func (s splashModel) nextTick() <-chan time.Time {
	if !s.visible() {
		return nil
	}
	remaining := splashLifetime - s.clock.Now().Sub(s.started)
	if remaining > 180*time.Millisecond {
		remaining = 180 * time.Millisecond
	}
	return s.clock.After(remaining)
}

func (s splashModel) view() string {
	if !s.visible() {
		return ""
	}
	dots := splashDots()
	return machSplashLogo + "\n\n" + dots[s.frame%len(dots)]
}
