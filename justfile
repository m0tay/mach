set shell := ["bash", "-euo", "pipefail", "-c"]
set positional-arguments := true

# Mach is cgo-free (purego); cgo on the host breaks the linux/arm64 agent build.
export CGO_ENABLED := "0"

# Show the available project commands.
default: list

list:
    @just --list

# Build and ad-hoc sign the Go product into .build/ (machd, mach-agent, mach/machctl links).
build:
    #!/usr/bin/env bash
    set -euo pipefail
    case "$(go env GOVERSION)" in go1.27*) ;; *) echo "Go 1.27.x required (try: nix develop)" >&2; exit 1 ;; esac
    version=$(tr -d '[:space:]' < VERSION)
    flags="-X github.com/m0tay/mach/internal/version.Version=$version"
    mkdir -p .build
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -buildvcs=false -trimpath -ldflags="$flags" -o .build/machd ./cmd/mach
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath -ldflags="$flags" -o .build/mach-agent ./cmd/mach-agent
    codesign --force --timestamp=none --entitlements entitlements.plist --sign - .build/machd
    ln -sf machd .build/mach
    ln -sf machd .build/machctl

# Run a dev controller beside the installed Mach, in the foreground (private state in ~/.mach-dev).
dev-controller: build
    scripts/dev.sh controller

# Run the dev machctl against the dev controller, e.g. `just dev vm create debian`.
dev *ARGS:
    scripts/dev.sh machctl "$@"

# Enter a dev VM through the dev portal, e.g. `just dev-mach -m debian uname -a`.
dev-mach *ARGS:
    scripts/dev.sh mach "$@"

# Format Go and protobuf sources.
fmt:
    go fmt ./...
    nix develop --command buf format -w

# Validate repository metadata and type-check the Go implementation.
check: agent-check
    nix develop --command buf lint
    go vet ./...
    go build ./...
    GOOS=linux GOARCH=arm64 go build -o /dev/null ./cmd/mach-agent

# Run unit and example tests (short TMPDIR keeps Unix-socket paths under the sun_path limit).
test:
    scripts/guarded.sh go test ./...

coverage:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p coverage
    TMPDIR=/private/tmp/mg CGO_ENABLED=0 scripts/guarded.sh go test ./... -coverprofile=coverage/unit.raw.out
    python3 scripts/coverage.py coverage/unit.raw.out --output coverage/unit.out --thresholds coverage/thresholds.json

coverage-html:
    mkdir -p coverage
    python3 scripts/coverage.py coverage/unit.raw.out --output coverage/unit.out --html coverage/report.html --thresholds coverage/thresholds.json

coverage-all:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p coverage
    if [[ -z "${GOCOVERDIR:-}" ]]; then
        echo "No e2e coverage data found (GOCOVERDIR is unset)."
        exit 0
    fi
    dirs=$(IFS=,; echo "${GOCOVERDIR//:/,}")
    if [[ ! -d "${GOCOVERDIR%%:*}" ]]; then
        echo "No e2e coverage data found."
        exit 0
    fi
    go tool covdata textfmt -i="$dirs" -o=coverage/e2e.raw.out
    inputs=()
    [[ -f coverage/unit.raw.out ]] && inputs+=(coverage/unit.raw.out)
    inputs+=(coverage/e2e.raw.out)
    python3 scripts/coverage.py --merge-output coverage/all.raw.out --merge-inputs "${inputs[@]}"
    python3 scripts/coverage.py coverage/all.raw.out --include-excluded --report-only

test-e2e *ARGS:
    GOCOVERDIR=/private/tmp/mg/e2e-cover MACH_E2E=1 scripts/guarded.sh go test -tags e2e -timeout 90m -p 1 ./tests/e2e/... {{ARGS}}
    @echo "E2E coverage data: /private/tmp/mg/e2e-cover"

test-e2e-one PATTERN:
    GOCOVERDIR=/private/tmp/mg/e2e-cover MACH_E2E=1 scripts/guarded.sh go test -tags e2e -timeout 90m -p 1 ./tests/e2e/... -run '{{PATTERN}}'
    @echo "E2E coverage data: /private/tmp/mg/e2e-cover"

