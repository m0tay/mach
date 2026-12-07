# E2: e2e for every `machctl vm` command

**Owns:** `tests/e2e/vm_test.go`. Build on the merged E1 harness (`tests/e2e/harness`): read its README and API first, and don't change it except by adding small helpers, listed in your report.

You can't run VMs in your sandbox. Write the cases so they compile (`go vet -tags e2e ./tests/e2e/...`) and are obviously correct; the coordinator runs them live and sends you failures. Every case calls `harness.Covers("group verb")` for each command it exercises, uses `e.Name`, and leaves nothing behind.

For each verb, cover success plus its main failures (exit code and message), using `e.Name` and isolated VMs:
- `create` with every flag (`--name`, `--cpus`, `--memory`, `--disk`, `--image` with a local raw file, `--isolated`) and auto-naming;
- `ls` with and without `--system` and `--json`, and `inspect`;
- `start`, `stop`, `restart`, and `rm` with and without `--force`;
- `default` get and set, including clearing on delete;
- `logs` with `--console`, `--previous` and `--follow` (bounded with a context);
- `run --rm` (the exit code propagates and nothing is left behind);
- `clone` and `rename` (stopped only);
- `upload`/`download` round trip with a binary payload, compared by checksum;
- `export`/`import` round trip, with the identity preserved;
- the create-while-listing regression (`vm ls` stays under 1 s during a create).

Group cases to share one VM where safe, to keep the run time down.
