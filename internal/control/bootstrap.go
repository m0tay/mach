package control

import (
	"context"
	"fmt"
	"os"
	"regexp"

	"github.com/m0tay/mach/internal/sshclient"
)

const legacyAgentService = `[Unit]
Description=Mach guest agent bootstrap
DefaultDependencies=no
After=local-fs.target
Conflicts=shutdown.target
Before=shutdown.target

[Service]
ExecStart=/usr/local/bin/mach-agent --machine-id %s --user %s
Restart=on-failure

[Install]
WantedBy=multi-user.target
`

var machineIdentity = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

type bootstrapSSH interface {
	WriteFile(context.Context, sshclient.TrustMode, string, []byte, os.FileMode) error
	RunScript(context.Context, sshclient.TrustMode, []byte) ([]byte, error)
}

func bootstrapLegacyAgent(ctx context.Context, root string, client bootstrapSSH, id string, agent []byte, identity guestIdentity) error {
	if _, err := client.RunScript(ctx, sshclient.TrustNew, []byte("true\n")); err != nil {
		return fmt.Errorf("probe legacy guest SSH: %w", err)
	}
	if err := blockMigrationRollback(root, "Legacy guest agent bootstrap"); err != nil {
		return fmt.Errorf("block rollback before legacy guest mutation: %w", err)
	}
	return installLegacyAgent(ctx, client, id, agent, identity, sshclient.TrustPinned)
}

func installLegacyAgent(ctx context.Context, client bootstrapSSH, id string, agent []byte, identity guestIdentity, trust sshclient.TrustMode) error {
	if !machineIdentity.MatchString(id) || !guestUserName.MatchString(identity.name) || identity.name == "root" || identity.uid == 0 || identity.gid == 0 {
		return fmt.Errorf("invalid legacy guest identity")
	}
	if len(agent) == 0 || len(agent) > 32<<20 {
		return fmt.Errorf("invalid legacy guest agent payload")
	}
	prepare := fmt.Sprintf(`
getent group %[1]d >/dev/null || groupadd --gid %[1]d mach-host-%[1]d
if ! id %[3]s >/dev/null 2>&1; then
    useradd --create-home --no-user-group --uid %[2]d --gid %[1]d --shell /bin/bash -- %[3]s
fi
test "$(id -u %[3]s)" = %[2]d
test "$(id -g %[3]s)" = %[1]d
mkdir -p /usr/local/bin /etc/systemd/system
`, identity.gid, identity.uid, identity.name)
	if _, err := client.RunScript(ctx, trust, []byte(prepare)); err != nil {
		return fmt.Errorf("prepare legacy guest identity: %w", err)
	}
	if err := client.WriteFile(ctx, sshclient.TrustPinned, "/usr/local/bin/mach-agent", agent, 0o755); err != nil {
		return fmt.Errorf("install legacy guest agent: %w", err)
	}
	unit := fmt.Sprintf(legacyAgentService, id, identity.name)
	if err := client.WriteFile(ctx, sshclient.TrustPinned, "/etc/systemd/system/mach-agent.service", []byte(unit), 0o644); err != nil {
		return fmt.Errorf("install legacy guest service: %w", err)
	}
	start := []byte(`systemctl daemon-reload
systemctl enable mach-agent.service
systemctl restart mach-agent.service
systemctl is-active --quiet mach-agent.service
`)
	if _, err := client.RunScript(ctx, sshclient.TrustPinned, start); err != nil {
		return fmt.Errorf("start legacy guest agent: %w", err)
	}
	return nil
}

func legacyBootstrapUnit(id, user string) ([]byte, error) {
	if !machineIdentity.MatchString(id) || !guestUserName.MatchString(user) || user == "root" {
		return nil, fmt.Errorf("invalid legacy bootstrap service identity")
	}
	return []byte(fmt.Sprintf(legacyAgentService, id, user)), nil
}
