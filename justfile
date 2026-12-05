set shell := ["bash", "-euo", "pipefail", "-c"]
set positional-arguments := true

# Show the available project commands.
default: list

list:
    @just --list

# Build and ad-hoc sign the debug binary.
build:
    cargo build
    codesign --force --entitlements entitlements.plist --sign - target/debug/mach

# Format the Rust workspace.
fmt:
    cargo fmt --all

# Validate repository metadata and type-check the current implementation.
check: agent-check
    cargo check --workspace --locked

# Run unit and documentation tests.
test:
    cargo test --workspace --locked

# Generate protobuf bindings and test the staged Go implementation.
go-check:
    nix develop --command buf lint
    nix develop --command buf generate
    nix develop --command go test ./...
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_check_go_release_archive.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_homebrew_go.py
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest scripts/test_port_perf_extra.py
    ./scripts/test_stage_go_install.sh
    git diff --exit-code -- internal/gen

# Evaluate and build every Nix flake check.
nix-check:
    nix flake check

# Run the live CLI primitive suite.
test-cli:
    ./tests/test_cli_primitives.sh

# Run the full live virtualization suite.
test-live:
    ./tests/test_real_deal.sh

# Run staged Go VM smoke checks on Apple Silicon macOS.
test-go-live:
    ./tests/test_go_vm.sh

# Run the first signed Go VM pass with no /Users share, Rosetta, or vmnet probes.
test-go-live-isolated:
    MACH_GO_ISOLATED_ONLY=1 ./tests/test_go_vm.sh

# Exercise SSH-to-Virtio bootstrap with a task-owned Rust-like Debian fixture.
test-go-legacy-bootstrap:
    ./tests/test_go_legacy_bootstrap.sh

# Prove machctl dns enable/disable and mach.local resolution (needs a terminal for sudo).
test-go-resolver-live:
    ./tests/test_go_resolver_live.sh

# Install the rendered Go formula keg-only in a throwaway tap and exercise it.
test-go-package-install:
    ./tests/test_go_package_install_live.sh

# Verify Go migration and rollback on a cloned Rust VM disk.
test-go-migration machine-directory:
    ./tests/test_go_migration.sh "$1"

# Build, sign, install, and package Mach locally.
install:
    ./install.sh

# Go release: rewrites Formula/Casks definitions; for the release workflow only.
release-go:
    ./install.sh --go

# Package a release candidate using the signed install pipeline.
package: install

# Build a signed Go archive without installing or changing release metadata.
package-go output-directory="dist":
    ./scripts/package_go.sh "$1"

# Verify that an archive contains the complete Go product layout.
verify-go-package archive:
    PYTHONDONTWRITEBYTECODE=1 python3 scripts/check_go_release_archive.py "$1"

# Materialize a verified Go archive beneath an absolute temporary DESTDIR.
install-go-staged archive destination:
    ./scripts/stage_go_install.sh "$1" "$2"

# Check canonical version metadata for drift.
version-check:
    python3 scripts/version.py check

# Set and synchronize the next product version.
version-set version:
    python3 scripts/version.py set "$1"
    cargo check --workspace
    python3 scripts/version.py check

# Validate portable agent instructions, adapters, and skills.
agent-check: version-check
    python3 scripts/validate_agent_workflow.py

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

# Remove Cargo build outputs.
clean:
    cargo clean
