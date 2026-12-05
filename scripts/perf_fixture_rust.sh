#!/usr/bin/env bash
# Disposable Rust (v0.15.0) benchmark VM inside a private MACH_HOME.
#
#   perf_fixture_rust.sh up   ROOT NAME   create + start + wait for SSH; print `machctl inspect --json` on stdout
#   perf_fixture_rust.sh down ROOT NAME   stop everything the root spawned and delete the VM; ROOT stays for the caller
#
# Everything except the final JSON goes to stderr. Never touches ~/.mach.
#
# Global side effects of the Rust CLI, and how this script neutralizes them (source references are to crates/mach-cli/src):
#   - Background daemon (commands/daemon.rs: DNS :5354, proxy :28080/:80/:443, host bridge 0.0.0.0:32222 are hardcoded;
#     config ports are ignored). `start`, `docker start` call ensure_daemon_running(), which only checks that
#     run/daemon.pid names a live pid. We pre-seed that file with a task-owned placeholder process, so no daemon spawns.
#   - /etc/resolver, Docker context, TLS trust, ~/.ssh/config managed block: only `dns`, `docker`, `tls`, `ssh` commands
#     touch them; this script never runs those. create/start only read ~/.ssh/*.pub for cloud-init.
#   - Menu worker (commands/menu_cmd.rs): spawned per MACH_HOME by almost every command. We let it run (a second status
#     item appears) and stop exactly the processes whose argv basename is mach/machctl and whose environment has
#     MACH_HOME=ROOT. Its "Quit" menu item is global (kills every VM and docker tunnel); nobody should click it.
#   - mDNS: `start` spawns a detached `dns-sd -P NAME ... NAME.mach.local IP`; down kills it by exact argv.
#   - `machctl stop`/`delete` on the last running machine SIGTERMs EVERY ssh whose argv contains
#     "docker.sock:/var/run/docker.sock" (commands/stop.rs terminate_docker_ssh_tunnel(None)), i.e. the user's real
#     Docker tunnel. down therefore never calls them; it kills our verified processes and removes the machine dir.
#   - VM discovery is `ps` substring matching on "run-vm ... --name NAME" (commands/mod.rs), so up refuses a NAME
#     that already appears in any process list entry.
#   - SSH_AUTH_SOCK is dropped so Mach does not forward the user's agent (-A) into the benchmark guest.
#   - Images download into ROOT/cache.
#
# Environment: MACH_BIN_DIR (default /opt/homebrew/bin).
set -euo pipefail

bin_dir=${MACH_BIN_DIR:-/opt/homebrew/bin}
guard_marker=perf-fixture-guard
marker_file=.perf-fixture

log() { printf 'perf-fixture: %s\n' "$*" >&2; }
die() { log "error: $*"; exit 1; }

usage() {
    cat >&2 <<'EOF'
Usage: perf_fixture_rust.sh up ROOT NAME
       perf_fixture_rust.sh down ROOT NAME

up    create ROOT (must not exist, never ~/.mach), write a confined config, create and start a debian
      VM (2 CPUs, 2048 MiB, 20 GiB), wait for `mach -m NAME true`, print `machctl inspect NAME --json`.
down  stop and delete the VM and every process this root spawned. ROOT is left for the caller to remove.
EOF
}

# Run a command with a wall-clock limit (macOS has no timeout(1)).
run_limited() {
    local seconds=$1; shift
    /usr/bin/perl -e 'alarm shift; exec @ARGV or die "exec: $!\n"' "$seconds" "$@"
}

validate_name() {
    [[ $1 =~ ^[a-z][a-z0-9-]{2,31}$ ]] || die "NAME must match ^[a-z][a-z0-9-]{2,31}\$"
    case $1 in mach-system|mach-docker|mach-k8s|mach-kubernetes) die "NAME is a protected infrastructure name" ;; esac
}

