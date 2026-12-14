package tui

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/m0tay/mach/internal/distro"
)

// SetupChoices are the answers of the first-run wizard.
type SetupChoices struct {
	Distro             string
	CPUs               uint32
	MemoryMiB, DiskGiB uint64
	ShareUsers         bool
	Rosetta            bool
	DNS                bool
	Docker             bool
	Builder            bool
	CreateVM           bool
}

// Setup step identifiers; the ones with a controller setting also name it.
const (
	SetupDistro   = "default_distro"
	SetupCPUs     = "default_cpus"
	SetupMemory   = "default_memory_mib"
	SetupDisk     = "default_disk_gib"
	SetupShare    = "share_users"
	SetupRosetta  = "rosetta"
	SetupDNS      = "dns.enabled"
	SetupDocker   = "docker"
	SetupBuilder  = "builder"
	SetupCreateVM = "create_vm"
)

// SetupOptions configure the wizard.
type SetupOptions struct {
	// Defaults are preselected and accepted by the one-key path.
	Defaults SetupChoices
	// Managed holds settings fixed outside Mach (nix-darwin). The wizard does
	// not ask about them and the caller must not write them.
	Managed map[string]bool
	Theme   Theme
}

// SetupResult is what the wizard returns. A cancelled wizard has Accepted
// false and the caller must write nothing.
type SetupResult struct {
	Choices  SetupChoices
	Accepted bool
}

type setupOption struct{ value, label, desc string }

type setupStep struct {
	id, title, help string
	options         []setupOption
	cursor          int
	managed         bool
}

type setupPhase int

const (
	setupWelcome setupPhase = iota
	setupAsking
	setupSummary
	setupFinished
)

// SetupModel is the bubbletea model for `machctl setup`.
type SetupModel struct {
	opts     SetupOptions
	steps    []*setupStep
	phase    setupPhase
	index    int
	accepted bool
}

func yesNo(def bool) ([]setupOption, int) {
	options := []setupOption{{value: "true", label: "Yes"}, {value: "false", label: "No"}}
	if def {
		return options, 0
	}
	return options, 1
}

func numberOptions[T uint32 | uint64](def T, presets []T, unit string) ([]setupOption, int) {
	values := append([]T(nil), presets...)
	if !slices.Contains(values, def) {
		values = append(values, def)
		slices.Sort(values)
	}
	options := make([]setupOption, len(values))
	cursor := 0
	for i, v := range values {
		text := strconv.FormatUint(uint64(v), 10)
		options[i] = setupOption{value: text, label: strings.TrimSpace(text + " " + unit)}
		if v == def {
			cursor = i
		}
	}
	return options, cursor
}

// NewSetupModel builds the wizard with every step preselected from Defaults.
func NewSetupModel(opts SetupOptions) SetupModel {
	d := opts.Defaults
	if d.Distro == "" {
		d.Distro = distro.Default
	}
	opts.Defaults = d
	m := SetupModel{opts: opts}
	add := func(id, title, help string, options []setupOption, cursor int) {
		m.steps = append(m.steps, &setupStep{id: id, title: title, help: help, options: options, cursor: cursor, managed: opts.Managed[id]})
	}
	var distros []setupOption
	cursor := 0
	for i, entry := range distro.All() {
		distros = append(distros, setupOption{value: entry.Name, label: entry.Title, desc: entry.Description})
		if entry.Name == d.Distro {
			cursor = i
		}
	}
	add(SetupDistro, "Default distro", "Used by `machctl vm create` when you name none.", distros, cursor)
	options, cursor := numberOptions(d.CPUs, []uint32{1, 2, 4, 6, 8}, "")
	add(SetupCPUs, "CPUs", "Virtual CPUs for new VMs.", options, cursor)
	options, cursor = numberOptions(d.MemoryMiB, []uint64{1024, 2048, 4096, 8192, 16384}, "MiB")
	add(SetupMemory, "Memory", "RAM for new VMs.", options, cursor)
	options, cursor = numberOptions(d.DiskGiB, []uint64{10, 20, 40, 80, 160}, "GiB")
	add(SetupDisk, "Disk", "Sparse disk size for new VMs.", options, cursor)
	for _, q := range []struct {
		id, title, help string
		def             bool
	}{
		{SetupShare, "Share /Users", "Guests of new VMs can read and write your host files under /Users.", d.ShareUsers},
		{SetupRosetta, "Rosetta", "Run x86_64 Linux binaries in new VMs.", d.Rosetta},
		{SetupDNS, "*.mach.local DNS", "Resolve VM names on the host (may ask for sudo).", d.DNS},
		{SetupDocker, "Docker and K3s engine", "Start the shared mach-system VM with Docker and K3s.", d.Docker},
		{SetupBuilder, "Linux Nix builder", "Run a Linux builder for Nix inside mach-system.", d.Builder},
		{SetupCreateVM, "Create your first VM now", "Uses the choices above and becomes the default VM.", d.CreateVM},
	} {
		options, cursor := yesNo(q.def)
		add(q.id, q.title, q.help, options, cursor)
	}
	return m
}

