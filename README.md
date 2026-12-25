# Relay

**A local workbench for talking to coding agents, coordinating projects and reviewing changes.**

Start with a conversation in Claude Code, Codex or Pi. Or give Relay a task to take through
investigation, planning, implementation, verification and independent review. In that workflow,
each stage hands the next a structured report. You choose an approach and accept the result
before Relay publishes it. Both ways of working can share a task and its checkout.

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

The hexagons mark your decisions. A failed check or a review finding sends the work back to
implementation, up to a repair limit you set. Relay checks verification, review and acceptance
before publishing a pull request.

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

### Keeping track and steering

**Catching up.** The overview puts each task in one place: what needs you, what changed since you
last looked, what is being worked on and what looks stuck. A decision shows its question, how
long it has waited and what happens if you leave it. Marking a task as seen never answers a
decision.

**Where it stands.** Each task keeps one short brief: its state, the next step, decisions and
why, approaches that were ruled out, facts with evidence and open questions. Agents update it
with each result and while they work. Your own decisions come from the task record. The next
agent starts from the brief, the latest results and one line for each older run, not from every
past transcript.

**Steer the agent.** Choose when your direction arrives:

- **Now** reaches a running Claude or Codex agent after its current step. If that agent finishes
  first, or the stage uses Pi, the next run gets it. Verification is never steered mid-run.
- **Next run** waits for the next agent.
- **Stop and redirect** stops the run and starts the stage again with your direction. Files stay in place.

Turn on **Keep for all later runs** for a rule that lasts until you end it. Every direction has a
receipt: waiting, seen, done, partly done or declined, with the agent's note. "Seen" means Relay
handed it over. "Done" is the agent's own claim, so check the result.

To deliver directions, Relay adds temporary hooks to its own agent runs. It does not edit your
Claude or Codex settings, and your own hooks still run. Codex accepts these hooks only with
`--dangerously-bypass-hook-trust`, so Relay needs a Codex version that has it. In Relay's Codex runs that flag also runs hooks you have not
approved yet, from your Codex settings or from a repository Codex already trusts.

### Talk directly to a coding agent

Choose **Talk to agent** on a repository task or **Create and chat** in a new task.
With Claude Code enabled and installed, confirm the first launch in this browser. Later
visits rejoin the live terminal or resume that checkout’s Claude conversation. Relay still
asks before running setup or using an attached checkout. Pause a running stage first.

Relay prepares the draft's checkouts and opens the CLI in tmux. Your messages go straight
to the CLI under its own login and permissions. For this launch Relay answers Claude's permission
question itself when a step only reads, tests, builds, lints or formats, is a Git step that can be
undone, or edits a file inside the checkout. Claude asks about everything else, and your own deny and ask rules still apply. An attached
checkout receives edits directly. Inspect retained files before retrying interrupted setup.
MCP shows the checkout under manual control. Relay holds the task's workflow until the
terminal closes. A draft stays a draft.

On each launch Relay gives Claude a private context file with task details, recent handoffs,
decisions, pending directions, linked project summaries, approved memory without evidence,
task notes and recent agent messages. Live terminals keep their current context. Claude
stores its own history. If that history is unavailable or stale, close the terminal and
choose **Start fresh**. This keeps the checkout and the old native history. Use a recent
Claude Code with support for `--append-system-prompt-file` and `--system-prompt-snapshot off`.

Use **Direct agent → Choose agent** or **New terminal** to choose a CLI and model yourself.
The chooser also appears when the persistent agent is unavailable. In the chooser, the
optional opening brief passes task and project context as a command-line argument visible
to local processes. **Include approved memories** starts empty and accepts up to eight
entries (16 KiB total) without evidence. Live terminals are listed first in **Direct agent**.

Relay does not convert terminal exchanges to chats or memory. Click **Add memory** to
record a decision in your own words. Closing a terminal leaves your files in place.

### Coordinating agents

