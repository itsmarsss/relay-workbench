import './terminal-display.css';
import { terminalChunk } from './terminal-input';
import { watchTerminal } from './terminal-stream';
import { useEffect, useRef, useState } from 'react';
import { useMutation, useResource, useSession, request, Notice } from './Session';
import { MemoryEditor } from './MemoryEditor';
import { scopeNames, type Memory } from './memory';
import { Modal } from './Modal';
import { Select, ProviderIcon, providerName } from './UI';
import { Icon } from './Icons';
import { EffortSelect, ModelSelect, useModelCatalog } from './WorkspacePages';
import { asObject, asText } from './task-data';
import type { FullTask } from './TaskExtras';
import type { TerminalRequest } from './route';
import { canTalkToAgent as availableForAgent } from './projects';

export type LiveTerminal = {
  taskAgent?: boolean;
  savedTaskAgentRepositoryId?: string;
  taskAgentSessionId?: string;
  repositoryId?: string;
  available: boolean;
  starting?: boolean;
  closing?: boolean;
  openingId?: string;
  message?: string;
  // Why the last interactive terminal failed to start, when it did.
  stopped?: string;
  output?: string;
  // A person's own agent terminal: the task keeps its state and Relay runs no stage on it.
  agent?: boolean;
  terminal?: { session: string; attachCommand: string; interactive: boolean };
  // The session's tmux windows: the first is the terminal it was started for.
  windows?: TerminalWindow[];
};
type TerminalWindow = { index: number; name: string; active: boolean; dead: boolean };
function windowName(name: string) {
  return /^(sh|shell|zsh|bash)$/.test(name)
    ? 'Shell'
    : ['codex', 'claude', 'pi'].includes(name)
      ? providerName(name)
      : name;
}
// The terminal wears the app's theme: its colours come from the same tokens as the page, with an
// ANSI palette picked to stay readable on that theme's surface.
function terminalTheme() {
  const tokens = getComputedStyle(document.documentElement),
    token = (name: string) => tokens.getPropertyValue(name).trim(),
    dark = document.documentElement.dataset.theme === 'dark';
  const ansi = dark
    ? ['#343a34', '#ff9d8f', '#86d3a2', '#f3cd72', '#adc6ff', '#c8b2ff', '#8fd6d6', '#c3cdc5']
    : ['#1f2a24', '#a12b1c', '#1a7f37', '#8a6100', '#1d4fa8', '#6a3fc0', '#0f6b70', '#5c6b61'];
  const bright = dark
    ? ['#6b776d', '#ffb3a5', '#9bdcab', '#f7dc97', '#c6d8ff', '#d9caff', '#aee6e6', '#f4f8f5']
    : ['#6b776d', '#c0392b', '#218a43', '#a06f00', '#2f66c9', '#7f55d6', '#168288', '#3d4a42'];
  const names = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white'];
  return {
    background: token('--surface'),
    foreground: token('--text'),
    cursor: token('--text'),
    cursorAccent: token('--surface'),
    selectionBackground: dark ? '#3d5247' : '#cfe3d6',
    ...Object.fromEntries(names.map((name, i) => [name, ansi[i]])),
    ...Object.fromEntries(
      names.map((name, i) => [`bright${name[0]!.toUpperCase()}${name.slice(1)}`, bright[i]]),
    ),
  };
}
const previewStatus = 'Read-only preview · Waiting for a live view';
export function Screen({
  taskId,
  info,
  output,
  onWindows,
  onStatus,
}: {
  taskId: string;
  info: NonNullable<LiveTerminal['terminal']>;
  output?: string;
  onWindows: () => void;
  onStatus: (status: string) => void;
}) {
  const host = useRef<HTMLDivElement>(null),
    surface = useRef<HTMLDivElement>(null),
    [preview, setPreview] = useState(false),
    { bootstrap } = useSession();
  const windowsChanged = useRef(onWindows),
    statusChanged = useRef(onStatus);
  windowsChanged.current = onWindows;
  statusChanged.current = onStatus;
  const setStatus = (status: string) => statusChanged.current(status);
  useEffect(() => {
    if (!host.current || !bootstrap) return;
    let stopped = false,
      cleanup = () => {};
    void (async () => {
      const [{ Terminal }, { FitAddon }] = await Promise.all([
        import('@xterm/xterm'),
        import('@xterm/addon-fit'),
      ]);
      if (stopped || !host.current || !surface.current) return;
      let disposed = false,
        viewer: AbortSignal | undefined,
        connected: boolean | undefined = false,
        inputFailed = false,
        sending = false,
        typed = '',
        queue = Promise.resolve(),
        resizeTimer: number | undefined;
      const term = new Terminal({
        cursorBlink: info.interactive,
        disableStdin: !info.interactive,
        fontSize: 13,
        fontFamily: 'ui-monospace, "SF Mono", Menlo, Monaco, Consolas, monospace',
        // Rows touch, so block-drawing characters join up instead of leaving stripes.
        lineHeight: 1,
        scrollback: 5000,
        minimumContrastRatio: 4.5,
        screenReaderMode: true,
        theme: terminalTheme(),
      });
      // Follow the appearance setting while the terminal is open.
      const themed = new MutationObserver(() => {
        term.options.theme = terminalTheme();
      });
      themed.observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['data-theme'],
      });
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(surface.current);
      term.textarea?.setAttribute(
        'aria-label',
        info.interactive ? 'Interactive terminal' : 'Agent terminal output',
      );
      const send = (body: Record<string, unknown>) => {
        const signal = viewer;
        if (!signal || signal.aborted) return;
        queue = queue
          .then(async () => {
            if (disposed || inputFailed || signal.aborted) return;
            await request(
              `/api/tasks/${taskId}/terminal-input`,
              bootstrap.token,
              { session: info.session, ...body },
              'POST',
              signal,
            );
          })
          .catch((error) => {
            if (!disposed && !signal.aborted) {
              inputFailed = true;
              connected = false;
              setStatus(String(error.message || 'Terminal input failed'));
            }
          });
      };
      // Everything typed while a request is in flight goes out together in the next one, so a
      // key never waits behind a backlog.
      const flush = () => {
        if (!connected || sending || !typed || disposed || inputFailed) return;
        sending = true;
        const data = terminalChunk(typed);
        typed = typed.slice(data.length);
        send({ type: 'input', data });
        queue = queue.then(() => {
          sending = false;
          flush();
        });
      };
      const listener = term.onData((data) => {
        // Keep keystrokes while the first snapshot is in flight. Never replay
        // them on reconnect or send them after a session has ended.
        if (!info.interactive || connected === false || inputFailed) return;
        // A program that asks for mouse tracking gets clicks, drags and the wheel, but not a
        // report for every pointer movement: those would swamp the keyboard.
        if (/^(\x1b\[<35;\d+;\d+[Mm])+$/.test(data)) return;
        typed += data;
        flush();
      });
      // With accessibility enabled, xterm leaves insertText events without a keydown
      // unhandled. Mobile keyboards and the system emoji picker use exactly that path.
      // Leave keypresses, composition and clipboard handling to xterm itself.
      const input = term.textarea;
      if (info.interactive && input) {
        let keyDown = false;
        input.addEventListener('keydown', () => {
          keyDown = true;
        });
        input.addEventListener('keyup', () => {
          keyDown = false;
        });
        input.addEventListener('blur', () => {
          keyDown = false;
        });
        input.addEventListener('input', (event) => {
          if (
            !keyDown &&
            event instanceof InputEvent &&
            !event.isComposing &&
            event.inputType === 'insertText' &&
            event.data
          )
            term.input(event.data, true);
        });
      }
      // A tmux resize produces a fresh snapshot, even for the same size. Only
      // request a new size after this viewer's dimensions or active window change.
      let lastSize = '',
        pane = '',
        restoring = false;
      const scrollDistance = () => {
        const buffer = term.buffer.active;
        return buffer.viewportY < buffer.baseY ? buffer.length - buffer.viewportY : 0;
      };
      const restoreScroll = (distance: number) => {
        if (distance) term.scrollToLine(Math.max(0, term.buffer.active.length - distance));
      };
      const resize = () => {
        if (
          !disposed &&
          !restoring &&
          host.current &&
          host.current.clientWidth > 80 &&
          host.current.clientHeight > 0
        ) {
          const distance = scrollDistance();
          fit.fit();
          restoreScroll(distance);
          if (!info.interactive || !connected) return;
          const cols = Math.max(20, Math.min(500, term.cols));
          const rows = Math.max(5, Math.min(200, term.rows));
          const size = cols + 'x' + rows;
          if (lastSize === size) return;
          lastSize = size;
          send({ type: 'resize', cols, rows });
        }
      };
      // On the task page the screen takes the height left under it in the window, so its last
      // row is on screen without scrolling the page. Measured as if the page were at its top.
      const place = () => {
        const element = host.current,
          page = element?.closest<HTMLElement>('main.page-main');
        if (!element || !element.clientWidth) return;
        const viewport = window.visualViewport;
        const height = viewport && viewport.scale === 1 ? viewport.height : window.innerHeight;
        if (element.closest('.terminal-frame[data-full="true"]')) {
          element
            .closest<HTMLElement>('.terminal-frame')
            ?.style.setProperty('--terminal-full-height', height + 'px');
          return;
        }
        if (!page || !element.closest('.task-detail-panel')) return;
        const top = element.getBoundingClientRect().top + page.scrollTop;
        element.style.setProperty(
          '--terminal-height',
          `${Math.max(180, Math.round(height - top - 28))}px`,
        );
      };
      place();
      window.addEventListener('resize', place);
      window.visualViewport?.addEventListener('resize', place);
      const observer = new ResizeObserver(() => {
        place();
        clearTimeout(resizeTimer);
        resizeTimer = window.setTimeout(resize, 100);
      });
      observer.observe(host.current);
      async function stream(signal: AbortSignal) {
        viewer = signal;
        setPreview(false);
        setStatus('Connecting…');
        connected = undefined;
        lastSize = '';
        signal.addEventListener(
          'abort',
          () => {
            connected = false;
            typed = '';
            restoring = false;
          },
          { once: true },
        );
        const controller = new AbortController();
        const stop = () => controller.abort();
        signal.addEventListener('abort', stop, { once: true });
        let ended = false;
        try {
          const response = await fetch(
            `/api/tasks/${taskId}/terminal-stream?session=${encodeURIComponent(info.session)}`,
            { headers: { 'X-Relay-Token': bootstrap!.token }, signal: controller.signal },
          );
          if (!response.ok || !response.body) throw new Error('Could not connect to terminal');
          const reader = response.body.getReader(),
            decoder = new TextDecoder();
          let pending = '',
            buffered = 0;
          let drained = Promise.resolve();
          const write = (data: Uint8Array) => {
            buffered += data.length;
            drained = new Promise<void>((resolve) =>
              term.write(data, () => {
                buffered -= data.length;
                resolve();
              }),
            );
          };
          while (!signal.aborted) {
            const { value, done } = await reader.read();
            if (done || signal.aborted) break;
            pending += decoder.decode(value, { stream: true });
            // tmux captures up to 8 MiB of ANSI data before base64 encoding.
            if (pending.length > 12 * 1024 * 1024)
              throw new Error('Terminal stream exceeded buffer');
            let end: number;
            while (!signal.aborted && (end = pending.indexOf('\n\n')) >= 0) {
              const frame = pending.slice(0, end);
              pending = pending.slice(end + 2);
              if (!frame.startsWith('data: ')) continue;
              const message = JSON.parse(frame.slice(6));
              if (message.type === 'closed' || message.type === 'error') {
                connected = false;
                ended = true;
                setStatus(message.message || 'Terminal closed');
                continue;
              }
              if (message.type === 'windows') {
                lastSize = '';
                windowsChanged.current();
              }
              if (!['snapshot', 'output'].includes(message.type)) continue;
              const data = Uint8Array.from(atob(message.data), (char) => char.charCodeAt(0));
              if (message.type === 'output') {
                write(data);
                if (buffered >= 256 * 1024) await drained;
                continue;
              }
              // A resize must not reflow the preceding pane's pending output or race
              // the new snapshot. xterm writes asynchronously, especially with history.
              await drained;
              if (signal.aborted || ended || inputFailed) return;
              const distance = pane === message.pane ? scrollDistance() : 0;
              pane = message.pane;
              restoring = true;
              if (!lastSize) lastSize = message.cols + 'x' + message.rows;
              term.resize(message.cols, message.rows);
              if (data.length) {
                write(data);
                await drained;
                if (signal.aborted || inputFailed) return;
              }
              restoring = false;
              connected = true;
              resize();
              restoreScroll(distance);
              flush();
              setStatus(info.interactive ? 'You have control' : 'Live · viewing agent output');
            }
          }
          if (!signal.aborted && !ended) {
            connected = false;
            setStatus('Terminal disconnected. Reconnect to resume.');
          }
        } catch (error) {
          if (signal.aborted) return;
          connected = false;
          setStatus(error instanceof Error ? error.message : 'Terminal disconnected');
        } finally {
          signal.removeEventListener('abort', stop);
          controller.abort();
        }
      }
      const stop = watchTerminal(host.current, stream, () => {
        setPreview(true);
        setStatus(previewStatus);
      });
      resize();
      cleanup = () => {
        disposed = true;
        stop();
        clearTimeout(resizeTimer);
        observer.disconnect();
        window.removeEventListener('resize', place);
        window.visualViewport?.removeEventListener('resize', place);
        themed.disconnect();
        listener.dispose();
        term.dispose();
      };
    })().catch((error) => {
      if (!stopped) setStatus(error.message || 'Could not load terminal');
    });
    return () => {
      stopped = true;
      cleanup();
    };
  }, [taskId, info.session, info.interactive, bootstrap?.token]);
  return (
    <div
      ref={host}
      className="live-terminal-screen"
      // Escape belongs to the program in the terminal: it must not also close a dialog or
      // drawer the terminal happens to sit in.
      onKeyDown={(event) => {
        if (event.key === 'Escape') event.stopPropagation();
      }}
    >
      <div ref={surface} hidden={preview} style={{ height: '100%' }} />
      {preview && (
        <div className="terminal-preview">
          <p>Waiting for a live view. Switch away from another terminal to free a spot.</p>
          {output && <pre>{output.replace(/\x1b\[[0-9;:]*m/g, '')}</pre>}
        </div>
      )}
    </div>
  );
}
type LiveRow = {
  seq: number;
  kind?: string;
  summary?: string;
  details?: string;
  at?: string;
  attemptId?: string;
  type?: string;
};
// What a running agent is doing, as it happens, in words: its messages, the tools it calls and
// what they returned. The raw terminal behind it is the agent's machine-readable event stream.
function AgentLive({ taskId, attemptId }: { taskId: string; attemptId: string }) {
  const [rows, setRows] = useState<LiveRow[]>([]),
    scroll = useRef<HTMLDivElement>(null),
    follow = useRef(true);
  useEffect(() => {
    let alive = true,
      last = 0,
      timer: number | undefined;
    const controller = new AbortController();
    async function load() {
      try {
        const page = await request<LiveRow[]>(
          `/api/tasks/${taskId}/events?${last ? `after=${last}` : 'before=0'}`,
          undefined,
          undefined,
          'GET',
          controller.signal,
        );
        if (!alive || !Array.isArray(page)) return;
        if (page.length) last = Math.max(last, ...page.map((row) => row.seq));
        const mine = page.filter((row) => row.type === 'activity' && row.attemptId === attemptId);
        if (mine.length)
          setRows((current) => {
            const seen = new Set(current.map((row) => row.seq));
            return [...current, ...mine.filter((row) => !seen.has(row.seq))].slice(-300);
          });
      } catch {}
      if (alive) timer = window.setTimeout(load, document.hidden ? 8000 : 1500);
    }
    void load();
    return () => {
      alive = false;
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [taskId, attemptId]);
  useEffect(() => {
    if (follow.current && scroll.current) scroll.current.scrollTop = scroll.current.scrollHeight;
  }, [rows]);
  const clip = (text = '', lines = 8) => {
    const all = text.split('\n');
    return all.length > lines
      ? `${all.slice(0, lines).join('\n')}\n… ${all.length - lines} more lines`
      : text;
  };
  return (
    <div
      className="agent-live"
      ref={scroll}
      tabIndex={0}
      aria-label="Agent activity"
      onScroll={(event) => {
        const el = event.currentTarget;
        follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
      }}
    >
      {!rows.length && <p className="muted">Waiting for the agent’s first step…</p>}
      {rows.map((row) => {
        const time = row.at
          ? new Date(row.at).toLocaleTimeString([], {
              hour: '2-digit',
              minute: '2-digit',
              second: '2-digit',
            })
          : '';
        if (row.kind === 'tool' && row.summary === 'Tool result')
          return (
            <div key={row.seq} className="agent-live-row is-result">
              <pre>{clip(row.details, 6)}</pre>
            </div>
          );
        if (row.kind === 'tool')
          return (
            <div key={row.seq} className="agent-live-row is-tool">
              <span className="agent-live-time">{time}</span>
              <strong>{row.summary || 'Tool'}</strong>
              {!!row.details && <pre>{clip(row.details, 4)}</pre>}
            </div>
          );
        return (
          <div
            key={row.seq}
            className={`agent-live-row is-message ${row.kind === 'handoff' ? 'is-handoff' : ''}`}
          >
            <span className="agent-live-time">{time}</span>
            {row.kind === 'handoff' && <strong>Result</strong>}
            <p>{row.summary}</p>
          </div>
        );
      })}
    </div>
  );
}
const lastAgentKey = 'relay-terminal-agent';
// Remember the preferred CLI independently of shells opened in other windows.
function lastAgent(): string | null {
  try {
    return localStorage.getItem(lastAgentKey);
  } catch {
    return null;
  }
}
export function canTalkToAgent(task: FullTask) {
  return (
    availableForAgent(task) &&
    asObject(task.migration)?.readOnly !== true &&
    asObject(task.workspaceCleanup)?.status !== 'removed' &&
    (task.status === 'draft' || (!!asText(task.workspaceRoot) && task.setupCompleted === true))
  );
}

export function TerminalPanel({
  taskId,
  terminalRequest,
}: {
  taskId: string;
  terminalRequest?: TerminalRequest;
}) {
  const { bootstrap } = useSession(),
    catalog = useModelCatalog(),
    // Every agent that is enabled and actually installed can open in a terminal, plus a shell.
    agents = ['claude', 'codex', 'pi'].filter(
      (name) =>
        asObject(asObject(bootstrap?.config.harnesses)?.[name])?.enabled === true &&
        (!catalog.data || asObject(catalog.data[name])?.status !== 'missing'),
    );
  const current = useResource<FullTask>(`/api/tasks/${taskId}`),
    live = useResource<LiveTerminal>(`/api/tasks/${taskId}/terminal`),
    mutation = useMutation();
  const [confirmAgent, setConfirmAgent] = useState<null | { fresh: boolean; revision: string }>(
    null,
  );
  const [connection, setConnection] = useState(0),
    // Which dialog is open: taking control of the task, or adding a terminal beside the others.
    [opening, setOpening] = useState<'' | 'control' | 'window'>(''),
    // In the New terminal dialog: work beside the task (agent terminal) or take control of it.
    [mode, setMode] = useState<'agent' | 'control'>('agent'),
    [full, setFull] = useState(false),
    [status, setStatus] = useState('Connecting…'),
    // A running agent is shown in words by default; its raw event stream is one click away.
    [raw, setRaw] = useState(false),
    [provider, setProvider] = useState(''),
    [includeBrief, setIncludeBrief] = useState(true),
    [selectedMemory, setSelectedMemory] = useState<Record<string, number>>({}),
    [writingMemory, setWritingMemory] = useState(false),
    [memorySaved, setMemorySaved] = useState(false),
    [draftRevision, setDraftRevision] = useState(''),
    [retrySetup, setRetrySetup] = useState(false),
    [model, setModel] = useState(''),
    [effort, setEffort] = useState(''),
    [repositoryId, setRepository] = useState('');
  const task = current.data,
    draft = task?.status === 'draft',
    starting = !!live.data?.starting,
    closing = !!live.data?.closing,
    ready = !live.loading && !live.error && !starting && !closing,
    terminal = live.data?.available ? live.data.terminal : undefined,
    activity = !terminal?.interactive && !raw && task?.currentRun?.id,
    windows = terminal ? live.data?.windows : undefined,
    rows =
      Array.isArray(task?.repositories) && task.repositories.length > 1
        ? task.repositories.map(asObject).filter(Boolean)
        : task
          ? [task]
          : [];
  const shareBrief = !!provider && includeBrief;
  const memories = useResource<Memory[]>(
    opening && shareBrief ? '/api/tasks/' + taskId + '/memories' : null,
  );
  const choices = Array.isArray(memories.data) ? memories.data : [];
  const count = Object.keys(selectedMemory).length;
  const staleSelection =
    count > 0 &&
    (memories.error ||
      choices.filter((row) => selectedMemory[row.id] === row.revision).length !== count);
  const briefOptions = {
    skipBrief: !includeBrief,
    ...(shareBrief && count ? { memoryRevisions: selectedMemory } : {}),
  };
  const selectedRepo =
    repositoryId || task?.repository?.id || asText(asObject(rows[0]?.repository)?.id);
  const interrupted =
    draft && !starting && !terminal ? rows.filter((row) => row?.setupRunning === true) : [];
  const attached = rows.filter((row) => asObject(row?.repository)?.strategy === 'attach');
  // Under manual control with no terminal left (it closed, failed, or Relay restarted), another
  // one can be opened without handing control back first.
  const lost = task?.status === 'manual' && live.data?.available === false;
  // Not while the person's own agent terminal is open: Relay refuses that (close it first).
  const canTakeover =
    task &&
    !task.demo &&
    asObject(task.migration)?.readOnly !== true &&
    asObject(task.workspaceCleanup)?.status !== 'removed' &&
    asText(task.workspaceRoot) &&
    ready &&
    !live.data?.agent &&
    (lost || !['draft', 'manual'].includes(task.status));
  // Your own agent opens beside a task that is not running; its state is left alone.
  const canOpenAgent = !!task && canTalkToAgent(task) && ready && !terminal;
  // Extra terminals open beside the first once a person has control.
  const canAdd = Boolean(terminal?.interactive && windows);
  const draftChanged = !!draftRevision && (draftRevision !== task?.taskRevision || !draft);
  const canSubmit =
    !mutation.busy &&
    !draftChanged &&
    !staleSelection &&
    (!interrupted.length || retrySetup) &&
    (opening === 'window' ? canAdd : mode === 'agent' ? canOpenAgent : canTakeover) &&
    (!provider || agents.includes(provider));
  async function act(operation: string) {
    const latest =
      draft && task?.taskRevision ? task : await request<FullTask>(`/api/tasks/${taskId}`);
    if (operation === 'agent-terminal' || operation === 'takeover')
      try {
        if (provider) localStorage.setItem(lastAgentKey, provider);
      } catch {}
    await mutation.run(`/api/tasks/${taskId}/${operation}`, {
      taskRevision: latest.taskRevision,
      ...(operation === 'takeover' || operation === 'agent-terminal'
        ? {
            provider,
            model,
            effort,
            ...briefOptions,
            ...(interrupted.length && retrySetup ? { retryInterruptedSetup: true } : {}),
            repositoryId: selectedRepo,
          }
        : { session: terminal?.session }),
    });
    setOpening('');
    void live.refresh();
  }
  function showDialog(chosen = '') {
    mutation.clearError();
    setProvider(chosen);
    setModel('');
    setEffort('');
    setIncludeBrief(true);
    setSelectedMemory({});
    setRetrySetup(false);
    setDraftRevision(draft ? task?.taskRevision || '' : '');
    setRepository('');
    setMode(canOpenAgent ? 'agent' : 'control');
    setOpening(canAdd ? 'window' : 'control');
  }
  const persistent = canOpenAgent && agents.includes('claude');
  const primaryRepo = task?.repository?.id || '';
  const rememberKey = 'relay-task-claude-v1';
  async function launchTaskAgent(fresh = false, confirmed = false) {
    if (!task?.taskRevision || !persistent || mutation.busy) return;
    let agreed = false;
    try {
      agreed = localStorage.getItem(rememberKey) === 'on';
    } catch {}
    const setup =
      draft &&
      rows.some(
        (row) =>
          row?.setupCompleted !== true &&
          Array.isArray(asObject(row?.repository)?.setup) &&
          (asObject(row?.repository)?.setup as unknown[]).length,
      );
    if (!confirmed && (!agreed || fresh || attached.length || interrupted.length || setup)) {
      setRetrySetup(false);
      setConfirmAgent({ fresh, revision: task.taskRevision });
      return;
    }
    try {
      await mutation.run('/api/tasks/' + taskId + '/agent-terminal', {
        taskRevision: confirmed ? confirmAgent?.revision : task.taskRevision,
        repositoryId: primaryRepo,
        provider: 'claude',
        taskAgent: true,
        ...(fresh ? { freshTaskAgent: true } : {}),
        ...(interrupted.length && retrySetup ? { retryInterruptedSetup: true } : {}),
      });
      try {
        localStorage.setItem(rememberKey, 'on');
      } catch {}
      setConfirmAgent(null);
      void live.refresh();
    } catch {
      void current.refresh();
    }
  }
  useEffect(() => {
    if (terminalRequest?.taskId !== taskId) return;
    if (
      live.error ||
      current.error ||
      catalog.error ||
      terminal ||
      starting ||
      closing ||
      (!current.loading && (!task || !canTalkToAgent(task) || task.id !== taskId))
    ) {
      terminalRequest.take();
      return;
    }
    if (!bootstrap || current.loading || live.loading || catalog.loading) return;
    const action = terminalRequest.take();
    if (!action) return;
    if (action === 'talk' && persistent) {
      void launchTaskAgent();
      return;
    }
    const remembered = lastAgent();
    showDialog(remembered && agents.includes(remembered) ? remembered : agents[0] || '');
  }, [
    terminalRequest,
    taskId,
    task?.id,
    current.loading,
    current.error,
    live.loading,
    live.error,
    starting,
    closing,
    terminal,
    canOpenAgent,
    catalog.loading,
    catalog.error,
    !!bootstrap,
  ]);
  async function windowAction(body: Record<string, unknown>) {
    await mutation.run(`/api/tasks/${taskId}/terminal-window`, {
      session: terminal?.session,
      ...body,
    });
    setOpening('');
    void live.refresh();
  }
  const add = (
    <button
      type="button"
      className="terminal-tab-add"
      onClick={() => showDialog()}
      disabled={mutation.busy || !(canAdd || canTakeover || canOpenAgent)}
    >
      <Icon name="plus" size={14} />
      New terminal
    </button>
  );
  return (
    <div className="terminal-panel">
      {/* With nothing open the tab and the message below say it; the row returns with a terminal. */}
      <div className={terminal || task?.status === 'manual' ? 'section-heading' : 'sr-only'}>
        <div>
          <h3>Terminals</h3>
          <small className="muted">
            {task?.status === 'manual'
              ? 'You have control · automation is paused'
              : live.data?.agent
                ? live.data.taskAgent
                  ? 'Claude · Task conversation · Workflow paused while open'
                  : 'Your terminal · Relay runs no stage on this task while it is open'
                : terminal
                  ? 'Watching the agent · open a terminal to take control'
                  : ''}
          </small>
        </div>
        <div className="inline">
          {terminal?.interactive && task && (
            <button
              type="button"
              onClick={() => {
                setMemorySaved(false);
                setWritingMemory(true);
              }}
            >
              <Icon name="memory" size={14} /> Add memory
            </button>
          )}
          {task?.status === 'manual' && (
            <button
              onClick={() => void act('return-control').catch(() => {})}
              disabled={mutation.busy}
            >
              Return control
            </button>
          )}
          {terminal &&
            !activity &&
            ![previewStatus, 'You have control', 'Live · viewing agent output'].includes(
              status,
            ) && (
              <button
                onClick={() => {
                  setConnection((value) => value + 1);
                  void live.refresh();
                }}
              >
                Reconnect
              </button>
            )}
        </div>
      </div>
      {writingMemory && task && (
        <MemoryEditor
          edit={{}}
          tasks={[task]}
          taskId={taskId}
          selected={task}
          taskOptions={[{ value: task.id, label: task.title }]}
          repos={(bootstrap?.config.repositories || []).map((r) => ({
            value: r.id,
            label: r.name,
          }))}
          current={null}
          onClose={() => setWritingMemory(false)}
          onSave={() => {
            setWritingMemory(false);
            setMemorySaved(true);
          }}
        />
      )}
      {memorySaved && (
        <small role="status">Memory saved. You can include it in a new agent brief.</small>
      )}
      {(live.error || current.error || (!opening && !confirmAgent && mutation.error)) && (
        <Notice>{live.error || current.error || mutation.error}</Notice>
      )}
      {terminal ? (
        <div className="terminal-frame" data-full={full}>
          <div className="terminal-bar">
            <div className="terminal-tabs" role="tablist" aria-label="Terminals">
              {/* An empty list still means one terminal: the one the session started with. */}
              {(windows?.length
                ? windows
                : [{ index: 0, name: '', active: true, dead: false }]
              ).map((item, at) => (
                <span key={item.index} className="terminal-tab" data-active={item.active}>
                  <button
                    type="button"
                    role="tab"
                    aria-selected={item.active}
                    disabled={mutation.busy}
                    onClick={() => {
                      if (!item.active && canAdd)
                        void windowAction({ action: 'select', index: item.index }).catch(() => {});
                    }}
                  >
                    <Icon name="terminal" size={14} />
                    {!terminal.interactive ? 'Agent' : windowName(item.name) || 'Terminal'}
                    {item.dead && <small>exited</small>}
                  </button>
                  {/* Extra terminals close on their own; the last one left ends the session. */}
                  {canAdd && (at > 0 || (windows?.length ?? 0) <= 1) && (
                    <button
                      type="button"
                      className="terminal-tab-close"
                      aria-label={`Close ${windowName(item.name)} terminal`}
                      title={
                        at > 0 || live.data?.agent
                          ? 'Close this terminal'
                          : 'Close the terminal and keep control'
                      }
                      disabled={mutation.busy}
                      onClick={() =>
                        void windowAction(
                          at > 0 ? { action: 'close', index: item.index } : { action: 'end' },
                        ).catch(() => {})
                      }
                    >
                      <Icon name="close" size={12} />
                    </button>
                  )}
                </span>
              ))}
            </div>
            {(canAdd || !terminal.interactive) && add}
            {!terminal.interactive && (
              <div className="segmented terminal-view" role="group" aria-label="Agent view">
                <button type="button" aria-pressed={!raw} onClick={() => setRaw(false)}>
                  Activity
                </button>
                <button type="button" aria-pressed={raw} onClick={() => setRaw(true)}>
                  Raw output
                </button>
              </div>
            )}
            <p className="terminal-status" role="status">
              {activity ? 'Live · viewing agent activity' : status}
            </p>
            <button
              type="button"
              className="icon-button terminal-full"
              aria-label={full ? 'Exit full screen' : 'Full screen'}
              title={full ? 'Exit full screen' : 'Full screen'}
              aria-pressed={full}
              onClick={() => setFull(!full)}
            >
              <Icon name={full ? 'fold' : 'expand'} size={15} />
            </button>
          </div>
          {activity && <AgentLive taskId={taskId} attemptId={activity} />}
          <div hidden={!!activity} className="terminal-raw">
            <Screen
              key={`${taskId}:${connection}`}
              taskId={taskId}
              info={terminal}
              output={live.data?.output}
              onWindows={() => void live.refresh()}
              onStatus={setStatus}
            />
          </div>
        </div>
      ) : (
        <div className="terminal-empty">
          <strong role="status">
            {closing
              ? 'Closing your terminal…'
              : live.data?.stopped
                ? 'The terminal stopped'
                : starting
                  ? 'Opening your terminal…'
                  : live.loading && !live.data
                    ? 'Looking for terminals…'
                    : 'No terminals open'}
          </strong>
          <p>
            {closing
              ? 'Relay is waiting for the terminal to release this workspace.'
              : live.data?.stopped
                ? live.data.stopped
                    .replace(/^./, (first) => first.toUpperCase())
                    .replace(/[.\s]*$/, '.')
                : starting
                  ? 'Follow setup in Activity. If you interrupt a setup command, inspect the workspace before continuing.'
                  : interrupted.length
                    ? 'Setup was interrupted. Inspect the retained workspace before choosing a CLI to retry.'
                    : canOpenAgent
                      ? 'Pick a coding CLI to work directly in this task’s workspace. Relay waits for you to close the terminal before running a stage.'
                      : lost
                        ? 'Reopen this workspace or return control to Relay.'
                        : 'A live terminal appears here while a workflow agent runs.'}
          </p>
          {starting && live.data?.openingId && (
            <button
              type="button"
              disabled={mutation.busy}
              onClick={() =>
                void windowAction({
                  action: 'cancel-opening',
                  session: live.data?.openingId,
                }).catch(() => {})
              }
            >
              Stop opening
            </button>
          )}
          {(canOpenAgent || canTakeover) && (
            <div className="inline">
              {persistent && (
                <button
                  type="button"
                  className="primary"
                  disabled={mutation.busy}
                  onClick={() => void launchTaskAgent()}
                >
                  <ProviderIcon provider="claude" size={16} />
                  Talk to Claude
                </button>
              )}
              {persistent && live.data?.savedTaskAgentRepositoryId === primaryRepo && (
                <button
                  type="button"
                  disabled={mutation.busy}
                  onClick={() => void launchTaskAgent(true)}
                >
                  Start fresh
                </button>
              )}
              {canOpenAgent &&
                agents
                  .filter((a) => a !== 'claude')
                  .map((name, index) => (
                    <button
                      key={name}
                      className={!persistent && index === 0 ? 'primary' : undefined}
                      disabled={mutation.busy}
                      onClick={() => showDialog(name)}
                    >
                      <ProviderIcon provider={name} size={16} />
                      {providerName(name)}…
                    </button>
                  ))}
              {add}
            </div>
          )}
        </div>
      )}
      {terminal?.attachCommand && (
        <details>
          <summary>Attach from your own terminal</summary>
          <code>{terminal.attachCommand}</code>
        </details>
      )}
      {confirmAgent && (
        <Modal
          title={
            confirmAgent.fresh
              ? 'Start a fresh Claude conversation?'
              : 'Open this task’s Claude agent'
          }
          onClose={() => setConfirmAgent(null)}
          footer={
            <>
              <button
                type="button"
                disabled={mutation.busy}
                onClick={() => {
                  setConfirmAgent(null);
                  showDialog('claude');
                }}
              >
                Other terminal options
              </button>
              <button
                type="button"
                className="primary"
                disabled={
                  !persistent ||
                  mutation.busy ||
                  confirmAgent.revision !== task?.taskRevision ||
                  (!!interrupted.length && !retrySetup)
                }
                onClick={() => void launchTaskAgent(confirmAgent.fresh, true)}
              >
                {confirmAgent.fresh ? 'Start fresh' : 'Open Claude'}
              </button>
            </>
          }
        >
          {confirmAgent.fresh && (
            <p>
              A separate conversation will become the default for this task. Your files and the old
              Claude history stay in place.
            </p>
          )}
          <p>
            Claude runs in {task?.repository?.name} with its own permissions. It can edit files and
            receives task details, approved memories, project context, notes and agent messages
            through Relay.
          </p>
          <p>
            Next time, Talk to agent reopens this conversation automatically. Use New terminal for a
            separate session.
          </p>
          {draft && (
            <p>
              Relay prepares the task’s repositories and runs any configured setup. No workflow
              stages start.
            </p>
          )}
          {!!attached.length && (
            <p>
              <strong>Attached checkout.</strong> Edits affect the original working files.
            </p>
          )}
          {!!interrupted.length && (
            <>
              <p>
                Inspect retained files in{' '}
                {interrupted.map((e) => asText(e?.workspaceRoot)).join(', ')} before retrying.
              </p>
              <label className="check-row">
                <input
                  type="checkbox"
                  checked={retrySetup}
                  onChange={(e) => setRetrySetup(e.target.checked)}
                />
                I inspected the files. Retry setup.
              </label>
            </>
          )}
          {confirmAgent.revision !== task?.taskRevision && (
            <Notice>This task changed. Close and reopen to review it.</Notice>
          )}
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
      {opening && (
        <Modal
          title="New terminal"
          onClose={() => setOpening('')}
          onSubmit={(e) => {
            e.preventDefault();
            if (!canSubmit) return;
            void (
              opening === 'window'
                ? windowAction({ action: 'new', provider, model, effort, ...briefOptions })
                : act(mode === 'agent' ? 'agent-terminal' : 'takeover')
            ).catch(() => {});
          }}
          footer={
            <>
              <button type="button" onClick={() => setOpening('')}>
                Cancel
              </button>
              <button className="primary" disabled={!canSubmit}>
                Open terminal
              </button>
            </>
          }
        >
          {draftChanged && (
            <Notice>
              This draft changed. Close this dialog and review it before opening a terminal.
            </Notice>
          )}
          {opening === 'control' && draft && (
            <p>
              Relay prepares {rows.length > 1 ? 'all repositories in this draft' : 'this workspace'}{' '}
              and runs any configured setup. The task stays a draft until you start investigation.
            </p>
          )}
          {opening === 'control' && !!interrupted.length && (
            <div>
              <p>Setup was interrupted. Check these folders for partial changes.</p>
              {interrupted.map((row) => (
                <p key={asText(row?.workspaceRoot)}>
                  <code>{asText(row?.workspaceRoot)}</code>
                </p>
              ))}
              <label className="check-row">
                <input
                  type="checkbox"
                  checked={retrySetup}
                  onChange={(event) => setRetrySetup(event.target.checked)}
                />
                I inspected the workspace. Retry interrupted setup from the beginning.
              </label>
            </div>
          )}
          {opening === 'control' && !!attached.length && (
            <p>
              <strong>Attached checkout.</strong> Changes go directly into{' '}
              {attached.map((row) => asText(asObject(row?.repository)?.name)).join(', ')}.
            </p>
          )}
          {opening === 'control' && canOpenAgent && canTakeover && (
            <label className="field">
              How
              <Select
                label="How"
                value={mode}
                onChange={(value) => setMode(value === 'control' ? 'control' : 'agent')}
                options={[
                  {
                    value: 'agent',
                    label: 'Work beside the task',
                    detail: 'Keeps its stage; Relay waits while the terminal is open',
                  },
                  {
                    value: 'control',
                    label: 'Take control',
                    detail: 'Pauses automation; needs fresh verification after',
                  },
                ]}
              />
            </label>
          )}
          {opening === 'control' && mode === 'control' && (
            <p>
              {lost
                ? 'Opens this worktree for you again. Returning control requires fresh verification.'
                : terminal
                  ? 'Stops the running agent and gives you control of this worktree. Returning control requires fresh verification.'
                  : 'Gives you control of this worktree and pauses automation. Returning control requires fresh verification.'}
            </p>
          )}
          {opening === 'control' && rows.length > 1 && (
            <label className="field">
              Repository
              <Select
                label="Repository"
                value={selectedRepo}
                onChange={setRepository}
                options={rows.map((row) => ({
                  value: asText(asObject(row?.repository)?.id),
                  label: asText(asObject(row?.repository)?.name),
                }))}
              />
            </label>
          )}
          <label className="field">
            Open
            <Select
              label="Open"
              value={provider}
              onChange={(value) => {
                setProvider(value);
                setSelectedMemory({});
                setModel('');
                setEffort('');
              }}
              options={[
                { value: '', label: 'Shell' },
                ...agents.map((value) => ({
                  value,
                  label: providerName(value),
                  icon: <ProviderIcon provider={value} size={22} />,
                })),
              ]}
            />
          </label>
          {provider && agents.length > 0 && !agents.includes(provider) && (
            <Notice>{providerName(provider)} is unavailable. Choose another CLI or a shell.</Notice>
          )}
          {!agents.length && !catalog.loading && (
            <p className="muted">
              Enable an installed coding CLI in Settings to talk to an agent. You can still open a
              shell.
            </p>
          )}
          {provider && agents.includes(provider) && (
            <>
              <p className="muted">
                {providerName(provider)} uses its own permissions and can edit files before workflow
                approval. Relay does not save a chat transcript.
              </p>
              <label className="check-row">
                <input
                  type="checkbox"
                  checked={includeBrief}
                  onChange={(event) => {
                    setSelectedMemory({});
                    setIncludeBrief(event.target.checked);
                  }}
                />
                Send the task brief and linked project context to {providerName(provider)}
              </label>
              {includeBrief && (
                <p className="muted">
                  The opening message is passed as a command-line argument. Include only details you
                  want to share with this provider.
                </p>
              )}
              {includeBrief && memories.error && <Notice>{memories.error}</Notice>}
              {staleSelection && (
                <p role="alert">
                  A selected memory changed.{' '}
                  <button type="button" onClick={() => setSelectedMemory({})}>
                    Clear selection
                  </button>
                </p>
              )}
              {includeBrief && !!choices.length && (
                <details className="terminal-memories">
                  <summary>Include approved memories · {count} selected</summary>
                  <small>
                    Choose up to eight entries (16 KiB total). Only the title, content, scope and
                    kind are sent.
                  </small>
                  {choices.map((row) => (
                    <div key={row.id}>
                      <label className="check-row">
                        <input
                          type="checkbox"
                          checked={selectedMemory[row.id] === row.revision}
                          disabled={count >= 8 && !selectedMemory[row.id]}
                          onChange={(e) => {
                            const next = { ...selectedMemory };
                            if (e.target.checked) next[row.id] = row.revision;
                            else delete next[row.id];
                            setSelectedMemory(next);
                          }}
                        />
                        {scopeNames[row.scope]} · {row.title}
                      </label>
                      <p>{row.content}</p>
                    </div>
                  ))}
                </details>
              )}
              <label className="field">
                Model
                <ModelSelect
                  sharedCatalog={catalog}
                  provider={provider}
                  value={model}
                  onChange={setModel}
                />
              </label>
              <label className="field">
                Effort
                <EffortSelect provider={provider} value={effort} onChange={setEffort} />
              </label>
            </>
          )}
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </div>
  );
}
