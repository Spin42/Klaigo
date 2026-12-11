# Guidance for coding agents

These rules apply to every AI coding agent working in this repository
(Claude Code, Codex, Hermes and others), and to the commits it prepares.

## Commits

### Never

- Do not add a `Signed-off-by:` trailer. If an imported patch carries one,
  strip it before committing.
- Do not add `Co-Authored-By:`, `Co-developed-by:` or any other co-authorship
  attribution. An AI is never a co-author.

### AI-assistance disclosure

Following the kernel.org convention
(<https://www.kernel.org/doc/html/latest/process/coding-assistants.html>),
when an AI assistant materially helped produce a commit, add one disclosure
trailer. It is a disclosure, not co-authorship:

```
Assisted-by: AGENT_NAME:MODEL_VERSION
```

For example `Assisted-by: Claude:claude-opus-4-8`. Append specialized
analysis tools actually used (e.g. `Assisted-by: Claude:claude-opus-4-8
staticcheck`); do not list ordinary tools such as git, compilers or editors.
Trivial, mechanical commits made without AI help need no trailer.

### Author

Commit under the identity of the person you work for, never as the agent.
When applying a patch whose author is a placeholder (such as
`root@localhost`), rewrite it to that person's identity.

### Language

Commit messages, code comments, branch names and pull request text are in
**English**, whatever the language of the conversation or issue behind them.

### No links to sessions

Commit messages and code comments never contain links to or identifiers for
AI or chat sessions: transcript URLs, session or task IDs, tool-run
references, or "see the conversation where…". The `Assisted-by:` trailer is
the only permitted trace of AI involvement.

### Concise messages

Noise is a defect.

- Subject line: imperative mood, at most 72 characters, no trailing period.
- Add a body only when the **why** is not obvious from the diff.
- Never restate the diff in prose.
- Never narrate the process ("first tried X, then Y", "after review").
- One logical change per commit.

## Code comments state present facts

A comment describes the code as it is when the comment is written, not how
it got there.

- No history: no "previously this did X", "changed from Y", "per feedback".
  Git holds the story.
- No process narration, session references or dated diary entries.
- Explain non-obvious *why* and invariants; skip what the code already says.
- A comment that has gone stale is deleted, not amended.

## Leave the disk clean

- Put scratch files in a temporary directory, not in the repository, and
  delete them when done. Keep only what the user needs, and say where it is.
- Build output (`klaigo`, `dist/`) is ignored by git; delete it when the work
  is merged or abandoned.
- Reuse what exists: no copies of the source tree to try a variant; use a
  branch or a git worktree.

## klaigo's invariants

These follow from [Why klaigo](README.md#why-klaigo). A change that breaks
one will not be merged.

- **No network.** klaigo makes no outbound connections. The only server is
  the dashboard on 127.0.0.1; keep its token cookie, Host check and Origin
  check. Pages load nothing from outside (the Tailwind stylesheet is
  compiled and embedded).
- **Metadata only.** Ingesters may read transcript content in memory to
  classify a message, and must discard it. Store times, folders, ids and
  counts, never prompt or code content. Repository scans store counts only.
- **Hooks never block.** A hook returns within its deadline, always exits 0,
  and fails open: if anything goes wrong, the agent runs as if klaigo were
  absent. Keep the hook path free of slow work (no repository scans, no
  full ingest).
- **Once a night.** Every offer or message goes through a claim in SQLite, so
  concurrent sessions and agents speak at most once per night.
- **Consent before changing agent configuration.** Setup edits an agent's
  files only after an explicit yes (or `--yes`), keeps a backup of the
  original, and uninstall restores it exactly.
- **Proxies, not diagnoses.** Indicators are built from timestamps; their
  wording must not claim to measure sleep, stress or health.

## Working on klaigo

```sh
make test      # go vet and go test; run before every commit
make css       # after changing templates or Tailwind classes (needs npx)
make notices   # after changing dependencies
gofmt -w .     # Go code is gofmt-formatted
```

**Never test against the user's real data.** klaigo finds its data in
`$KLAIGO_HOME`, else `$XDG_DATA_HOME/klaigo`, else `~/.local/share/klaigo`,
and reads the agents' folders from `$HOME` (or `CLAUDE_CONFIG_DIR`,
`CODEX_HOME`, `HERMES_HOME`). Setting `HOME` alone is not enough when
`XDG_DATA_HOME` is set. Isolate everything:

```sh
env -i HOME=/tmp/k-home PATH="$PATH" KLAIGO_NOW=2026-12-12T00:10:00+01:00 ./klaigo status
```

`KLAIGO_NOW` (RFC 3339) fakes the clock, so the night loop can be exercised
at any hour. Do not edit the user's `~/.claude`, `~/.codex` or `~/.hermes`
while testing; point the agent variables at copies instead.
