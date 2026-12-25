import type { Project } from './projects';
import { projectOptions } from './project-links';
import { TaskViews } from './TaskViews';
import { QuickApprove } from './AttentionList';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { motion } from 'motion/react';
import { createPortal } from 'react-dom';
import { lastActivity, type PullRequest, type Task } from './types';
import {
  columns,
  taskLane,
  boardFilters,
  boardURL,
  deckSelectionLimit,
  pickTasks,
  taskProjects,
  filteredTasks,
  taskScopes,
  archivedLanes,
  isArchived,
  inTaskScope,
  inTaskView,
  foldedLanes,
  toggleLane,
  boardOrder,
  placeCard,
} from './board';
import { Select, Icon, ProviderIcon, providerName } from './UI';
import { Notice, request, useMutation, useSession } from './Session';
import { TaskMeta } from './TaskMeta';
import { useWorkspaceSizes } from './useWorkspaceSizes';
import { Modal } from './Modal';
import {
  ago,
  nextStep,
  repositoryNames,
  stageNote,
  ticketRef,
  ticketURL,
  waitingKind,
  plainSummary,
} from './presentation';
export { taskLane } from './board';
const useClientLayoutEffect = typeof window === 'undefined' ? useEffect : useLayoutEffect;
function currentFilters() {
  let layout: 'board' | 'list' = 'list',
    showEmpty = false,
    hideFinished = false;
  try {
    layout = localStorage.getItem('relay-task-layout') === 'board' ? 'board' : 'list';
    showEmpty = localStorage.getItem('relay-task-show-empty-v2') === 'true';
    hideFinished = localStorage.getItem('relay-task-hide-finished') === 'true';
  } catch {}
  return boardFilters(typeof location === 'undefined' ? '' : location.hash, {
    layout,
    showEmpty,
    hideFinished,
  });
}
function savedFolds() {
  try {
    return foldedLanes(localStorage.getItem('relay-task-folded-stages'));
  } catch {
    return [];
  }
}
// The board is one row of stages that scrolls sideways inside its own area. Its frame shows a
// fading edge on each side with more stages past it. Shift+wheel, and a plain wheel over anything
// that does not scroll itself (a short stage, a strip, the gaps), move along the row.
function useBoardScroll(board: HTMLDivElement | null) {
  useEffect(() => {
    const frame = board?.parentElement;
    if (!board || !frame) return;
    const edges = () => {
      const end = board.scrollWidth - board.clientWidth;
      frame.dataset.moreStart = String(board.scrollLeft > 1);
      frame.dataset.moreEnd = String(board.scrollLeft < end - 1);
    };
    const wheel = (event: WheelEvent) => {
      if (event.ctrlKey || Math.abs(event.deltaX) >= Math.abs(event.deltaY)) return;
      // Shift turns any wheel sideways; otherwise a stage or page that can still scroll keeps it.
      if (!event.shiftKey) {
        const lane = (event.target as Element).closest('.task-lane');
        if (lane && lane.scrollHeight > lane.clientHeight + 1) return;
        const main = board.closest('main');
        if (
          main &&
          (event.deltaY > 0
            ? main.scrollTop < main.scrollHeight - main.clientHeight - 1
            : main.scrollTop > 0)
        )
          return;
      }
      const end = board.scrollWidth - board.clientWidth;
      if (event.deltaY > 0 ? board.scrollLeft >= end - 1 : board.scrollLeft <= 0) return;
      event.preventDefault();
      board.scrollLeft += event.deltaY * (event.deltaMode === 1 ? 16 : 1);
    };
    // A card held near either side of the board pulls the row along.
    const drag = (event: DragEvent) => {
      const bounds = board.getBoundingClientRect(),
        reach = Math.min(64, bounds.width / 6);
      if (event.clientX < bounds.left + reach) board.scrollLeft -= 18;
      else if (event.clientX > bounds.right - reach) board.scrollLeft += 18;
    };
    // With the board itself focused, Home and End go to either end of the row; the arrow keys
    // already step along it.
    const key = (event: KeyboardEvent) => {
      if (event.target !== board || !['Home', 'End'].includes(event.key)) return;
      event.preventDefault();
      board.scrollTo({ left: event.key === 'Home' ? 0 : board.scrollWidth });
    };
    const resize = new ResizeObserver(edges);
    resize.observe(board);
    for (const lane of board.children) resize.observe(lane);
    const lanes = new MutationObserver(() => {
      for (const lane of board.children) resize.observe(lane);
      edges();
    });
    lanes.observe(board, { childList: true });
    board.addEventListener('scroll', edges, { passive: true });
    board.addEventListener('wheel', wheel, { passive: false });
    board.addEventListener('dragover', drag);
    board.addEventListener('keydown', key);
    edges();
    return () => {
      resize.disconnect();
      lanes.disconnect();
      board.removeEventListener('scroll', edges);
      board.removeEventListener('wheel', wheel);
      board.removeEventListener('dragover', drag);
      board.removeEventListener('keydown', key);
    };
  }, [board]);
}
type LinkDraft = { task: Task; repositoryId: string; url: string; status: string };
const linkStatuses = [
  { value: 'draft', label: 'Draft' },
  { value: 'open', label: 'Open' },
  { value: 'merged', label: 'Merged' },
  { value: 'closed', label: 'Closed' },
];
// Repositories of a task with the pull request shown for each, if any.
function taskRepositories(task: Task) {
  // The service reads a task with one repository from the task itself.
  const rows = (
    task.repositories && task.repositories.length > 1
      ? task.repositories.map((row) => row.repository)
      : [task.repository]
  ).filter((row): row is NonNullable<typeof row> => !!row);
  return rows.map((repository) => ({
    repository,
    link: task.pullRequests?.find(
      (link) => !link.repositoryId || link.repositoryId === repository.id,
    ),
  }));
}
const linkDraft = (task: Task, repositoryId: string, link?: PullRequest): LinkDraft => ({
  task,
  repositoryId,
  url: link?.url || '',
  status: link ? (link.state === 'open' ? (link.draft ? 'draft' : 'open') : link.state) : 'draft',
});
const selectionKey = 'relay-deck-selection-v1';
function readSelection(): string[] {
  try {
    const value: unknown = JSON.parse(sessionStorage.getItem(selectionKey) || '[]');
    return Array.isArray(value)
      ? pickTasks(
          [],
          value.filter((id) => typeof id === 'string' && /^[a-f0-9-]{36}$/.test(id)),
        )
      : [];
  } catch {
    return [];
  }
}

