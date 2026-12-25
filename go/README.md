# Relay Go backend

This Go service and the React/TypeScript frontend in `../web` are Relay. Relay started as a Node.js service, which has since been removed; `--export-legacy` below still reads that version's saved state.

Requires Go 1.22+, a C compiler, `pkg-config`, SQLite development headers/libraries, Git and macOS or Linux. Provider CLIs use their existing authentication. tmux enables live agent terminals and browser takeover. The server itself does not require Node; frontend builds and Pi's JavaScript CLI do.

## Build and run

```sh
pnpm install --frozen-lockfile
pnpm --dir web run build
cd go
go build -o ../.relay/bin/relay-go ./cmd/relay-go
cd ..
.relay/bin/relay-go --data-dir .relay/rewrite-state --web-dir web/dist --port 4311
```

The first state directory must be absent or empty. Thereafter its marker and exclusive process lock identify it as Go-owned state. The listener binds to `127.0.0.1`. Configuration and mutations require the browser session token. Stop with SIGTERM or Ctrl+C; subprocesses are cancelled and interrupted work remains available for explicit resume.

## Implemented surfaces

- Repository discovery/profiles, ordinary Git worktrees, configured workspace managers, explicitly attached clean checkouts, cross-repository dependencies and full issue context.
- Routing, investigation, planning, human approach approval, implementation, supervised agent-selected checks, independent review, final human acceptance, bounded repair/debugger recovery and deliberate Auto delegation.
- Agent publication/rebase, pull request state, read-only monitoring, deduplicated feedback repairs, post-acceptance follow-ups, editable provider/model/effort and browser terminal takeover.
- Persistent workspace and task chats, streamed text/tools, task mentions, source/Git/GitHub reads, approved memory, task/settings/storage proposals and exact human approval.
- Git checkpoints, staged/unstaged/untracked restoration into fresh continuation worktrees, alternate saved approach/debugger decisions, execution branches and history.
- React board/list, task deck with tabs/splits, rich Markdown/images, inline revision-bound diff comments, activity pagination, inbox, settings, themes, low motion and searchable controls.
- `relay-go mcp [--url http://127.0.0.1:4310]` runs a stdio server in `internal/agentmcp`. It calls the HTTP API with the session token from `/api/bootstrap` and resolves unique task prefixes. Only an unpinned `send_direction` retries once on a generic task revision conflict.
- `GET /api/projects` lists planning projects and supports private ETag revalidation. Create with `POST /api/projects` and edit with `PATCH /api/projects/{id}` including the full editable state and current `revision`. Projects link tasks independently of repository profiles. Assignments and team names are local labels. Use `projectId` and `projectRevision` together on `POST /api/tasks` or MCP `create_task` to create and link a draft atomically.
- MCP `list_projects` discovers project IDs and revisions. `work_queue` filters tasks by `projectId` and `task_brief` can narrow the project summaries with the same argument. Only explicitly linked, active projects contribute context. The memory API scope `project` still targets a repository ID.
- Authenticated `POST /api/form-fill` accepts `{"kind":"task","source":"…"}` as JSON. Use `task` for direct sessions, `project` for planning projects or `memory` for new memories. The source limit is 256 KiB of UTF-8. The workspace agent runs in a temporary directory without Relay tools or chat history. Preview each NDJSON `{"field":"title","value":"…"}` line. Apply only after `{"done":true}` and discard partial results on error or disconnect. Closing the request cancels the turn. Relay permits two simultaneous fills and limits each to two minutes.
- `POST /api/chats` with `{"orchestrator":true}` opens or returns a persistent workspace operator. Add `projectId` for the project operator and use `GET /api/chats?projectId=…` to list it. A project operator uses only scoped Relay tools. Opening a conversation does not start a provider.
- `POST /api/chats/{id}/stop` requires the running `messageId` and the ordered `queuedIds` array shown to the user. Supply an empty array for an empty queue. Refresh after a conflict so a stale tab cannot cancel a newer response or discard unseen messages.
- The authenticated `/api/notebook?address=…` supports GET and revision-checked PUT of `{revision, markdown, links}`. Addresses are `relay`, `task:<full id>` and `project:<full id>`. The notebook stays separate from reviewed memory. Imported pages require review before agent use.
- The authenticated `/api/agent-directory` and `/api/agent-mail` use the same address parameter. The directory supports `query` and `offset`. POST a target and message to agent-mail for asynchronous delivery. Each inbox retains 64 messages of up to 4096 bytes. Prompts include up to eight recent messages. Former contacts may remain in received history. Unlinking a project stops new handoffs through that project.
- `relay-go mcp --agent task:<full id>` exposes coordination, the scoped notebook and that task’s brief and activity. This narrows the supplied tool set. A CLI with shell access still runs under the local account. The ordinary MCP command retains the owner's controls.
- Set `provider: "claude"` and `taskAgent: true` on the agent-terminal request to use a persistent task conversation. `freshTaskAgent: true` starts a different session. The native provider owns transcripts. Relay stores a generation per task and repository. Reopening attaches to any matching active session, otherwise the provider receives a fresh context snapshot via a temporary file and a scoped MCP configuration.
- Interactive agent terminals can prepare a draft under the checkout lease without starting a stage. Confirm setup before launch and inspect retained work before retrying interrupted setup. In the manual chooser the optional opening brief includes task and project context as one CLI argument. Optional `memoryRevisions` maps up to eight selected memory IDs to their exact approved revisions. Relay rechecks applicability after setup. Subsequent input goes straight to the chosen CLI under its own permissions. While the checkout is in use, `directTerminal` reports `opening` or `open` and MCP includes it in the manual queue.
- `GET /api/catch-up` returns every task that needs the person, changed since they last looked, is being worked on or looks stuck, each once. `POST /api/catch-up/seen` takes the `at` of the view that was read and optional `taskIds`; markers only move forward and live in `seen:<taskId>`. MCP `catch_up` reads the same view and marks nothing.
- `GET /api/skills` lists custom instructions, skills, recent uses and waiting suggestions. `POST` and revision-checked `PATCH` and `DELETE` on `/api/skills` are for the page: sending `content` approves exactly that text, and turning on text nobody approved is refused without it. `GET /api/tasks/{id}/skills?place=plan` previews the exact prompt text, and `PUT {required: [ids]}` sets the required skills. Agents use only `POST /api/skill-reads` and `POST /api/skill-proposals`, through `read_skill` and `propose_skill`. The built-in writing style is connected in `skills.DefaultWritingStyle`, which every prompt passes to `Packet.WritingStyle`.
- `work_queue` reports live coordination and overlaps. `task_brief` combines a compact task handoff and paged memory from `GET /api/tasks/{id}/memories?details=1`. The response contains `entries`, `projects`, `omitted` and `taskRevision`. Without the query flag the endpoint returns the entries array. MCP callers can include the queue’s `taskRevision` in `task_brief`. Every nonzero `memoryOffset` requires the initial brief’s `memoryRevision`. Restart pagination if either snapshot changes. `propose_memory` uses `POST /api/memory-proposals` to create an inactive suggestion. Stages and follow-ups commit their suggestions with the task event.
- **MCP compatibility change.** Call `publish_preview` before `publish_pull_request` and `push_update_preview` before `push_accepted_update`. Repeat the reviewed plan arguments plus the returned `taskRevision` and `previewDigest`. Confirmations recompute the preview and reject changes. `update_branch` actions `push` and `discard` require the inspected `get_task` revision.
- Live elapsed/progress indicators, observational routing evidence, opt-in desktop decision notifications, structured repository command editors and multi-repository delivery summaries.

