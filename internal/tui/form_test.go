package tui

import (
	"errors"
	"testing"
)

func TestFormValidatesFieldsAndReturnsCopy(t *testing.T) {
	f := newForm([]Field{
		{Name: "name", Label: "Name", Required: true},
		{Name: "network", Label: "Network", Kind: FieldSelect, Options: []FieldOption{{Value: "nat"}}},
		{Name: "share", Label: "Share", Kind: FieldBoolean},
		{Name: "path", Label: "Path", Validate: func(v Values) error {
			if v.String("path") != "" && v.String("path")[0] != '/' {
				return errors.New("must be absolute")
			}
			return nil
		}},
	})
	f.set("network", "wrong")
	f.set("share", "perhaps")
	f.set("path", "tmp/file")
	if _, err := f.submit(); err == nil {
		t.Fatal("invalid form submitted")
	}
	f.set("name", "alpha")
	f.set("network", "nat")
	f.set("share", "true")
	f.set("path", "/tmp/file")
	values, err := f.submit()
	if err != nil || values.String("name") != "alpha" {
		t.Fatalf("submit = %#v, %v", values, err)
	}
	values["name"] = "changed"
	if f.value("name") != "alpha" {
		t.Fatal("submit leaked form values")
	}
}

func TestFormFocusAndConfirmationCannotBypassValidation(t *testing.T) {
	f := newForm([]Field{{Name: "one", Label: "One"}, {Name: "two", Label: "Two"}})
	f.focusNext()
	if f.focused != 1 {
		t.Fatalf("focus = %d", f.focused)
	}
	f.focusPrevious()
	if f.focused != 0 {
		t.Fatalf("focus = %d", f.focused)
	}
	typed := newConfirmation(Action{Label: "delete", Danger: DangerTypedTarget}, Row{ID: "alpha"})
	typed.setInput("alp")
	if typed.approved() {
		t.Fatal("partial target approved")
	}
	typed.setInput("alpha")
	if !typed.approved() {
		t.Fatal("exact target rejected")
	}
	confirm := newConfirmation(Action{Label: "disable", Danger: DangerConfirm}, Row{})
	if confirm.approved() {
		t.Fatal("default confirmation is not no")
	}
	confirm.selectYes(true)
	if !confirm.approved() {
		t.Fatal("selected yes rejected")
	}
}

func TestRawCommandDangerDelegatesToShellRisk(t *testing.T) {
	shell := Shell{Risk: func(args []string) Danger {
		if len(args) == 2 && args[0] == "vm" && args[1] == "rm" {
			return DangerConfirm
		}
		return DangerNone
	}}
	if got := rawCommandDanger(shell, []string{"vm", "rm"}); got != DangerConfirm {
		t.Fatalf("danger = %v", got)
	}
	if got := rawCommandDanger(Shell{}, []string{"vm", "rm"}); got != DangerNone {
		t.Fatalf("nil risk danger = %v", got)
	}
}
