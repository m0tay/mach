package menu

import "unicode"

// Item is a visible menu item.
type Item struct {
	Title     string
	Enabled   bool
	Action    string
	Machine   string
	Separator bool
	Children  []Item
}

// Items returns the menu contents for a controller snapshot.
func Items(snapshot Snapshot) []Item {
	items := []Item{{Title: "Controller: " + valueOrUnknown(snapshot.ControllerState), Enabled: false}}
	for _, machine := range snapshot.Machines {
		if machine.IsSystem {
			continue
		}
		marker := ""
		if machine.IsDefault {
			marker = " (default)"
		}
		items = append(items, Item{Title: machine.Name + marker + ": " + valueOrUnknown(machine.State), Enabled: false})
		switch machine.State {
		case "running":
			items = append(items,
				Item{Title: "Stop " + machine.Name, Enabled: true, Action: "stop", Machine: machine.Name},
				Item{Title: "Restart " + machine.Name, Enabled: true, Action: "restart", Machine: machine.Name},
			)
		case "stopped":
			items = append(items, Item{Title: "Start " + machine.Name, Enabled: true, Action: "start", Machine: machine.Name})
		}
	}
	for _, engine := range snapshot.Engines {
		items = append(items, Item{Title: titleCase(engine.Name) + ": " + valueOrUnknown(engine.State), Enabled: false})
	}
	return append(items, Item{Title: "Quit Mach", Enabled: true, Action: "quit"})
}

func titleCase(value string) string {
	if value == "" {
		return value
	}
	letters := []rune(value)
	letters[0] = unicode.ToUpper(letters[0])
	return string(letters)
}

func valueOrUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