A task's board override only changes its displayed column. It never grants implementation or final acceptance. Auto mode is a recorded, task-scoped human delegation. Failed checks, missing structured handoffs, unresolved reviews and modified accepted source block progression.

Editing prepared task requirements revokes the selected approach and Auto delegation and returns the task to planning. Repository scope stays fixed after any workspace preparation; use a continuation for another scope. Long activity histories use bounded windows: loading earlier events pauses live appends until **Jump to latest**.

Each task checkout has one writer at a time (a stage, publication, a terminal, an operator turn that edits), across Go processes too; tasks in separate worktrees of one repository run in parallel up to the concurrency setting. State the worktrees share (adding or removing a worktree, checkpoint refs, fetch, push) changes only under a short, queued repository lock. Accepting, approving, pausing and resolving a blocker never wait on another task. A queued task reports what it waits for (an agent slot, its checkout, the repository lock) in `waitingFor`, and `/api/health` reports agents holding a slot as `running` and waiting jobs as `queued`.

### Shared Git settings

All checkouts of a repository share one Git config file, and a plain copy of a task checkout still points at it. A test suite that sets up Git in such a copy can break every checkout.

- **Prevention.** Agents are told to keep Git out of plain copies. New task worktrees use a relative `.git` pointer, so Git usually refuses to run in a copy placed elsewhere. It can still work when the copy sits at a depth where the relative path leads to the repository.
- **Detection.** Relay compares `core.worktree`, `core.bare`, `core.hooksPath`, `core.fsmonitor` and `core.sshCommand` before and after every agent run. A change blocks the task and names the file, the setting, both values and the command that undoes it. Any task whose Git command fails because of `core.worktree` or `core.bare` names that cause too.
- **Repair.** Relay never edits the config. Run the command, then resume the task.

## Pull request checks

Scheduled checks never start an agent to read a pull request. `gh` repositories are read with `gh`. Every other repository uses a status script, one per repository, kept in the `status-script:<repositoryId>` metadata record.

