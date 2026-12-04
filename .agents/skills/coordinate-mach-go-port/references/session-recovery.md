# Recovering the latest Codex session

Sessions live at `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`. Each line is JSON; the first line holds `.payload.cwd`.

```sh
repo=$PWD
for f in $(ls -t ~/.codex/sessions/*/*/*/rollout-*.jsonl | head -20); do
  [ "$(head -1 "$f" | jq -r '.payload.cwd')" = "$repo" ] && { echo "$f"; break; }
done
```

Last messages (set `f` to the file found; avoid printing whole files):

```sh
jq -r 'select(.type=="response_item" and .payload.type=="message" and (.payload.role=="user" or .payload.role=="assistant"))
  | "\(.payload.role): \([.payload.content[]?.text // empty] | join(" "))"' "$f" | tail -n 6 | cut -c1-1500
```

Treat the transcript as unverified: confirm claims against `git log`, the working tree, and the plan.
