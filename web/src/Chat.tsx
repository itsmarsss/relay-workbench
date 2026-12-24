import { NotebookButton } from './Notebook';
import { withProjects } from './project-links';
import { matchTasks, taskOption } from './TaskPicker';
import { assignChatDraft, chatDraft, forgetChatDraft } from './chat-drafts';
import { MemoryEditor } from './MemoryEditor';
import { taskProjects } from './board';
import { ProposalCard } from './Decisions';
import { RememberedPermissions } from './Asks';
import { groupProposals, type Proposal } from './approvals';
import { useEffect, useId, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { createPortal } from 'react-dom';
import { AnimatePresence, motion } from 'motion/react';
import { request, useMutation, useResource, useSession, Notice } from './Session';
import {
  Icon,
  CopyButton,
  OptionList,
  Select,
  ProviderIcon,
  RelayMark,
  providerName,
  type ListOption,
} from './UI';
import { Markdown } from './Markdown';
import { useImageUpload } from './ImageUpload';
import { Modal } from './Modal';
import { ModelSelect, EffortSelect } from './WorkspacePages';
import { asObject } from './task-data';
import type { Task } from './types';
import { ago } from './presentation';
import { useAnchoredPopover, revealOption } from './useAnchoredPopover';
import { GivenList } from './TaskSkills';
import { isOn, slashQuery, type GivenSkills, type SkillLibrary } from './skills';
import { AssistantTurn, type Decide } from './ChatTranscript';
import { fileHref, type Approval, type Call, type Part } from './chat-transcript';
type Message = {
  id: string;
  question: string;
  answer: string;
  status: string;
  error?: string;
  provider: string;
  model: string;
  effort: string;
  revisionOf?: string;
  mentions: string[];
  toolCalls: Call[];
  parts?: Part[];
  approvals?: Approval[];
  givenSkills?: GivenSkills;
};
type Chat = {
  id: string;
  name: string;
  taskId?: string;
  projectId?: string;
  orchestrator?: boolean;
  // operator: the working agent with shell, files, git and Relay task actions; otherwise Ask Relay.
  mode?: string;
  revision: number;
  updatedAt?: string;
  messages: Message[];
  proposals?: Proposal[];
};
type ChatMode = 'ask' | 'operator';
// New conversations are operator chats (Relay as a working agent that asks before outward steps)
// whenever Claude is enabled; Ask (read-only answers) stays one setting away.
const modeKey = 'relay-chat-mode';
function storedMode(): ChatMode | '' {
  try {
    const value = localStorage.getItem(modeKey);
    return value === 'ask' || value === 'operator' ? value : '';
  } catch {
    return '';
  }
}
function requestedChat() {
  try {
    return new URLSearchParams(location.hash.split('?')[1]).get('chat') || '';
  } catch {
    return '';
  }
}
function setChatURL(id: string) {
  const [base, query] = location.hash.split('?');
  const params = new URLSearchParams(query);
  if (id) params.set('chat', id);
  else params.delete('chat');
  history.replaceState(history.state, '', base + (params.size ? '?' + params.toString() : ''));
}
export function ChatPanel({
  projectId = '',
  taskId = '',
  compact = false,
  persistSelection = true,
}: {
  projectId?: string;
  taskId?: string;
  compact?: boolean;
  persistSelection?: boolean;
}) {
  const { bootstrap, projects = [], draftFromChat, refresh } = useSession(),
    list = useResource<Chat[]>(
      '/api/chats' +
        (projectId
          ? '?projectId=' + encodeURIComponent(projectId)
          : taskId
            ? '?taskId=' + encodeURIComponent(taskId)
            : ''),
    ),
    tasks = useResource<Task[]>('/api/tasks'),
    mutation = useMutation();
  const project = projects.find((p) => p.id === projectId);
  const projectTasks = new Set(project?.tasks.map((t) => t.taskId));
  const scope = projectId ? 'project:' + projectId : taskId;
  const [selected, setSelected] = useState(() => (persistSelection ? requestedChat() : '')),
    [capture, setCapture] = useState<Message | null>(null),
    [remembered, setRemembered] = useState(''),
    [cursor, setCursor] = useState(0),
    [activeMention, setActiveMention] = useState(0),
    [mentionOpen, setMentionOpen] = useState(false),
    [chatQuery, setChatQuery] = useState(''),
    [chatListOpen, setChatListOpen] = useState(false),
    [settings, setSettings] = useState(false),
    [renaming, setRenaming] = useState<Chat | null>(null),
    [rename, setRename] = useState(''),
    [deleting, setDeleting] = useState<Chat | null>(null),
    [provider, setProvider] = useState(''),
    [model, setModel] = useState(''),
    [effort, setEffort] = useState(''),
    [preferredMode, setPreferredMode] = useState<ChatMode | ''>(storedMode),
    [behind, setBehind] = useState(false);
  const chat = useResource<Chat>(selected ? `/api/chats/${selected}` : null),
    scroll = useRef<HTMLDivElement>(null),
    textarea = useRef<HTMLTextAreaElement>(null),
    mentionLayer = useRef<HTMLDivElement>(null),
    content = useRef<HTMLDivElement>(null),
    toggled = useRef(0),
    follow = useRef(true);
  const workspaceAgent = asObject(bootstrap?.config.workspaceAgent),
    selectedProvider = projectId
      ? 'claude'
      : provider || String(workspaceAgent?.provider || 'claude'),
    configuredModel =
      selectedProvider === String(workspaceAgent?.provider || 'claude')
        ? workspaceAgent?.model
        : undefined,
    displayModel =
      model ||
      String(
        configuredModel ||
          asObject(asObject(bootstrap?.config.harnesses)?.[selectedProvider])?.model ||
          providerName(selectedProvider),
      );
  const claudeEnabled = asObject(asObject(bootstrap?.config.harnesses)?.claude)?.enabled === true,
    newMode: ChatMode = projectId
      ? 'operator'
      : claudeEnabled && preferredMode !== 'ask'
        ? 'operator'
        : 'ask';
  const current =
      chat.data?.id === selected &&
      (chat.data.projectId || '') === projectId &&
      (chat.data.taskId || '') === taskId
        ? chat.data
        : null,
    running = current?.messages?.find((m) => m.status === 'running')?.id,
    queued = current?.messages?.filter((m) => m.status === 'queued') || [],
    waiting = current?.messages?.some((m) => m.approvals?.some((a) => a.status === 'pending')),
    // The open conversation's mode; before one exists, the mode a new one will get.
    operator = current ? current.mode === 'operator' : newMode === 'operator',
    // The operator runs on Claude, whatever the chat agent setting says.
    sendProvider = operator ? 'claude' : selectedProvider;
  const shownModel =
    operator && selectedProvider !== 'claude'
      ? String(asObject(asObject(bootstrap?.config.harnesses)?.claude)?.model || 'claude')
      : displayModel;
  const composer = chatDraft(scope, selected),
    { text, sending, error: sendError } = useSyncExternalStore(composer.subscribe, composer.read),
    { draft, editing } = text,
    hasTarget =
      !!list.data && (selected ? list.data.some((row) => row.id === selected) : !list.data.length),
    ready =
      !!bootstrap &&
      (!projectId || (!!project && !project.archived && claudeEnabled)) &&
      hasTarget &&
      (!selected || !!current);
  const active = useRef<string | null>(selected);
  const awaitingList = useRef('');
  useLayoutEffect(() => {
    active.current = selected;
    return () => {
      active.current = null;
    };
  }, [selected]);
  const setDraft = (value: string | ((draft: string) => string)) => composer.change(value);
  const uploads = useImageUpload((text) => setDraft((value) => value + text));
  const mentionID = useId();
  const chatNavigationID = useId();
  const chatListToggle = useRef<HTMLButtonElement>(null);
  const chatNavigation = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!chatListOpen) return;
    function outside(event: PointerEvent) {
      const target = event.target as Node;
      if (!chatNavigation.current?.contains(target) && !chatListToggle.current?.contains(target))
        setChatListOpen(false);
    }
    function escape(event: KeyboardEvent) {
      if (event.key !== 'Escape' || document.querySelector('dialog[open]')) return;
      setChatListOpen(false);
      chatListToggle.current?.focus();
    }
    document.addEventListener('pointerdown', outside);
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('pointerdown', outside);
      document.removeEventListener('keydown', escape);
    };
  }, [chatListOpen]);
  const mentionMatch = mentionOpen
      ? draft.slice(0, cursor).match(/(?:^|\s)@([^@\n]{0,60})$/)
      : null,
    mentionQuery = mentionMatch?.[1]?.toLowerCase(),
    taskSuggestions =
      mentionQuery === undefined
        ? []
        : matchTasks(
            withProjects(
              (tasks.data || []).filter((t) =>
                projectId ? projectTasks.has(t.id) : !taskId || t.id === taskId,
              ),
              projects,
            ),
            mentionQuery,
          ).slice(0, 7);
  // "/" offers the skills that are on, so the person can ask for one by name.
  const skillQuery = mentionOpen ? slashQuery(draft.slice(0, cursor)) : undefined;
  const skills = useResource<SkillLibrary>(skillQuery === undefined ? null : '/api/skills');
  const suggestions: ListOption[] =
    skillQuery === undefined
      ? taskSuggestions.map(taskOption)
      : (skills.data?.entries || [])
          .filter((row) => row.kind === 'skill' && isOn(row) && row.name.includes(skillQuery))
          .slice(0, 7)
          .map((row) => ({ value: '/' + row.name, label: row.name, detail: row.description }));
  useAnchoredPopover(suggestions.length > 0, textarea, mentionLayer, () => setMentionOpen(false), {
    maxHeight: 290,
  });
  useEffect(() => {
    if (!persistSelection) return;
    const followURL = () => setSelected(requestedChat());
    window.addEventListener('popstate', followURL);
    window.addEventListener('hashchange', followURL);
    return () => {
      window.removeEventListener('popstate', followURL);
      window.removeEventListener('hashchange', followURL);
    };
  }, [persistSelection]);
  useEffect(() => {
    if (!list.data) return;
    const listed = list.data.some((c) => c.id === selected);
    // A poll started before creation can finish before the requested refresh.
    // Keep the new selection until the list catches up or the detail request fails.
    if (selected && awaitingList.current === selected && !listed && !chat.error) return;
    awaitingList.current = '';
    if (listed) return;
    const id = list.data.find((c) => c.orchestrator)?.id || list.data[0]?.id || '';
    setSelected(id);
    if (persistSelection) setChatURL(id);
  }, [list.data, selected, persistSelection, chat.error]);
  useEffect(() => {
    const el = textarea.current;
    if (el) {
      el.style.height = 'auto';
      el.style.height = Math.max(30, Math.min(el.scrollHeight, 160)) + 'px';
    }
  }, [draft]);
  useEffect(() => {
    if (suggestions.length)
      revealOption(
        document.getElementById(mentionID),
        document.getElementById(`${mentionID}-${activeMention}`),
      );
  }, [mentionID, activeMention, suggestions.length]);
  // The view follows a streaming answer only while it is at the bottom; scrolling up stops
  // following (a button jumps back), and opening a tool line never moves the view.
  useEffect(() => {
    if (follow.current && scroll.current) scroll.current.scrollTop = scroll.current.scrollHeight;
  }, [current]);
  useEffect(() => {
    const el = content.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      // A tool line the person just opened grows in place; the view stays where they are.
      if (follow.current && scroll.current && Date.now() - toggled.current > 400)
        scroll.current.scrollTop = scroll.current.scrollHeight;
    });
    observer.observe(el);
    // toggle does not bubble; a capturing listener still hears every tool line opening.
    const opened = () => (toggled.current = Date.now());
    const area = scroll.current;
    area?.addEventListener('toggle', opened, true);
    return () => {
      observer.disconnect();
      area?.removeEventListener('toggle', opened, true);
    };
  }, [selected]);
  useEffect(() => {
    setActiveMention(0);
    setMentionOpen(false);
    follow.current = true;
    setBehind(false);
  }, [selected]);
  function toLatest() {
    follow.current = true;
    setBehind(false);
    scroll.current?.scrollTo({ top: scroll.current.scrollHeight, behavior: 'smooth' });
  }
  const taskData = useResource<Task & { repositories?: unknown[]; workspace?: string }>(
    taskId ? `/api/tasks/${taskId}` : null,
  );
  const roots = (() => {
    const value = asObject(taskData.data),
      entries =
        Array.isArray(value?.repositories) && value.repositories.length > 1
          ? value.repositories
          : [value];
    return entries
      .map((entry) => asObject(entry))
      .flatMap((entry) => [String(entry?.workspace || ''), String(entry?.workspaceRoot || '')])
      .filter(Boolean);
  })();
  const linkFile = taskId ? (path: string) => fileHref(taskId, path, roots) : undefined;
  const proposalGroups = groupProposals(current?.proposals || []),
    messageIds = new Set((current?.messages || []).map((m) => m.id));
  function decideProposals(ids: string[], decision: 'approve' | 'reject' | 'retry') {
    if (!ids.length) return;
    void mutation
      .run(
        `/api/chats/${selected}/proposal`,
        ids.length === 1 ? { proposalId: ids[0], decision } : { proposalIds: ids, decision },
      )
      .then(chat.refresh)
      .catch(() => {});
  }
  const decide: Decide = async (
    approval,
    decision,
    { reason, selected: chosen, scope, trust } = {},
  ) => {
    if (!current) return;
    try {
      await mutation.run(`/api/chats/${current.id}/permission`, {
        approvalId: approval.id,
        decision,
        ...(reason ? { reason } : {}),
        ...(scope ? { scope } : {}),
        ...(trust ? { trust } : {}),
        ...(chosen ? { selected: chosen } : {}),
      });
      follow.current = true;
      await chat.refresh();
    } catch {
      await chat.refresh();
    }
  };
  async function decideAll(ids: string[], decision: 'allow' | 'deny') {
    if (!current) return;
    try {
      await mutation.run(`/api/chats/${current.id}/permission`, { approvalIds: ids, decision });
      follow.current = true;
    } catch {}
    await chat.refresh();
  }
  function choose(id: string) {
    setSelected(id);
    if (persistSelection) setChatURL(id);
    setChatListOpen(false);
  }
  async function create(mode: ChatMode = newMode, orchestrator = false) {
    try {
      const value = await mutation.run<Chat>(
        '/api/chats',
        projectId || orchestrator
          ? { orchestrator: true, ...(projectId ? { projectId } : {}) }
          : {
              taskId,
              name: mode === 'operator' ? 'New operator chat' : 'New conversation',
              mode: mode === 'operator' ? 'operator' : '',
            },
      );
      if (!selected) assignChatDraft(scope, value.id, composer);
      if (active.current === selected) {
        awaitingList.current = value.id;
        choose(value.id);
      }
      void list.refresh();
      return value;
    } catch {
      return null;
    }
  }
  async function send() {
    if (!bootstrap || !ready || uploads.busy) return;
    // While an answer runs, a new message queues and is sent when it ends.
    if (!draft.trim() || mutation.busy || (running && editing)) return;
    if (!composer.start(text)) return;
    let value = current;
    if (!value) value = await create(newMode, !taskId && operator);
    if (!value) {
      composer.finish(text, 'Could not start a conversation.');
      return;
    }
    const mentions = [
      ...new Set([...draft.matchAll(/#task\/([a-f0-9-]{36})\/overview/g)].map((m) => m[1]!)),
    ];
    try {
      // Sending belongs to the conversation and can run concurrently with another chat.
      await request(`/api/chats/${value.id}/send`, bootstrap.token, {
        revision: running ? 0 : value.revision,
        ...(running ? { appendAfter: value.messages.at(-1)?.id } : {}),
        question: draft,
        mentions,
        ...(editing ? { revisionOf: editing } : {}),
        provider: sendProvider,
        model: operator && provider && provider !== 'claude' ? '' : model,
        effort: operator && provider && provider !== 'claude' ? '' : effort,
      });
    } catch (error) {
      composer.finish(text, error instanceof Error ? error.message : 'Could not send message.');
      return;
    }
    composer.finish(text);
    window.dispatchEvent(new Event('relay-data-change'));
    void refresh();
    if (active.current === value.id) {
      follow.current = true;
      await chat.refresh();
    }
    await list.refresh();
  }
  // Stop ends the answer; messages queued behind it come back to the composer, unsent.
  async function stop() {
    if (!current || !running) return;
    const held = queued.map((m) => m.question);
    try {
      await mutation.run(`/api/chats/${current.id}/stop`, {
        messageId: running,
        queuedIds: queued.map((m) => m.id),
      });
      if (held.length)
        setDraft((value) => [...held, value].filter((text) => text.trim()).join('\n\n'));
    } catch {
      // A different tab may have added a message or the next turn may already be running.
    } finally {
      await chat.refresh();
    }
  }
  function unqueue(id: string) {
    if (!current) return;
    void mutation
      .run(`/api/chats/${current.id}/unqueue`, { messageId: id })
      .then(chat.refresh)
      .catch(() => {});
  }
  function insertSuggestion(value: string) {
    const before = draft.slice(0, cursor);
    const start = before.lastIndexOf(value[0] === '/' ? '/' : '@');
    const task = taskSuggestions.find((item) => item.id === value);
    const inserted = task
      ? `[@${task.title.replace(/[\[\]\n]/g, ' ')}](#task/${task.id}/overview) `
      : value + ' ';
    const next = draft.slice(0, start) + inserted + draft.slice(cursor);
    setDraft(next);
    const position = start + inserted.length;
    setCursor(position);
    setActiveMention(0);
    requestAnimationFrame(() => {
      textarea.current?.focus();
      textarea.current?.setSelectionRange(position, position);
    });
  }
  return (
    <section
      className={`relay-conversations ${projectId ? 'project-chat' : ''} ${compact ? 'compact' : ''} ${chatListOpen ? 'chat-list-open' : ''} ${!current?.messages.length ? 'empty-conversation' : ''}`}
      aria-label={taskId ? 'Ask Relay' : 'Relay conversations'}
    >
      {!compact && !projectId && (
        <div className="chat-mobile-bar">
          <button
            type="button"
            ref={chatListToggle}
            onClick={() => setChatListOpen(!chatListOpen)}
            aria-expanded={chatListOpen}
            aria-controls={chatNavigationID}
          >
            <Icon name="chat" size={16} />
            Chats
          </button>
          <button
            className="icon-button"
            aria-label="New mobile conversation"
            onClick={() => void create()}
          >
            <Icon name="plus" size={16} />
          </button>
        </div>
      )}
      {!compact && !projectId && (
        <aside
          className="chat-navigation"
          ref={chatNavigation}
          id={chatNavigationID}
          aria-label="Chats"
        >
          <div className="section-heading">
            <strong>
              Chats <span>{list.data?.length || 0}</span>
            </strong>
          </div>
          {!taskId && claudeEnabled && (
            <button
              type="button"
              className="new-chat-button"
              disabled={mutation.busy}
              onClick={() => void create('operator', true)}
            >
              <Icon name="relay" size={16} />
              Relay orchestrator
            </button>
          )}
          <button
            type="button"
            className="new-chat-button"
            disabled={mutation.busy}
            onClick={() => void create()}
          >
            <Icon name="plus" size={16} />
            New chat
          </button>
          <label className="chat-search">
            <Icon name="search" size={16} />
            <input
              aria-label="Search chats"
              placeholder="Search chats"
              value={chatQuery}
              onChange={(event) => setChatQuery(event.target.value)}
            />
          </label>
          <div className="chat-list">
            {list.data
              ?.filter((row) => row.name.toLowerCase().includes(chatQuery.toLowerCase()))
              .map((row) => (
                <div key={row.id} className={row.id === selected ? 'active' : ''}>
                  <button
                    onClick={() => {
                      choose(row.id);
                      setChatListOpen(false);
                    }}
                  >
                    <span>
                      <strong>{row.name}</strong>
                      <small>{ago(row.updatedAt)}</small>
                    </span>
                  </button>
                  <button
                    className="icon-button"
                    aria-label={`Conversation settings: ${row.name}`}
                    title="Conversation settings"
                    onClick={() => {
                      setRenaming(row);
                      setRename(row.name);
                    }}
                  >
                    <Icon name="more" size={15} />
                  </button>
                </div>
              ))}
          </div>
          <button className="text-button" onClick={() => setSettings(true)}>
            <Icon name="settings" size={16} />
            Agent settings
          </button>
        </aside>
      )}
      <div className="chat-conversation">
        <header className="chat-header">
          <div>
            {compact && (list.data?.length || 0) > 1 ? (
              // The dock has no chat list beside it: switch between this task's (or the
              // workspace's) conversations here.
              <div className="chat-switcher">
                <Select
                  label="Conversation"
                  value={selected}
                  options={(list.data || []).map((row) => ({
                    value: row.id,
                    label: row.name,
                    detail: `${row.mode === 'operator' ? 'Operator' : 'Ask'} · ${ago(row.updatedAt)}`,
                  }))}
                  onChange={choose}
                />
              </div>
            ) : compact ? (
              current && <h2>{current.name}</h2>
            ) : (
              <h1 data-overflow>
                {projectId ? project?.name || 'Project agent' : current?.name || 'Relay'}
              </h1>
            )}
          </div>
          <div className="inline">
            {projectId && (
              <>
                <a href={'#projects?id=' + encodeURIComponent(projectId)}>View project</a>
                <NotebookButton address={scope} name={project?.name || 'Project'} />
                {current && (
                  <button
                    type="button"
                    className="icon-button"
                    aria-label="Project conversation settings"
                    onClick={() => {
                      setRename(current.name);
                      setRenaming(current);
                    }}
                  >
                    <Icon name="more" size={16} />
                  </button>
                )}
              </>
            )}
            <span
              className={`chat-mode ${operator ? 'operator' : 'ask'}`}
              title={
                projectId
                  ? 'Coordinates linked tasks using Relay tools'
                  : operator
                    ? 'Operator: works in your tools and asks before pushing, posting or deleting'
                    : 'Ask: reads and answers; changes go through proposals'
              }
            >
              {projectId
                ? 'Project agent'
                : current?.orchestrator
                  ? 'Workspace agent'
                  : operator
                    ? 'Operator'
                    : 'Ask'}
            </span>
            {compact && (
              <button
                className="icon-button"
                aria-label={taskId ? 'New side conversation' : 'New conversation'}
                onClick={() => void create()}
              >
                <Icon name="plus" size={16} />
              </button>
            )}
            <button
              className="text-button chat-model-button"
              aria-label={'Model settings, ' + shownModel}
              onClick={() => setSettings(true)}
            >
              <ProviderIcon provider={sendProvider} size={20} />
              <span data-overflow>{shownModel}</span>
              <Icon name="chevron" size={14} />
            </button>
          </div>
        </header>
        <div
          className="chat-scroll"
          ref={scroll}
          onScroll={() => {
            const el = scroll.current;
            if (!el) return;
            follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 90;
            setBehind(!follow.current);
          }}
        >
          {projectId && project?.archived && (
            <Notice>Restore this project to continue the conversation.</Notice>
          )}
          {capture && bootstrap && (
            <MemoryEditor
              edit={{
                seed: {
                  title: capture.question.trim().replace(/\s+/g, ' ').slice(0, 100),
                  content: capture.answer,
                  evidence:
                    'Conversation · ' +
                    (capture.provider || 'Relay') +
                    ' · ' +
                    capture.id.slice(0, 8),
                  scope: taskId ? 'task' : 'project',
                  targetId: taskId,
                  kind: 'observation',
                },
              }}
              tasks={tasks.data || []}
              taskId={taskId}
              selected={tasks.data?.find((t) => t.id === taskId)}
              taskOptions={(tasks.data || []).map((t) => ({
                value: t.id,
                label: t.title,
                detail: t.id.slice(0, 8),
              }))}
              repos={bootstrap.config.repositories.map((r) => ({ value: r.id, label: r.name }))}
              current={null}
              onClose={() => setCapture(null)}
              onSave={() => {
                setRemembered(capture.id);
                setCapture(null);
              }}
            />
          )}
          <div ref={content} className="chat-content">
            {(!current || current.messages.length === 0) && (
              <div className="chat-welcome">
                <h2>
                  {projectId
                    ? 'What should we coordinate?'
                    : operator
                      ? taskId
                        ? 'What should I do on this task?'
                        : 'What should I get done?'
                      : taskId
                        ? 'Ask about this task'
                        : 'What are we working on?'}
                </h2>
                {taskId && (
                  <p>
                    {operator
                      ? 'Relay works directly in this task’s checkout with your tools: it can read the changes, run checks, fix things and get the branch ready. It shows you each push, pull request or post and waits for your OK; you still approve plans and accept results.'
                      : 'Inspect the task and its worktree without interrupting the pipeline.'}
                  </p>
                )}
                {projectId && (
                  <p>
                    {project?.goal ||
                      'Review linked tasks, discuss decisions and coordinate agents.'}{' '}
                    · {projectTasks.size} linked tasks
                  </p>
                )}
                {projectId && !claudeEnabled && (
                  <p>Enable Claude in Agents to start this project conversation.</p>
                )}
                {!taskId && !projectId && operator && (
                  <p>
                    Your agent with its usual tools, plus Relay: it can fix things directly or
                    start, retry and update tasks. It stops and asks before anything leaves this
                    machine.
                  </p>
                )}
                {(!taskId || operator) && (
                  <div className="chat-starters">
                    {(projectId
                      ? [
                          'Summarize progress and blockers',
                          'Which tasks can run in parallel?',
                          'Check for agent messages',
                        ]
                      : operator
                        ? taskId
                          ? [
                              'Is this ready to push?',
                              'Why is this task stuck?',
                              'Fix the failing check',
                            ]
                          : [
                              'What needs my attention?',
                              'Update branches that are behind main',
                              'Retry tasks blocked by flaky checks',
                            ]
                        : [
                            'What needs my attention?',
                            'Check the active workflows',
                            'Help me plan my next task',
                          ]
                    ).map((text) => (
                      <button
                        key={text}
                        onClick={() => {
                          setDraft(text);
                          textarea.current?.focus();
                        }}
                      >
                        {text}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
            {current?.messages.map((message) => (
              <article key={message.id} className="chat-exchange">
                <div className="chat-user-message">
                  <div className="message-meta">
                    <strong>You</strong>
                    <span className="message-actions">
                      <CopyButton text={message.question} />
                      {message.status === 'queued' && (
                        <button
                          className="text-button"
                          aria-label="Remove queued message"
                          onClick={() => unqueue(message.id)}
                        >
                          Remove
                        </button>
                      )}
                      <button
                        className="text-button"
                        disabled={!!running || !!editing || sending}
                        onClick={() => {
                          composer.edit(message.id, message.question);
                          textarea.current?.focus();
                        }}
                      >
                        Edit
                      </button>
                    </span>
                  </div>
                  <Markdown text={message.question} breaks />
                  {message.revisionOf && <small className="muted">Revised question</small>}
                  {message.status === 'queued' && (
                    <small className="queued-note">Queued · sends when Relay finishes</small>
                  )}
                </div>
                <div className="chat-assistant-message" hidden={message.status === 'queued'}>
                  <div className="message-meta">
                    <span className="inline message-agent">
                      <Icon name="relay" size={16} />
                      <strong>Relay</strong>
                      <small title={message.model || message.provider}>
                        {message.model || message.provider}
                      </small>
                    </span>
                    <CopyButton text={message.answer} />
                  </div>
                  {message.status !== 'queued' && (
                    <AssistantTurn
                      message={message}
                      onDecide={decide}
                      onDecideAll={decideAll}
                      fileHref={linkFile}
                    />
                  )}
                  {message.error && <Notice>{message.error}</Notice>}
                  {message.givenSkills && (
                    <details className="answer-skills">
                      <summary>
                        Given {message.givenSkills.given.length} of your instructions and skills
                      </summary>
                      <GivenList value={message.givenSkills} />
                    </details>
                  )}
                  {message.status === 'complete' && message.answer?.trim() && (
                    <div className="answer-tools">
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => {
                          const origin = tasks.data?.find((t) => t.id === taskId);
                          const repositories = origin ? taskProjects(origin).map((r) => r.id) : [];
                          draftFromChat?.({
                            title: message.question.trim().replace(/\s+/g, ' ').slice(0, 120),
                            description:
                              message.question + '\n\n## Conversation notes\n\n' + message.answer,
                            repositories: repositories.every((id) =>
                              bootstrap?.config.repositories.some((r) => r.id === id),
                            )
                              ? repositories
                              : [],
                          });
                        }}
                      >
                        <Icon name="tasks" size={14} />
                        Draft task
                      </button>
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => setCapture(message)}
                      >
                        <Icon name="memory" size={14} />
                        Save to memory
                      </button>
                      {remembered === message.id && <small role="status">Saved</small>}
                    </div>
                  )}
                  {message.status === 'interrupted' && !message.error && (
                    <p className="muted">Response stopped. Your question is saved.</p>
                  )}
                  {proposalGroups
                    .filter((group) => group[0]!.messageId === message.id)
                    .map((group) => (
                      <ProposalCard
                        key={group[0]!.id}
                        group={group}
                        busy={mutation.busy}
                        onDecide={decideProposals}
                      />
                    ))}
                </div>
              </article>
            ))}
            {/* Proposals no answer of this chat claims (older ones) follow the conversation. */}
            {proposalGroups
              .filter((group) => !messageIds.has(group[0]!.messageId || ''))
              .map((group) => (
                <ProposalCard
                  key={group[0]!.id}
                  group={group}
                  busy={mutation.busy}
                  onDecide={decideProposals}
                />
              ))}
          </div>
        </div>
        {behind && (
          <button type="button" className="chat-latest" onClick={toLatest}>
            <Icon name="arrow" size={14} />
            {running ? 'Follow the answer' : 'Jump to latest'}
          </button>
        )}
        <form
          {...uploads.zone}
          className="chat-composer"
          onSubmit={(e) => {
            e.preventDefault();
            void send();
          }}
        >
          {(list.error || chat.error || mutation.error || sendError) && (
            <Notice>{list.error || chat.error || mutation.error || sendError}</Notice>
          )}
          {editing && (
            <div className="composer-editing">
              <span>Editing a saved question</span>
              <button
                type="button"
                className="text-button"
                onClick={() => {
                  composer.cancelEdit();
                }}
              >
                Cancel edit
              </button>
            </div>
          )}
          <div className="composer-input">
            {suggestions.length > 0 &&
              typeof document !== 'undefined' &&
              createPortal(
                <div
                  ref={mentionLayer}
                  className="select-popover mention-suggestions"
                  role="region"
                  aria-label={skillQuery === undefined ? 'Task mentions' : 'Skills'}
                  style={{
                    position: 'fixed',
                    inset: 'auto',
                    visibility: 'hidden',
                    margin: 0,
                    zIndex: 1100,
                  }}
                >
                  <OptionList
                    id={mentionID}
                    label={skillQuery === undefined ? 'Mention a task' : 'Use a skill'}
                    items={suggestions}
                    active={activeMention}
                    onActive={setActiveMention}
                    onChoose={insertSuggestion}
                    empty="No matching tasks"
                  />
                </div>,
                textarea.current?.closest('dialog') || document.body,
              )}
            <textarea
              rows={1}
              onPaste={uploads.onPaste}
              ref={textarea}
              aria-label={taskId ? 'Ask Relay about this task' : 'Message Relay'}
              aria-autocomplete="list"
              aria-controls={suggestions.length ? mentionID : undefined}
              aria-activedescendant={
                suggestions[activeMention] ? `${mentionID}-${activeMention}` : undefined
              }
              placeholder={
                operator
                  ? taskId
                    ? 'Tell the operator what to do on this task…'
                    : 'Tell the operator what to do · @ to mention a task'
                  : taskId
                    ? 'Ask about this task…'
                    : 'Message Relay · @ to mention a task'
              }
              readOnly={!hasTarget}
              aria-busy={!hasTarget}
              value={draft}
              onChange={(e) => {
                setMentionOpen(true);
                setDraft(e.target.value);
                setCursor(e.target.selectionStart);
                setActiveMention(0);
              }}
              onSelect={(e) => setCursor(e.currentTarget.selectionStart)}
              onFocus={() => setMentionOpen(true)}
              onBlur={() => setMentionOpen(false)}
              onKeyDown={(e) => {
                if (e.nativeEvent.isComposing) return;
                if (e.key === 'Escape' && suggestions.length) {
                  e.preventDefault();
                  e.stopPropagation();
                  setMentionOpen(false);
                  return;
                }
                if (suggestions.length && ['ArrowDown', 'ArrowUp'].includes(e.key)) {
                  e.preventDefault();
                  setActiveMention(
                    Math.max(
                      0,
                      Math.min(
                        suggestions.length - 1,
                        activeMention + (e.key === 'ArrowDown' ? 1 : -1),
                      ),
                    ),
                  );
                  return;
                }
                if (e.key === 'Enter' && !e.shiftKey) {
                  e.preventDefault();
                  if (suggestions[activeMention])
                    insertSuggestion(suggestions[activeMention]!.value);
                  else void send();
                }
              }}
            />
            {running && draft.trim() && !editing && (
              <button
                className="send-message queue-message"
                aria-label="Queue message"
                title="Send when Relay finishes"
                disabled={sending || mutation.busy || uploads.busy || !ready}
              >
                <Icon name="send" size={18} />
              </button>
            )}
            {running ? (
              <button
                type="button"
                className="primary send-message stop-response"
                aria-label="Stop response"
                title={
                  queued.length ? 'Stop response; queued messages return here' : 'Stop response'
                }
                disabled={mutation.busy || sending}
                onClick={() => void stop()}
              >
                <Icon name="stop" size={16} />
              </button>
            ) : (
              <button
                className="primary send-message"
                aria-label="Send message"
                disabled={!draft.trim() || sending || mutation.busy || uploads.busy || !ready}
              >
                <Icon name="send" size={18} />
              </button>
            )}
          </div>
          <div className="composer-meta">
            {uploads.control}
            <small className="composer-hint">
              {waiting
                ? 'Relay is waiting for your confirmation above'
                : running
                  ? 'Enter queues your message · it sends when Relay finishes'
                  : operator
                    ? 'Asks before pushing, posting or deleting · Enter to send'
                    : taskId
                      ? 'Read only · Your pipeline keeps running'
                      : 'Enter to send · Shift+Enter for a new line'}
            </small>
          </div>
        </form>
      </div>
      {settings && (
        <Modal
          title="Relay agent"
          className="is-small"
          onClose={() => setSettings(false)}
          onSubmit={(e) => {
            e.preventDefault();
            setSettings(false);
          }}
          footer={<button className="primary">Done</button>}
        >
          <p className="muted">Model and effort apply to the next message in this view.</p>
          {!projectId && (
            <label className="field">
              New chats
              <Select
                label="Mode for new chats"
                value={newMode}
                options={[
                  {
                    value: 'operator',
                    label: 'Operator',
                    detail: 'Works with your tools; asks before pushing, posting or deleting',
                    disabled: !claudeEnabled,
                  },
                  {
                    value: 'ask',
                    label: 'Ask',
                    detail: 'Reads and answers; changes need proposals',
                  },
                ]}
                onChange={(value) => {
                  const mode = value === 'ask' ? 'ask' : 'operator';
                  setPreferredMode(mode);
                  try {
                    localStorage.setItem(modeKey, mode);
                  } catch {}
                }}
              />
            </label>
          )}
          {operator && (
            <div className="field">
              Allowed for now
              <RememberedPermissions />
            </div>
          )}
          {!projectId && (
            <label className="field">
              Agent
              <Select
                label="Chat agent"
                value={selectedProvider}
                options={['codex', 'claude', 'pi'].map((value) => ({
                  value,
                  label: value === 'codex' ? 'Codex' : value === 'claude' ? 'Claude' : 'Pi',
                  icon: <ProviderIcon provider={value} size={22} />,
                  disabled:
                    asObject(asObject(bootstrap?.config.harnesses)?.[value])?.enabled !== true,
                }))}
                onChange={(value) => {
                  setProvider(value);
                  setModel('');
                  setEffort('');
                }}
              />
            </label>
          )}
          <label className="field">
            Model
            <ModelSelect provider={selectedProvider} value={model} onChange={setModel} />
          </label>
          <label className="field">
            Effort
            <EffortSelect provider={selectedProvider} value={effort} onChange={setEffort} />
          </label>
        </Modal>
      )}
      {renaming && (
        <Modal
          title="Conversation settings"
          className="is-small"
          onClose={() => setRenaming(null)}
          onSubmit={(e) => {
            e.preventDefault();
            void mutation
              .run(
                `/api/chats/${renaming.id}`,
                { revision: renaming.revision, name: rename },
                'PATCH',
              )
              .then(() => {
                setRenaming(null);
                return list.refresh();
              })
              .catch(() => {});
          }}
          footer={
            <>
              <button
                className="danger text-button"
                type="button"
                onClick={() => {
                  setDeleting(renaming);
                  setRenaming(null);
                }}
              >
                Delete conversation
              </button>
              <button type="button" onClick={() => setRenaming(null)}>
                Cancel
              </button>
              <button className="primary" disabled={mutation.busy}>
                Save name
              </button>
            </>
          }
        >
          <label className="field">
            Name
            <input
              autoFocus
              required
              maxLength={100}
              value={rename}
              onChange={(e) => setRename(e.target.value)}
            />
          </label>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
      {deleting && (
        <Modal
          title="Delete conversation?"
          className="is-small"
          onClose={() => setDeleting(null)}
          onSubmit={(e) => {
            e.preventDefault();
            void mutation
              .run(`/api/chats/${deleting.id}`, { revision: deleting.revision }, 'DELETE')
              .then(() => {
                forgetChatDraft(scope, deleting.id);
                setDeleting(null);
                return list.refresh();
              })
              .catch(() => {});
          }}
          footer={
            <>
              <button type="button" onClick={() => setDeleting(null)}>
                Cancel
              </button>
              <button className="danger" disabled={mutation.busy}>
                Delete conversation
              </button>
            </>
          }
        >
          <p>Delete “{deleting.name}” and its messages?</p>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </section>
  );
}
export function RelayPage({ projectId = '' }: { projectId?: string }) {
  return <ChatPanel projectId={projectId} />;
}
const askWidthKey = 'relay-ask-width';
// Docked beside the page the conversation leaves the task at least 920px; on narrower windows it
// lies over the page instead and may use the full width.
function fitAskWidth(width: number) {
  const docked = window.innerWidth >= 1280,
    most = docked ? Math.min(640, window.innerWidth - 920) : Math.min(640, window.innerWidth);
  return Math.round(Math.min(most, Math.max(Math.min(360, most), width)));
}
export function SideChat({ taskId }: { taskId: string }) {
  const [open, setOpen] = useState(() => {
      try {
        return new URLSearchParams(location.hash.split('?')[1]).get('ask') === '1';
      } catch {
        return false;
      }
    }),
    [width, setWidth] = useState(() => {
      let stored = 0;
      try {
        stored = Number(localStorage.getItem(askWidthKey));
      } catch {}
      return fitAskWidth(stored || 420);
    }),
    [viewport, setViewport] = useState(() => window.innerWidth),
    [slot, setSlot] = useState<HTMLElement | null>(null);
  const launcher = useRef<HTMLButtonElement>(null),
    drag = useRef<{ x: number; width: number } | null>(null);
  // When the conversation covers the entire screen, its siblings must also
  // leave keyboard navigation until the task becomes visible again.
  const fullscreen = open && width >= viewport;
  useEffect(() => {
    if (!slot || !fullscreen) return;
    const behind = Array.from(
      slot.parentElement!.querySelectorAll<HTMLElement>(
        ':scope > .sidebar, :scope > .main-shell, :scope > .ask-bar',
      ),
    ).filter((element) => !element.inert);
    behind.forEach((element) => (element.inert = true));
    if (!slot.contains(document.activeElement))
      slot.querySelector<HTMLElement>('textarea')?.focus({ preventScroll: true });
    return () => {
      behind.forEach((element) => (element.inert = false));
    };
  }, [slot, fullscreen]);
  useEffect(() => {
    setSlot(document.getElementById('ask-dock'));
    const followURL = () =>
      setOpen(new URLSearchParams(location.hash.split('?')[1]).get('ask') === '1');
    const resize = () => {
      setViewport(window.innerWidth);
      setWidth((current) => fitAskWidth(current));
    };
    window.addEventListener('hashchange', followURL);
    window.addEventListener('popstate', followURL);
    window.addEventListener('resize', resize);
    return () => {
      window.removeEventListener('hashchange', followURL);
      window.removeEventListener('popstate', followURL);
      window.removeEventListener('resize', resize);
    };
  }, []);
  function toggle() {
    const next = !open;
    setOpen(next);
    const [base, q] = location.hash.split('?'),
      params = new URLSearchParams(q);
    if (next) params.set('ask', '1');
    else params.delete('ask');
    history.replaceState(history.state, '', base + (params.size ? '?' + params.toString() : ''));
    if (!next) {
      const restore = () => launcher.current?.focus({ preventScroll: true });
      if (fullscreen) requestAnimationFrame(restore);
      else restore();
    } else
      requestAnimationFrame(() =>
        document
          .querySelector<HTMLElement>(`#side-chat-${CSS.escape(taskId)} textarea`)
          ?.focus({ preventScroll: true }),
      );
  }
  function resizeTo(value: number) {
    const next = fitAskWidth(value);
    setWidth(next);
    try {
      localStorage.setItem(askWidthKey, String(next));
    } catch {}
  }
  const least = fitAskWidth(0),
    most = fitAskWidth(Infinity);
  return (
    <>
      <button
        ref={launcher}
        className="ask-relay-launcher"
        onClick={toggle}
        aria-expanded={open}
        aria-controls={open ? `side-chat-${taskId}` : undefined}
      >
        <Icon name="relay" size={15} />
        Ask Relay
      </button>
      {slot &&
        createPortal(
          <AnimatePresence>
            {open && (
              <motion.aside
                id={`side-chat-${taskId}`}
                aria-label="Task conversation"
                className="ask-dock"
                // The task page gives up its second column while a docked conversation leaves it
                // too little room for both; below 1280px it floats over the page instead.
                data-squeeze={viewport >= 1280 && viewport - width < 1200}
                // It slides in from the right edge on a negative margin, so the page gives up the
                // room as it arrives; the width itself is plain style and follows a resize at once.
                style={{ width }}
                initial={{ marginRight: -width }}
                animate={{ marginRight: 0 }}
                exit={{ marginRight: -width, transition: { duration: 0.18, ease: 'easeIn' } }}
                transition={{ duration: 0.24, ease: [0.2, 0.8, 0.2, 1] }}
                onKeyDown={(event) => {
                  if (event.key === 'Escape' && !(event.target as HTMLElement).closest('dialog')) {
                    event.preventDefault();
                    toggle();
                  }
                }}
              >
                <div className="ask-dock-panel">
                  <div
                    className="ask-dock-resize"
                    role="separator"
                    tabIndex={0}
                    aria-label="Resize Ask Relay"
                    aria-orientation="vertical"
                    aria-valuemin={least}
                    aria-valuemax={most}
                    aria-valuenow={width}
                    onDoubleClick={() => resizeTo(420)}
                    onKeyDown={(event) => {
                      if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
                      event.preventDefault();
                      resizeTo(
                        event.key === 'Home'
                          ? least
                          : event.key === 'End'
                            ? most
                            : width + (event.key === 'ArrowLeft' ? 24 : -24),
                      );
                    }}
                    onPointerDown={(event) => {
                      if (event.button !== 0) return;
                      event.preventDefault();
                      drag.current = { x: event.clientX, width };
                      event.currentTarget.setPointerCapture(event.pointerId);
                    }}
                    onPointerMove={(event) => {
                      const start = drag.current;
                      if (start) resizeTo(start.width - (event.clientX - start.x));
                    }}
                    onLostPointerCapture={() => {
                      drag.current = null;
                    }}
                    onPointerUp={(event) => {
                      if (event.currentTarget.hasPointerCapture(event.pointerId))
                        event.currentTarget.releasePointerCapture(event.pointerId);
                    }}
                  />
                  <header className="ask-dock-header">
                    <span>
                      <Icon name="relay" size={15} />
                      Ask Relay
                    </span>
                    <button className="icon-button" aria-label="Close Ask Relay" onClick={toggle}>
                      <Icon name="close" size={16} />
                    </button>
                  </header>
                  <ChatPanel key={taskId} taskId={taskId} compact />
                </div>
              </motion.aside>
            )}
          </AnimatePresence>,
          slot,
        )}
    </>
  );
}