function ProjectLine({ task, focus }: { task: Task; focus: string }) {
  const linked = (task.workProjects || []).filter((p) => !focus || p.id === focus);
  if (!linked.length) return null;
  const title = linked.map((p) => [p.name, p.assignee].filter(Boolean).join(' · ')).join(' / ');
  return (
    <span className="task-project-line" data-overflow>
      {title}
    </span>
  );
}
export function TasksPage({
  projects = [],
  tasks: loaded,
  onOpen,
  onOpenDeck,
  onCreate,
  loading = false,
}: {
  projects?: Project[];
  tasks: Task[];
  onOpen: (id: string) => void;
  onOpenDeck?: (ids: string[]) => boolean;
  onCreate: () => void;
  loading?: boolean;
}) {
  const [filters, setFilters] = useState(currentFilters),
    [filtersOpen, setFiltersOpen] = useState(false),
    [picks, setPicks] = useState(readSelection),
    [dragging, setDragging] = useState(''),
    [target, setTarget] = useState(''),
    [menu, setMenu] = useState<{ task: Task; x: number; y: number; move?: boolean } | null>(null),
    [deleting, setDeleting] = useState<Task | null>(null),
    [folded, setFolded] = useState(savedFolds),
    // Where a held card would land: ahead of `before`, or at the end of the stage.
    [insert, setInsert] = useState<{ lane: string; before: string | null } | null>(null),
    [placed, setPlaced] = useState<string[] | null>(null),
    [orderError, setOrderError] = useState(''),
    [linking, setLinking] = useState<LinkDraft | null>(null);
  const mutation = useMutation();
  const session = useSession();
  const usage = useWorkspaceSizes();
  // A drop shows at once; the saved order takes over when the service reports the same one.
  const tasks = useMemo(() => {
    if (!placed) return loaded;
    const ranks = new Map(placed.map((id, index) => [id, index]));
    return loaded.map((task) => ({ ...task, boardRank: ranks.get(task.id) }));
  }, [loaded, placed]);
  useEffect(() => {
    if (placed && boardOrder(loaded).join() === placed.join()) setPlaced(null);
  }, [loaded, placed]);
  const menuPanel = useRef<HTMLDivElement>(null),
    menuTrigger = useRef<HTMLElement | null>(null),
    [board, setBoard] = useState<HTMLDivElement | null>(null);
  useBoardScroll(board);
  function closeMenu(restoreFocus = true) {
    setMenu(null);
    if (restoreFocus) menuTrigger.current?.focus({ preventScroll: true });
  }
  useEffect(() => {
    const follow = () => setFilters(currentFilters());
    window.addEventListener('hashchange', follow);
    window.addEventListener('popstate', follow);
    return () => {
      window.removeEventListener('hashchange', follow);
      window.removeEventListener('popstate', follow);
    };
  }, []);
  useEffect(() => {
    try {
      localStorage.setItem('relay-task-layout', filters.layout);
      localStorage.setItem('relay-task-show-empty-v2', String(filters.showEmpty));
    } catch {}
  }, [filters.layout, filters.showEmpty]);
  function fold(lane: string) {
    const next = toggleLane(folded, lane);
    setFolded(next);
    try {
      localStorage.setItem('relay-task-folded-stages', JSON.stringify(next));
    } catch {}
  }
  useClientLayoutEffect(() => {
    if (!menu || !menuPanel.current) return;
    const panel = menuPanel.current,
      bounds = panel.getBoundingClientRect();
    panel.style.left = `${Math.max(8, Math.min(menu.x, innerWidth - bounds.width - 8))}px`;
    panel.style.top = `${Math.max(8, Math.min(menu.y, innerHeight - bounds.height - 8))}px`;
    panel.style.visibility = 'visible';
  }, [menu]);
  useEffect(() => {
    if (!menu) return;
    menuPanel.current
      ?.querySelector<HTMLElement>(menu.move ? '.select-trigger' : 'button')
      ?.focus({ preventScroll: true });
    const close = (event: Event) => {
      if (event.target instanceof Node && menuPanel.current?.contains(event.target)) return;
      closeMenu(false);
    };
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') closeMenu();
    };
    window.addEventListener('pointerdown', close);
    window.addEventListener('keydown', key);
    window.addEventListener('scroll', close, true);
    window.addEventListener('resize', close);
    return () => {
      window.removeEventListener('pointerdown', close);
      window.removeEventListener('keydown', key);
      window.removeEventListener('scroll', close, true);
      window.removeEventListener('resize', close);
    };
  }, [menu]);
  function filter(patch: Partial<typeof filters>) {
    const next = { ...filters, ...patch };
    setFilters(next);
    history.replaceState(history.state, '', boardURL(next));
  }
  function setHideFinished(hideFinished: boolean) {
    // Opening a bookmark or saved view should not change the person's default.
    try {
      localStorage.setItem('relay-task-hide-finished', String(hideFinished));
    } catch {}
    filter({ hideFinished });
  }
  const narrowed = useMemo(
    () =>
      filteredTasks(
        tasks,
        { ...filters, scope: 'every', hideFinished: false },
        filters.layout === 'board',
      ),
    [tasks, filters],
  );
  const allView = { ...filters, scope: 'all' };
  const allRows = narrowed.filter((task) => inTaskView(task, allView));
  const visible =
    filters.scope === 'all' ? allRows : narrowed.filter((task) => inTaskScope(task, filters.scope));
  const archivedMatches = narrowed.filter(isArchived).length;
  const plainAll = filters.scope === 'all' && !filters.stage;
  const hiddenCount = plainAll ? narrowed.length - archivedMatches - allRows.length : 0;
  // A search that only an archived task answers should say where it is.
  const archivedHits = plainAll && filters.query.trim() ? archivedMatches : 0;
  const total = filters.stage
    ? tasks.length
    : tasks.filter((task) => isArchived(task) === (filters.scope === 'archived')).length;
  const filterCount = [
    filters.repositories.length,
    filters.agent,
    filters.stage,
    filters.cross,
    filters.scope === 'all' && !filters.stage && filters.hideFinished,
  ].filter(Boolean).length;
  const reset = () =>
    filter({
      query: '',
      project: '',
      repositories: [],
      agent: '',
      cross: false,
      stage: '',
      scope: 'all',
    });
  // A selection belongs to this browser tab until it is opened or cleared.
  useEffect(() => {
    try {
      if (picks.length) sessionStorage.setItem(selectionKey, JSON.stringify(picks));
      else sessionStorage.removeItem(selectionKey);
    } catch {}
  }, [picks]);
  const selected = picks.flatMap((id) => tasks.find((task) => task.id === id) || []);
  useEffect(() => {
    if (!loading)
      setPicks((current) => {
        const remaining = current.filter((id) => tasks.some((task) => task.id === id));
        return remaining.length === current.length ? current : remaining;
      });
  }, [tasks, loading]);
  // Group picks follow the order of the list or expanded board columns on screen.
  const available = (
    filters.layout === 'list'
      ? visible
      : columns.flatMap(([lane]) =>
          folded.includes(lane) ? [] : visible.filter((task) => taskLane(task) === lane),
        )
  ).filter((task) => !picks.includes(task.id));
  const room = Math.max(0, deckSelectionLimit - selected.length);
  const togglePick = (id: string) =>
    setPicks((ids) =>
      ids.includes(id) ? ids.filter((other) => other !== id) : pickTasks(ids, [id]),
    );
  const populated = columns.filter(([lane]) => visible.some((task) => taskLane(task) === lane));
  // The board never reflows mid-drag; every stage stays reachable from the dock instead.
  const lanes =
    filters.showEmpty || tasks.length === 0
      ? columns.filter(
          (column) =>
            archivedLanes.includes(column[0]) === (filters.scope === 'archived') ||
            populated.includes(column),
        )
      : populated;
  const dragged = tasks.find((task) => task.id === dragging);
  // Zones only claim the highlight; the page clears it once the pointer is over none of them,
  // so crossing a zone's own children never flickers.
  const dropZone = (id: string, lane: string, sortable = false) => {
    const claim = (e: React.DragEvent) => {
      if (!dragging) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      if (target !== id) setTarget(id);
      if (!sortable) {
        if (insert) setInsert(null);
        return;
      }
      // The card lands ahead of the first card whose middle is below the pointer.
      const next = [...e.currentTarget.querySelectorAll<HTMLElement>('.task-card')].find(
        (element) => {
          const bounds = element.getBoundingClientRect();
          return e.clientY < bounds.top + bounds.height / 2;
        },
      );
      const before = next?.dataset.task || null;
      if (insert?.lane !== lane || insert.before !== before) setInsert({ lane, before });
    };
    return {
      'data-drop-zone': id,
      onDragEnter: claim,
      onDragOver: claim,
      onDrop: (e: React.DragEvent) => {
        e.preventDefault();
        const place = sortable && insert?.lane === lane ? insert : null;
        setDragging('');
        setTarget('');
        setInsert(null);
        if (dragged) void drop(dragged, lane, place);
      },
    };
  };
  const repositories = useMemo(
    () =>
      new Map(
        tasks
          .flatMap(taskProjects)
          .sort((a, b) => a.name.localeCompare(b.name))
          .map((repo) => [repo.id, repo.name]),
      ),
    [tasks],
  );
  const agents = [
    ...new Set(tasks.map((task) => task.currentRun?.harness).filter((id): id is string => !!id)),
  ].sort();
  const toggleRepository = (id: string) =>
    filter({
      repositories: !id
        ? []
        : filters.repositories.includes(id)
          ? filters.repositories.filter((repo) => repo !== id)
          : [...filters.repositories, id],
    });
  async function move(task: Task, lane: string) {
    const column = columns.find((row) => row[0] === lane);
    if (!column || taskLane(task) === lane) return;
    try {
      await mutation.run(`/api/tasks/${task.id}/status-override`, {
        taskRevision: task.taskRevision,
        value: column[2],
        lane,
      });
    } catch {}
  }
  // Final acceptance from the board: the same decision as on the task page, on its revision.
  async function accept(task: Task) {
    try {
      await mutation.run(`/api/tasks/${task.id}/accept`, { taskRevision: task.taskRevision });
    } catch {}
  }
  async function setParked(task: Task, parked: boolean) {
    try {
      await mutation.run(
        `/api/tasks/${task.id}/status-override`,
        parked
          ? { taskRevision: task.taskRevision, value: 'parked', lane: 'parked' }
          : { taskRevision: task.taskRevision, value: null },
      );
    } catch {}
  }
  async function saveOrder(order: string[]) {
    if (order.join() === boardOrder(tasks).join()) return;
    setPlaced(order);
    setOrderError('');
    const settle = () => setPlaced((current) => (current === order ? null : current));
    try {
      await request('/api/board/order', session.bootstrap?.token, { order }, 'PUT');
      void session.refresh();
      window.setTimeout(settle, 6000);
    } catch (failure) {
      settle();
      setOrderError(failure instanceof Error ? failure.message : 'Could not save the card order');
    }
  }
  // A drop on a board stage places the card; a drop on the dock only changes its stage, and the
  // card joins the top of that stage like any card that has not been placed.
  async function drop(task: Task, lane: string, place: { before: string | null } | null) {
    if (place) {
      if (place.before === task.id) return;
      // The card stays where it was dropped only under the default sort.
      if (filters.sort !== 'priority') filter({ sort: 'priority' });
      void saveOrder(placeCard(tasks, task.id, lane, place.before));
    } else if (taskLane(task) !== lane && task.boardRank != null)
      void saveOrder(boardOrder(tasks).filter((id) => id !== task.id));
    await move(task, lane);
  }
  // The issue reference opens the issue when the ticket is a link. A link cannot sit inside the
  // button that opens the task, so it goes on the card's meta line; a plain reference stays put.
  const ticketLink = (task: Task) => {
    const url = ticketURL(task.ticket || '');
    return url ? (
      <a
        className="task-ticket"
        href={url}
        target="_blank"
        rel="noopener noreferrer"
        draggable={false}
        title={`Open ${task.ticket}`}
      >
        {ticketRef(task.ticket)}
      </a>
    ) : null;
  };
  const ticketText = (task: Task) =>
    task.ticket && !ticketURL(task.ticket) ? (
      <span className="task-ticket" title={task.ticket}>
        {ticketRef(task.ticket)}
      </span>
    ) : null;
  const dropLine = (lane: string, before: string | null) =>
    dragging &&
    insert?.lane === lane &&
    insert.before === before && <div className="board-drop-line" aria-hidden="true" />;
  const card = (task: Task) => (
    <motion.article
      layout={!dragging}
      key={task.id}
      className={`task-card ${filters.layout === 'board' ? 'board-task-card' : ''} ${dragging === task.id ? 'is-dragging' : ''}`}
      data-lane={taskLane(task)}
      data-task={task.id}
      data-picked={picks.includes(task.id)}
      draggable={!mutation.busy}
      onDragStartCapture={(e) => {
        e.dataTransfer.setData('text/plain', task.id);
        e.dataTransfer.effectAllowed = 'move';
        setDragging(task.id);
      }}
      onDragEndCapture={() => {
        setDragging('');
        setTarget('');
        setInsert(null);
      }}
      onContextMenu={(e) => {
        e.preventDefault();
        menuTrigger.current = e.currentTarget.querySelector('.card-menu');
        setMenu({
          task,
          x: e.clientX,
          y: e.clientY,
        });
      }}
      onKeyDown={(event) => {
        if (event.key.toLowerCase() !== 'm' || event.ctrlKey || event.metaKey || event.altKey)
          return;
        event.preventDefault();
        menuTrigger.current = event.currentTarget.querySelector('.card-menu');
        const bounds = event.currentTarget.getBoundingClientRect();
        setMenu({ task, x: bounds.left + 20, y: bounds.top + 20, move: true });
      }}
    >
      {onOpenDeck && (
        <label
          className="task-pick"
          title={
            room || picks.includes(task.id)
              ? 'Select for the task deck'
              : 'A task deck fits eight tasks'
          }
        >
          <input
            type="checkbox"
            aria-label={`Select ${task.title} for deck`}
            checked={picks.includes(task.id)}
            onChange={() => togglePick(task.id)}
            disabled={!room && !picks.includes(task.id)}
          />
        </label>
      )}
      <button className="task-card-open" onClick={() => onOpen(task.id)}>
        {filters.layout === 'board' ? (
          <>
            <strong className="board-task-title" data-overflow>
              {task.title}
            </strong>
            <ProjectLine task={task} focus={filters.project} />
            <span className="board-task-repository">
              <Icon name="repository" size={13} />
              <span>{repositoryNames(task)}</span>
              {ticketText(task)}
            </span>
            {(task.error || task.latestSummary) && (
              <span className={`task-card-summary ${task.error ? 'is-error' : ''}`}>
                {plainSummary(task.error || task.latestSummary)}
              </span>
            )}
            <span className="board-task-next">
              <span>
                {task.statusOverride && 'Moved · '}
                {task.directTerminal
                  ? 'Direct terminal'
                  : task.status === 'queued'
                    ? nextStep(task)
                    : stageNote(task)
                      ? `${waitingKind(task)} · ${stageNote(task)}`
                      : nextStep(task)}
              </span>
              {task.currentRun?.harness && (
                <ProviderIcon provider={task.currentRun.harness} size={17} />
              )}
              <time>{ago(lastActivity(task))}</time>
            </span>
          </>
        ) : (
          <>
            <span className="task-card-copy">
              <strong data-overflow>{task.title}</strong>
              <ProjectLine task={task} focus={filters.project} />
              <small>
                <Icon name="repository" size={13} />
                {repositoryNames(task)}
                {task.directTerminal && ' · Direct terminal'}
                {ticketText(task) && <> · {ticketText(task)}</>}
                {stageNote(task) && ` · ${stageNote(task)}`}
              </small>
              {(task.error || task.latestSummary) && (
                <span className={`task-card-summary ${task.error ? 'is-error' : ''}`}>
                  {plainSummary(task.error || task.latestSummary)}
                </span>
              )}
            </span>
            {task.currentRun?.harness ? (
              <span
                className="task-agent"
                title={task.currentRun.status === 'running' ? 'Running now' : 'Last run'}
              >
                <ProviderIcon provider={task.currentRun.harness} size={17} />
                <span>{providerName(task.currentRun.harness)}</span>
                <small>{task.currentRun.actualModel || task.currentRun.model}</small>
              </span>
            ) : (
              <span className="task-agent" />
            )}
            <span className="task-card-state">
              <span className={`task-status status-${task.statusOverride?.value || task.status}`}>
                {columns.find((row) => row[0] === taskLane(task))?.[1]}
              </span>
              <strong data-overflow>
                {task.statusOverride && 'Moved · '}
                {nextStep(task)}
              </strong>
              <time>{ago(lastActivity(task))}</time>
            </span>
          </>
        )}
      </button>
      <TaskMeta
        task={task}
        ticket={ticketLink(task)}
        size={usage.sizes[task.id]}
        measuring={usage.measuring.includes(task.id)}
      />
      {/* The next step for a card that only needs a go-ahead, without opening it. */}
      {filters.layout === 'board' && task.status === 'draft' && !task.statusOverride && (
        <button
          type="button"
          className="card-quick"
          disabled={mutation.busy}
          onClick={() =>
            void mutation
              .run(`/api/tasks/${task.id}/start`, {})
              .then(() => window.dispatchEvent(new Event('relay-data-change')))
              .catch(() => {})
          }
        >
          <Icon name="bolt" size={14} />
          Start
        </button>
      )}
      {filters.layout === 'board' && task.status === 'awaiting_plan' && !task.statusOverride && (
        <QuickApprove task={task} className="card-quick" label="Approve recommended" />
      )}
      {filters.layout === 'board' && task.status === 'awaiting_final' && !task.statusOverride && (
        <button
          type="button"
          className="card-quick"
          disabled={mutation.busy}
          title="Accept the verified, reviewed result"
          onClick={() => void accept(task)}
        >
          <Icon name="check" size={14} />
          Accept
        </button>
      )}
      <button
        className="icon-button card-menu"
        aria-label={`Actions for ${task.title}`}
        onClick={(e) => {
          menuTrigger.current = e.currentTarget;
          const r = e.currentTarget.getBoundingClientRect();
          setMenu({
            task,
            x: r.left,
            y: r.bottom + 4,
          });
        }}
      >
        <Icon name="more" />
      </button>
    </motion.article>
  );
  return (
    <section
      className="tasks-page task-queue"
      aria-busy={loading}
      data-filters-open={filtersOpen}
      onDragOver={(e) => {
        if (!(e.target as Element).closest('[data-drop-zone]')) {
          if (target) setTarget('');
          if (insert) setInsert(null);
        }
      }}
    >
      <div className="page-title">
        <h1>Tasks</h1>
        <TaskViews filters={filters} onApply={filter} />
        <div className="segmented task-layout-switch" role="group" aria-label="Task layout">
          {(['board', 'list'] as const).map((layout) => (
            <button
              key={layout}
              aria-pressed={filters.layout === layout}
              onClick={() => filter({ layout })}
            >
              <Icon name={layout === 'board' ? 'board' : 'list'} size={16} />
              {layout === 'board' ? 'Board' : 'List'}
              {filters.layout === layout && (
                <motion.span className="segmented-thumb" layoutId="task-layout" />
              )}
            </button>
          ))}
        </div>
      </div>
      {(projects.some((p) => !p.archived) || filters.project) && (
        <div className="project-queue-filter">
          <Select
            label="Filter project"
            options={projectOptions(projects, filters.project, 'All projects')}
            value={filters.project}
            onChange={(project) => filter({ project })}
          />
          {filters.project && (
            <a href={'#projects?id=' + encodeURIComponent(filters.project)}>View project</a>
          )}
        </div>
      )}
      <nav className="task-scopes" aria-label="Task status filters">
        {taskScopes.map(([scope, label]) => (
          <button
            key={scope}
            aria-pressed={filters.scope === scope}
            onClick={() => filter({ scope })}
          >
            {label}
            <span>
              {scope === 'all'
                ? allRows.length
                : narrowed.filter((task) => inTaskScope(task, scope)).length}
            </span>
            {filters.scope === scope && (
              <motion.span className="scope-indicator" layoutId="task-scope" />
            )}
          </button>
        ))}
      </nav>
      <div className="task-filters">
        <label className="task-search">
          <Icon name="search" size={17} />
          <input
            type="search"
            aria-label="Search tasks"
            placeholder="Search issues, tasks, models…"
            value={filters.query}
            onChange={(e) => filter({ query: e.target.value })}
          />
        </label>
        <button
          type="button"
          className="toggle-task-filters"
          aria-expanded={filtersOpen}
          onClick={() => setFiltersOpen(!filtersOpen)}
        >
          Filters{filterCount > 0 && ' (' + filterCount + ')'}
          <Icon name="chevron" size={14} />
        </button>
        <label className="task-filter-field">
          <span className="sr-only">Repository</span>
          <Select
            label="Filter repository"
            value=""
            options={[
              {
                value: '',
                label: filters.repositories.length ? 'Add repository' : 'All repositories',
                disabled: true,
              },
              ...[...repositories].map(([value, label]) => ({
                value,
                label,
                disabled: filters.repositories.includes(value),
              })),
            ]}
            onChange={toggleRepository}
            disabled={
              repositories.size === 0 ||
              [...repositories.keys()].every((id) => filters.repositories.includes(id))
            }
          />
        </label>
        <label className="task-filter-field">
          <span className="sr-only">Agent</span>
          <Select
            label="Filter agent"
            value={filters.agent}
            options={[
              { value: '', label: 'All agents' },
              ...agents.map((value) => ({
                value,
                label: providerName(value),
                icon: <ProviderIcon provider={value} size={15} />,
                detail: 'Current or most recent run',
              })),
            ]}
            onChange={(agent) => filter({ agent })}
          />
        </label>
        <label className="task-filter-field">
          <span className="sr-only">Stage</span>
          <Select
            label="Filter stage"
            value={filters.stage}
            options={[
              { value: '', label: 'All stages' },
              ...columns.map(([value, label]) => ({ value, label })),
            ]}
            onChange={(stage) => filter({ stage })}
          />
        </label>
        <label className="task-filter-field">
          <span className="sr-only">Sort</span>
          <Select
            label="Sort tasks"
            value={filters.sort}
            options={[
              { value: 'priority', label: 'Needs you first' },
              { value: 'recent', label: 'Recently updated' },
              { value: 'title', label: 'Title' },
            ]}
            onChange={(sort) => filter({ sort })}
          />
        </label>
      </div>
      {filters.repositories.length > 0 && (
        <div className="task-repo-picks" role="group" aria-label="Included repositories">
          <span>Any of</span>
          {filters.repositories.map((id) => (
            <button
              key={id}
              onClick={() => toggleRepository(id)}
              aria-label={`Remove repository ${repositories.get(id) || id}`}
            >
              <Icon name="repository" size={13} />
              <span>{repositories.get(id) || id}</span>
              <Icon name="close" size={13} />
            </button>
          ))}
        </div>
      )}
      <div className="task-results-toolbar">
        <p role="status">
          {loading ? 'Loading tasks…' : `${visible.length} of ${total} tasks`}
          {!loading && !!hiddenCount && (
            <span className="sr-only"> · {hiddenCount} finished tasks hidden</span>
          )}
        </p>
        {!loading && !!archivedHits && !!visible.length && (
          <button className="text-button" onClick={() => filter({ scope: 'archived' })}>
            {archivedHits} more in Archived
          </button>
        )}
        {onOpenDeck && !!available.length && !!room && (
          <button
            className="text-button"
            onClick={() =>
              setPicks(
                pickTasks(
                  picks,
                  available.map((task) => task.id),
                ),
              )
            }
          >
            {available.length > room
              ? `Select first ${room}`
              : selected.length
                ? 'Select remaining'
                : 'Select all'}
          </button>
        )}
        <div className="inline">
          {!!(
            filters.project ||
            filters.query ||
            filters.repositories.length ||
            filters.agent ||
            filters.cross ||
            filters.stage ||
            filters.scope !== 'all'
          ) && (
            <button className="text-button" onClick={reset}>
              Clear filters
            </button>
          )}
          {filters.scope === 'all' && !filters.stage && (
            <label
              className="inline"
              title="Hide accepted and investigated tasks. Open pull requests, live runs and pending decisions stay visible."
            >
              <input
                type="checkbox"
                aria-label="Hide finished"
                checked={filters.hideFinished}
                onChange={(e) => setHideFinished(e.target.checked)}
              />
              Hide finished
              {!!hiddenCount && <span aria-hidden="true">({hiddenCount})</span>}
            </label>
          )}
          <label className="inline">
            <input
              type="checkbox"
              checked={filters.cross}
              onChange={(e) => filter({ cross: e.target.checked })}
            />
            Cross-repo only
          </label>
          {filters.layout === 'board' && (
            <label className="inline">
              <input
                type="checkbox"
                checked={filters.showEmpty}
                onChange={(e) => filter({ showEmpty: e.target.checked })}
              />
              Empty stages
            </label>
          )}
        </div>
      </div>
      {onOpenDeck && !!selected.length && (
        <div className="task-deck-selection" role="group" aria-label="Task deck selection">
          <strong role="status">
            {selected.length} / {deckSelectionLimit} selected
          </strong>
          <div className="task-deck-picks">
            {selected.map((task) => (
              <button
                key={task.id}
                aria-label={`Deselect ${task.title}`}
                onClick={() => togglePick(task.id)}
              >
                <span data-overflow>{task.title}</span>
                <Icon name="close" size={13} />
              </button>
            ))}
          </div>
          <button className="text-button" onClick={() => setPicks([])}>
            Clear selection
          </button>
          <button
            className="primary"
            onClick={() => {
              if (onOpenDeck(selected.map((task) => task.id))) {
                try {
                  sessionStorage.removeItem(selectionKey);
                } catch {}
                setPicks([]);
              }
            }}
          >
            <Icon name="board" size={15} /> Open in deck
          </button>
        </div>
      )}
      {(mutation.error || orderError) && <Notice>{mutation.error || orderError}</Notice>}
      {loading ? null : tasks.length === 0 && filters.layout !== 'board' ? (
        <div className="empty-state">
          <h2>No tasks yet</h2>
          <p>Create a draft to add requirements and repositories.</p>
          <button className="primary" onClick={onCreate}>
            <Icon name="plus" size={16} />
            Create task
          </button>
        </div>
      ) : archivedHits > 0 && !visible.length ? (
        <div className="empty-state">
          <h2>Only archived tasks match</h2>
          <button onClick={() => filter({ scope: 'archived' })}>
            Show {archivedHits} archived {archivedHits === 1 ? 'task' : 'tasks'}
          </button>
        </div>
      ) : hiddenCount > 0 && !visible.length ? (
        <div className="empty-state">
          <h2>Only finished tasks match</h2>
          <p>
            {hiddenCount} finished {hiddenCount === 1 ? 'task is' : 'tasks are'} hidden.
          </p>
          <button onClick={() => setHideFinished(false)}>Show finished tasks</button>
        </div>
      ) : tasks.length > 0 &&
        !visible.length &&
        (filters.layout !== 'board' || !filters.showEmpty) ? (
        <div className="empty-state">
          <Icon name="search" size={28} />
          <h2>No matching tasks</h2>
          <p>Try another filter or clear your search.</p>
          <button onClick={reset}>Clear filters</button>
        </div>
      ) : filters.layout === 'list' ? (
        <div className="task-list">{visible.map(card)}</div>
      ) : (
        <div className="task-board-workspace">
          <motion.div
            ref={setBoard}
            layoutScroll
            className={`task-board ${dragging ? 'is-sorting' : ''}`}
            role="region"
            aria-label="Task board"
            // The row scrolls with the arrow keys once the board itself has focus.
            tabIndex={0}
          >
            {lanes.map(([lane, label]) => {
              const rows = visible.filter((task) => taskLane(task) === lane);
              // A stage with nothing in it is a narrow rail with its count, so the stages that
              // hold work get the width. An empty workspace keeps the backlog open to create in.
              const isEmpty = !rows.length && (tasks.length > 0 || lane !== 'backlog');
              const isFolded = !isEmpty && tasks.length > 0 && folded.includes(lane);
              const isRail = isEmpty || isFolded;
              return (
                <motion.section
                  layoutScroll
                  key={lane}
                  data-lane={lane}
                  data-populated={rows.length > 0}
                  aria-label={`${label} column`}
                  className={`task-lane ${isFolded ? 'is-folded' : ''} ${isEmpty ? 'is-empty' : ''} ${target === lane && (isRail || (dragged && taskLane(dragged) !== lane)) ? 'drop-target' : ''}`}
                  {...dropZone(lane, lane, !isRail)}
                >
                  {isEmpty ? (
                    <div className="board-lane-strip" title={`${label}: no tasks`}>
                      <span className={`lane-dot lane-dot-${lane}`} aria-hidden="true" />
                      <span className="lane-count">0</span>
                      <span className="board-lane-strip-label">{label}</span>
                    </div>
                  ) : isFolded ? (
                    <button
                      className="board-lane-strip"
                      aria-expanded={false}
                      aria-label={`Expand ${label}, ${rows.length} ${rows.length === 1 ? 'task' : 'tasks'}`}
                      title={`Expand ${label}`}
                      onClick={() => fold(lane)}
                    >
                      <span className={`lane-dot lane-dot-${lane}`} aria-hidden="true" />
                      <span className="lane-count">{rows.length}</span>
                      <span className="board-lane-strip-label">{label}</span>
                    </button>
                  ) : (
                    <>
                      <header className="board-lane-heading">
                        <h2>
                          <span>
                            <span className={`lane-dot lane-dot-${lane}`} aria-hidden="true" />
                            {label}
                          </span>
                          <span className="lane-count">{rows.length}</span>
                        </h2>
                        {tasks.length > 0 && (
                          <button
                            className="icon-button board-lane-fold"
                            aria-expanded
                            aria-label={`Collapse ${label}`}
                            title={`Collapse ${label}`}
                            onClick={() => fold(lane)}
                          >
                            <Icon name="fold" size={14} />
                          </button>
                        )}
                      </header>
                      {rows.map((task) => [dropLine(lane, task.id), card(task)])}
                      {dropLine(lane, null)}
                      {tasks.length === 0 && lane === 'backlog' && (
                        <button className="board-create-task" onClick={onCreate}>
                          <Icon name="plus" size={16} /> Create task
                        </button>
                      )}
                    </>
                  )}
                </motion.section>
              );
            })}
          </motion.div>
        </div>
      )}
      {dragged && (
        <div className="stage-dock" role="group" aria-label="Move to stage">
          <p>Move to</p>
          <div className="stage-dock-targets">
            {columns.map(([lane, label]) => (
              <div
                key={lane}
                className={`stage-dock-target ${target === `dock:${lane}` ? 'drop-target' : ''}`}
                aria-label={`Move to ${label}`}
                aria-current={taskLane(dragged) === lane ? 'true' : undefined}
                {...dropZone(`dock:${lane}`, lane)}
              >
                <span className={`lane-dot lane-dot-${lane}`} aria-hidden="true" />
                {label}
              </div>
            ))}
          </div>
        </div>
      )}
      {menu &&
        typeof document !== 'undefined' &&
        createPortal(
          <div
            ref={menuPanel}
            className="task-context-menu surface"
            role="dialog"
            aria-label="Task actions"
            data-popover-container="true"
            style={{ left: menu.x, top: menu.y, visibility: 'hidden' }}
            onPointerDown={(e) => e.stopPropagation()}
          >
            <button
              onClick={() => {
                onOpen(menu.task.id);
                setMenu(null);
              }}
            >
              <Icon name="arrow" size={15} />
              Open task
            </button>
            {/* A draft can start straight from the board, without opening it first. */}
            {menu.task.status === 'draft' && (
              <button
                disabled={mutation.busy}
                onClick={() => {
                  const task = menu.task;
                  setMenu(null);
                  void mutation
                    .run(`/api/tasks/${task.id}/start`, {})
                    .then(() => window.dispatchEvent(new Event('relay-data-change')))
                    .catch(() => {});
                }}
              >
                <Icon name="bolt" size={15} />
                Start investigation
              </button>
            )}
            {menu.task.status === 'awaiting_final' && !menu.task.statusOverride && (
              <button
                disabled={mutation.busy}
                onClick={() => {
                  const task = menu.task;
                  setMenu(null);
                  void accept(task);
                }}
              >
                <Icon name="check" size={15} />
                Accept result
              </button>
            )}
            {taskLane(menu.task) === 'parked' ? (
              <button
                disabled={mutation.busy}
                onClick={() => {
                  const task = menu.task;
                  setMenu(null);
                  void setParked(task, false);
                }}
              >
                <Icon name="bolt" size={15} />
                Unpark
              </button>
            ) : (
              <button
                disabled={mutation.busy}
                onClick={() => {
                  const task = menu.task;
                  setMenu(null);
                  void setParked(task, true);
                }}
              >
                <Icon name="pause" size={15} />
                Park
              </button>
            )}
            <div className="menu-field">
              <Icon name="board" size={15} />
              <span>Column</span>
              <Select
                label="Move to column"
                value={taskLane(menu.task)}
                options={columns.map(([value, label]) => ({ value, label }))}
                onChange={(lane) => {
                  void move(menu.task, lane);
                  setMenu(null);
                }}
              />
            </div>
            {menu.task.statusOverride && taskLane(menu.task) !== 'parked' && (
              <button
                onClick={() => {
                  void mutation
                    .run(`/api/tasks/${menu.task.id}/status-override`, {
                      taskRevision: menu.task.taskRevision,
                      value: null,
                    })
                    .catch(() => {});
                  setMenu(null);
                }}
              >
                <Icon name="bolt" size={15} />
                Follow workflow status
              </button>
            )}
            {/* Pull requests Relay published are tracked on the task page; the rest can be linked here. */}
            {taskRepositories(menu.task).some((row) => !row.link || row.link.manual) && (
              <button
                onClick={() => {
                  const row = taskRepositories(menu.task).find(
                    (item) => !item.link || item.link.manual,
                  )!;
                  mutation.clearError();
                  setLinking(linkDraft(menu.task, row.repository.id, row.link));
                  setMenu(null);
                }}
              >
                <Icon name="git" size={15} />
                {menu.task.pullRequests?.some((link) => link.manual)
                  ? 'Edit pull request link…'
                  : 'Link pull request…'}
              </button>
            )}
            <hr />
            <button
              className="danger"
              onClick={() => {
                setDeleting(menu.task);
                setMenu(null);
              }}
            >
              <Icon name="trash" size={15} />
              Delete task
            </button>
          </div>,
          document.body,
        )}
      {linking && (
        <Modal
          title="Link pull request"
          className="is-small"
          returnFocus={menuTrigger.current}
          onClose={() => {
            if (!mutation.busy) setLinking(null);
          }}
          onSubmit={(e) => {
            e.preventDefault();
            void mutation
              .run(`/api/tasks/${linking.task.id}/pull-request`, {
                taskRevision: linking.task.taskRevision,
                repositoryId: linking.repositoryId,
                url: linking.url.trim(),
                state: linking.status === 'draft' ? 'open' : linking.status,
                draft: linking.status === 'draft',
              })
              .then(() => setLinking(null))
              .catch(() => {});
          }}
          footer={
            <>
              {taskRepositories(linking.task).find(
                (row) => row.repository.id === linking.repositoryId,
              )?.link?.manual && (
                <button
                  type="button"
                  className="danger"
                  disabled={mutation.busy}
                  onClick={() =>
                    void mutation
                      .run(`/api/tasks/${linking.task.id}/pull-request`, {
                        taskRevision: linking.task.taskRevision,
                        repositoryId: linking.repositoryId,
                        url: null,
                      })
                      .then(() => setLinking(null))
                      .catch(() => {})
                  }
                >
                  Remove link
                </button>
              )}
              <button type="button" onClick={() => setLinking(null)}>
                Cancel
              </button>
              <button className="primary" disabled={mutation.busy || !linking.url.trim()}>
                Save link
              </button>
            </>
          }
        >
          <p>
            Show a pull request you opened outside Relay on “{linking.task.title}”. Relay does not
            check it, and workflow gates are unchanged.
          </p>
          {taskRepositories(linking.task).length > 1 && (
            <label className="field">
              <span>Repository</span>
              <Select
                label="Repository"
                value={linking.repositoryId}
                options={taskRepositories(linking.task).map((row) => ({
                  value: row.repository.id,
                  label: row.repository.name,
                  disabled: !!row.link && !row.link.manual,
                }))}
                onChange={(repositoryId) =>
                  setLinking(
                    linkDraft(
                      linking.task,
                      repositoryId,
                      taskRepositories(linking.task).find(
                        (row) => row.repository.id === repositoryId,
                      )?.link,
                    ),
                  )
                }
              />
            </label>
          )}
          <label className="field">
            <span>Pull request address</span>
            <input
              type="url"
              required
              autoFocus
              placeholder="https://…"
              value={linking.url}
              onChange={(e) => setLinking({ ...linking, url: e.target.value })}
            />
          </label>
          <label className="field">
            <span>Status</span>
            <Select
              label="Pull request status"
              value={linking.status}
              options={linkStatuses}
              onChange={(status) => setLinking({ ...linking, status })}
            />
          </label>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
      {deleting && (
        <Modal
          title="Delete task?"
          className="is-small"
          returnFocus={menuTrigger.current}
          onClose={() => {
            if (!mutation.busy) setDeleting(null);
          }}
          onSubmit={(e) => {
            e.preventDefault();
            void mutation
              .run(`/api/tasks/${deleting.id}`, { taskRevision: deleting.taskRevision }, 'DELETE')
              .then(() => setDeleting(null))
              .catch(() => {});
          }}
          footer={
            <>
              <button type="button" onClick={() => setDeleting(null)}>
                Cancel
              </button>
              <button className="danger" disabled={mutation.busy}>
                Delete task
              </button>
            </>
          }
        >
          <p>Delete “{deleting.title}” and its activity? Workspace files are retained.</p>
          {mutation.error && <Notice>{mutation.error}</Notice>}
        </Modal>
      )}
    </section>
  );
}
