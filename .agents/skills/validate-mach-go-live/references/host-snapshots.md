# Host Snapshots

Write a baseline before the run and a post-run snapshot after cleanup, then `diff -r` them. Keep them outside the repo.

```
snap() {  # usage: snap DIR
  d=$1; mkdir -p "$d"
  shasum -a 256 /opt/homebrew/bin/mach /opt/homebrew/bin/machctl >"$d/binaries" 2>&1
  find "$HOME/.mach" -mindepth 1 -maxdepth 2 2>/dev/null | sort >"$d/mach-home-tree"
  shasum -a 256 /etc/resolver/* >"$d/resolvers" 2>&1
  scutil --dns | shasum -a 256 >"$d/scutil-dns"
  docker context ls --format '{{.Name}} {{.DockerEndpoint}}' >"$d/docker-contexts" 2>&1
  docker context show >>"$d/docker-contexts" 2>&1
  kubectl config current-context >"$d/kube-context" 2>&1
  launchctl list | awk 'tolower($0)~/mach/' >"$d/launchctl" 2>&1
  ls "$HOME/Library/LaunchAgents" | grep -i mach >"$d/launchagents" 2>&1
  ps -axo pid=,command= | awk '/[m]ach(d|ctl| menu| worker)/' >"$d/processes"
  ls "$HOME/.mach/machines" >"$d/machines" 2>&1
}
snap /private/tmp/mach-go-live-host-$(date +%s)   # baseline; repeat for post-run
```

Expected differences are process PIDs and timestamps only. Any new `com.machvm.go.controller` or `com.machvm.go.menu` job, `LaunchAgents` plist, resolver file, Docker/kube context change, or `~/.mach` change is a finding. Check a single job with `launchctl print gui/$(id -u)/<label>` (read-only).

Do not run an installed Rust-era `mach`/`machctl` while snapshotting or validating: it starts the Rust menu (`machctl menu`) and creates `~/.mach/run/menu.pid`. If a run started it, stop only that PID after checking its command line.

Adjust the binary paths if Mach is installed elsewhere (`~/.local/bin`, Homebrew).
