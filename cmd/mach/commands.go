package main

type adminCommandMetadata struct {
	group      string
	verb       string
	usage      string
	controller bool
	desc       string
}

// publicAdminCommands is the single source for machctl's advertised command
// surface. Internal fixture commands are dispatched separately and stay out of
// help and shell completion.
var publicAdminCommands = []adminCommandMetadata{
	{group: "system", verb: "status", usage: "system status", controller: true, desc: "Controller version, state, uptime, VM counts"},
	{group: "system", verb: "logs", usage: "system logs [--follow]", controller: true, desc: "Controller event log"},
	{group: "system", verb: "doctor", usage: "system doctor", controller: true, desc: "Host capability checks"},
	{group: "system", verb: "start", usage: "system start", desc: "Start the controller launch agents"},
	{group: "system", verb: "stop", usage: "system stop", desc: "Stop the controller launch agents"},
	{group: "system", verb: "restart", usage: "system restart", desc: "Restart the controller launch agents"},
	{group: "system", verb: "install", usage: "system install", desc: "Install and start the launch agents"},
	{group: "system", verb: "uninstall", usage: "system uninstall", desc: "Remove the launch agents"},
	{group: "system", verb: "migrate", usage: "system migrate [--rollback]", controller: true, desc: "Upgrade or roll back config.yaml schema"},
	{group: "container", verb: "setup", usage: "container setup [--package PATH] [--verify-only]", desc: "Install or verify Apple container"},
	{group: "container", verb: "dns", usage: "container dns enable|disable [--force]", desc: "Manage the Apple container DNS domain"},
	{group: "container", verb: "start", usage: "container start", controller: true, desc: "Start the Apple container service"},
	{group: "container", verb: "stop", usage: "container stop", controller: true, desc: "Stop the Apple container service"},
	{group: "container", verb: "status", usage: "container status", controller: true, desc: "Apple container service state"},
	{group: "container", verb: "doctor", usage: "container doctor", controller: true, desc: "Apple container diagnostics and clusters"},
	{group: "docker", verb: "enable", usage: "docker enable", controller: true, desc: "Opt in to the Docker engine VM"},
	{group: "docker", verb: "disable", usage: "docker disable", controller: true, desc: "Opt out and stop the Docker engine"},
	{group: "docker", verb: "start", usage: "docker start", controller: true, desc: "Start the Docker engine"},
	{group: "docker", verb: "stop", usage: "docker stop", controller: true, desc: "Stop the Docker engine"},
	{group: "docker", verb: "restart", usage: "docker restart", controller: true, desc: "Restart the Docker engine"},
	{group: "docker", verb: "import", usage: "docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY", controller: true, desc: "Import a stopped Rust-era engine VM"},
	{group: "docker", verb: "status", usage: "docker status", controller: true, desc: "Docker engine state, socket, and counts"},
	{group: "docker", verb: "logs", usage: "docker logs [--lines N]", controller: true, desc: "Docker engine log tail"},
	{group: "k8s", verb: "status", usage: "k8s status", controller: true, desc: "K3s state and API endpoint"},
	{group: "network", verb: "status", usage: "network status", controller: true, desc: "NAT addresses, DNS, proxy, published ports"},
	{group: "dns", verb: "enable", usage: "dns enable", controller: true, desc: "Enable *.mach.local DNS"},
	{group: "dns", verb: "disable", usage: "dns disable", controller: true, desc: "Disable *.mach.local DNS"},
	{group: "dns", verb: "status", usage: "dns status", controller: true, desc: "DNS listener and host resolver state"},
	{group: "config", verb: "list", usage: "config list", controller: true, desc: "All settings"},
	{group: "config", verb: "get", usage: "config get KEY", controller: true, desc: "One setting value"},
	{group: "config", verb: "set", usage: "config set KEY VALUE", controller: true, desc: "Change a setting"},
	{group: "vm", verb: "clone", usage: "vm clone SOURCE NEW_NAME", controller: true, desc: "Copy a stopped VM"},
	{group: "vm", verb: "rename", usage: "vm rename OLD NEW", controller: true, desc: "Rename a stopped VM"},
	{group: "vm", verb: "export", usage: "vm export MACHINE ABSOLUTE_RAW_DISK", controller: true, desc: "Write a VM disk as a raw image"},
	{group: "vm", verb: "import", usage: "vm import ABSOLUTE_RAW_DISK NAME [--share-users]", controller: true, desc: "Create a VM from a raw image"},
	{group: "vm", verb: "create", usage: "vm create DISTRO [--name NAME] [--image PATH] [--cpus N] [--memory MIB] [--disk GIB] [--isolated]", controller: true, desc: "Create a VM"},
	{group: "vm", verb: "ls", usage: "vm ls [--system]", controller: true, desc: "List VMs"},
	{group: "vm", verb: "inspect", usage: "vm inspect [MACHINE]", controller: true, desc: "Show one VM"},
	{group: "vm", verb: "start", usage: "vm start [MACHINE]", controller: true, desc: "Start a VM"},
	{group: "vm", verb: "stop", usage: "vm stop [MACHINE]", controller: true, desc: "Stop a VM"},
	{group: "vm", verb: "restart", usage: "vm restart [MACHINE]", controller: true, desc: "Restart a VM"},
	{group: "vm", verb: "rm", usage: "vm rm MACHINE [--force]", controller: true, desc: "Delete a VM"},
	{group: "vm", verb: "logs", usage: "vm logs [MACHINE] [--console] [--previous | --follow]", controller: true, desc: "Worker or console log"},
	{group: "vm", verb: "default", usage: "vm default [MACHINE]", controller: true, desc: "Show or set the default VM"},
	{group: "vm", verb: "run", usage: "vm run --rm DISTRO -- COMMAND", desc: "Run a command in a disposable VM"},
	{group: "vm", verb: "upload", usage: "vm upload MACHINE ABSOLUTE_GUEST_PATH", desc: "Copy stdin to a guest file"},
	{group: "vm", verb: "download", usage: "vm download MACHINE ABSOLUTE_GUEST_PATH", desc: "Copy a guest file to stdout"},
	{group: "completion", verb: "bash", usage: "completion bash|fish|zsh", desc: "Shell completion script"},
	{group: "completion", verb: "fish"},
	{group: "completion", verb: "zsh"},
	{group: "version", usage: "version", desc: "Print the machctl version"},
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
