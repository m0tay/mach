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

func (f *formModel) view(width, height int, theme Theme) string {
	lines := []string{theme.Bold("Form")}
	for i, field := range f.fields {
		marker := "  "
		if i == f.focused {
			marker = "> "
		}
		label := field.Label
		if field.Required {
			label += " *"
		}
		line := marker + label + ": " + f.value(field.Name)
		if err := f.errors[field.Name]; err != "" {
			line += " — " + err
		}
		lines = append(lines, line)
		if field.Help != "" && i == f.focused {
			lines = append(lines, "  "+field.Help)
		}
	}
	lines = append(lines, "tab next field  enter submit  esc cancel")
	return overlayLines(lines, width, height)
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