# Sets ROOT to an absolute, symlink-resolved path that is not (and does not contain) the user's ~/.mach.
resolve_root() {
    local input=$1 parent resolved real_mach
    [[ $input = /* ]] || die "ROOT must be an absolute path"
    [[ $input =~ ^[A-Za-z0-9._/+@=,:-]+$ ]] || die "ROOT may only contain [A-Za-z0-9._/+@=,:-]"
    [[ $input != *..* ]] || die "ROOT must not contain '..'"
    input=${input%/}
    [[ -n $input ]] || die "ROOT must not be /"
    parent=$(dirname "$input")
    [[ -d $parent ]] || die "parent of ROOT does not exist: $parent"
    resolved="$(cd "$parent" && pwd -P)/$(basename "$input")"
    real_mach=$(cd "$HOME/.mach" 2>/dev/null && pwd -P || true)
    for protected in "$HOME/.mach" "$real_mach"; do
        [[ -n $protected ]] || continue
        case "$resolved/" in
            "$protected"/*) die "refusing ROOT inside the real Mach state: $protected" ;;
        esac
        case "$protected/" in
            "$resolved"/*) die "refusing ROOT that contains the real Mach state: $protected" ;;
        esac
    done
    ROOT=$resolved
}

# Print PIDs of processes spawned by this root. Matching is by argv basename AND a root-specific marker:
#   mach/machctl with MACH_HOME=ROOT in their environment (menu worker, VMM, daemon, CLI), a run-vm with our disk path,
#   our perl guard, ssh tunnels to ROOT/run/docker.sock, and our dns-sd registration. Never by bare name.
owned_pids() {
    ps -axwwE -o pid=,command= | F_ROOT=$ROOT F_NAME=$NAME F_GUARD=$guard_marker F_SKIP="$$ $PPID" awk '
        function tok(s,   i, e) {
            i = index($0, s)
            if (i == 0) return 0
            e = i + length(s)
            return (e > length($0) || substr($0, e, 1) == " ")
        }
        BEGIN {
            root = ENVIRON["F_ROOT"]; name = ENVIRON["F_NAME"]; guard = ENVIRON["F_GUARD"]
            n = split(ENVIRON["F_SKIP"], skip, " ")
            for (i = 1; i <= n; i++) skipped[skip[i]] = 1
        }
        {
            if ($1 in skipped) next
            m = split($2, parts, "/"); base = parts[m]
            hit = 0
            if ((base == "mach" || base == "machctl") && tok(" MACH_HOME=" root)) hit = 1
            if ((base == "mach" || base == "machctl") && index($0, " run-vm ") && index($0, " --disk " root "/machines/" name "/disk.raw ")) hit = 1
            if (base == "perl" && tok(" " guard " " root)) hit = 1
            if (base == "ssh" && index($0, " -L " root "/run/docker.sock:")) hit = 1
            if (base == "dns-sd" && index($0, " -P " name " _workstation._tcp local 22 " name ".mach.local ")) hit = 1
            if (hit) print $1
        }'
}

stop_owned() {
    local i sig pids
    for i in 1 2 3 4 5 6 7 8 9 10 11 12; do
        pids=$(owned_pids | tr '\n' ' ')
        [[ -n ${pids// } ]] || return 0
        sig=""
        if [[ $i -eq 1 ]]; then sig=TERM; elif [[ $i -ge 8 ]]; then sig=KILL; fi
        if [[ -n $sig ]]; then
            log "SIG$sig -> $pids"
            # shellcheck disable=SC2086 # PIDs are space separated integers from awk.
            kill -$sig $pids 2>/dev/null || true
        fi
        sleep 1
    done
    pids=$(owned_pids | tr '\n' ' ')
    [[ -z ${pids// } ]] || die "processes still alive after SIGKILL: $pids"
}

write_config() {
    cat > "$ROOT/config.yaml" <<EOF
default_distro: debian
default_cpus: 2
default_memory_mib: 2048
system_memory_mib: 4096
default_disk_gib: 20
rosetta: true
network:
  nat: true
  dns_port: 25354
  domain: mach.local
  host_bridge_port: 32322
docker:
  enabled: false
  socket_path: $ROOT/run/docker.sock
  system_symlink: false
  was_running: false
k8s:
  port: 26543
  was_running: false
log_level: info
data_dir: $ROOT
machines_dir: $ROOT/machines
socket_path: $ROOT/run/mach.sock
EOF
}

start_guard() {
    # Placeholder "daemon": ensure_daemon_running() sees a live run/daemon.pid and spawns nothing that binds :5354/:28080/:32222.
    # perl is an Apple platform binary (environment hidden from ps), so ownership rests on the argv marker carrying ROOT.
    /usr/bin/perl -e 'sleep 2592000' "$guard_marker" "$ROOT" </dev/null >/dev/null 2>&1 &
    local pid=$!
    disown "$pid" 2>/dev/null || true
    printf '%s\n' "$pid" > "$ROOT/run/daemon.pid"
    printf '%s\n' "$pid" > "$ROOT/run/guard.pid"
}

teardown() {
    stop_owned
    # Anything the CLI recorded that survived verification is not ours; report instead of killing.
    local pidfile pid
    for pidfile in "$ROOT/run/menu.pid" "$ROOT/run/daemon.pid"; do
        [[ -f $pidfile ]] || continue
        pid=$(tr -dc '0-9' < "$pidfile" || true)
        if [[ -n $pid ]] && kill -0 "$pid" 2>/dev/null; then
            log "warning: $pidfile names live pid $pid that is not owned by this root; left alone"
        fi
    done
    if [[ -d $ROOT/machines/$NAME && ! -L $ROOT/machines/$NAME ]]; then
        rm -rf -- "$ROOT/machines/${NAME:?}"
        log "deleted $ROOT/machines/$NAME"
    fi
    rm -f -- "$ROOT/run/menu.pid" "$ROOT/run/daemon.pid" "$ROOT/run/guard.pid" "$ROOT/run/docker.sock"
    if [[ -f $ROOT/config.yaml ]]; then
        grep -v "^default_machine: " "$ROOT/config.yaml" > "$ROOT/config.yaml.tmp" || true
        mv -f -- "$ROOT/config.yaml.tmp" "$ROOT/config.yaml"
    fi
}

# shellcheck disable=SC2329 # invoked via trap.
on_up_exit() {
    if [[ $up_ok -ne 1 ]]; then
        log "up failed; tearing down (ROOT kept for logs: $ROOT/logs, $ROOT/machines/$NAME/vm.log)"
        teardown || true
    fi
}

cmd_up() {
    [[ ! -e $ROOT && ! -L $ROOT ]] || die "ROOT already exists: $ROOT (run 'down', remove it, then retry)"
    [[ -x $bin_dir/mach && -x $bin_dir/machctl ]] || die "mach/machctl not found in $bin_dir"
    if ps -axwwo command= | grep -F -- "--name $NAME" | grep -F -e ' run-vm ' >/dev/null; then
        die "a running VMM already matches '--name $NAME'; pick a more distinctive NAME"
    fi
    log "using $("$bin_dir/machctl" --version 2>&1 | head -1)"

    mkdir -m 700 -- "$ROOT"
    printf 'name=%s\ncreated=%s\n' "$NAME" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$ROOT/$marker_file"
    mkdir -m 700 -- "$ROOT/run" "$ROOT/logs" "$ROOT/machines" "$ROOT/ssh" "$ROOT/cache"
    write_config

    export MACH_HOME=$ROOT LC_ALL=C
    unset SSH_AUTH_SOCK

    up_ok=0
    trap on_up_exit EXIT

    start_guard
    log "creating $NAME (log: $ROOT/logs/fixture-up.log)"
    {
        run_limited 3600 "$bin_dir/machctl" create debian "$NAME" --cpus 2 --memory 2048 --disk 20
        run_limited 600 "$bin_dir/machctl" start "$NAME"
    } >> "$ROOT/logs/fixture-up.log" 2>&1 || {
        tail -n 20 "$ROOT/logs/fixture-up.log" >&2 || true
        die "create/start failed"
    }

    local i
    for i in $(seq 1 60); do
        if run_limited 30 "$bin_dir/mach" -m "$NAME" true >/dev/null 2>&1; then
            up_ok=1
            run_limited 60 "$bin_dir/machctl" inspect "$NAME" --json
            return 0
        fi
        sleep 2
    done
    die "mach -m $NAME true did not succeed within ~2 minutes"
}

cmd_down() {
    if [[ -d $ROOT ]]; then
        [[ -f $ROOT/$marker_file ]] || die "$ROOT has no $marker_file marker; refusing to touch it"
    else
        log "ROOT does not exist; sweeping for stray processes only"
    fi
    teardown
    log "down complete; remove $ROOT yourself when done"
}

main() {
    if [[ ${1:-} = -h || ${1:-} = --help ]]; then usage; exit 0; fi
    [[ $# -eq 3 ]] || { usage; exit 2; }
    local action=$1
    NAME=$3
    validate_name "$NAME"
    resolve_root "$2"
    case $action in
        up) cmd_up ;;
        down) cmd_down ;;
        *) usage; exit 2 ;;
    esac
}

main "$@"
