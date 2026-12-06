# Debugging Mach

Mach writes structured JSON-lines logs under `<state root>/logs` (normally
`~/.mach/logs`): `machd.log`, `client.log`, rotated `.1`…`.5` files, and
`machd.stderr.log` for launchd stderr and crash output.

Set `MACH_LOG_LEVEL=debug` for clients. For the controller, set it in the
launchd environment (or the Nix module's `programs.mach.environment`) and
restart the controller with `machctl system restart`.

Every invocation has a request ID. Follow it across client, dashboard and
controller with:

    machctl system logs --file controller --request ID --follow

Use `machctl system logs --file client --lines 200 --since 10m`; add
`--level`, `--json`, or `--follow` as needed. `machctl system bundle` writes a
sanitized `.tar.gz` containing logs, recent run logs, config, diagnostic
command output, and host version information. It never includes disks, keys,
SSH state, kubeconfigs, or certificates.

After a controller crash, read `machd.stderr.log`; Go panics and fatal runtime
errors may be there even when the structured controller log ends abruptly.
