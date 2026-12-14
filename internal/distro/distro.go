// Package distro lists the guest distributions users can pick for their own
// VMs. It is the single source for the first-run setup, the TUI create flow and
// help text. The controller's image catalog (internal/control/images.go) must
// provide an image for every entry; a test there keeps them in step.
//
// The protected infrastructure VM (mach-system) is always Debian and is not a
// user choice, so it is not listed here.
package distro

// Status says how much a distribution is trusted for daily work.
type Status string

const (
	Stable       Status = "stable"
	Experimental Status = "experimental"
)

// Distro is one choice in a picker.
type Distro struct {
	Name        string // value for `machctl vm create NAME` and the default_distro setting
	Title       string // human label
	Description string // one short line shown under the title
	Status      Status
}

// Default is preselected in every picker.
const Default = "debian"

// All returns the user-selectable distributions in display order, Default first.
func All() []Distro {
	return []Distro{
		{Name: "debian", Title: "Debian 12", Description: "Stable and conservative. Recommended.", Status: Stable},
		{Name: "ubuntu", Title: "Ubuntu 24.04 LTS", Description: "Popular, newer packages.", Status: Stable},
		{Name: "fedora", Title: "Fedora", Description: "Current upstream packages, SELinux.", Status: Stable},
		{Name: "nixos", Title: "NixOS", Description: "Declarative; your config lives in /etc/nixos.", Status: Stable},
		{Name: "arch", Title: "Arch Linux ARM", Description: "Rolling release, minimal base.", Status: Experimental},
	}
}

// Lookup returns the named distribution.
func Lookup(name string) (Distro, bool) {
	for _, d := range All() {
		if d.Name == name {
			return d, true
		}
	}
	return Distro{}, false
}