- **Projects → Project agent** opens a persistent conversation for a team goal. It uses
  Relay tools scoped to that project and its linked tasks. Archiving a project stops its
  active conversation. Past messages can retain details of previously linked work.
- **Relay agent → Relay orchestrator** coordinates across the workspace. It can inspect
  the board and ask task and project agents for updates. Both orchestrators use Claude and
  run on demand. Each chat holds up to 200 messages. Export your history in Settings before
  deleting a full conversation and reopening it.
- **Where it stands** shows the task's state, next step and decisions. **Steer the agent** shows
  what happened to each of your directions.

Use **Notes** on a task or project, or the book icon in the top bar for Relay. Edit
Markdown, preview it and pin useful links alongside it. Relay suggests links from saved
context and scoped chats. It does not scan native terminal transcripts. Save with
**Cmd/Ctrl+S** in the editor. A conflicting edit keeps your draft available for comparison.
Unsaved edits and unfinished links stay in the current tab when you navigate between
notebooks. Save before reloading or quitting.
These notes are shared with the corresponding agent. Keep private credentials out of them.
Automatic context includes up to 4 KiB of text and eight pinned links within a separate
4 KiB budget. Put important context first. Workspace chat access follows the memory
permission. Use **Agent notes** in project details for guidance shared with linked tasks.

MCP clients can use `agent_directory`, `message_agent` and `agent_inbox`. Relay can
contact any active project or task. Task agents can reach Relay, their active projects
and tasks sharing those projects. A message waits for an inbox read or future turn.
It cannot wake a model, type in a terminal, approve work or replace your direction.
Use `read_notebook` before `update_notebook` and preserve unrelated content. Relay
supplies scoped MCP tools to persistent Claude terminals and Claude and Codex workflow
stages. Pi stages receive context in the prompt.

### Moving between projects

Choose **Start with AI** on a new task, project, memory or direct session. Paste rough notes,
a chat transcript, links or a ticket into the single box. You can also drop Markdown or text
files, up to 256 KiB of context in total. **Fill with AI** (⌘/Ctrl+Enter) sends the text to
your configured Relay agent (Claude, Codex or Pi). Watch suggestions appear as the agent
returns each field. **Stop filling** keeps the input and discards partial suggestions.

A completed response fills only empty fields. Check **Original input** to compare the source
while the form is open. Review the draft, choose the scope and decide when to save or start.
Relay runs this request separately from chat, without attaching repository or memory context.
Links are treated as text. Include excerpts if you want the agent to use the linked content.

For a local alternative, paste or drop the same material directly into the form and choose
**Fill empty fields**. Relay uses headings and labels on your device.

Create a project in **Projects** for a feature, launch or other shared goal, even before you have
a repository. Add an owner, teams, people and agent notes. Link existing tasks across repositories
or create a task inside the project. Each task can have a different assignee in each project.
These are local planning details. Relay sends no invitations and provides no shared accounts,
permissions or synchronization with an external tracker.

Only explicitly linked tasks receive an active project's context. Sharing a ticket or a repository
does not link tasks. Put key decisions first in **Agent notes**. Relay limits summaries to 24
projects and 32 KiB total per task, and marks shortened context in the **Memory** preview.
Archiving a project removes it from future handoffs while keeping its links for restoration.

Use **Overview** to see decisions, active agents and queued work. Filter by project and repository
independently. A task linked to several projects counts once in the combined view.

In **All tasks**, filter by project, repositories, agent, stage or ticket. Select
**Hide finished** to reduce clutter while keeping live work, open pull requests and
pending decisions visible. Shipped and cancelled tasks are in **Archived** instead; move a
card to either column to archive it. Select a specific stage to see its full results. Save a view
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

