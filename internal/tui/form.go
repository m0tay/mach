package tui

import (
	"fmt"
	"strconv"
	"strings"
)

// formModel is the shared validated input model used by action forms. It is
// intentionally presentation-neutral; the root supplies text editing and
// calls submit before an action can run.
type formModel struct {
	fields  []Field
	values  Values
	focused int
	errors  map[string]string
	// title and submit name the form and its enter key; both are optional.
	title, submitText string
}

func newForm(fields []Field) *formModel {
	f := &formModel{fields: append([]Field(nil), fields...), values: Values{}, errors: map[string]string{}}
	for _, field := range f.fields {
		f.values[field.Name] = field.Default
	}
	return f
}

func (*formModel) kind() overlayKind { return overlayForm }

func (f *formModel) value(name string) string { return f.values.String(name) }

func (f *formModel) set(name, value string) {
	f.values[name] = value
	delete(f.errors, name)
}

func (f *formModel) focusNext() {
	if len(f.fields) > 0 {
		f.focused = (f.focused + 1) % len(f.fields)
	}
}

func (f *formModel) focusPrevious() {
	if len(f.fields) > 0 {
		f.focused = (f.focused - 1 + len(f.fields)) % len(f.fields)
	}
}

func (f *formModel) validate() error {
	f.errors = map[string]string{}
	for _, field := range f.fields {
		value := strings.TrimSpace(f.values.String(field.Name))
		if field.Required && value == "" {
			f.errors[field.Name] = "required"
			continue
		}
		if value != "" && field.Kind == FieldBoolean {
			if _, err := strconv.ParseBool(value); err != nil {
				f.errors[field.Name] = "must be true or false"
				continue
			}
		}
		if value != "" && field.Kind == FieldSelect && !fieldOption(field.Options, value) {
			f.errors[field.Name] = "choose a listed value"
			continue
		}
		if field.Validate != nil {
			if err := field.Validate(f.values); err != nil {
				f.errors[field.Name] = err.Error()
			}
		}
	}
	if len(f.errors) == 0 {
		return nil
	}
	for _, field := range f.fields {
		if err := f.errors[field.Name]; err != "" {
			return fmt.Errorf("%s: %s", field.Label, err)
		}
	}
	return fmt.Errorf("form is invalid")
}

func (f *formModel) submit() (Values, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	values := make(Values, len(f.values))
	for key, value := range f.values {
		values[key] = value
	}
	return values, nil
}

func fieldOption(options []FieldOption, value string) bool {
	for _, option := range options {
		if option.Value == value {
			return true
		}
	}
	return false
}

func (f *formModel) submitLabel() string {
	if f.submitText == "" {
		return "submit"
	}
	return f.submitText
}

// hints lists only the keys that do something for the focused field.
func (f *formModel) hints() []string {
	var hints []string
	if len(f.fields) > 1 {
		hints = append(hints, "tab next")
	}
	if len(f.fields) > 0 && f.fields[f.focused].Kind != FieldText && f.fields[f.focused].Kind != "" {
		hints = append(hints, "←→ choose")
	}
	return append(hints, "enter "+f.submitLabel(), "esc cancel")
}

// cycle moves the focused select or boolean field to its next value.
func (f *formModel) cycle(delta int) {
	if len(f.fields) == 0 {
		return
	}
	field := f.fields[f.focused]
	switch field.Kind {
	case FieldBoolean:
		f.set(field.Name, strconv.FormatBool(f.value(field.Name) != "true"))
	case FieldSelect:
		n := len(field.Options)
		if n == 0 {
			return
		}
		at := 0
		for i, option := range field.Options {
			if option.Value == f.value(field.Name) {
				at = i
			}
		}
		f.set(field.Name, field.Options[(at+delta%n+n)%n].Value)
	}
}