// Init implements tea.Model.
func (m SetupModel) Init() tea.Cmd { return nil }

// Accepted reports whether the user confirmed the choices.
func (m SetupModel) Accepted() bool { return m.accepted }

// Result returns the wizard outcome so far.
func (m SetupModel) Result() SetupResult {
	return SetupResult{Choices: m.Choices(), Accepted: m.accepted}
}

// Choices returns the current answers; managed settings keep their defaults.
func (m SetupModel) Choices() SetupChoices {
	c := m.opts.Defaults
	for _, s := range m.steps {
		if s.managed {
			continue
		}
		v := s.options[s.cursor].value
		b := v == "true"
		switch s.id {
		case SetupDistro:
			c.Distro = v
		case SetupCPUs:
			n, _ := strconv.ParseUint(v, 10, 32)
			c.CPUs = uint32(n)
		case SetupMemory:
			c.MemoryMiB, _ = strconv.ParseUint(v, 10, 64)
		case SetupDisk:
			c.DiskGiB, _ = strconv.ParseUint(v, 10, 64)
		case SetupShare:
			c.ShareUsers = b
		case SetupRosetta:
			c.Rosetta = b
		case SetupDNS:
			c.DNS = b
		case SetupDocker:
			c.Docker = b
		case SetupBuilder:
			c.Builder = b
		case SetupCreateVM:
			c.CreateVM = b
		}
	}
	return c
}

func (m *SetupModel) finish(accepted bool) {
	m.accepted, m.phase = accepted, setupFinished
}

// advance moves to the next unmanaged step, or to the summary.
func (m *SetupModel) advance() {
	for m.index++; m.index < len(m.steps); m.index++ {
		if !m.steps[m.index].managed {
			return
		}
	}
	m.phase = setupSummary
}

func (m *SetupModel) back() {
	if m.phase == setupSummary {
		m.index = len(m.steps)
	}
	for i := m.index - 1; i >= 0; i-- {
		if !m.steps[i].managed {
			m.index, m.phase = i, setupAsking
			return
		}
	}
	m.phase = setupWelcome
}

func (m *SetupModel) beginAsking() {
	m.index = -1
	m.phase = setupAsking
	m.advance()
}

// Update implements tea.Model.
func (m SetupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	k := key.String()
	if k == "esc" || k == "q" || k == "ctrl+c" {
		m.finish(false)
		return m, tea.Quit
	}
	switch m.phase {
	case setupWelcome:
		switch k {
		case "enter":
			// Nothing has been touched yet, so Choices() equals Defaults.
			m.finish(true)
			return m, tea.Quit
		case "c", "right", "tab":
			m.beginAsking()
		}
	case setupAsking:
		s := m.steps[m.index]
		switch k {
		case "up", "k":
			s.cursor = (s.cursor + len(s.options) - 1) % len(s.options)
		case "down", "j":
			s.cursor = (s.cursor + 1) % len(s.options)
		case "y", "n":
			if len(s.options) == 2 && s.options[0].value == "true" {
				s.cursor = map[string]int{"y": 0, "n": 1}[k]
				m.advance()
			}
		case "enter", "right":
			m.advance()
		case "left", "h", "backspace":
			m.back()
		}
	case setupSummary:
		switch k {
		case "enter", "y":
			m.finish(true)
			return m, tea.Quit
		case "left", "h", "backspace":
			m.back()
		}
	}
	return m, nil
}