test-guest:
    just test-e2e-one TestGuestUnits

# Check a snapshot taken with `scripts/machine_guard.py snapshot FILE`.
guard-verify FILE:
    python3 scripts/machine_guard.py verify "{{FILE}}"

# Generate protobuf bindings and test the Go implementation and release scripts.
go-check:
    nix develop --command buf lint
    nix develop --command buf generate
    scripts/guarded.sh nix develop --command go test ./...
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_check_go_release_archive.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_port_perf_extra.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_machine_guard.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_pin_guest_image.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_coverage.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_validate_user_skill.py
    ./scripts/test_stage_go_install.sh
    git diff --exit-code -- internal/gen

# Evaluate and build every Nix flake check.
nix-check:
    nix flake check

# Run the live CLI primitive suite.
test-cli:
    ./tests/test_cli_primitives.sh

# Exercise stopped-disk export/import and identity preservation on a live VM.
test-go-export-import-live:
    ./tests/test_go_export_import_live.sh

# Run the full live virtualization suite.
test-live:
    ./tests/test_go_vm.sh

# Alias of test-live, kept for one release.
test-go-live: test-live

# Run the first signed Go VM pass with no /Users share, Rosetta, or vmnet probes.
test-go-live-isolated:
    MACH_GO_ISOLATED_ONLY=1 ./tests/test_go_vm.sh

# Reproduce first-boot races by starting several fresh VMs together.
test-go-concurrent-boot-live:
    ./tests/test_go_concurrent_boot_live.sh

# Exercise SSH-to-Virtio bootstrap with a task-owned legacy Debian fixture.
test-go-legacy-bootstrap:
    ./tests/test_go_legacy_bootstrap.sh

# Prove machctl dns enable/disable and mach.local resolution (needs a terminal for sudo).
test-go-resolver-live:
    ./tests/test_go_resolver_live.sh

# Prove a VM start waits out an orphaned worker's disk lease after a SIGKILLed controller.
test-go-lease-live:
    ./tests/test_go_lease_recovery_live.sh

# Upgrade a private controller from MACH_UPGRADE_FROM (default v0.18.0) while a VM runs.
test-go-upgrade-live:
    ./tests/test_go_upgrade_live.sh

# Provision Docker and K3s from scratch in private state (downloads Docker and K3s).
test-go-fresh-engine-live:
    ./tests/test_go_fresh_engine_live.sh

# Prove container.mach.local DNS and clusters through Mach (needs a terminal for sudo).
test-go-apple-container-live:
    ./tests/test_go_apple_container_live.sh

# Verify Go migration and rollback on a cloned legacy VM disk.
test-go-migration machine-directory:
    ./tests/test_go_migration.sh "$1"

