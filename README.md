# klaigo

A private, local night loop for developers who work with AI coding agents:
a wind-down offer before your declared bedtime, a five-minute brain dump, a
ledger of the projects you carry, and a short morning view. Works with
**Claude Code**, **Codex CLI** and **Hermes Agent**. Nothing leaves the machine.

## Install

```sh
make install                 # static binary in ~/.local/bin/klaigo
klaigo install               # hooks for all three harnesses, login service, first-run scan
```

`klaigo install` does the following:

| Harness | What it changes | Removed by `klaigo uninstall` |
| --- | --- | --- |
| Claude Code | `SessionStart`, `UserPromptSubmit`, `Stop` hooks in `~/.claude/settings.json` (backup: `settings.json.klaigo-backup`) | exactly those entries |
| Codex | the same three hooks in `~/.codex/hooks.json` | exactly those entries |
| Hermes | plugin `~/.hermes/plugins/klaigo`, enabled with `hermes plugins enable klaigo` | plugin disabled and deleted |
| Daemon | systemd user unit (Linux) or launchd agent (macOS) | unit removed |

Codex runs new hooks only after review: start `codex`, type `/hooks` and
trust the three klaigo hooks. `klaigo install --codex-pretrust` writes the same
trust entries into `~/.codex/config.toml` for you instead.

In a Fedora toolbox the login service cannot be registered from inside the
container. Run `klaigo install` in the toolbox, then
`~/.local/bin/klaigo install --service-only` in a host terminal. The home
directory is shared, so both sides use the same data.

Then run `klaigo open` and set your bedtimes in **Settings**.

## Use

| Command | What it does |
| --- | --- |
| `klaigo open [page]` | local UI: home, `dump`, `morning`, `projects`, `history`, `settings` |
| `klaigo init` | read every session the harnesses still keep, check repositories, list what you carry |
| `klaigo report` | projects of the last 14 days and a text histogram of late nights |
| `klaigo status` | tonight's wind-down and bedtime, and whether the daemon runs |
| `klaigo skip` | not tonight |

**Night.** At wind-down (bedtime minus a lead time derived from your own
agent turn durations), klaigo offers the dump once per night:

- a desktop notification with *Open dump* and *Not tonight*;
- one line in the next agent session (`systemMessage` in Claude Code and Codex,
  a plugin message in Hermes);
- if steering is on, one factual line to the model of one session: the local
  time, your bedtime, and that this is the last task of the night.

Several concurrent sessions agree on "once per night" through a row claimed in
SQLite, so it holds without the daemon.

**Dump.** Free text, two gentle prompts, one first step for tomorrow and up to
three open decisions, then a closing line: *Parked. Tomorrow starts with X.*

**Morning.** The first session of the day shows the first step and open
decisions once. Items nobody acts on drop off after seven days.

**Projects.** A project is a repository root (or the working directory). Each
counts up to 1 toward what you carry:

```
weight = recency × engagement × openness × decision
recency     0.5 ^ (days since you last typed a prompt there / half-life, default 7)
engagement  0.5 + 0.05 per day worked in the last 30 days, at most 1
openness    1 with uncommitted files or commits on no remote (or no repository), 0.6 when clean and pushed
decision    active 1, parked 0.25, killed / done / not a project 0
```

The ledger shows the sum next to your declared limit, and lets you park (with
a restart condition), kill (with a reason), mark finished, rename and merge.

## Data

Everything lives in `~/.local/share/klaigo` (`KLAIGO_HOME`).

- **Session data is metadata only:** project directory, session id,
  timestamps of typed prompts and agent messages, turn durations. Transcript
  content is read in memory to classify a message and then discarded.
- **Repository state is counts only:** uncommitted files and commits on no
  remote.
- **Dumps are your own text,** deleted after a set number of days (default 30).
  Settings has a button that deletes them all at once.
- **No account, no telemetry, no network** except the UI on 127.0.0.1, which a
  token cookie and a Host check protect.

Sources read, all read-only:

| Harness | Path | Typed prompt |
| --- | --- | --- |
| Claude Code | `~/.claude/projects/*/*.jsonl` | `origin.kind = human`; tool results, sidechains, meta records and notifications are excluded |
| Codex | `~/.codex/sessions/**/rollout-*.jsonl[.zst]` | `UserMessage` items in turns triggered by `user`, `queue` or `remote_ios`; goal turns and subagent threads are excluded |
| Hermes | `~/.hermes/state.db` (opened read-only) | user rows minus compression summaries and system nudges; subagent, cron and kanban sessions are excluded |

## Testing without waiting for bedtime

`KLAIGO_NOW` (RFC 3339) fakes the clock, and `KLAIGO_HOME` isolates the data:

```sh
KLAIGO_HOME=/tmp/k KLAIGO_NOW=2026-12-12T00:10:00+01:00 \
  claude -p --settings hooks.json "anything about my evening?"
```

## Not in this build

These should-haves from the brief are not built yet: the optional model sort
of the dump, the rate-limited stale-project question, and the new-project
gate. The weekly late-hours view exists (**Late hours** page and
`klaigo report`).