// SetupSummaryLines describes choices one line each, marking managed settings.
func SetupSummaryLines(c SetupChoices, managed map[string]bool) []string {
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	title := c.Distro
	if d, ok := distro.Lookup(c.Distro); ok {
		title = d.Title
	}
	rows := []struct{ id, label, value string }{
		{SetupDistro, "Default distro", title},
		{SetupCPUs, "CPUs", strconv.FormatUint(uint64(c.CPUs), 10)},
		{SetupMemory, "Memory", fmt.Sprintf("%d MiB", c.MemoryMiB)},
		{SetupDisk, "Disk", fmt.Sprintf("%d GiB", c.DiskGiB)},
		{SetupShare, "Share /Users", yn(c.ShareUsers)},
		{SetupRosetta, "Rosetta", yn(c.Rosetta)},
		{SetupDNS, "*.mach.local DNS", yn(c.DNS)},
		{SetupDocker, "Docker and K3s", yn(c.Docker)},
		{SetupBuilder, "Linux Nix builder", yn(c.Builder)},
		{SetupCreateVM, "Create first VM", yn(c.CreateVM)},
	}
	lines := make([]string, len(rows))
	for i, r := range rows {
		value := r.value
		if managed[r.id] {
			value += " (managed by nix-darwin)"
		}
		lines[i] = fmt.Sprintf("%-18s %s", r.label, value)
	}
	return lines
}

// View implements tea.Model.
func (m SetupModel) View() tea.View {
	t := m.opts.Theme
	var b strings.Builder
	b.WriteString(t.Bold("Mach setup") + "\n\n")
	switch m.phase {
	case setupWelcome:
		b.WriteString("Pick defaults for new VMs, or accept the recommended ones.\n\n")
		for _, line := range SetupSummaryLines(m.opts.Defaults, m.opts.Managed) {
			b.WriteString("  " + line + "\n")
		}
		b.WriteString("\n" + t.Accent("enter") + " use recommended defaults   " + t.Accent("c") + " customize   " + t.Accent("esc") + " cancel\n")
	case setupAsking:
		s := m.steps[m.index]
		position, total := 0, 0
		for i, o := range m.steps {
			if o.managed {
				continue
			}
			total++
			if i <= m.index {
				position++
			}
		}
		b.WriteString(t.Dim(fmt.Sprintf("Step %d of %d", position, total)) + "\n")
		b.WriteString(t.Bold(s.title) + "\n" + s.help + "\n\n")
		for i, o := range s.options {
			line := o.label
			if o.desc != "" {
				line += "  " + t.Dim(o.desc)
			}
			if i == s.cursor {
				b.WriteString(t.Accent("> ") + line + "\n")
			} else {
				b.WriteString("  " + line + "\n")
			}
		}
		hint := t.Accent("up/down") + " choose   " + t.Accent("enter") + " next   " + t.Accent("left") + " back   " + t.Accent("esc") + " cancel"
		if len(s.options) == 2 && s.options[0].value == "true" {
			hint = t.Accent("y/n") + " answer   " + hint
		}
		b.WriteString("\n" + hint + "\n")
	case setupSummary:
		b.WriteString("Ready to apply:\n\n")
		for _, line := range SetupSummaryLines(m.Choices(), m.opts.Managed) {
			b.WriteString("  " + line + "\n")
		}
		b.WriteString("\n" + t.Accent("enter") + " apply   " + t.Accent("left") + " back   " + t.Accent("esc") + " cancel\n")
	}
	return tea.NewView(b.String())
}

// RunSetup runs the wizard on in and out and returns its result.
func RunSetup(ctx context.Context, opts SetupOptions, in io.Reader, out io.Writer) (SetupResult, error) {
	final, err := tea.NewProgram(NewSetupModel(opts), tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out)).Run()
	if err != nil {
		return SetupResult{}, err
	}
	model, ok := final.(SetupModel)
	if !ok {
		return SetupResult{}, fmt.Errorf("unexpected setup model %T", final)
	}
	return model.Result(), nil
}
