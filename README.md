# Kero

A local coding assistant written in Go. Connects to any OpenAI Chat Completions–compatible API and works in the terminal on Windows, macOS, and Linux.

## Install

Download a pre-built binary from the [Releases](https://github.com/zpzhue/kero/releases) page, or build from source:

```sh
go build -o kero ./cmd/kero
```

Requires Go 1.24 or later.

## Quick start

Run `kero` in your project directory. On first launch Kero asks for an API base URL, model ID, an optional API key environment variable, and a permission mode. Settings are saved to your user config directory (`kero/config.json`) and loaded automatically on subsequent runs.

```sh
kero              # start a new session in the current directory
kero -c           # continue the most recent session
kero -r           # pick a session from the interactive list
kero -s <id>      # resume a specific session by ID
kero --plan       # start a read-only planning session
kero -v           # print version
```

## Configuration

Edit with `kero config` or open `kero config path` to see the file location.

### Multiple profiles

```json
{
  "permission": "ask",
  "default_profile": "general",
  "profiles": {
    "general": {
      "base_url": "https://api.example.com/v1",
      "model": "model-id",
      "api_key_env": "KERO_API_KEY",
      "context_tokens": 32768
    },
    "fast": {
      "base_url": "http://127.0.0.1:3425/v1",
      "model": "provider/fast-model"
    }
  },
  "routing": {
    "enabled": true,
    "fast_profile": "fast",
    "complex_profile": "general"
  }
}
```

The original single-model format still works. API keys are read from the named environment variable at runtime — never stored in the config file. Leave `api_key_env` empty for endpoints that do not require authentication.

`context_tokens` overrides the auto-detected context window. Without it, Kero queries `/models` on the configured endpoint and falls back to 32 768 tokens if the model is not found.

Switch profiles mid-session with `/model <name>` or `/model auto` to restore routing.

### Permission modes

| Mode | File edits | Commands |
|---|---|---|
| `ask` | confirm each | confirm each |
| `workspace` | allow within workspace | confirm each |
| `plan` | blocked (read-only) | blocked |
| `auto` | allow within workspace | allow automatically |

Choose `plan` in `kero config` (Change permission → Save), or set `"permission": "plan"` in the config file, to make read-only mode the default. New configurations still default to `ask`. Plan mode only exposes list, read and search tools, and the executor rejects any other call. It may still save your conversation.

Use `kero --plan` to override the saved permission for this invocation, including when resuming a session, without changing your config. This startup flag locks plan mode until Kero exits.

In the TUI, use `/permission plan` or `/permission ask` when no task or queued message is active. The change applies to that open session until Kero exits and is not written to config. `/permission` shows the current mode.

Commands are not sandboxed. In `auto` mode the model can run arbitrary shell commands; use it only when you trust the model and the workspace. File tools are restricted to the workspace root; commands are not.

## TUI

Kero opens a full-screen TUI in an interactive terminal. The conversation is Markdown-rendered in the center pane; a bordered input box sits at the bottom; a status line below it shows the model, context usage, project name, Git diff stats, and permission mode.

### Keys

| Key | Action |
|---|---|
| Enter | Send message; queues input while a reply is running |
| Alt+Enter / Ctrl+J | Insert newline |
| `/` | Open command menu |
| Esc | Cancel reply / clear input / dismiss confirmation |
| Ctrl+C | Cancel reply and clear queue, or clear input |
| Ctrl+D Ctrl+D | Quit (two presses within ~2 s) |
| PgUp / PgDn | Scroll conversation |
| Ctrl+O | Expand or collapse completed tool groups and their full records |
| Ctrl+G | Toggle mouse capture |

### Mouse

Mouse capture is on by default. Scroll the conversation with the wheel; hold the left button and drag to the top or bottom edge for continuous scroll (up to 3 lines per 80 ms). Release or move away to stop.

When capture is on, the terminal's native text selection may be suppressed depending on your terminal. Press Ctrl+G to release the mouse back to the terminal; some terminals support Shift-drag for native selection regardless of capture state.

### Slash commands

| Command | Description |
|---|---|
| `/help` | Show key bindings and commands |
| `/status` | Current session, workspace, model, and permission |
| `/models` | List configured profiles |
| `/model <name>` | Switch profile for this session |
| `/model auto` | Restore routing |
| `/sessions` | Search and resume a session |
| `/rename <title>` | Rename the current session |
| `/resume <id>` | Open a session by ID |
| `/exit` | Quit |

### Tool output

Each tool call shows a one-line status and a short result preview by default. Press Ctrl+O to expand the full command and output; press again to collapse. Failed or rejected calls are marked. File edits display a red/green diff.

### Approval dialog

Commands and edits that need approval temporarily replace the composer with a panel below the conversation. The default is **Deny**. Use Up/Down or Tab to choose **Allow once**, **Allow for this session**, or **Deny**, then Enter. Page Up/Page Down or Home/End scroll long details; Esc denies and Y still means allow once. The draft is restored afterward.

Session grants are kept only while this session is open in the TUI. A command grant matches the exact command and workspace; a file grant matches the resolved file and operation (create, edit, or batch edit). Switching sessions or exiting clears grants. Grants do not change permission modes, bypass Plan mode, or change what ordinary edits must validate.

## Sessions

Sessions are stored as JSONL files in the user config directory. A session is only written to disk after the first message is sent.

Restore a session with `kero -c` (most recent), `kero -r` (interactive picker), or `kero -s <id>`. Sessions are workspace-scoped; a session started in one directory cannot be resumed from another.

The session title shown in `/sessions` and the picker is set with `/rename` and defaults to the first user message. Session IDs appear in the welcome card, `/status`, and the picker.

**Note:** session logs and input history may contain source code and other sensitive information.

## Project instructions

Put an `AGENTS.md` in the workspace root to describe conventions, tests, and files to avoid. Kero reads it at the start of each turn, including after resuming a session. Only the root file is supported; it must be a regular UTF-8 file of at most 4 KiB. Nested files and symlinks are not followed. The contents are sent to the selected model, so do not put secrets in it. Project instructions do not change tool permissions.

## Context and long sessions

The status bar shows an estimated context usage (`used / window`). The estimate is based on UTF-8 byte counts of the session history and excludes the system prompt and tool definitions; it is not the actual token count returned by the API.

When the history exceeds the request budget, Kero drops the oldest complete turns. Where budget allows, it appends a limited verbatim excerpt of earlier messages as a summary, labelled with its source and truncation point. The excerpt cannot guarantee that all constraints, file edits, or test results are preserved; restate critical requirements when continuing a long session. Verbose tool results in the latest turn are shortened only in the outbound request when that turn would otherwise exceed the budget, keeping head and tail evidence with an explicit omission marker while the saved session history stays unchanged.

Long tasks continue automatically. For failed `go test` commands, bounded output preserves the tail and highlights observed file/line diagnostics and failing test names. The actual exit status remains the source of truth. Progress is reported every 32 model requests. A task pauses (with a prompt to continue) if four consecutive tool call rounds produce identical calls and results, or if a single round reaches 256 model requests.

## Plain-text mode

When input or output is redirected, or `TERM=dumb` is set, Kero uses plain-text I/O: press Enter to send, end a line with `\` to continue it, type a command starting with `/` or type `/exit` to quit.

Full tool output can be read by resuming the session in an interactive terminal and pressing Ctrl+O.

## Model self-check

Run `kero doctor --profile fast` (omit the profile flag to use the default). It checks the model listing, streaming and one synthetic tool call without reading your workspace or executing tools. A missing model-list endpoint is a warning if direct requests work. The two small prompts are sent to your configured provider and may count toward its usage.

## Non-interactive runs

With a profile already configured, run a single read-only task without opening the TUI or answering prompts:

```sh
kero run --format jsonl --timeout 90s "Explain how configuration is loaded"
```

The default output is text; `jsonl` writes one JSON event per line. Exit status is 0 for a completed turn and 1 for errors, including timeouts. This command always uses plan permissions, even when the saved permission is `auto`; it can save a session but cannot edit workspace files or run shell commands.

## Tools

| Tool | Description |
|---|---|
| `read_file` | Read a file, optionally a line range |
| `search` | Search file contents (plain text or Go regex) |
| `list_files` | List or match files in the workspace |
| `edit_file` | Apply a precise replacement to a file read this session |
| `edit_file_batch` | Apply several exact replacements to one file in one write, with a single preview |
| `preview_multi_file_edit` | Check proposals against previously read files and show one combined preview without writing |
| `run_command` | Run a shell command (`cmd.exe /C` on Windows, `/bin/sh -c` elsewhere) |

Edits require reading the file first in the current session. Kero checks for external modifications after the read and again before writing; it cannot eliminate all races with concurrent writers. A multi-file preview rejects an invalid or stale file before returning the combined preview; it does not guarantee the files will stay unchanged later and is not a cross-file transaction.

While running a session, Kero labels command outcomes from the executor: passed, failed, canceled, or not run. A model claiming tests passed is not a command result.

Command exit status reflects the whole shell command. Pipes and `&&` chains may mask failures from earlier stages.

## Building from source

With plain Go tooling:

```sh
go build -o kero ./cmd/kero                             # local build
go test ./...                                            # run tests

# cross-compile
GOOS=linux  GOARCH=amd64 go build -o kero-linux-amd64  ./cmd/kero
GOOS=darwin GOARCH=arm64 go build -o kero-darwin-arm64 ./cmd/kero
```

Or with the provided Makefile:

```sh
make build        # local build, version from git describe
make build-all    # cross-compile windows/amd64, linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 into dist/
make test         # go test ./...
make vet          # go vet ./...
make clean        # remove build artifacts
```

The release version is injected at build time:

```sh
go build -ldflags "-X main.version=v0.1.0" -o kero ./cmd/kero
```

## Coding regression benchmarks

The suite runs three independent Go fixtures: interface migration across callers,
repair of a failing test, and interrupt/reopen/resume during a two-file edit.
It verifies actual command exit codes, which files changed, and a separate
`go test` run. Each case logs the model, protocol, outcome, request and tool
counts, repeated reads, edit failures, and elapsed time.

Run the same harness offline with a scripted provider:

```sh
go test ./internal/agent -run '^TestCodingRegressionHarness$' -v -count=1
```

For live results, export `KERO_E2E_BASE_URL` and `KERO_E2E_MODEL`, and set
`KERO_E2E_API_KEY` securely in the test environment if required. Use
`KERO_E2E_NON_STREAMING=1` for a JSON-only endpoint. Run the following once
per endpoint (for example Magpie, then the local endpoint). Compare the
case results and metrics, not just the final test process status:

```sh
go test ./internal/agent -run '^TestLiveCodingLoop$' -v -count=1
```

For the opt-in multi-package scenario, use the same endpoint variables:

```sh
KERO_E2E_COMPLEX=1 go test ./internal/agent -run '^TestLiveComplexCodingLoop$' -v -count=1
```

It checks a single approved three-file edit, a read-only review returned to
the parent, preservation of staged/unstaged/untracked files, and independent
Go contract tests. `TestComplexCodingRegression` also covers the same harness
offline and actively checks that a native edit to an existing dirty file is refused.

If neither endpoint variable is present, live tests skip as **not tested**;
a partial configuration fails. Use synthetic fixtures only. The harness
allows edits only to selected source files and only the two fixed test
commands, but running Go tests still executes code. Run live models in a
disposable environment without unrelated credentials or files. No key is
needed for the offline suite, and it does not measure real model quality.

## License

MIT. A `LICENSE` file has not yet been added to the repository.

### Recover an unfinished TUI task

Use `/task` to see the saved goal, model-reported plan, and executor-observed changes and command outcomes. After canceling or reopening the session, `/continue` resumes the unfinished task. It does not dispatch historical calls and rejects identical recorded commands on the resumed turn. An unknown outcome requires inspection, not guessing. A normal new prompt starts a new task.

### Go code navigation and related edits

`find_go_symbol` uses the Go parser to report definitions and candidate references, including matches in tests. Candidates match by identifier spelling, not resolved type identity, and do not evaluate build tags. Use text search for other languages. Run normal project checks to validate related changes.

`multi_file_edit` previews previously read files unless `apply: true` is requested. In ask mode, the normal approval panel presents the combined change once; Plan remains read-only. Files are rechecked after approval. Writes are atomic per file, not a cross-file transaction: if a later write fails, the result lists which files were applied.

### Keep existing work separate

In the TUI, `/diff` reads staged and unstaged Git changes and lists untracked names. It does not stage, write, or call the model. At the start of a Git-backed task, native edit tools protect already dirty paths. This is not enforcement for shell commands, and it cannot detect every concurrent external change. For isolation from existing uncommitted files, run `kero worktree ../kero-task` with a new path outside the checkout and launch Kero from that detached workspace. A worktree is not a shell sandbox.

### Provider compatibility and regression measurements

The default is streaming. If a compatible endpoint only supports full JSON chat responses, set `"non_streaming": true` on its named profile and run `kero doctor --profile <name>`. Both modes validate tool calls before dispatch. The main turn retries an unseen transient failure at most once (short 429/502/503/504, a network timeout, or an incomplete stream before any visible output). It does not change providers or replay tools, and longer rate-limit delays return to the user. `/status` shows request, retry, tool, repeated-read, edit-failure and time counters from the last completed turn. To use the opt-in live fixture against a JSON-only endpoint, set `KERO_E2E_NON_STREAMING=1` with that endpoint's normal fixture variables.

### OpenCode Go

Set the profile base URL to `https://opencode.ai/inference/go/openai/v1`, the model to its OpenCode Go ID, and use an environment variable for the API key. Kero identifies itself as `Kero` and automatically sends a stable `x-opencode-session` for the active conversation only on the official HTTPS Go endpoint. Reopening a saved session reuses that identifier; other providers and custom proxies do not receive it.

### Read-only subagents

In an active TUI task outside Plan, the main model can delegate a scoped code exploration or review using `delegate_readonly`. A child uses the current model and sees its specific question plus the local read-only tool results it requests. It cannot use the shell, write files, grant permissions, or delegate again. A task can start at most two children; cancelling the parent cancels its active child. Child tool paths are relative to the selected scope. At the read or request limit, the child gets a final tool-free turn to summarize observed evidence and identify unchecked items; over-budget reads do not run. The parent retains responsibility for validating child findings. Child IDs and outcomes are stored with the task. External MCP and custom project workflows are not enabled by this feature.


### Explicit writing delegation

In the TUI, use `/delegate-write ../kero-task internal/a.go,internal/b.go -- describe the task`.
From the command line, use:

```sh
kero delegate --worktree ../kero-task --allow internal/a.go --allow internal/b.go "Describe the change"
```

Run from the Git repository root, outside Plan mode. The destination must be
new and outside the repository. Only the exact existing tracked files you name
can be edited; if a named file already has local changes, delegation stops
rather than using a stale version. The worker cannot create files, execute
commands, or delegate. It leaves the worktree and a review diff, including
partial changes on interruption, without merging or running tests. Review the
isolated diff and run tests before bringing any changes back. To remove the
checkout after review, use the normal Git worktree cleanup workflow.

### Go semantic navigation

When `gopls` is available on PATH, Kero can query Go definitions, references,
and file diagnostics. For example:

```sh
kero go references internal/pkg/file.go 14 8
kero go definition internal/pkg/file.go 14 8
kero go check internal/pkg/file.go
```

Positions are one-based UTF-8 byte columns. Navigation is for the active build
configuration, not every possible build tag or OS. If `gopls` is missing,
navigation falls back to explicitly labeled same-spelling candidates; file
diagnostics report that they did not run. In a Go module/workspace, model-initiated `go_semantic`
requests need approval in Ask/Workspace mode and are unavailable in Plan and
in subagents. Go tooling runs without network downloads, so dependencies
must already be cached. Diagnostics are not tests: review the isolated diff,
then use the normal approved test command before applying any child changes.

### Review, apply, and undo changes

After an isolated writing task, use `kero changes review <child-worktree>`
to recheck its recorded diff. `kero changes apply <child-worktree>` explicitly
applies that reviewed version and prints the session ID for
`kero changes undo <session-id>`. It does not merge, stage, or run tests.
Clean LF/CRLF checkout differences are normalized for comparison while preserving the target file’s line endings. Conflicted paths fail the batch before writing; if a file changes during
application, Kero stops and reports the already-applied replacements.

In the TUI, `/task-diff` and `/undo-task` review or revert existing-file
replacements recorded by native edit tools for the latest task. `kero changes
task <session-id>` shows the same record. Undo rejects staged or subsequently
changed files. Shell edits, newly created/deleted files, file-mode changes,
and oversized backups are not covered. The review copies are kept locally
in the session log, not added to the model's task context.

### Workspace preferences and script output

A workspace-root `kero.project.json` can contain
`{"profile":"team","plan_only":true}`. Settings are loaded when the process
starts. A workspace can only select a named profile that you explicitly list
under `project_profile_allowlist` in your user config; it cannot add endpoints,
keys, or write permissions. Explicit user selection takes precedence over
the workspace profile, then automatic routing and the user default. Project
`plan_only` and `--plan` cannot be overridden in that run.

Optional user-level `review_profile` chooses a separate model for read-only
subagents. A profile explicitly marked `"tool_calls": false` is rejected for
coding flows rather than silently routed to a different model. Unknown support
is left to the normal provider/tool check.

`kero run --format jsonl-v1 "prompt"` keeps the read-only behavior and emits
versioned events. After starting, its final `result` reports `succeeded`,
`failed`, `canceled`, or `timed_out`, and request/tool counts. Existing
`jsonl` output remains unchanged.

### Test a build before publishing

Run the **CI** workflow manually for the commit you want to verify. After CI
and native regressions pass, the run produces candidate Artifacts with SHA-256
checksums. Download a candidate from that run to test without creating a Git
tag or a Release. A formal tag build runs those same checks before publishing.

Session locks now use the filesystem rather than a loopback port. Close
older Kero processes before opening the same saved session with this version.