func (f *formModel) view(width, height int, theme Theme) string {
	title := f.title
	if title == "" && f.submitText != "" {
		title = strings.ToUpper(f.submitText[:1]) + f.submitText[1:]
	}
	if title == "" {
		title = "Form"
	}
	labelWidth := 0
	for _, field := range f.fields {
		labelWidth = max(labelWidth, len([]rune(field.Label)))
	}
	// Expanded option lists are a luxury: keep them only while they fit.
	need := 3
	for _, field := range f.fields {
		need += 1 + len(expandedOptions(field))
	}
	lines := []string{theme.Bold(title), ""}
	for i, field := range f.fields {
		focused := i == f.focused
		marker := "  "
		if focused {
			marker = theme.Accent("› ")
		}
		label := padRight(field.Label, labelWidth)
		if !focused {
			label = theme.Dim(label)
		}
		var line string
		switch field.Kind {
		case FieldBoolean:
			box := "[ ]"
			if f.value(field.Name) == "true" {
				box = "[x]"
			}
			line = box
		case FieldSelect:
			if options := expandedOptions(field); len(options) > 0 && (focused || need <= height) {
				lines = append(lines, marker+label)
				lines = append(lines, f.optionLines(field, theme)...)
				if err := f.errors[field.Name]; err != "" {
					lines = append(lines, "    "+theme.Error(err))
				}
				continue
			}
			line = "‹ " + selectedLabel(field, f.value(field.Name)) + " ›"
			if theme.ASCII() {
				line = "< " + selectedLabel(field, f.value(field.Name)) + " >"
			}
		default:
			line = f.value(field.Name)
			if line == "" && field.Placeholder != "" {
				line = theme.Dim(field.Placeholder)
			}
			if focused {
				cursor := "▏"
				if theme.ASCII() {
					cursor = "_"
				}
				if f.value(field.Name) == "" {
					line = cursor + line
				} else {
					line += cursor
				}
			}
		}
		if err := f.errors[field.Name]; err != "" {
			line += "  " + theme.Error(err)
		}
		lines = append(lines, marker+label+"  "+line)
		if field.Help != "" && focused {
			lines = append(lines, "  "+padRight("", labelWidth)+"  "+theme.Dim(field.Help))
		}
	}
	return overlayLines(lines, width, height)
}

// expandedOptions are the options of a select that shows a described list.
func expandedOptions(field Field) []FieldOption {
	if field.Kind != FieldSelect {
		return nil
	}
	for _, option := range field.Options {
		if option.Description != "" {
			return field.Options
		}
	}
	return nil
}

func (f *formModel) optionLines(field Field, theme Theme) []string {
	titleWidth := 0
	for _, option := range field.Options {
		titleWidth = max(titleWidth, len([]rune(option.Label)))
	}
	on, off := "●", "○"
	if theme.ASCII() {
		on, off = "(*)", "( )"
	}
	var lines []string
	for _, option := range field.Options {
		chosen := option.Value == f.value(field.Name)
		mark, name := off, padRight(option.Label, titleWidth)
		if chosen {
			mark, name = theme.Accent(on), theme.Bold(name)
		}
		line := "    " + mark + " " + name + "  " + theme.Dim(option.Description)
		if option.Badge != "" {
			line += " " + theme.Pending(option.Badge)
		}
		lines = append(lines, line)
	}
	return lines
}

func selectedLabel(field Field, value string) string {
	for _, option := range field.Options {
		if option.Value == value {
			return option.Label
		}
	}
	return value
}

func padRight(s string, width int) string {
	if n := len([]rune(s)); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// confirmModel supports both target-typed deletion and a default-No prompt.
// Only approved reports true, so roots cannot accidentally bypass validation.
type confirmModel struct {
	danger Danger
	target string
	label  string
	input  string
	yes    bool
}

func newConfirmation(action Action, row Row) *confirmModel {
	target := row.ID
	if target == "" && len(row.Cells) > 0 {
		target = row.Cells[0]
	}
	return &confirmModel{danger: action.Danger, target: target, label: action.Label}
}

func (*confirmModel) kind() overlayKind { return overlayConfirm }

func (c *confirmModel) setInput(input string) { c.input = input }
func (c *confirmModel) selectYes(yes bool)    { c.yes = yes }

func (c confirmModel) approved() bool {
	switch c.danger {
	case DangerTypedTarget:
		return c.target != "" && c.input == c.target
	case DangerConfirm:
		return c.yes
	default:
		return true
	}
}

func (c *confirmModel) view(width, height int, theme Theme) string {
	lines := []string{theme.Bold("Confirm " + c.label)}
	if c.danger == DangerTypedTarget {
		lines = append(lines, "Type "+c.target+" to continue", "> "+c.input)
	} else {
		choice := "No"
		if c.yes {
			choice = "Yes"
		}
		lines = append(lines, "This action may have consequences.", "["+choice+"]  y/n select, enter confirm")
	}
	lines = append(lines, "esc cancel")
	return overlayLines(lines, width, height)
}

// rawCommandDanger is the sole bridge from a raw command to the shared
// confirmation overlay. A nil classifier leaves raw commands literal.
func rawCommandDanger(shell Shell, args []string) Danger {
	if shell.Risk == nil {
		return DangerNone
	}
	return shell.Risk(args)
}