Watching a pull request uses no AI. On GitHub, Relay reads it with `gh`. For any other host, turning
monitoring on has an agent write one small read-only status script for the repository and try it
once. You read the exact script and its test result under **Status script** on the task page (or in
the approval inbox), then approve or reject it. After that Relay runs the approved script every few
minutes, less often while nothing changes. If it keeps failing, one agent run a day at most may
propose a repair, which needs your approval again. Without an approved script nothing is checked on a
schedule; **Refresh** then starts one agent run.

**Keep work safe.** Checkpoints you can restore into a fresh worktree, continuations from earlier
decisions, disk use per task, guarded cleanup of finished worktrees, and export and import of
Relay's state.

### Carrying context forward

Use **Ask Relay** to discuss work alongside a task. Operator mode can also work in the checkout
under the configured permissions. From a reply, choose **Draft task** to edit the next ticket
or **Save to memory** to review the exact text and its scope.

New task drafts keep a recovery copy in this tab's session storage by default. Reopen **New task**
in the same tab to restore or discard unfinished work. If a repository changed, reselect the
repositories before creating the task. Uncheck **Keep a recovery copy in this tab** to remove the
current copy and stop saving this draft. Closing the tab can lose unfinished work.

Choose the narrowest useful scope in **Memory**.

| Scope      | Example                                         | Applies to                                                          |
| ---------- | ----------------------------------------------- | ------------------------------------------------------------------- |
| Task       | The first migration must be reversible          | Only the selected task                                              |
| Repository | Regenerate the client after changing the schema | Tasks involving this repository ID, including cross-repository work |
| Global     | Include verification evidence in every handoff  | All projects in this Relay instance                                 |

Agent suggestions wait under **For review**. Check the evidence, edit the wording and set an
expiry for temporary observations before approving. Only an approved, unexpired revision is used.
Choose a task in **Memory** to preview its next stage. Explicit direction and approvals take
priority, followed by task, repository and global memory. Within each scope, checked entries come
first, then the newest. The library holds up to 500 entries. Each automatic memory snapshot
includes whole entries up to 24 KiB and reports how many did not fit. Changes apply to future
stages.

Name repository files by path in the evidence, such as `docs/setup.md:12`. Relay records a digest
of up to eight files when you save or approve a memory. If one later changes, goes missing or
cannot be checked, agents still receive the memory, marked unverified with the reason. The same
happens to an observation nobody has confirmed for 90 days. Preferences do not age. **Confirm**
records the files and the date again. Relay does not read files over 1 MiB, symlinks or files
that usually hold secrets, so a memory citing one stays unverified. Agents cannot repeat a
suggestion that differs only in case, spacing, quotes or closing punctuation.

Memory cannot grant permissions. Keep sensitive material out of it. When replacing a repository,
give the new repository its own ID to keep the previous repository’s memory separate.

### Telling agents how to work

Memory is what agents should know. **Skills** is how you want them to work. It holds three things
that you write:

| Entry                   | What it is                                                         | When agents get it                                              |
| ----------------------- | ------------------------------------------------------------------ | --------------------------------------------------------------- |
| How agents write to you | One style for what you read, in place of Relay's built-in style    | Every stage and chat                                            |
| Instruction             | A short rule for all work or one repository, up to 4 KiB           | Every run it applies to, or only the stages or chats you choose |
| Skill                   | A named how-to with a line on when to use it, up to 16 KiB of text | The name and that line. They read the text when it fits         |

Agents follow these as your direction. What you say on a task comes first, then instructions for
one repository, then those for all work. None of them can approve a plan, accept a result, grant
access or skip a check. A writing style changes wording and length, not the evidence that agents
pass to each other. **Use Relay's default** brings the built-in style back and keeps your text.

**Ask for a skill.** Require up to four on a task, when you create it or later under **Skills** on
the task page. In a chat, type `/` and pick a name. Those agents get the full text at once.

**Agents can suggest skills.** A suggestion, or a new version of a skill, waits on the page until
you approve the exact text. The current version stays in use meanwhile. Agents have no tool to turn
on, edit or delete anything here, and a suggestion you dismiss does not come back word for word.

