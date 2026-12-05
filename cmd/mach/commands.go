package main

import "strings"

type adminCommandMetadata struct {
	group      string
	verb       string
	usage      string
	controller bool
}

// publicAdminCommands is the single source for machctl's advertised command
// surface. Internal fixture commands are dispatched separately and stay out of
// help and shell completion.
var publicAdminCommands = []adminCommandMetadata{
	{group: "system", verb: "status", usage: "system status", controller: true},
	{group: "system", verb: "logs", usage: "system logs [--follow]", controller: true},
	{group: "system", verb: "doctor", usage: "system doctor", controller: true},
	{group: "system", verb: "start", usage: "system start"},
	{group: "system", verb: "stop", usage: "system stop"},
	{group: "system", verb: "restart", usage: "system restart"},
	{group: "system", verb: "install", usage: "system install"},
	{group: "system", verb: "uninstall", usage: "system uninstall"},
	{group: "system", verb: "migrate", usage: "system migrate [--rollback]", controller: true},
	{group: "container", verb: "setup", usage: "container setup [--package PATH] [--verify-only]"},
	{group: "container", verb: "dns", usage: "container dns enable|disable [--force]"},
	{group: "container", verb: "start", usage: "container start", controller: true},
	{group: "container", verb: "stop", usage: "container stop", controller: true},
	{group: "container", verb: "status", usage: "container status", controller: true},
	{group: "container", verb: "doctor", usage: "container doctor", controller: true},
	{group: "docker", verb: "enable", usage: "docker enable", controller: true},
	{group: "docker", verb: "disable", usage: "docker disable", controller: true},
	{group: "docker", verb: "start", usage: "docker start", controller: true},
	{group: "docker", verb: "stop", usage: "docker stop", controller: true},
	{group: "docker", verb: "restart", usage: "docker restart", controller: true},
	{group: "docker", verb: "import", usage: "docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY", controller: true},
	{group: "docker", verb: "status", usage: "docker status", controller: true},
	{group: "docker", verb: "logs", usage: "docker logs [--lines N]", controller: true},
	{group: "k8s", verb: "status", usage: "k8s status", controller: true},
	{group: "network", verb: "status", usage: "network status", controller: true},
	{group: "dns", verb: "enable", usage: "dns enable", controller: true},
	{group: "dns", verb: "disable", usage: "dns disable", controller: true},
	{group: "dns", verb: "status", usage: "dns status", controller: true},
	{group: "config", verb: "list", usage: "config list", controller: true},
	{group: "config", verb: "get", usage: "config get KEY", controller: true},
	{group: "config", verb: "set", usage: "config set KEY VALUE", controller: true},
	{group: "vm", verb: "clone", usage: "vm clone SOURCE NEW_NAME", controller: true},
	{group: "vm", verb: "rename", usage: "vm rename OLD NEW", controller: true},
	{group: "vm", verb: "export", usage: "vm export MACHINE ABSOLUTE_RAW_DISK", controller: true},
	{group: "vm", verb: "import", usage: "vm import ABSOLUTE_RAW_DISK NAME [--share-users]", controller: true},
	{group: "vm", verb: "create", usage: "vm create DISTRO [OPTIONS]", controller: true},
	{group: "vm", verb: "ls", usage: "vm ls [--system]", controller: true},
	{group: "vm", verb: "inspect", usage: "vm inspect [MACHINE]", controller: true},
	{group: "vm", verb: "start", usage: "vm start [MACHINE]", controller: true},
	{group: "vm", verb: "stop", usage: "vm stop [MACHINE]", controller: true},
	{group: "vm", verb: "restart", usage: "vm restart [MACHINE]", controller: true},
	{group: "vm", verb: "rm", usage: "vm rm MACHINE [--force]", controller: true},
	{group: "vm", verb: "logs", usage: "vm logs [MACHINE] [--console] [--previous | --follow]", controller: true},
	{group: "vm", verb: "default", usage: "vm default [MACHINE]", controller: true},
	{group: "vm", verb: "run", usage: "vm run --rm DISTRO -- COMMAND"},
	{group: "vm", verb: "upload", usage: "vm upload MACHINE ABSOLUTE_GUEST_PATH"},
	{group: "vm", verb: "download", usage: "vm download MACHINE ABSOLUTE_GUEST_PATH"},
	{group: "completion", verb: "bash", usage: "completion SHELL"},
	{group: "completion", verb: "fish"},
	{group: "completion", verb: "zsh"},
	{group: "version", usage: "version"},
}

var controllerCommandSet = func() map[string]struct{} {
	commands := make(map[string]struct{})
	for _, command := range publicAdminCommands {
		if command.controller {
			commands[command.group+" "+command.verb] = struct{}{}
		}
	}
	return commands
}()

var adminUsage = func() string {
	usages := make([]string, 0, len(publicAdminCommands))
	for _, command := range publicAdminCommands {
		if command.usage != "" {
			usages = append(usages, command.usage)
		}
	}
	return "Usage: machctl " + strings.Join(usages, " | ") + "\nRead commands accept --json."
}()

func adminCommandHelp(args []string) (string, bool) {
	var group, verb string
	switch {
	case len(args) == 1 && args[0] == "help":
		return adminUsage, true
	case len(args) == 2 && args[0] == "help":
		group = args[1]
	case len(args) == 2 && args[1] == "--help":
		group = args[0]
	case len(args) == 3 && args[2] == "--help":
		group, verb = args[0], args[1]
	default:
		return "", false
	}
	usages := make([]string, 0, 8)
	for _, command := range publicAdminCommands {
		if command.group == group && command.usage != "" && (verb == "" || command.verb == verb) {
			usages = append(usages, "  machctl "+command.usage)
		}
	}
	if len(usages) == 0 {
		return "", false
	}
	return "Usage:\n" + strings.Join(usages, "\n"), true
}