- **Contract.** The script gets the pull request's address as its only argument and prints one JSON object with the `publication` and `feedback` shapes in `internal/harness/schema/monitor.json`. Agent answers and script output go through the same `parseObservation`.
- **Writing.** Turning monitoring on, or a watched repository with no record yet, starts one agent run with the `monitor-script` schema. Relay runs the returned text once inside that run and stores it as a proposal with the result. An interrupted first run is started once more. A failed one waits for a person.
- **Approval.** `POST /api/status-script` takes `action` (`approve`, `reject`, `remove` or `request`), `repositoryId`, `taskId`, and the `hash` of the text for approve and reject. It needs the session token and Relay's own `Origin`, so MCP and assistant tools cannot call it. `GET` with `repositoryId` and `taskId` returns the record. Archives never carry an approval.
- **Running.** Each check compares the text with its approved SHA-256, writes it to a new private directory, and runs its `#!` interpreter there under the process supervisor with a 60 second limit and 512 KB of output. No checkout is needed, so a cleaned-up task can still be watched. The schedule is the one `gh` uses.
- **Repair.** Three failures in a row, at least four minutes apart, ask for a repair, or eight while all of them look like network trouble. At most one repair starts per repository in 24 hours. The approved script keeps being tried until a person approves the repaired one.

## Storage

Warning and critical limits apply to state, workspace and explicitly monitored volumes. Critical pressure blocks new work; it does not kill a running agent or invoke a debugger. Checkpoints store incremental Git objects rather than directory copies. The latest 100 snapshots and snapshots referenced by continuations are retained; Git's normal object maintenance controls eventual collection of unreferenced objects.

An accepted, published task offers **Clean up workspace**. It removes only this instance's clean ordinary worktrees, preserving branches, pull requests and checkpoints. Dirty files block removal. Ignored files require a separate explicit choice. Attached checkouts, external managed workspaces and shared build caches are excluded. Reopen work through a checkpoint continuation. Cleanup is explicit, not an unattended global deletion policy.

Relay compresses older history without dropping any of it. A minute after it starts and every 30 minutes after that:

- Each task keeps its newest 256 or so events as rows in `events`. Older ones move, up to 128 at a time, into compressed blocks in `event_blocks`. A block is read back and compared before its rows go, and every read, export and page works the same either way.
- An attempt's `stdout.jsonl` under `artifacts/` becomes `stdout.jsonl.gz` a day after it was written. Read it with `gzip -dc`.
- With no agent, chat or terminal working, Relay returns unused database space to the disk. Requests wait during this, about three seconds for a 400 MB database.

A build from before event blocks opens the same database and keeps working, but shows and exports only the events still kept as rows. The rest reappears in a newer build. Keep a copy of the state directory before going back to an older build for long.

## Export and migration

Settings can download a bounded `.tar.gz` snapshot while this instance runs. It includes database records, configuration and image attachments with SHA-256 checksums. It excludes worktrees, caches, build output and process capabilities. Exported configuration can contain private repository paths and commands; keep archives private.

For a stopped Go instance:

```sh
.relay/bin/relay-go --data-dir .relay/rewrite-state --export-state /path/to/new-backup.tar.gz
.relay/bin/relay-go --import-state /path/to/new-backup.tar.gz --data-dir /path/to/absent-state
```

Legacy migration reads only a stopped, checkpointed source or an offline copy. It refuses the legacy server lock and nonempty SQLite WAL. It never creates a marker, lock or SHM file in the legacy source:

```sh
.relay/bin/relay-go --export-legacy /path/to/offline-legacy-state --export-state /path/to/new-backup.tar.gz
```

Imports validate inventory, sizes, checksums, record structure and paths before atomically installing into an absent directory. Existing destinations cannot be overwritten, including by concurrent import attempts. The expanded archive is capped at 16 GiB, ten million records and 5,000 attachments. Builds from before this limit refuse archives over 512 MiB. Imports retain tasks, activity, conversations and checkpoint descriptions as **read-only history**. They remove workspace authority, approvals, Auto delegation and process capabilities; providers, imported memory and imported skills are disabled, and skill suggestions are dropped. Imported planning projects are archived. Review configuration, enable providers, then choose **Create fresh draft** on an imported task. This deliberately avoids adopting another instance's live worktrees or stale test evidence. Imported checkpoint descriptions do not include the original repository's Git objects and cannot restore source.

## Validation

```sh
cd go
go test -race -p 2 ./...
go vet ./...
cd ../web
pnpm run check
pnpm test
pnpm run test:e2e
pnpm run test:workspace
```

Browser tests use disposable state and repositories. Install Playwright Chromium or set `RELAY_CHROME` to a compatible browser executable. From the repository root, `pnpm test` and `pnpm run check` run the Go and web suites together. Parity tests compare against recorded answers from the original Node implementation (`internal/legacytest`).

## Operational limits

Continuations and debugger runs use fresh provider sessions with retained workspace/context, rather than resuming native sessions. Supervision cancels process groups and private tmux sessions; it is not an OS sandbox. A descendant that deliberately detaches can escape ordinary process-group cancellation. Source reads can overlap a running worker and include revision evidence; they are not atomic filesystem snapshots.

Claude and Codex workspace-chat adapters have been smoke-tested with real installed CLIs. Pi's restricted tool adapter has protocol tests, but needs a launcher that allows disabling bundled tools/extensions. A managed launcher that refuses those flags returns an actionable error; Relay does not bypass its policy or silently grant extra tools. Model availability, authentication and permissions still depend on each installed provider.