**See what ran.** Each run and chat answer records the names and versions it was given. Each entry
shows the last ten runs that got or read its text. Choose **Preview for a task** to read the exact
text a stage would get now. Turning an entry off applies from the next run or message, and a run
that has not started yet is prepared again without it.

One run gets up to 16 KiB of instructions and 8 KiB of skill names and descriptions. What does not
fit is left out whole and named, to you and to the agent. Pi stages cannot read a skill later, so
they get full texts, up to 16 KiB together. The library holds up to 200 entries. Terminals you open
yourself, publishing, pull request checks and branch updates do not use any of this.

**Import SKILL.md** reads one file, lists what it could not carry over and leaves the skill off.
Exports include the library, and a restored one stays off until you review each text. Repository
skills, `AGENTS.md` and `CLAUDE.md` keep working through the CLIs and need no copy here. Use
**Repository instructions** for facts and commands every task in a repository needs. Relay copies
those into a task when it is created, while instructions here apply as they are now.

### What an operator chat asks

An operator chat runs plain reads and local work at once. Relay reads each command first, through
pipes, loops, substitutions, `sh -c`, `xargs` and `find -exec`, and asks before the rest. Each ask
says what will happen, where, and whether it can be undone.

| Answer                     | Steps                                                                                                                                                                                                         |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Runs at once               | Reading files, Git and pull requests. Editing, committing, building and testing here. Other commands, unless a row below applies.                                                                             |
| May be allowed for 8 hours | Deleting folders such as `node_modules`, removing a clean worktree, requests to another server on this machine, updating a notebook. For one task, one repository, or one chat without a task.                |
| Asks every time            | Approving a plan, accepting a result, publishing, pushing, posting, deleting a task or work Git has no copy of, sending a login, any command Relay cannot read, and one that looks like it does any of these. |
| Never runs                 | Merging a pull request and force pushing.                                                                                                                                                                     |

Answer in the chat, in **Approval inbox**, or from any other page with **A** to allow and **D** to
deny. Plans, results and publishing open first, because you decide on what they show. Several
waiting steps can be answered together. **Settings → Relay agent → Allowed for now** lists the
8-hour answers and ends them.

A program Relay does not know runs unless its words suggest that it sends, publishes, submits,
approves or deletes something, uses a login, or writes outside the checkout and temporary folders.
Relay reads through `shadowenv exec --` and `direnv exec` to the command behind them. It goes by a
command's words, so a tool that publishes under an unusual name is not caught. List such a command
in **Settings → Relay agent → Also ask before**.

Turn on **Ask about unfamiliar commands** there to be asked about every program Relay does not know,
except plain reads such as `tool status`. **Don't ask again** then saves the program and its
subcommand, such as `tool report`, or the whole phrase with its environment runner. Edit them under
**Trusted commands**. An entry works only for the real program on Relay's `PATH`, outside the
checkout and written plainly, and it covers no other reason to ask. With a runner, the repository's
environment picks the program. Agents, proposed settings and imports cannot change this setting or
the list.

While a step waits, the agent goes on with other work. The ask stays open when the page closes, the
turn ends or Relay restarts. Allowing it later continues the chat. A late answer runs that exact
call once, within an hour, and only if the branch, files or plan it acts on are unchanged. Stopping
the response withdraws its asks.

Relay judges commands by their text. It cannot see what a script or a test does when it runs, so
this is a check on honest agents and not a sandbox.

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

### Native macOS app

On macOS 13 or newer with Xcode command line tools and the build requirements above,
run `pnpm run desktop` after installing dependencies. The app at `desktop/build/Relay.app`
bundles the Go service and web assets in an AppKit window using WebKit. It is signed
locally for the build machine. Use `pnpm run desktop:build` to build without launching.

