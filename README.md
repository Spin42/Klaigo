# klaigo

A private night loop for people who work with AI coding agents. klaigo reads
the history your agents already keep, shows how much you are carrying and
how your evenings really end, offers a five-minute brain dump before the
bedtime you choose, and hands you the first step in the morning. Works with
**Claude Code**, **Codex CLI** and **Hermes Agent**, on Linux and macOS.
Everything stays on your computer.

> [!WARNING]
> **klaigo is in active development and testing.** Expect rough edges,
> changing indicators and the odd bug. Data formats may change between
> versions without a migration. Bug reports, ideas and pull requests are very
> welcome; see [Contributing](#contributing).

## Why klaigo

Agents make it easy to start things and hard to stop. A task is always one
prompt from done, a new idea gets its own worktree in a minute, and the
evening slides past bedtime one "last" prompt at a time. Open projects then
keep running in your head long after the laptop is closed.

klaigo is built on a few convictions:

- **Your data stays yours.** No account, no cloud, no telemetry, no network.
  klaigo reads times, folders and counts, never the content of your prompts
  or your code, and its only server listens on 127.0.0.1. The one piece of
  text it keeps is the dump you write yourself, and it deletes that after 30
  days.
- **Your rules, not ours.** There is no universal bedtime or project limit.
  You set yours, and klaigo measures you against them.
- **Close loops instead of blocking work.** klaigo never stops an agent and
  never locks you out. It speaks at most once a night, then gets out of the
  way. Writing down what is still open is what lets your mind let go of it.
- **Decide, don't drift.** Every project you touched still weighs something
  until you finish, park or kill it. klaigo makes that weight visible and the
  decision one click away.
- **Honest numbers.** The indicators borrow their rationale from published
  research on sleep timing, working hours, interruptions and unfinished
  goals. They are proxies built from timestamps, not measures of sleep,
  stress or health, and the dashboard says so.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/Spin42/Klaigo/main/scripts/install.sh | sh
```

The script downloads the release for your system, checks its SHA-256, puts
`klaigo` in `~/.local/bin` and starts the guided setup. Read it first if you
prefer: [`scripts/install.sh`](scripts/install.sh).

From source, with Go 1.22 or later (1.23 or later on macOS, whose loader rejects binaries from older Go releases):

```sh
go install github.com/spin42/klaigo/cmd/klaigo@latest
klaigo setup
```

### What setup does

`klaigo setup` takes about a minute and asks before it changes anything
outside its own data folder:

1. **Finds your agents:** Claude Code (`~/.claude`), Codex (`~/.codex`),
   Hermes (`~/.hermes`).
2. **Reads their history**, every session they still keep, and checks each
   project folder for uncommitted work, unpushed commits and extra worktrees.
3. **Asks your bedtimes** for weeknights and weekends, and shows when your
   evenings have actually been ending.
4. **Shows what the history says** right away: estimated cognitive load,
   nights past bedtime, context switching, recovery days, the projects
   weighing most, and where to start.
5. **Connects your agents**, one by one, only with your yes:

   | Agent | What it changes | Removed by `klaigo uninstall` |
   | --- | --- | --- |
   | Claude Code | `SessionStart`, `UserPromptSubmit`, `Stop` hooks in `~/.claude/settings.json`, with a backup | exactly those entries |
   | Codex | the same three hooks in `~/.codex/hooks.json`; optionally their trust entries in `~/.codex/config.toml` | exactly those entries |
   | Hermes | plugin `~/.hermes/plugins/klaigo`, enabled with `hermes plugins enable klaigo` | plugin disabled and deleted |

6. **Starts the dashboard**: a systemd user service on Linux, a launchd agent
   on macOS, or a background process where neither is available (`klaigo open`
   starts it again after a reboot). The dashboard opens in your browser.

Run `klaigo setup` again at any time to change your answers. For scripts:
`klaigo setup --yes --bedtime 23:00 --weekend-bedtime 00:30` (add
`--codex-pretrust`, `--no-hooks`, `--no-service`, `--no-open` as needed).
Without a terminal and without `--yes`, setup never edits an agent's
configuration.

Codex runs new hooks only after review. If you did not let setup trust them,
start `codex`, type `/hooks` and trust the three klaigo hooks.

In a Fedora toolbox or a similar container, the login service cannot be
registered from inside. Setup starts the daemon in the background and prints
the command to run once in a host terminal.

### Uninstall

```sh
klaigo uninstall            # remove hooks, plugin and login service; keep your data
klaigo uninstall --purge    # and delete all klaigo data
rm ~/.local/bin/klaigo
```

## Use

| Command | What it does |
| --- | --- |
| `klaigo` | the first time, setup; afterwards, opens the dashboard |
| `klaigo open [page]` | dashboard (default), `projects`, `dump`, `morning`, `method`, `settings` |
| `klaigo status` | tonight's wind-down and bedtime, your load, whether the daemon runs |
| `klaigo skip` | not tonight |
| `klaigo init` | re-read all history and print what it says |
| `klaigo report` | projects of the last 14 days and a text histogram of late nights |

**Dashboard.** An overall status (*Sustainable pace*, *Stretched* or
*Overloaded*) from eight indicators: estimated cognitive load, nights past
bedtime, wind-down buffer, stop-time regularity, context switching, hands-on
hours, recovery days and open loops. Each shows its thresholds, a suggested
action and the study it borrows its rationale from; the **How it works** page
lists them all with full references. Charts cover load over four weeks, when
your evenings end against bedtime, a weekday × half-hour heatmap of late
prompts, weekly hours and daily switches, each with a table view.

**Night.** At wind-down (bedtime minus a lead time derived from your own
agents' turn durations), klaigo offers the dump once per night:

- a desktop notification with *Open dump* and *Not tonight* (on macOS the
  notification cannot be clicked; use the link in your agent session);
- one line in the next agent session;
- if steering is on, one factual line to the model of one session: the local
  time, your bedtime, and that this is the last task of the night.

Concurrent sessions agree on "once per night" through a row claimed in
SQLite, so this holds even when the daemon is not running.

**Dump.** Free text, two gentle prompts, one first step for tomorrow and up to
three open decisions, then a closing line: *Parked. Tomorrow starts with X.*

**Morning.** The first session of the day shows the first step and the open
decisions once. Items nobody acts on drop off after seven days.

**Projects.** A project is a repository root, or the working directory
outside a repository. Each counts up to 1 toward what you carry:

```
weight = recency × engagement × openness × decision
recency     0.5 ^ (days since you last typed a prompt there / half-life, default 7)
engagement  0.5 + 0.05 per day worked in the last 30 days, at most 1
openness    1 with uncommitted files, commits on no remote or extra worktrees (or no repository), 0.6 when clean and pushed
decision    active 1, parked 0.25, killed / done / not a project 0
```

The project board sorts projects into columns by unfinished work
(uncommitted files + commits on no remote + 3 per extra worktree) and sorts
each column by load, last typed, unfinished work, days worked or name. Each
card lets you park (with a restart condition), kill (with a reason), mark
finished, rename or merge.

## Data and privacy

Everything lives in `~/.local/share/klaigo` (or `$XDG_DATA_HOME/klaigo`, or
`$KLAIGO_HOME`).

- **Session data is metadata only:** project folder, session id, timestamps
  of typed prompts and agent messages, turn durations. Transcript content is
  read in memory to tell your prompts from the agent's messages, then
  discarded.
- **Repository state is counts only:** uncommitted files, commits on no
  remote, extra worktrees.
- **Dumps are your own text,** deleted after 30 days by default. Settings has
  a button that deletes them all at once.
- **No account, no telemetry, no network.** The only server is the dashboard
  on 127.0.0.1, protected by a random token cookie and a Host check.

Sources, all read-only:

| Agent | Path | What counts as a prompt you typed |
| --- | --- | --- |
| Claude Code | `~/.claude/projects/*/*.jsonl` | `origin.kind = human`; tool results, sidechains, meta records and notifications are excluded |
| Codex | `~/.codex/sessions/**/rollout-*.jsonl[.zst]` | `UserMessage` items in turns triggered by `user`, `queue` or `remote_ios`; goal turns and subagent threads are excluded |
| Hermes | `~/.hermes/state.db` | user rows minus compression summaries and system nudges; subagent, cron and kanban sessions are excluded |

`CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `HERMES_HOME` are honoured. Claude Code
deletes transcripts after 30 days by default (`cleanupPeriodDays`), so on a
new install the dashboard may start with only a month of history.

## Platforms

| | Linux | macOS | Windows |
| --- | --- | --- | --- |
| Dashboard, hooks, history | yes | yes | not yet |
| Start at login | systemd user service | launchd agent | – |
| Desktop notification | clickable (D-Bus) | shown, not clickable | – |

## Contributing

Pull requests are welcome, from typo fixes to new agents and indicators. For
anything large, open an issue first so we can agree on the approach, and
check it against [Why klaigo](#why-klaigo): changes that send data off the
machine, read prompt content, or block an agent will not be merged.

```sh
make test        # go vet and go test
make build       # ./klaigo
make css         # rebuild the Tailwind stylesheet after changing templates (needs npx)
make notices     # regenerate THIRD_PARTY_NOTICES.md after changing dependencies
make dist        # release archives and SHA256SUMS in dist/
```

Pushing a `v*` tag builds the archives and publishes a GitHub release.

To try the night loop without waiting for bedtime, fake the clock with
`KLAIGO_NOW` (RFC 3339) and isolate the data with `KLAIGO_HOME`:

```sh
KLAIGO_HOME=/tmp/k KLAIGO_NOW=2026-12-12T00:10:00+01:00 klaigo status
```

Not built yet: the optional model sort of the dump, the rate-limited
stale-project question and the new-project gate.

## License

Copyright 2026 Spin42 SRL. Licensed under the [Apache License, Version 2.0](LICENSE).
Contributions are accepted under the same license. The release binaries
include third-party software listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