# Build the signed archive, then stage it under ~/.local (never launchd or ~/.mach).
install:
    #!/usr/bin/env bash
    set -euo pipefail
    prefix="${MACH_PREFIX:-$HOME/.local}"
    version=$(tr -d '[:space:]' < VERSION)
    work=$(mktemp -d "${TMPDIR:-/tmp}/mach-install.XXXXXX")
    trap 'rm -rf "$work"' EXIT
    work=$(cd "$work" && pwd -P)
    TMPDIR="$work" ./scripts/package_go.sh "$work/out"
    archive="$work/out/mach-$version-aarch64-apple-darwin.tar.gz"
    TMPDIR="$work" ./scripts/stage_go_install.sh "$archive" "$work/stage"
    libexec="$prefix/libexec/mach"
    mkdir -p "$prefix/libexec" "$prefix/bin" "$prefix/share/man/man1"
    rm -rf "$libexec.new"
    cp -R "$work/stage" "$libexec.new"
    rm -rf "$libexec"
    mv "$libexec.new" "$libexec"
    ln -sf "$libexec/bin/mach" "$prefix/bin/mach"
    ln -sf "$libexec/bin/machctl" "$prefix/bin/machctl"
    cp man/man1/mach.1 man/man1/machctl.1 "$prefix/share/man/man1/"
    echo "Installed mach v$version to $libexec"
    echo "Links: $prefix/bin/mach, $prefix/bin/machctl (ensure $prefix/bin is in PATH)"
    existing=$(command -v mach || true)
    if [[ -n $existing && $existing != "$prefix/bin/mach" ]]; then
        echo "Note: 'mach' on PATH resolves to $existing; an earlier PATH entry wins."
    fi
    # nix-darwin is the canonical install; a second copy talks to the same
    # launchd controller and can skew versions against it.
    for candidate in $(type -ap mach 2>/dev/null); do
        resolved=$(readlink -f "$candidate" 2>/dev/null || echo "$candidate")
        if [[ $resolved == /nix/store/* ]]; then
            echo "Warning: a nix-darwin mach is installed ($candidate). The canonical install is nix-darwin;"
            echo "  this development copy in $prefix shares its controller. Remove it with: rm -r $libexec $prefix/bin/mach $prefix/bin/machctl"
            break
        fi
    done

# Release: build and verify the archive without installing; for the release workflow only.
release:
    ./install.sh

# Alias of release, kept for one release.
release-go: release

# Build a signed release archive without installing or changing release metadata.
package output-directory="dist":
    ./scripts/package_go.sh "$1"

# Alias of package, kept for one release.
package-go output-directory="dist": (package output-directory)

# Verify that an archive contains the complete Go product layout.
verify-go-package archive:
    PYTHONDONTWRITEBYTECODE=1 python3 scripts/check_go_release_archive.py "$1"

# Materialize a verified Go archive beneath an absolute temporary DESTDIR.
install-go-staged archive destination:
    ./scripts/stage_go_install.sh "$1" "$2"

# Build and publish the prebuilt NixOS guest image in CI (nixos-image-YYYYMMDD).
nixos-image release:
    gh workflow run nixos-image.yml --ref main -f release={{release}}

# Pin a published NixOS guest image as the `vm create nixos` default.
nixos-image-pin release:
    python3 scripts/pin_guest_image.py nixos {{release}}

# Build and publish the prebuilt Arch Linux ARM guest image in CI (arch-image-YYYYMMDD).
arch-image release:
    gh workflow run arch-image.yml --ref main -f release={{release}}

# Pin a published Arch Linux ARM guest image as the `vm create arch` default.
arch-image-pin release:
    python3 scripts/pin_guest_image.py arch {{release}}

# Check canonical version metadata for drift.
version-check:
    python3 scripts/version.py check

# Set and synchronize the next product version.
version-set version:
    python3 scripts/version.py set "$1"
    python3 scripts/version.py check

# Validate portable agent instructions, adapters, and skills, including the
# shipped machctl user skill against `machctl help`.
agent-check: version-check
    python3 scripts/validate_agent_workflow.py
    PYTHONDONTWRITEBYTECODE=1 python3 scripts/validate_user_skill.py

# Run a supported coding agent in a clone-mode Docker Sandbox.
agent agent:
    #!/usr/bin/env bash
    set -euo pipefail
    case "$1" in
        codex|claude) ;;
        *) echo "agent must be codex or claude" >&2; exit 2 ;;
    esac
    sbx run --clone --name "mach-$1" "$1" .

# Run Codex in the clone-mode sandbox by default, or directly on the host.
agent-codex mode="sandbox":
    #!/usr/bin/env bash
    set -euo pipefail
    case "$1" in
        sandbox) exec sbx run --clone --name mach-codex codex . ;;
        host)
            if [[ -n ${SANDBOX_NAME:-} || -d /run/sandbox/source ]]; then
                echo "Run 'just agent-codex host' from a terminal on the host." >&2
                exit 2
            fi
            exec codex
            ;;
        *) echo "Usage: just agent-codex [sandbox|host]" >&2; exit 2 ;;
    esac

agent-claude: (agent "claude")

# Remove only the selected named agent sandbox.
agent-rm agent:
    #!/usr/bin/env bash
    set -euo pipefail
    case "$1" in
        codex|claude) ;;
        *) echo "agent must be codex or claude" >&2; exit 2 ;;
    esac
    sbx rm "mach-$1"

# Remove local build outputs (dist/ is left alone).
clean:
    rm -rf .build