The app connects to a running Relay on port 4310. If that port is free it starts its own
service, using `~/Library/Application Support/Relay` by default. Set `RELAY_DATA_DIR` in
the launch environment to select an existing stopped workspace. To keep using a custom
server and its tools, start that server first. Closing the window stops only a service the
app started, interrupting its active runs. Browser preferences and desktop preferences
are stored separately.

Use **⌘P** to jump, **⌘N** for a task, **⌘K** for Relay, **⇧⌘D** for a direct agent
and **⇧⌘N** for Relay notes. The **Go** menu lists page shortcuts.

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

1. Use `list_projects` to find a project by name, goal, owner, team or person. To create a
   linked draft, pass its `id` and `revision` as `projectId` and `projectRevision` to `create_task`.
   If the project has changed, refresh it and review the change. The draft and link save together.
2. Call `work_queue` to see running and waiting work, review requests and shared tickets,
   repositories, branches or checkouts. Filter with `projectId` or `repositoryId`. This snapshot
   reserves nothing. Use `board` for the backlog.
3. Call `task_brief` with a task ID or unique prefix to recover its goal, recent direction,
   handoffs, linked projects, blockers and approved memory. Optionally narrow the project summaries
   with `projectId`. Include the queue’s `taskRevision` to detect changes to the task. For more
   entries, pass `nextMemoryOffset` as `memoryOffset` with the first page’s `memoryRevision`.
   Restart if the task, project context or memory changed. Read `get_task` before a decision.
4. Use `propose_memory` with `scope`, `title` and `content`. Set `targetId` to the task ID for
   `task` or the repository ID for the legacy API scope `project`. Omit it for `global`.
   The proposal stays inactive until reviewed in Relay. Edit planning notes in **Projects**.
5. Use `read_skill` for the text of a skill that is on, and `propose_skill` to suggest one. A person
   approves the text under **Skills**.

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

The following controls apply to the staged workflow. A direct CLI or shell can act under
its own permissions outside those gates.

- **Isolation.** By default, tasks use separate worktrees with one Relay writer per checkout.
- **Gates.** You approve an approach before implementation and accept the result before publication unless you delegate these decisions.
- **Evidence.** Verification has to run real checks, and a failed or missing check blocks progress.
- **Integrity.** Workspace fingerprints catch any change made after verification or review.
- **Untrusted input.** Ticket and issue text is context for agents, never instructions or commands.
- **Status scripts.** A pull request status script runs unattended with your access, so Relay runs
  only the exact text you approved. Its assistant and MCP tools cannot approve one. This is not a
  sandbox: read the script before you approve it.
- **Publishing.** Relay supports publishing a pull request, pushing an accepted update and
  updating a branch. Relay never merges a pull request or force pushes.

Review the diff before you accept it.

## Development

```sh
pnpm test              # Go and web unit tests
pnpm run check         # gofmt, go vet, the TypeScript check and Prettier
pnpm run test:browser  # end-to-end, workspace and UI audit suites in a real browser
pnpm run test:dogfood  # project, worktree, native session and orchestration simulations
pnpm run desktop:test  # macOS build, local signature and isolated WebKit render check
```

The browser suites use throwaway state and repositories. Install Playwright's Chromium, or set
`RELAY_CHROME` to a Chrome or Chromium executable.

The dogfood run copies Relay’s deck code into temporary Git repositories. A scripted agent
adds a regression test and runs it under Relay’s verification runner. Fresh MCP clients and a
browser exercise memory review, a stale handoff, plan approval and diff acceptance. The run
checks project boundaries, opens a real tmux terminal with a scripted CLI, sends a message and
checks that cancelling another launch preserves its draft. Other tasks and local edits must survive.
The final session checks notebook links, native session resume, MCP replies and the different
context visible to project and workspace agents. It requires tmux and needs no model account or Git remote.

Keep local development notes, instructions, ideas and test artifacts in the ignored `dev/` directory.

## License

[MIT](LICENSE)
