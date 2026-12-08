# Mach TUI overhaul plan

## Coordinator review (2026-12-08)

Approved for implementation. Notes for task agents: the header shows the real controller version (the mocks' `0.22.0` is illustrative); the wide-layout ASCII sketch is approximate, and the Task 2 rectangle tests are authoritative; the `EngineLogs` RPC is an approved internal `v1alpha1` addition.

## Scope and decisions

This plan replaces the presentation and orchestration of the no-argument `machctl` dashboard. It does not change the `mach` portal contract, move administration out of `machctl`, touch the menu bar app, migrate state, or claim live correctness from unit tests. The dashboard remains an alternate-screen Bubble Tea application and uses the controller as the owner of VM, network, engine, DNS, system, and event state.

The overhaul keeps the useful parts that already exist: the generic `Resource` adapters, ANSI-safe table sizing, per-view selection, `:` lexer/completion/history, background `machctl` jobs, Docker/Kubernetes workload views, and `tea.ExecProcess` handoff for interactive shells. The primary navigation becomes VMs, Networks, Engines, System/DNS, and Events; the current Containers, Images, Pods, Deployments, Services, Nodes, and Config views remain reachable from the navigation rail and `:` palette rather than being discarded.

One controller gap must be closed. `EngineService.DockerLogs` exposes the Docker journal, but there is no controller-owned way to read K3s logs. Add a generic, unary `EngineLogs(name, lines)` RPC, implement only the whitelisted `docker` and `k3s` systemd units inside the controller, and retain `DockerLogs` by delegating to the generic implementation. Do not have the TUI run `journalctl` through generic guest exec: service knowledge belongs in the engine subsystem. This is an internal `v1alpha1` addition, needs no state migration, and does not alter the stable `machctl docker logs` output.

## Current TUI critique

The current dashboard is functional, but it feels like a command table rather than an operations console.

- `internal/tui/tui.go` is a 1,096-line root model with roughly sixty fields. It owns modes, resource loading, VM compatibility state, process jobs, completion caches, timers, styling, layout, and rendering. That makes focus, panes, streaming, and deterministic timing difficult to add safely.
- The visible UI is one table or one full-screen text/help pane. `d` opens details as another full-screen output pane, so the user repeatedly loses list context. There is no pane focus or stable inspector.
- A two-second timer reloads the active resource forever, even when nothing changes. Controller events already exist and are a better live-update source. Conversely, ordinary VM actions execute in a background `tea.Cmd` without an operation tick, so a long start, stop, create, or clone can appear frozen.
- VM state is duplicated across `vms`, `selected`, `filter`, `showSystem`, the VM resource, and the table. Both `loadedMsg` and `resourceMsg` update overlapping paths. Tests exercise some compatibility paths that `Init` no longer uses. This invites selection and status drift.
- The backend only exposes list/start/stop/restart/delete/logs/shell. Create, clone, rename, default selection, transfers, named networks, system doctor, engine lifecycle/logs, DNS mutation/status, and the event stream are absent.
- Existing adapters are broader than the backend, but some status views are placeholders. `network` shows running NAT addresses and published Docker ports instead of `ListNetworks` helper health, definitions, and attachments. `dns` reads one config key but does not show reachability/resolver state. `system` omits doctor results and events. Docker/K3s only appear as compact header text, and K3s has no log path.
- VM logs are fetched into a finite string, preferring console output and falling back to worker output. The user cannot deliberately select worker/current-console/previous-console or follow a stream.
- Errors replace the table, discarding useful last-known state. Empty, filtered-empty, unavailable, and first-load failure states are not visually distinct. Confirmations are a one-line `y` check with little consequence context.
- `NO_COLOR` is honored, but styles re-read the process environment during every render and there is no cached terminal capability/theme. Help and hint text are hand-written separately from actual bindings, so they can drift.

The existing unit suite passes, and `go build ./...` succeeds. This establishes a clean source/test baseline only; it is not live VM evidence.

## Target experience

### Information architecture

The wide-screen navigation rail groups views as follows:

```text
COMPUTE       VMs
NETWORK       Networks, DNS
ENGINES       Engines
SYSTEM        Status, Doctor, Events, Config
WORKLOADS     Containers, Images, Pods, Deployments, Services, Nodes
```

At 80 columns, the rail collapses to a one-line primary switcher: `1 VMs`, `2 Networks`, `3 Engines`, `4 Events`, with System/DNS and workload views available through `:`. The selected resource owns the table and contextual actions. The inspector follows the selected row and is not another navigation level.

The top bar always shows Mach/controller version, controller connection, Docker and K3s state, running background-job count, and a short clock. In a no-color theme, semantic state is written as `[ok]`, `[~]`, `[off]`, or `[!]`; color is never the only signal.

### 80 x 24 layout

The normal 80-column layout uses a 49-column list, one divider, and a 30-column inspector. Borders are deliberately sparse so the data survives at this size.

```text
MACH 0.22.0  controller [ok]  docker [ok]  k3s [ok]          12:31
[1 VMs]  2 Networks  3 Engines  4 Events                    : more
NAME             STATE      DISTRO     | alpha (default)
> alpha          running    ubuntu     | state       running
  dev            stopped    debian     | address     192.0.2.4
  build          starting   alpine     | cpus        4
                                         | memory      8 GiB
                                         | disk        40 GiB
                                         | network     nat
                                         | architecture arm64
                                         |
                                         | latest event
                                         | worker.ready  12:30:58
                                         |
                                         | enter  shell
                                         | l      logs
                                         | a      all actions
                                         |
                                         |
                                         |
READY  updated just now                   | INSPECTOR  tab/h/l focus
j/k move  enter shell  a actions  / filter  : palette  ? help
```

The status line is reserved: it never causes the table to jump. During work it reads, for example, `[..=>..] starting alpha  00:04  esc cancel`, and errors remain visible until dismissed or superseded by a successful retry.

### Wide layout (120 columns and above)

```text
MACH 0.22.0  controller ●  docker ●  k3s ●     1 job                         12:31
┌─ NAVIGATION ─────┬─ VMS (3) ────────────────────────┬─ alpha ─────────────────┐
│ Compute           │ NAME       STATE    DISTRO   CPU  MEMORY IP   │ default · running                 │
│ > VMs             │ > alpha    running  ubuntu    4   8 GiB  ... │ network: nat                       │
│ Network           │   dev      stopped  debian    2   4 GiB      │ latest: worker.ready               │
│   Networks        │   build    starting alpine    6  12 GiB      │                                    │
│   DNS             │                                              │ actions                            │
│ Engines           │                                              │ enter shell  l logs  a all        │
│   Engines         │                                              │                                    │
│ System            │                                              │                                    │
│   Status          │                                              │                                    │
│   Doctor          │                                              │                                    │
│   Events          │                                              │                                    │
│ Workloads         │                                              │                                    │
│   Containers      │                                              │                                    │
│   Pods            │                                              │                                    │
└──────────────────└──────────────────────────────────────────────└──────────────────────────────────────┘
READY  event stream connected · updated 1s ago
j/k move  tab/h/l focus  enter primary  a actions  / filter  : palette  ? help
```

From 72 through 119 columns, omit the navigation rail. Below 72 columns or 18 rows, render one pane at a time: list first, `enter`/`i` opens the inspector, and `esc` returns. Below 40 columns or 10 rows, show only name/state, a one-line status, and `?:keys`; omit art, borders, secondary columns, candidate descriptions, and animation bars. The TUI is already terminal-only; if `TERM=dumb` is encountered on a TTY, use the survival layout with ASCII separators.

### Focus and navigation

Focus is explicit and visible in the pane title, never only in border color.

- `Tab` / `Shift+Tab` and `h` / `l`: next/previous visible pane. Wide screens cycle navigation, list, inspector; 80-column screens cycle list and inspector. Text-entry overlays consume these keys locally.
- `j` / `k` or arrows: move within the focused pane. `g` / `G`: first/last. `Ctrl+d` / `Ctrl+u`: half-page. Inspector and log panes use the same scrolling keys.
- `1`, `2`, `3`, `4`: VMs, Networks, Engines, Events. `R`: refresh the focused resource. `/`: live filter the list. `Esc`: close the top overlay, leave detail-only mode, or clear an applied filter, in that order. `q`: close an overlay/pane; from the base screen, quit. `Ctrl+c`: interrupt the focused running job/stream; with none focused, quit.
- `enter`: the selected row's primary action. For a running VM it opens a shell; for a non-running VM or a read-only row it focuses/opens the inspector. `i`: always focus/open the inspector. `a`: contextual action palette. `?`: help. `:`: command palette/command mode. `!`: reopen the most recent background command output.

Contextual keys are:

| View | Keys |
| --- | --- |
| VMs | `n` create, `s` start, `x` stop, `r` restart, `c` clone, `e` rename, `D` remove, `*` make default, `enter` shell, `l` log chooser, `u` upload, `d` download |
| Networks | `enter`/`i` inspect definition, helper health, and attached machines |
| Engines | `s` start Docker, `x` stop Docker, `r` restart Docker, `l` logs for selected Docker/K3s row; K3s lifecycle keys show “managed with Docker” rather than acting |
| DNS | `t` enable/disable, `R` re-probe; inspector shows enabled, address, resolver, and actual reachability separately |
| System | `d` run doctor, `l` open controller events, `R` refresh status |
| Events | `f` toggle follow, `c` clear the local display (not controller history), `/` filter kind/resource/message |
| Containers | existing `s`, `x`, `r`, `D`, `l`, `enter` shell |
| Images | existing `D` remove |
| Pods | existing `l`, `D`, `enter` shell; Deployments keep `r` rollout restart |

Unavailable actions remain visible but disabled, with the reason in the action palette and inspector. Examples: shell on a stopped VM; delete on a system VM; K3s stop; upload without an absolute guest path. This is more discoverable than silently ignoring a key.

### `:` mode, action palette, forms, and help

Preserve the current `:` grammar and shell lexer:

- A single resource or alias switches view: `:vm`, `:network`, `:events`, `:pods`.
- `:view words` switches and applies `words` as the row filter.
- A known `machctl` group executes the exact arguments as a background `machctl` process; output streams into the output pane. Quoting, completion, history, `!`, cancellation, the 5,000-line cap, and request IDs remain.
- The popup searches canonical resource names, aliases, command groups, subcommands, flags, and dynamic values. First `Tab` expands the common prefix; repeated `Tab`/`Shift+Tab` cycles. Up/down traverse history. The current usage line remains below candidates.
- Before executing a high-impact raw command (`vm rm`, `docker disable`, `system stop`, `system uninstall`, or `system migrate --rollback`), `Shell.Risk(args)` routes through the same confirmation overlay as contextual actions. Other raw commands remain literal; the TUI does not reinterpret `mach` guest commands.

`a` opens a searchable contextual action palette. It shows key, label, enabled/disabled state, and reason. Actions needing input use one reusable form overlay with field labels, inline validation, `Tab`/`Shift+Tab`, `enter` submit, and `esc` cancel. Forms cover create (distro, name, CPUs, memory, disk, network, share `/Users`, isolated), clone name, rename, upload/download host and absolute guest paths, and log source/follow. Defaults come from controller/config state; blank optional fields stay blank rather than being invented by the TUI.

Help is generated from the central keymap plus the current resource actions. At 80 columns it is a scrollable two-column overlay (“key”, “action”); at small sizes it is a single column. It includes a one-line focus explanation and a link-like hint to `:help`, but no independent hard-coded key list.

### Confirmations, failures, and empty states

- VM/container/image/pod deletion uses a modal showing the object, consequence, and target. The user must type the displayed object name (or short immutable ID where names are ambiguous); `enter` is disabled until it matches. System VMs cannot reach this modal.
- Deployment restart, DNS disable, Docker disable, system stop/uninstall, migration rollback, and overwriting a host download use a `No`-selected `y/N` confirmation. Stop/restart of an ordinary VM remains immediate and cancelable while pending.
- Forms validate before starting work. Downloads write a sibling temporary file and atomically rename only on success; an existing destination requires the overwrite confirmation. Failed or canceled transfers remove only their task-owned temporary file.
- After a refresh error, retain last-known rows and inspector data, mark them `STALE · <age>`, and show `R retry` plus a concise error. If there has never been a successful load, show a centered error panel with the gRPC status, next action, and `:system doctor`; do not show an empty table.
- “No rows”, “no filter matches”, and “service unavailable” are distinct. Core empty messages are: `No VMs yet — n creates one`, `No named networks — VMs still use NAT`, `No engine configured`, and `No events yet — listening…`. Workload views keep engine-specific recovery commands.
- Success notifications last two seconds. Warnings last five seconds. Errors persist until `esc`, retry, or a later success. Background jobs never steal focus from a form, palette, help, or another log pane.

### Art and animation inventory

There are no decorative animations outside this list.

1. **Splash/logo.** At least 64x20, show this centered static logo while the first snapshot is in flight, dismissing on the first snapshot, any key, or after 650 ms:

   ```text
    __  __    _    ____ _   _
   |  \/  |  / \  / ___| | | |
   | |\/| | / _ \| |   | |_| |
   | |  | |/ ___ \ |___|  _  |
   |_|  |_/_/   \_\____|_| |_|
   ```

   Beneath it, the only splash animation is `.  `, `.. `, `...` at 180 ms per frame. It never delays already-loaded content.

2. **Operation spinner.** Color/Unicode terminals use `⠋ ⠙ ⠹ ⠸ ⠼ ⠴ ⠦ ⠧ ⠇ ⠏` at 100 ms. ASCII/`TERM=dumb` uses `| / - \` at 120 ms. It appears in the affected row and status line for create, clone, start, stop, restart, engine lifecycle, transfers, and background commands.

3. **Indeterminate operation bar.** Long VM create/clone/start/stop/restart operations use these honest, non-percentage frames at 120 ms: `[>.....]`, `[=>....]`, `[.=>...]`, `[..=>..]`, `[...=>.]`, `[....=>]`, `[....<=]`, `[...<=.]`, `[..<=..]`, `[.<=...]`, `[<=....]`. The label and elapsed time carry the information; controller events may change `queued` to `starting` to `ready`, but the TUI never fabricates percent complete.

4. **State completion.** On completion, replace the spinner/bar with `✓ <state>` or `! <error>` for 1.5 seconds, then render the stable state. No flashing or whole-screen transition is used.

5. **VM empty art.** Only the unfiltered VM empty state, at least 60x16, adds:

   ```text
      .------.
     /  VM  /|
    +------+ |
    | off  |/
    +------+
   ```

`NO_COLOR` removes all ANSI color and style but keeps semantic text and, where supported, Unicode. `TERM=dumb` forces ASCII borders/spinner and disables splash, empty art, and motion. `MACH_TUI_REDUCE_MOTION=1` also skips the splash and freezes active work to `*` plus `[busy..]`. Layouts below 60x18 omit splash/empty art and show only the spinner in the status line. Animation commands are scheduled only while splash, an active operation, or an active follow stream needs them; idle screens schedule no animation tick.

## Architecture inside `internal/tui`

### Package shape and contracts

Keep one package and split by responsibility; subpackages would add ceremony without isolating an external dependency.

```text
internal/tui/
  backend.go          controller-neutral domain types and DashboardBackend
  resource.go         Resource/Action plus form, danger, refresh metadata
  theme.go            cached terminal capability and semantic styles
  keymap.go           one source of truth for bindings and help
  clock.go            Clock and production/test implementations
  layout.go           breakpoints and pane rectangles
  table.go            filtered selectable table only
  pane.go             scroll/follow/wrap text pane
  cmdline.go          lexer, history, view/command completion
  overlay.go          palette, help, confirmation stack
  form.go             reusable validated forms
  art.go              exact static frames above
  vmresource.go       VM rows/details/actions/forms
  core_resources.go   network, engine, DNS, system/doctor, event resources
  jobs.go             background command and streaming-pane lifecycle
  tui.go              small root model, message routing, composition
```

Retain the current small `Backend` temporarily as an internal compatibility seam while the root is replaced. Add the final `DashboardBackend`, composed from focused interfaces rather than exposing gRPC types:

```go
type DashboardBackend interface {
    MachineBackend
    NetworkBackend
    EngineBackend
    SystemBackend
    EventBackend
    TransferBackend
}
```

The focused interfaces use TUI domain structs and explicit methods: list/get/create/clone/rename/start/stop/restart/delete/default for machines; list/get for named networks; list/set-state/logs for engines; DNS status/set, system status/doctor; event watch after a sequence cursor; worker/console/previous/follow machine-log streams; upload/download; and `ShellCommand`. Streams expose `Recv` and `Close`, not generated gRPC clients. `cmd/mach` is the only layer translating between protobufs/processes/files and these types.

Do not replace the proven `Resource` abstraction. Extend it with optional capability interfaces:

- `GlobalActions() []Action` for create/doctor and other no-row actions;
- `EmptyState() EmptyState` for message/art/next action;
- `RefreshPolicy() RefreshPolicy` for event kinds and optional visible-only polling;
- `PrimaryAction(Row) string` and disabled reasons;
- richer `Action` fields for stable ID, form, danger level, availability, and an `ActionResult` (text, stream, exec, refresh request).

Existing workload resources can implement only the capabilities they need. The root never type-switches on concrete resource implementations.

### Models and message flow

The root `Model` owns only application-wide state: dimensions/theme, current resource, focus, overlay stack, notification, operation registry, event cursor/health, and child models. Navigation, table, inspector, palette/form/help/confirm, and job/log panes are independent value models with `Update` and `View`-style methods.

Message flow is one-way:

```text
key/window/backend stream
          |
          v
      root router -----> focused component state
          |
          +---- actionRequestedMsg ----> tea.Cmd/backend
          |                                  |
          |                    progress/event/done messages
          |                                  |
          +<---------------------------------+
          |
          +---- resourceInvalidatedMsg --> coalesced load --> rows/details
```

Use typed messages carrying resource ID, row ID, operation ID, and generation. A late detail/list response is ignored when its generation no longer matches. Preserve table selection by immutable row ID across refreshes. Debounce inspector RPCs by 120 ms so fast `j/k` navigation does not issue one request per row; cache detail by resource/row/revision.

Start one controller event reader at initialization with cursor zero. Each `Recv` is a blocking `tea.Cmd`; after delivering `eventMsg`, schedule the next receive. Append at most 500 session events, advance the sequence cursor, update matching operation phases, and invalidate only resources whose `RefreshPolicy` names that event kind. If the stream ends, show stale state and reconnect after 250 ms, 1 s, 2 s, then 5 s maximum, resuming after the last sequence. `OutOfRange` restarts from zero once and records a warning.

Event-backed core views do not poll. Docker/Kubernetes workload resources, whose state can change outside the controller event stream, use a visible-only two-second refresh and stop scheduling when hidden. A 30-second reconciliation load runs only while the event stream is disconnected. Manual `R` always works. Coalesce invalidations for 100 ms and allow only one in-flight load per resource.

Ordinary actions and stream/process jobs share an operation registry. Starting an operation immediately adds optimistic `queued`/`starting` state and schedules the first animation tick. Event messages refine the phase; completion replaces optimistic state with the authoritative reload. Cancellation cancels the operation context, never the application context. Interactive shells still use `tea.ExecProcess`, restoring the alternate screen and forcing a refresh afterward.

### Timers, CPU use, and deterministic tests

All time enters through:

```go
type Clock interface {
    Now() time.Time
    After(time.Duration) <-chan time.Time
}
```

Production uses a real clock. Tests use a manual clock that advances explicitly. Do not call `time.Now`, `time.After`, `time.Tick`, or `tea.Tick` directly in models/components. Completion-cache TTLs, notification expiry, splash timeout, debounce, reconnect backoff, elapsed labels, polling, and animation frames all use `Clock`.

Rendering tests run with a fixed plain theme, fixed time, fixed rows, and no goroutines. Add golden-frame tests at 80x24, 144x32, 71x17, and 39x9; compare ANSI-stripped full frames and separately assert every rendered line's display width. Add a color smoke test and a `NO_COLOR` test that rejects escape bytes. Update tests send messages directly and advance the manual clock. Stream tests use scripted `Recv` results and verify cursor resume/cancellation. Forms and destructive confirmations use table-driven pure tests. Do not use wall-clock sleeps in TUI tests.

## Implementation tasks

File ownership below is exclusive across tasks. A task may read any file but must not edit files owned by another task. Each agent uses its own worktree and task-owned `TMPDIR`/`GOCACHE`. Tasks 1 and 4 can start together; after Task 1, Tasks 2, 3, and 5 can run together; after their dependencies, Tasks 6, 7, and 8 can run together. Task 9 waits for Tasks 2, 3, 5, and 8. Task 10 waits for all prior tasks and is the only task that performs final cross-package verification. The coordinator, not a task agent, owns any later live suite.

### Task 1 — Freeze TUI contracts, theme, keymap, and clock

**Goal.** Establish the non-gRPC domain contract and shared primitives that every later task imports. Keep current exported/internal fields needed for compilation, but add the final `DashboardBackend`, stream interfaces, domain request/result structs, optional resource capabilities, richer actions/forms, cached theme/capabilities, central bindings, and injectable clock.

**Owns.** `internal/tui/backend.go`, `internal/tui/resource.go`, new `internal/tui/theme.go`, `theme_test.go`, `keymap.go`, `keymap_test.go`, `clock.go`, `clock_test.go`.

**Interfaces to create/keep.** Keep current `Backend`, `Resource`, `Column`, `Row`, `Shell`, and simple `Action.Run`/`Interactive` long enough for adapters to compile. Add `DashboardBackend` and focused embedded interfaces; `EventStream`/`TextStream`; `ActionResult`, `Field`, `Values`, `Danger`, `EmptyState`, `RefreshPolicy`; optional `GlobalActionResource`, `EmptyResource`, `RefreshingResource`, and `PrimaryActionResource`; `Shell.Risk`; `Theme`; `KeyMap`; `Clock`. Domain types must not import protobuf/grpc packages.

**Tests.** Theme semantic markers in color/plain/dumb modes; no escape bytes under `NO_COLOR`; key uniqueness within a scope; help rows generated from bindings; manual-clock ordering and cancellation; compile-time fake implementations of every backend sub-interface.

**Done.** Existing packages still compile with the compatibility interfaces, new contracts have Go documentation, no later task needs to edit these files, `go test ./internal/tui/...` and `git diff --check` pass.

### Task 2 — Build deterministic layout, table, and text-pane primitives

**Goal.** Make rendering/focus primitives pure and size-aware. Preserve ANSI-safe truncation, filtering, row-ID selection, and column priorities; add breakpoint layout rectangles, visible focus labels, inspector/log scrolling, follow, wrapping, and stale/empty/error render states.

**Owns.** `internal/tui/table.go`, `internal/tui/table_test.go`, new `internal/tui/layout.go`, `layout_test.go`, `pane.go`, `pane_test.go`.

**Interfaces to create/keep.** Keep `newTable`, row-ID-preserving `setRows`, filter/navigation behavior, and display-width guarantees. Expose package-local `layoutFor(width,height)`, `tableModel`, and `textPane`; accept `Theme` rather than reading environment variables.

**Tests.** Exact breakpoint rectangles at 144x32, 120x24, 80x24, 71x17, and 39x9; priority-column dropping; Unicode/ANSI width; row retention after reorder/filter; focused/unfocused titles; text wrap/follow behavior; stale data vs first-load error vs no rows vs no matches. No test sleeps.

**Done.** Every render stays within its rectangle, the 80x24 layout reserves header/status/help lines, and `go test ./internal/tui/...` plus `git diff --check` pass. Depends on Task 1; can run parallel with Tasks 3 and 5.

### Task 3 — Implement overlays, forms, command/action palettes, help, and art

**Goal.** Turn the existing `:` engine into the shared overlay system without losing exact shell parsing/history/completion. Add contextual action search, validated forms, risk confirmations, generated help, and only the specified art/animation frames.

**Owns.** `internal/tui/cmdline.go`, `internal/tui/cmdline_test.go`, new `internal/tui/overlay.go`, `overlay_test.go`, `form.go`, `form_test.go`, `help.go`, `help_test.go`, `art.go`, `art_test.go`.

**Interfaces to create/keep.** Keep `splitWords`, prompt history, common-prefix then cycle completion, aliases, view filters, completion descriptions, and draft restoration. Create a package-local overlay stack with palette/help/form/confirm models. Forms consume Task 1 `Field`/`Values`; confirmation supports typed target and default-No modes. Art exports no mutable global state and selects frames from capability/reduced-motion input.

**Tests.** Preserve all current lexer/completion/history cases; action disabled reasons; field focus and validation; exact typed confirmation; raw-command `Shell.Risk`; help derived from keymap/resource actions; exact frame arrays and 650 ms splash dismissal using the manual clock; small/dumb/reduced-motion suppression.

**Done.** No overlay has a private copy of global keys, destructive submit cannot bypass validation, all states render at 39x9 without panic, and focused tests plus `git diff --check` pass. Depends on Task 1; can run parallel with Tasks 2 and 5.

### Task 4 — Add controller-owned Docker/K3s engine logs

**Goal.** Close the only controller API gap required by the target domain while keeping public Docker behavior compatible.

**Owns.** `api/mach/control/v1alpha1/control.proto`, generated `internal/gen/mach/control/v1alpha1/control.pb.go` and `control_grpc.pb.go`, `internal/control/docker_guest.go`, `internal/control/docker_guest_test.go`, new `internal/control/engine_logs.go`, `engine_logs_test.go`.

**Interfaces to create/keep.** Add unary `EngineLogs(EngineLogsRequest{name,lines}) -> EngineLogsResponse{text}` to `EngineService`. Accept only `docker` and `k3s`; validate the existing 1..10,000 line bound; run fixed argv `/usr/bin/journalctl -u <whitelisted unit> --no-pager -o short-iso -n N` through the existing guest client. Keep `DockerLogs` and its messages/CLI response by delegating with name `docker`.

**Tests.** Protobuf drift; default/max/invalid lines; docker and k3s fixed argv; unknown engine rejection; infrastructure missing/disabled/stopped; guest stderr/nonzero exit; Docker RPC compatibility.

**Done.** No arbitrary unit or command crosses the trust boundary, no engine lifecycle/storage behavior changes, `just go-check`, focused controller tests, and `git diff --check` pass. This can start in parallel with Task 1. Live K3s log proof is explicitly deferred to the coordinator's private-state live validation.

### Task 5 — Implement core resource models and all domain actions

**Goal.** Build VM, named-network, engine, DNS, system/doctor, and event resources entirely against `DashboardBackend`. Define rows, details, empty states, event invalidation, primary actions, forms, availability, and danger levels. Do not render application chrome here.

**Owns.** `internal/tui/vmresource.go`, `internal/tui/vmresource_test.go`, new `internal/tui/core_resources.go`, `core_resources_test.go`, `resource_actions_test.go`.

**Interfaces to create/keep.** VM actions and keys exactly match the UX section. Log chooser must represent worker/current console/previous console and follow. Networks use controller definitions/helper/attachments, not Docker port synthesis. Engines list Docker and K3s independently, expose K3s logs, and disable K3s lifecycle with a reason. DNS separates configured/enabled/reachable/resolver. System and doctor are separate views over the same backend. Events use immutable sequence IDs and follow/filter metadata.

**Tests.** Table-driven action availability by state/system/default; form defaults/validation; typed-delete target; all backend request mappings; named-network helper unavailable/healthy/attachments; engine logs and Docker-only lifecycle; DNS toggle; doctor pass/warn/fail rows; event row ordering/deduplication; precise empty and recovery states.

**Done.** Every requested domain operation has a visible action or an explicit disabled reason, no resource imports grpc/protobuf or executes a host process, and focused tests plus `git diff --check` pass. Depends on Task 1; can run parallel with Tasks 2 and 3.

### Task 6 — Implement the `cmd/mach` controller backend adapter

**Goal.** Translate the final backend contract to existing controller RPCs and safe host process/file operations, without owning any visual behavior or changing CLI routing.

**Owns.** New `cmd/mach/tui_backend.go` and `cmd/mach/tui_backend_test.go` only.

**Interfaces to create/keep.** Implement `tui.DashboardBackend` as `dashboardBackend`: bounded RPC contexts; machine CRUD/default; named networks; engine list/state/generic logs; DNS status using the same controller/config plus host reachability/resolver facts as `machctl dns status`; system status/doctor; cursor-resumable event and machine-log stream wrappers; existing `mach -m VM` shell handoff; upload/download through the existing transfer helper. Download uses a sibling temporary file and atomic rename, never truncating an existing file without the UI-approved overwrite flag.

**Tests.** Fake gRPC server coverage for every request mapping and stream cursor; context cancellation; console/previous/follow flags; engine-log name; DNS partial failure; upload/download bytes, cancellation cleanup, existing-target refusal, and atomic success; shell argv remains `mach -m NAME`.

**Done.** The adapter satisfies a compile-time `DashboardBackend` assertion, contains no layout/key decisions, mutates no state outside explicit backend calls/selected transfer paths, and focused tests plus `git diff --check` pass. Depends on Tasks 1 and 4; can run parallel with Task 7.

### Task 7 — Preserve and adapt Docker/Kubernetes workload resources

**Goal.** Keep the current containers/images/pods/deployments/services/nodes functionality under the richer resource contract and remove the misleading controller-status adapters that Task 5 replaces.

**Owns.** `cmd/mach/tui_resources.go`, `cmd/mach/tui_resources_test.go`, `cmd/mach/p2_tui_resources_test.go`, and the TUI-specific cases in `cmd/mach/resources_cov_test.go` (this task owns that entire test file to avoid shared edits).

**Interfaces to create/keep.** Expose `tuiWorkloadResources(root,conn)` returning only containers, images, pods, deployments, services, and nodes. Preserve aliases, columns, Docker/Kubernetes clients, lazy kubeconfig, current actions, missing-CLI errors, and recovery text. Add visible-only two-second `RefreshPolicy`, primary/disabled action metadata, empty states, and danger metadata. Do not reimplement Networks, DNS, Config, or System.

**Tests.** Existing adapter behavior; refresh policy stops when hidden as asserted through metadata; action availability and danger; engine unavailable vs legitimately empty; missing docker/kubectl; aliases and resource order.

**Done.** No workload capability regresses, no controller core view is duplicated, focused `cmd/mach` resource tests and `git diff --check` pass. Depends on Task 1; can run parallel with Task 6.

### Task 8 — Extract jobs, streams, and operation lifecycle

**Goal.** Isolate process/stream ownership and active-operation state before replacing the root model. Preserve the current background-command behavior while giving VM actions, transfers, log streams, and shell handoffs one deterministic lifecycle.

**Owns.** New `internal/tui/jobs.go`, `jobs_component_test.go`, `operation.go`, `operation_test.go`; existing `internal/tui/command_test.go`, `job_status_test.go`, and `jobs_test.go`.

**Interfaces to create/keep.** Create package-local `jobsModel` and `operationModel` using Task 1 contracts/clock. Keep request IDs, merged stdout/stderr, 5,000-line cap, exit status, `!`, interrupt then bounded kill, focus-steal prevention, and `tea.ExecProcess` return refresh. Add text-stream receive/cancel, operation phase/elapsed/completion state, and “schedule next tick only while active.” Do not render application chrome or call a domain backend directly.

**Tests.** Preserve all existing command parsing/job output/follow/cancel/status regressions; add scripted text-stream EOF/error/cancel, concurrent job selection, operation phase updates, exact animation scheduling, success/error hold expiry, and no command when idle. Replace wall-clock sleeps with the manual clock and controlled fake processes/streams where possible.

**Done.** Process and stream cleanup is idempotent, closing an output pane does not stop its background job, no job can pull focus from an overlay, no idle tick is returned, and focused tests plus `git diff --check` pass. Depends on Tasks 1 and 3; can run parallel with Tasks 6 and 7.

### Task 9 — Replace the root application model and add golden frames

**Goal.** Compose Tasks 1–3, 5, and 8 into the final pane-based application. This task owns focus, overlays, event lifecycle, coalesced refresh, notifications, responsive rendering, and compatibility entry points. It must not add domain-specific RPC or process logic.

**Owns.** `internal/tui/tui.go`, `internal/tui/tui_test.go`, `internal/tui/cov_test.go`, `internal/tui/p14_tui_test.go`, new `internal/tui/app_golden_test.go`, and `internal/tui/testdata/*.golden`.

**Interfaces to create/keep.** Add `RunDashboard(ctx, DashboardBackend, version, Options)`. Keep `Run`/`NewModel` as a small internal compatibility path until command wiring lands; do not make new features depend on it. Implement the typed messages, generation checks, event reconnect cursor/backoff, 100 ms invalidation coalescing, 120 ms detail debounce, visible-only resource poll, and no-idle-animation rule described above. Delegate jobs, streams, operations, and animation scheduling to Task 8.

**Tests.** Deterministic message-flow tests for focus and every overlay; event invalidation/dedupe/500-event cap/reconnect/out-of-range; stale data; late-generation discard; selection retention; no tick when idle; full ANSI-stripped goldens at 80x24, 144x32, 71x17, and 39x9; line widths; color/NO_COLOR/dumb/reduced motion.

**Done.** The root no longer stores duplicate VM selection/filter state, `View` has no environment/time/backend side effects, idle `Update` schedules no timer except a visible workload poll, current job/stream regressions stay fixed through Task 8, and `go test ./internal/tui/...` plus `git diff --check` pass. Depends on Tasks 1, 2, 3, 5, and 8.

### Task 10 — Wire the dashboard and perform final non-live verification

**Goal.** Remove the old controller backend/wiring, instantiate `dashboardBackend`, register core plus workload resources, start `RunDashboard`, and verify the merged product. This is the only integration task and must not redesign components.

**Owns.** `cmd/mach/tui.go` and `cmd/mach/tui_test.go` only.

**Interfaces to create/keep.** `runTUI` keeps terminal gating, signal ownership, controller connection, version fallback, `tuiShell`, and existing exit codes. Pass `dashboardBackend`, the Task 5 core resource set, Task 7 workload resources, real clock/theme options, and shell risk classification to `RunDashboard`. Preserve `machctl` dispatch for background commands and `NO_COLOR=1` in captured child output.

**Tests.** Startup resource order; controller version fallback; shell argv/completion/risk classification; SIGTERM/application cancellation; non-terminal behavior; one integration model load with a fake gRPC server including an event and K3s log response.

**Done.** Export `GOCACHE=/private/tmp/mg-tuiplan/gocache`, then run `just check`, `just test`, `just build`, `just go-check`, `just agent-check`, and `git diff --check`. Do not run VMs, touch `~/.mach`, install, release, or bump `VERSION`. Record that compilation/unit/golden tests are not live proof. Depends on Tasks 4, 6, 7, and 9.

## Risks, validation, and cuts

1. **Event coverage is incomplete for external Docker/Kubernetes changes.** Controller events cover VM/engine/DNS/network/controller transitions but not every container or pod update. Mitigation: core views are event-driven; only the visible workload resource polls every two seconds. Keep the 30-second disconnected reconciliation rather than reintroducing a global timer.
2. **Long RPCs provide no numeric progress.** Fabricated percentages would be worse than an indeterminate bar. Use elapsed time plus real event phases; if the controller later exposes operation progress, it can replace the bar without changing the action model.
3. **The generic engine-log RPC crosses a guest boundary.** Restrict engine/unit names, argv, and line bounds in the controller. Preserve `DockerLogs`. Unit tests prove request construction, but the coordinator must later use `$validate-mach-go-live` with private `MACH_HOME` to prove Docker and K3s journals on a signed live guest. No implementation agent should run that suite concurrently.
4. **Interactive exec and transfers can expose host files.** Shell remains the explicit `mach` portal handoff. Transfer forms show both paths, require an absolute guest path, never infer paths from `/Users`, and use atomic download replacement. Tests use only temporary directories.
5. **Responsive rendering can regress on Unicode/ANSI widths.** Centralize width/truncation and require line-width assertions for every golden. The dumb/plain theme must remain a first-class golden, not a style afterthought.
6. **Parallel work can create interface drift.** Task 1 freezes contracts and is merged before dependent work. File ownership is exclusive, and only Task 10 reconciles wiring. If a later task needs a Task 1 contract change, stop and send the proposed change to the coordinator instead of editing the shared file.
7. **Scope can expand into a general terminal framework.** Keep one package, existing dependencies, existing Resource adapters, and one reusable overlay/form/pane implementation. Do not add Bubbles, a fuzzy-search dependency, persistence for UI preferences, mouse support, plugin APIs, or customizable keybindings in this overhaul.

If time runs short, cut in this order while preserving the domain and safety requirements:

1. Cut the animated splash (keep the compact static header logo and operation spinner).
2. Cut the wide navigation rail (keep the 80-column switcher and `:` access).
3. Cut inspector detail caching and wrapping controls (keep the inspector and scrolling).
4. Cut raw `machctl` fuzzy search; retain current prefix completion/history and risk confirmation.
5. Cut the VM empty-state art and completion success hold.

Do **not** cut named-network/helper visibility, K3s logs, system doctor/events, transfer atomicity, destructive confirmations, `NO_COLOR`/small-terminal behavior, deterministic clocks, stale-data handling, or live validation before making a future correctness claim.
