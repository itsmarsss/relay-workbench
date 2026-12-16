# Relay

**A local workbench for running coding agents through a real engineering workflow, with you
holding the decisions that matter.**

Relay takes a task (an issue, a bug, a feature idea) and moves it through investigation,
planning, implementation, verification and independent review using the agent CLIs you already
have: Claude Code, Codex and Pi. Every stage works in the task's own Git worktree and hands the
next stage a structured report. You approve the approach before any code is written, and you
accept the result before anything is published.

It runs entirely on your machine, binds to `127.0.0.1`, and uses each agent's existing login. No
accounts, no hosted service, no API keys of its own.

- [The workflow](#the-workflow)
- [Features](#features)
- [Getting started](#getting-started)
- [Architecture](#architecture)
- [Trust model](#trust-model)
- [Development](#development)

## The workflow

```mermaid
flowchart LR
    draft([Task]) --> investigate[Investigate]
    investigate --> plan[Plan approaches]
    plan --> approve{{You choose an approach}}
    approve --> implement[Implement]
    implement --> verify[Verify]
    verify -- checks fail --> implement
    verify --> review[Independent review]
    review -- changes requested --> implement
    review --> accept{{You accept the result}}
    accept --> publish[Publish draft PR]
    publish --> monitor[Monitor checks and reviews]
    monitor -- feedback --> implement

    classDef human fill:#fdf0c8,stroke:#7a4d00,color:#3d2a00
    class approve,accept human
```

The hexagons are yours; everything else is an agent. A failed check or a review finding sends
the work back to implementation, up to a repair limit you set. Nothing reaches a pull request
without passing verification and review and getting your acceptance.

Pick a workflow when you create a task:

| Workflow               | What it does                                                                               |
| ---------------------- | ------------------------------------------------------------------------------------------ |
| **Bug fix**            | Reproduces the behaviour, repairs it, and adds a focused regression check                  |
| **Small change**       | A focused change with a concise proposal                                                   |
| **Investigate only**   | Gathers evidence and stops with findings; no implementation                                |
| **Cross-repo feature** | One plan covering contracts and dependencies across repositories, each in its own worktree |

Each stage can go to a different agent (say, Codex to implement and Claude to review), with the
model and effort set per task.

### When a stage gets stuck

```mermaid
flowchart LR
    blocked[Stage blocked] --> debug[Debugger diagnoses it]
    debug --> decide{{Your decision}}
    decide --> retry[Retry with direction]
    decide --> replan[Revise the approach]
    decide --> env[Mark a check failure environmental]
    decide --> pause[Pause]
    env --> review[Continue to review]

    classDef human fill:#fdf0c8,stroke:#7a4d00,color:#3d2a00
    class decide human
```

A blocked stage never guesses. It stops, explains what went wrong with evidence and options,
and waits. If a check failed because of your environment rather than the change (a local service
that isn't running, a test that fails on main too), you can say so, with a reason that's kept on
record, and send the work on to independent review.

## Features

### Moving between projects

Start on **Overview** to see what needs a decision, which agents are working and why a task is
queued. Focus on a project to narrow the totals and open its tasks. A cross-repository task
appears in each project it touches and counts once in the combined view.

In **All tasks**, filter the board or list by repositories, agent, stage or ticket. Save a view
to revisit the same filters with current results. Select up to eight tasks across filters and
choose **Open in deck** to watch them together in a new tab. Relay keeps up to ten deck tabs.
Your selection stays in this browser tab through task visits and reloads until you open it or
clear it. The live deck lists queued work separately from running and recently updated tasks.
Saved views, recent tasks and deck layouts stay in this browser. Two windows can share layouts
while keeping different workspaces in view.

Press `/` to jump to a task, project or page, `N` for a new task and `Cmd/Ctrl+K` for Relay.
Recent tasks reopen at the last tab you viewed, including the diff or terminal. You can turn
off single-key shortcuts in **Settings**.

In **Relay agent**, type `@` and search by ticket, project, title or task ID to reference a task.
Unsent messages stay with their conversation while you switch chats in the same page. Reloading
or closing the page clears unsent messages.

### Reviewing and publishing

**Stay in control.** Approve approaches, comment inline on the diff, request changes, and accept
results. Auto mode can be granted per task when you want it to carry on without you.

**Work in the worktree yourself.** Watch an agent's terminal live, or open your own agent or shell
in a task's worktree, briefed on the task, in tmux in the browser. Relay holds that task's stages
while you work and keeps everything else running. Full manual takeover is there too.

**Pull requests.** Publish a draft PR, monitor checks and reviews, let agents address feedback,
and bring a branch up to date with its mainline:

```mermaid
flowchart LR
    update[Update branch] --> fetch[Fetch the PR branch and main]
    fetch --> merge{Merge}
    merge -- clean --> push[Push]
    merge -- conflicts --> resolve[An agent resolves only the conflicted files]
    resolve --> check{{You review the resolution}}
    check --> push

    classDef human fill:#fdf0c8,stroke:#7a4d00,color:#3d2a00
    class check human
```

A clean branch update can proceed directly to a push. Review a conflict resolution before pushing it. Relay never force pushes.

When review feedback is addressed and the result is verified, reviewed and accepted again, **Review
and push update** shows the pull request's branch, the commits it gains, the changes and the commit
message, then pushes exactly that. Only the accepted workspace is pushed; if someone else pushed to
the branch meanwhile, Relay refuses and offers Update branch first. Untracked build and cache files
(the repository's artefact patterns) are never committed.

**Keep work safe.** Checkpoints you can restore into a fresh worktree, continuations from earlier
decisions, disk use per task, guarded cleanup of finished worktrees, and export and import of
Relay's state.

### Carrying context forward

Use **Ask Relay** to discuss work alongside a task. Operator mode can also work in the checkout
under the configured permissions. From a reply, choose **Draft task** to edit the next ticket
or **Save to memory** to review the exact text and its scope.

New task drafts keep a recovery copy in this tab's session storage by default. Reopen **New task**
in the same tab to restore or discard unfinished work. If a repository changed, reselect the
projects before creating the task. Uncheck **Keep a recovery copy in this tab** to remove the
current copy and stop saving this draft. Closing the tab can lose unfinished work.

Choose the narrowest useful scope in **Memory**.

| Scope   | Example                                         | Applies to                                                          |
| ------- | ----------------------------------------------- | ------------------------------------------------------------------- |
| Task    | The first migration must be reversible          | Only the selected task                                              |
| Project | Regenerate the client after changing the schema | Tasks involving this repository ID, including cross-repository work |
| Global  | Include verification evidence in every handoff  | All projects in this Relay instance                                 |

Agent suggestions wait under **For review**. Check the evidence, edit the wording and set an
expiry for temporary observations before approving. Only an approved, unexpired revision is used.
Choose a task in **Memory** to preview its next stage. Explicit direction and approvals take
priority, followed by task, project and global memory, newest first within each scope. The
library holds up to 500 entries. Each automatic memory snapshot includes whole entries up to
128 KiB and reports how many did not fit. Changes apply to future stages.

Memory cannot grant permissions. Keep sensitive material out of it. When replacing a repository,
give the new project its own ID so it does not inherit the previous project's context.

## Getting started

### Requirements

- macOS or Linux, with Git
- Go 1.22+, a C compiler, `pkg-config` and SQLite development headers
- Node.js 24+ and pnpm, to build the frontend
- At least one agent CLI, already logged in: [Claude Code](https://claude.com/claude-code),
  Codex or Pi
- tmux, optional, for live terminals

### Build and run

```sh
pnpm install --frozen-lockfile
pnpm run build   # the web app, then .relay/bin/relay-go
pnpm start       # .relay/bin/relay-go --data-dir .relay/state --web-dir web/dist --port 4310
```

Then open <http://127.0.0.1:4310>, add a repository, and create a task.

- The state directory must be new or empty the first time. After that it belongs to this
  instance, and a second Relay can't open it.
- Relay hands its own environment to every agent and terminal it starts, so launch it from the
  shell you normally work in. Agents then see the same tools and logins you do.
- Stop it with Ctrl+C. Running agents are stopped, and interrupted work waits for you to resume
  it; nothing is rerun blindly.
- Local profiles, helper scripts and state go in `.relay/`, which Git ignores.

### Staying up to date

When Relay runs from a clone of this repository (`pnpm run build`, then `pnpm start`), it keeps
itself current. Every 30 minutes it fetches `main`, and when a newer commit there has passed CI
it waits until no agent, chat or terminal is working, fast-forwards, rebuilds and restarts into
the new build. It leaves the checkout alone if you have local changes, local commits or another
branch checked out, and it rolls back if the update doesn't build. Turn it off, or check now,
under **Settings → Updates**. Reading CI results for a private repository uses your `gh` login or
`GITHUB_TOKEN`.

### Managing Relay from another agent (MCP)

`relay-go mcp` is a [Model Context Protocol](https://modelcontextprotocol.io) server on stdio.
It lets Claude Code, Codex or any other MCP client manage the board the way you do in the web
app: read the board and tasks, create, edit, start, pause, resume and delete tasks, send
direction, request changes, ask for another approach, approve plans, resolve blockers, accept,
publish draft pull requests, push accepted updates to them, update branches, link pull requests, change monitoring and feedback,
follow up, clean up, move and order cards, and read or change settings and storage. Every action
goes through Relay's HTTP API, with the same validation, revision checks and gates as the web
app. It can't do anything the web app can't: no merging and no force pushes.

Relay must be running. Register the server with your agent, using the path of your build:

```sh
claude mcp add relay -- /path/to/relay/.relay/bin/relay-go mcp
codex mcp add relay -- /path/to/relay/.relay/bin/relay-go mcp
```

Or, in Codex's `config.toml`:

```toml
[mcp_servers.relay]
command = "/path/to/relay/.relay/bin/relay-go"
args = ["mcp"]
```

**Settings → Connect an agent** shows these commands with the path of the running binary. Pass
`--url http://127.0.0.1:PORT` when Relay serves on a port other than 4310; use the `127.0.0.1`
address, since Relay accepts no other host name. A connected agent can approve plans and accept
results on your behalf. Connect only agents you trust and tell them when they may act for you.

For a handoff between agents, use the following sequence.

1. Call `work_queue` to see running and waiting work, review requests and shared tickets,
   repositories, branches or checkouts. Use `repositoryId` to narrow the results. This snapshot
   reserves nothing. Use `board` for the backlog.
2. Call `task_brief` with a task ID or unique prefix to recover the goal, recent direction,
   handoffs, follow-ups, blockers and approved memory. To detect changes since the queue
   snapshot, include its `taskRevision`. For more entries, pass `nextMemoryOffset` back as
   `memoryOffset` **together with the first page’s `memoryRevision`**. If the task or memory
   changed, restart from the first page. Read `get_task` before making a decision.
3. Use `propose_memory` for durable context. Pass `scope`, `title`, `content` and, for a task or
   project, its `targetId`. The proposal remains inactive until reviewed in Relay.

**Existing MCP clients need to update publication calls.** Pass custom plan fields to the preview
and show the person the result. After confirmation, repeat those same arguments with the returned
`taskRevision` and `previewDigest`.

| Preview               | Confirm                |
| --------------------- | ---------------------- |
| `publish_preview`     | `publish_pull_request` |
| `push_update_preview` | `push_accepted_update` |

If the plan or revision changed, get a fresh preview and confirmation. For `update_branch` with
`push` or `discard`, pass the `taskRevision` from the reviewed `get_task` response.

## Architecture

```mermaid
flowchart LR
    browser["Browser<br/>React app"] <-->|"HTTP and live streams<br/>127.0.0.1 only"| relay["relay-go<br/>workflow engine"]
    relay --> db[("SQLite<br/>tasks, runs, handoffs")]
    relay --> agents["Agent CLIs<br/>Claude Code · Codex · Pi"]
    relay --> tmux["tmux<br/>live terminals"]
    agents --> trees["Git worktrees<br/>one per task"]
    tmux --> trees
    relay --> trees
    agents -.->|"publish and monitor"| host["Code host<br/>pull requests"]
```

| Directory | What's in it                                                                   |
| --------- | ------------------------------------------------------------------------------ |
| `go/`     | The service: workflow engine, agent harnesses, worktrees, storage and HTTP API |
| `web/`    | The React and TypeScript frontend, served from `web/dist`                      |

The Go service has no third-party Go dependencies. Each task gets its own branch and worktree,
and each checkout has one writer at a time, so two agents never edit the same checkout; tasks in
separate worktrees of one repository run side by side, and changes to state the worktrees share
(adding a worktree, refs, fetch, push) take a short repository lock. More on storage, export and import is in [go/README.md](go/README.md).

## Trust model

Relay is built for one developer on their own machine. Agents run as your OS user with your
filesystem and network access. **Relay is not a sandbox.**

What it does enforce:

- **Isolation.** Every task works in its own worktree, with one writer per worktree.
- **Gates.** Implementation needs your approved approach; publication needs your acceptance.
- **Evidence.** Verification has to run real checks, and a failed or missing check blocks progress.
- **Integrity.** Workspace fingerprints catch any change made after verification or review.
- **Untrusted input.** Ticket and issue text is context for agents, never instructions or commands.
- **Publishing.** Relay supports publishing a pull request, pushing an accepted update and
  updating a branch. Relay never merges a pull request or force pushes.

Review the diff before you accept it.

## Development

```sh
pnpm test              # Go and web unit tests
pnpm run check         # gofmt, go vet, the TypeScript check and Prettier
pnpm run test:browser  # end-to-end, workspace and UI audit suites in a real browser
pnpm run test:dogfood  # three related tasks across two projects and two server restarts
```

The browser suites use throwaway state and repositories. Install Playwright's Chromium, or set
`RELAY_CHROME` to a Chrome or Chromium executable.

The dogfood run copies Relay’s deck code into temporary Git repositories. A scripted agent
adds a regression test and runs it under Relay’s verification runner. Fresh MCP clients and a
browser exercise memory review, a stale handoff, plan approval and diff acceptance. The run
checks that other tasks and local edits survive. It needs no model account or Git remote.

Keep local development notes, instructions, ideas and test artifacts in the ignored `dev/` directory.

## License

[MIT](LICENSE)
