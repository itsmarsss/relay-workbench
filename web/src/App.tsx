import { NotebookButton } from './Notebook';
import { QuickSwitch } from './QuickSwitch';
import { readVisits, remember, taskDestinations } from './switcher';
import { useConfirmationNotifications, useTaskNotifications } from './Notifications';
import { ignoreStrayFileDrops } from './ImageUpload';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { MotionConfig, motion, useReducedMotion } from 'motion/react';
import { ProjectsPage } from './ProjectsPage';
import { DirectPage } from './DirectPage';
import { withProjects } from './project-links';
import type { Project } from './projects';
import { SessionProvider, useResource, type ChatDraft } from './Session';
import { RelayPage, ChatPanel } from './Chat';
import { Appearance, type Theme } from './Appearance';
import { OverviewPage } from './OverviewPage';
import { Icon, RelayMark } from './UI';
import { Modal } from './Modal';
import { SettingsPage, MemoryPage } from './WorkspacePages';
import { InboxPage, useInbox } from './Inbox';
import { pageTitle, pendingConfirmations } from './approvals';
import { seedPanes } from './deck';
import { useDeck } from './useDeck';
import { type RelayConfig, type RepositoryProfile, type Task } from './types';
import { TaskDeck } from './TaskDeck';
import { useRelay } from './useRelay';
import { DraftComposer } from './DraftComposer';
import { RepositoryEditor } from './RepositoryEditor';
import { RepositoriesPage } from './RepositoriesPage';
import { TasksPage } from './TasksPage';
import { RestartBanner } from './RestartBanner';
import { TaskPage } from './TaskPage';
import { StoragePage } from './StoragePage';
import { useStorage } from './useStorage';
import { parseRoute, requestAgentTerminal, type TerminalRequest } from './route';

const usePageLayoutEffect = typeof window === 'undefined' ? useEffect : useLayoutEffect;
const workspaceNavigation = [
  ['overview', 'Overview', 'grid'],
  ['direct', 'Direct agent', 'terminal'],
  ['relay', 'Relay agent', 'relay'],
  ['projects', 'Projects', 'graph'],
  ['tasks', 'All tasks', 'tasks'],
  ['deck', 'Task deck', 'board'],
  ['inbox', 'Approval inbox', 'inbox'],
  ['repositories', 'Repositories', 'repository'],
  ['agents', 'Agents', 'bolt'],
  ['memory', 'Memory', 'memory'],
] as const;

function preference(key: string) {
  try {
    return localStorage.getItem(key) || '';
  } catch {
    return '';
  }
}
export default function App() {
  const prefersReducedMotion = useReducedMotion();
  const {
      tasks: taskRows,
      bootstrap,
      connected,
      error,
      create,
      updateConfig,
      act,
      approve,
      accept,
      resolve,
      importTicket,
      refresh,
    } = useRelay(),
    planning = useResource<Project[]>('/api/projects', bootstrap?.token),
    [savedProject, setSavedProject] = useState<Project | null>(null),
    projects = useMemo(() => {
      const rows = Array.isArray(planning.data) ? planning.data : [];
      return savedProject &&
        !rows.some((p) => p.id === savedProject.id && p.revision >= savedProject.revision)
        ? [savedProject, ...rows.filter((p) => p.id !== savedProject.id)]
        : rows;
    }, [planning.data, savedProject]),
    tasks = useMemo(() => withProjects(taskRows, projects), [taskRows, projects]),
    [deck, setDeck, deckUnsaved] = useDeck(),
    [jumpOpen, setJumpOpen] = useState(false),
    [shortcuts, setShortcuts] = useState(() => preference('relay-single-keys') !== 'off'),
    [deckFull, setDeckFull] = useState(false),
    [visits, setVisits] = useState(() => readVisits(preference('relay-visits'))),
    [collapsed, setCollapsed] = useState(() => preference('relay-sidebar-collapsed') === 'true'),
    [sidebarWidth, setSidebarWidth] = useState(() =>
      Math.max(208, Math.min(340, Number(preference('relay-sidebar-width')) || 232)),
    ),
    [resizingSidebar, setResizingSidebar] = useState(false),
    [mobileNavOpen, setMobileNavOpen] = useState(false),
    [theme, setTheme] = useState<Theme>(
      () =>
        (['light', 'dark'].includes(preference('relay-theme'))
          ? preference('relay-theme')
          : 'system') as Theme,
    ),
    [systemDark, setSystemDark] = useState(
      () =>
        typeof window !== 'undefined' && window.matchMedia('(prefers-color-scheme: dark)').matches,
    ),
    [relayOpen, setRelayOpen] = useState(false),
    [lowMotion, setLowMotion] = useState(() => preference('relay-low-motion') === 'true'),
    [focus, setFocus] = useState(''),
    [modal, setModal] = useState<{ kind: 'rename' | 'close'; tabId: string } | null>(null),
    [tabName, setTabName] = useState(''),
    [route, setRoute] = useState(() =>
      parseRoute(typeof location === 'undefined' ? '' : location.hash),
    ),
    [draftOpen, setDraftOpen] = useState(false),
    [draftSeed, setDraftSeed] = useState<ChatDraft | null>(null),
    [repoEditor, setRepoEditor] = useState<{
      config: RelayConfig;
      revision: string;
      profile?: RepositoryProfile;
    } | null>(null);
  useEffect(() => {
    if (
      savedProject &&
      Array.isArray(planning.data) &&
      planning.data.some((p) => p.id === savedProject.id && p.revision >= savedProject.revision)
    )
      setSavedProject(null);
  }, [savedProject, planning.data]);
  const projectQuery = new URLSearchParams(
    typeof location === 'undefined' ? '' : location.hash.split('?')[1],
  );
  const projectId =
    (route.kind === 'projects'
      ? projectQuery.get('id')
      : ['tasks', 'overview', 'direct', 'relay'].includes(route.kind)
        ? projectQuery.get('project')
        : null) || '';
  const visitID = route.kind === 'task' ? route.id : '';
  const visitTab = route.kind === 'task' ? route.tab : 'overview';
  const validVisit = tasks.some((t) => t.id === visitID);
  useEffect(() => {
    if (!validVisit) return;
    const visit = { id: visitID, tab: visitTab };
    try {
      const next = remember(readVisits(localStorage.getItem('relay-visits') || ''), visit);
      localStorage.setItem('relay-visits', JSON.stringify(next));
      setVisits(next);
    } catch {
      setVisits((items) => remember(items, visit));
    }
  }, [visitID, visitTab, validVisit]);
  useEffect(() => {
    function syncVisits(event: StorageEvent) {
      if (event.key === 'relay-visits') setVisits(readVisits(preference('relay-visits')));
    }
    window.addEventListener('storage', syncVisits);
    return () => window.removeEventListener('storage', syncVisits);
  }, []);
  const lastTasks = taskDestinations(
    tasks.filter((t) => visits.some((v) => v.id === t.id)),
    visits,
    '',
  ).slice(0, 4);
  const returnView = typeof history === 'undefined' ? null : history.state?.board;
  const lastBoard =
    typeof returnView === 'string' && /^#(?:tasks|projects|direct)(?:\?|$)/.test(returnView)
      ? returnView
      : '#tasks';
  function openTask(id: string, tab: 'overview' | 'diff' = 'overview') {
    navigate('#task/' + id + '/' + tab);
  }
  const motionDisabled = lowMotion || prefersReducedMotion;
  const dark = theme === 'dark' || (theme === 'system' && systemDark);
  useEffect(() => {
    const media = window.matchMedia('(prefers-color-scheme: dark)');
    const change = () => setSystemDark(media.matches);
    media.addEventListener('change', change);
    return () => media.removeEventListener('change', change);
  }, []);
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.repeat) return;
      if ((event.target as HTMLElement)?.closest?.('.live-terminal-screen')) return;
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        if (document.querySelector('dialog[open]:not(.orchestrator-dialog)')) return;
        event.preventDefault();
        setRelayOpen((current) => !current);
        return;
      }
      if (
        !shortcuts ||
        event.ctrlKey ||
        event.metaKey ||
        event.altKey ||
        document.querySelector('dialog[open]') ||
        (event.target as HTMLElement)?.closest(
          'input,textarea,select,[contenteditable]:not([contenteditable=false]),[role=combobox],[role=textbox]',
        )
      )
        return;
      if (event.key === '/') {
        event.preventDefault();
        setJumpOpen(true);
      } else if (event.key.toLowerCase() === 'n' && bootstrap) {
        event.preventDefault();
        setDraftOpen(true);
      }
    }
    window.addEventListener('keydown', shortcut);
    return () => window.removeEventListener('keydown', shortcut);
  }, [bootstrap, shortcuts]);
  useEffect(() => {
    try {
      localStorage.setItem('relay-single-keys', shortcuts ? 'on' : 'off');
    } catch {}
  }, [shortcuts]);
  useTaskNotifications(tasks, !!bootstrap);
  // The inbox is the one list of decisions: the nav badge, the page title and the inbox page agree.
  const inbox = useInbox(bootstrap?.token, tasks),
    plans = useMemo(
      () =>
        new Map(
          inbox.items.flatMap((item) =>
            item.kind === 'plan' && item.taskId && !item.stale && !item.confirmation
              ? [[item.taskId, item] as const]
              : [],
          ),
        ),
      [inbox.items],
    ),
    waiting = inbox.items.length,
    confirmations = pendingConfirmations(inbox.items);
  useEffect(() => {
    document.title = pageTitle('Relay — Development workbench', waiting, confirmations);
  }, [waiting, confirmations]);
  useConfirmationNotifications(inbox.items);
  useEffect(() => {
    function desktop(event: Event) {
      const command = (event as CustomEvent<string>).detail;
      if (command === 'relay' && relayOpen) {
        setRelayOpen(false);
        return;
      }
      if (document.querySelector('dialog[open]')) return;
      if (command === 'new-task') setDraftOpen(true);
      if (command === 'quick-switch') setJumpOpen(true);
      if (command === 'relay') setRelayOpen(true);
      if (command === 'direct') location.hash = 'direct';
      if (command === 'notes')
        document.querySelector<HTMLButtonElement>('.topbar-actions .notebook-button')?.click();
    }
    window.addEventListener('relay-desktop', desktop);
    return () => window.removeEventListener('relay-desktop', desktop);
  }, [relayOpen]);
  useEffect(ignoreStrayFileDrops, []);
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light';
    try {
      localStorage.setItem('relay-theme', theme);
    } catch {}
  }, [dark, theme]);
  useEffect(() => {
    document.documentElement.dataset.lowMotion = String(lowMotion);
    try {
      localStorage.setItem('relay-low-motion', String(lowMotion));
    } catch {}
  }, [lowMotion]);
  useEffect(() => {
    try {
      localStorage.setItem('relay-sidebar-collapsed', String(collapsed));
      localStorage.setItem('relay-sidebar-width', String(sidebarWidth));
    } catch {}
  }, [collapsed, sidebarWidth]);
  const storage = useStorage();
  const main = useRef<HTMLElement>(null);
  const pageKey = route.kind === 'task' ? `${route.kind}/${route.id}/${route.tab}` : route.kind;
  usePageLayoutEffect(() => {
    main.current?.scrollTo({ top: 0, left: 0, behavior: 'instant' });
  }, [pageKey]);
  const sidebarDrag = useRef<{ x: number; width: number } | null>(null);
  const active = deck.tabs.find((tab) => tab.id === deck.active) || deck.tabs[0]!;
  useEffect(() => {
    function followURL() {
      setRoute(parseRoute(location.hash));
      const requested = new URLSearchParams(location.hash.split('?')[1]).get('tab');
      setDeck((current) =>
        current.tabs.some((tab) => tab.id === requested)
          ? { ...current, active: requested! }
          : current,
      );
      setFocus('');
    }
    window.addEventListener('popstate', followURL);
    window.addEventListener('hashchange', followURL);
    return () => {
      window.removeEventListener('popstate', followURL);
      window.removeEventListener('hashchange', followURL);
    };
  }, []);
  function navigate(hash: string, terminalRequest?: TerminalRequest) {
    const wasTasks = location.hash.startsWith('#tasks');
    const source =
      wasTasks || location.hash.startsWith('#projects') || location.hash.startsWith('#direct')
        ? location.hash
        : lastBoard;
    history.pushState(hash.startsWith('#task/') ? { board: source } : null, '', hash);
    if (wasTasks && hash.startsWith('#tasks'))
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    setRoute(parseRoute(hash, terminalRequest));
    setModal(null);
  }
  function talk(task: Task, choose = false) {
    navigate('#task/' + task.id + '/terminals', requestAgentTerminal(task, choose));
  }
  function editRepository(profile?: RepositoryProfile) {
    if (!bootstrap) return;
    setRepoEditor({
      config: structuredClone(bootstrap.config),
      revision: bootstrap.configRevision,
      ...(profile ? { profile: structuredClone(profile) } : {}),
    });
  }
  function openDeck(ids: string[] = []) {
    let added = '';
    setDeck((current) => {
      if (current.tabs.length >= 10) return current;
      added = crypto.randomUUID();
      const tab = {
        id: added,
        name: ids.length
          ? 'Selection ' + current.tabs.length
          : 'Workspace ' + (current.tabs.length + 1),
        root: seedPanes(ids),
        layout: 'grid' as const,
        columns: 3 as const,
        density: 'auto' as const,
        mode: 'pinned' as const,
      };
      return { tabs: [...current.tabs, tab], active: tab.id };
    });
    if (!added) {
      setDeckFull(true);
      return false;
    }
    setFocus('');
    navigate('#deck?tab=' + added);
    return true;
  }
  function selectTab(id: string) {
    setDeck((current) =>
      current.tabs.some((tab) => tab.id === id) ? { ...current, active: id } : current,
    );
    setFocus('');
    history.pushState(null, '', `#deck?tab=${encodeURIComponent(id)}`);
    setRoute({ kind: 'deck' });
  }

  return (
    <SessionProvider
      value={{
        bootstrap,
        refresh,
        projects,
        plans: inbox.error ? undefined : plans,
        draftFromChat: (seed) => {
          setDraftSeed(seed);
          setDraftOpen(true);
        },
      }}
    >
      <Appearance.Provider
        value={{ theme, setTheme, lowMotion, setLowMotion, shortcuts, setShortcuts }}
      >
        <MotionConfig
          skipAnimations={!!motionDisabled}
          reducedMotion={lowMotion ? 'always' : 'user'}
          transition={{ duration: motionDisabled ? 0 : 0.18 }}
        >
          <div className={`app ${collapsed ? 'sidebar-collapsed' : ''}`}>
            <motion.aside
              animate={{ width: collapsed ? 64 : sidebarWidth }}
              transition={{ duration: resizingSidebar || motionDisabled ? 0 : 0.22 }}
              className="sidebar"
              aria-label="Workspace sidebar"
            >
              <div className="brand">
                <button
                  className="brand-home"
                  aria-label="Relay home"
                  onClick={() => navigate('#overview')}
                >
                  <RelayMark />
                  {!collapsed && <span>relay</span>}
                </button>
                <button
                  className="icon-button sidebar-toggle"
                  aria-label={collapsed ? 'Expand sidebar' : 'Collapse sidebar'}
                  aria-expanded={!collapsed}
                  onClick={() => setCollapsed(!collapsed)}
                >
                  <Icon name="sidebar" />
                </button>
              </div>
              <div className="sidebar-section-label">Workspace</div>
              <button
                className="mobile-nav-toggle"
                onClick={() => setMobileNavOpen(true)}
                aria-haspopup="dialog"
                aria-expanded={mobileNavOpen}
              >
                <Icon name="menu" size={18} />
                Menu
              </button>
              <nav className="app-nav" aria-label="Workspace">
                {workspaceNavigation.map(([kind, label, icon]) => (
                  <button
                    aria-label={
                      kind === 'inbox' && waiting
                        ? `${label}, ${waiting} need you`
                        : kind === 'memory' && inbox.memoryReview
                          ? `Memory, ${inbox.memoryReview} for review`
                          : label
                    }
                    title={label}
                    aria-current={
                      route.kind === kind || (kind === 'tasks' && route.kind === 'task')
                        ? 'page'
                        : undefined
                    }
                    key={kind}
                    onClick={() =>
                      navigate(
                        kind === 'deck'
                          ? `#deck?tab=${encodeURIComponent(deck.active)}`
                          : '#' + kind,
                      )
                    }
                  >
                    {(route.kind === kind || (kind === 'tasks' && route.kind === 'task')) && (
                      <motion.i className="nav-pill" layoutId="nav-pill" aria-hidden="true" />
                    )}
                    <Icon name={icon!} />
                    {/* The count that matters is what is waiting on you, on the inbox. */}
                    {collapsed && kind === 'inbox' && waiting > 0 && (
                      <span className="nav-dot" aria-hidden="true" />
                    )}
                    {!collapsed && (
                      <>
                        {label}{' '}
                        {kind === 'memory' && inbox.memoryReview > 0 && (
                          <span className="nav-count" title="Suggestions for review">
                            {inbox.memoryReview}
                          </span>
                        )}
                        {kind === 'inbox' && waiting > 0 && (
                          <span className="nav-count is-attention" aria-hidden="true">
                            {waiting}
                          </span>
                        )}
                      </>
                    )}
                  </button>
                ))}
              </nav>
              {!collapsed && lastTasks.length > 0 && (
                <nav className="recent-tasks" aria-label="Recently opened">
                  <div className="sidebar-section-label">Recent tasks</div>
                  {lastTasks.map((item) => (
                    <button
                      key={item.hash}
                      title={item.label + ' · ' + item.detail}
                      onClick={() => navigate(item.hash)}
                    >
                      <Icon name="clock" size={14} />
                      <span>{item.label}</span>
                    </button>
                  ))}
                </nav>
              )}
              <div className="sidebar-bottom">
                <button
                  className="sidebar-settings"
                  aria-label="Settings"
                  title="Settings"
                  aria-current={route.kind === 'settings' ? 'page' : undefined}
                  onClick={() => navigate('#settings')}
                >
                  <Icon name="settings" />
                  {!collapsed && 'Settings'}
                </button>
                {storage.report &&
                  ['warning', 'critical'].includes(storage.report.pressure.state) && (
                    <button
                      className="storage-alert"
                      aria-label="Low disk space"
                      title="Low disk space"
                      onClick={() => navigate('#storage')}
                    >
                      <Icon name="alert" size={16} />
                      {!collapsed && 'Low disk space'}
                    </button>
                  )}
                <div
                  className="connection"
                  title={connected ? 'Connected locally' : 'Reconnecting'}
                >
                  <span className={`connection-dot ${connected ? '' : 'offline'}`} />
                  {!collapsed && (
                    <>
                      <span>{connected ? 'Connected locally' : 'Reconnecting'}</span>
                    </>
                  )}
                </div>
              </div>
              {!collapsed && (
                <div
                  className="sidebar-resize"
                  role="separator"
                  tabIndex={0}
                  aria-label="Resize sidebar"
                  aria-orientation="vertical"
                  aria-valuemin={208}
                  aria-valuemax={340}
                  aria-valuenow={sidebarWidth}
                  onDoubleClick={() => setSidebarWidth(232)}
                  onKeyDown={(e) => {
                    if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return;
                    e.preventDefault();
                    setSidebarWidth((width) =>
                      e.key === 'Home'
                        ? 208
                        : e.key === 'End'
                          ? 340
                          : Math.max(
                              208,
                              Math.min(340, width + (e.key === 'ArrowLeft' ? -16 : 16)),
                            ),
                    );
                  }}
                  onPointerDown={(e) => {
                    if (e.button !== 0) return;
                    e.preventDefault();
                    sidebarDrag.current = { x: e.clientX, width: sidebarWidth };
                    e.currentTarget.setPointerCapture(e.pointerId);
                    setResizingSidebar(true);
                  }}
                  onPointerMove={(e) => {
                    const start = sidebarDrag.current;
                    if (start)
                      setSidebarWidth(
                        Math.max(208, Math.min(340, start.width + e.clientX - start.x)),
                      );
                  }}
                  onLostPointerCapture={() => {
                    sidebarDrag.current = null;
                    setResizingSidebar(false);
                  }}
                  onPointerUp={(e) => {
                    if (e.currentTarget.hasPointerCapture(e.pointerId))
                      e.currentTarget.releasePointerCapture(e.pointerId);
                  }}
                />
              )}
            </motion.aside>
            <div className="main-shell">
              <header className="app-topbar">
                <nav className="breadcrumb" aria-label="Breadcrumb">
                  {route.kind === 'task' ? (
                    <a href={lastBoard}>
                      {lastBoard.startsWith('#projects')
                        ? 'Projects'
                        : lastBoard.startsWith('#direct')
                          ? 'Direct agent'
                          : 'Tasks'}
                    </a>
                  ) : (
                    <span>Workspace</span>
                  )}
                  <Icon name="chevron" size={13} />
                  <span>
                    {
                      {
                        projects: 'Projects',
                        direct: 'Direct agent',
                        deck: 'Task deck',
                        tasks: 'Tasks',
                        task:
                          tasks.find((item) => item.id === (route as { id?: string }).id)?.title ||
                          'Task',
                        relay: 'Relay agent',
                        inbox: 'Approval inbox',
                        repositories: 'Repositories',
                        storage: 'Storage',
                        memory: 'Memory',
                        settings: 'Settings',
                        overview: 'Overview',
                        agents: 'Agents',
                      }[route.kind]
                    }
                  </span>
                </nav>
                <div className="topbar-actions">
                  <NotebookButton compact />
                  <button
                    className="jump-trigger"
                    aria-label="Jump to a task, project or page"
                    aria-keyshortcuts={shortcuts ? '/' : undefined}
                    onClick={() => setJumpOpen(true)}
                  >
                    <Icon name="search" size={16} />
                    <span>Jump to</span>
                    {shortcuts && (
                      <kbd className="keyboard-hint" aria-hidden="true">
                        /
                      </kbd>
                    )}
                  </button>
                  <span className="shortcut-action">
                    <button
                      className="relay-shortcut"
                      aria-label="Open Relay agent"
                      aria-keyshortcuts="Meta+k Control+k"
                      onClick={() => setRelayOpen(true)}
                    >
                      <Icon name="relay" size={17} />
                      <span>Relay</span>
                    </button>
                    <kbd className="keyboard-hint" aria-hidden="true">
                      {typeof navigator !== 'undefined' &&
                      /Mac|iPhone|iPad/.test(navigator.platform)
                        ? '⌘K'
                        : 'Ctrl K'}
                    </kbd>
                  </span>
                  <span className="shortcut-action shortcut-primary">
                    <button
                      className="primary"
                      aria-label="New task"
                      aria-keyshortcuts={shortcuts ? 'n' : undefined}
                      disabled={!bootstrap}
                      onClick={() => setDraftOpen(true)}
                    >
                      <Icon name="plus" size={16} />
                      <span>New task</span>
                    </button>
                    {shortcuts && (
                      <kbd className="keyboard-hint" aria-hidden="true">
                        N
                      </kbd>
                    )}
                  </span>
                </div>
              </header>
              <motion.main
                ref={main}
                layoutScroll
                layout={!resizingSidebar}
                className={route.kind === 'deck' ? 'deck-main' : 'page-main'}
              >
                {/* On a phone only a critical shortage is worth the room; a warning stays in the menu. */}
                {storage.report?.pressure.state === 'critical' && (
                  <button className="mobile-storage-alert" onClick={() => navigate('#storage')}>
                    Low disk space · Review storage
                  </button>
                )}
                {(route.kind === 'overview' || route.kind === 'tasks') && (
                  <RestartBanner
                    tasks={tasks}
                    onResume={(id) => act(id, 'resume')}
                    onOpen={openTask}
                  />
                )}
                {route.kind === 'projects' ? (
                  <ProjectsPage
                    onSaved={setSavedProject}
                    projects={projects}
                    tasks={tasks}
                    loading={planning.loading || !bootstrap}
                    error={planning.error}
                    onNavigate={navigate}
                    onTalk={talk}
                    onCreateTask={() => setDraftOpen(true)}
                  />
                ) : route.kind === 'direct' ? (
                  <DirectPage
                    tasks={tasks}
                    projects={projects}
                    config={bootstrap?.config}
                    projectId={projectId}
                    onCreate={create}
                    onTalk={talk}
                    onNavigate={navigate}
                  />
                ) : route.kind === 'overview' ? (
                  <OverviewPage
                    projects={projects}
                    tasks={tasks}
                    decisions={waiting}
                    loading={!bootstrap}
                    onNavigate={navigate}
                    onCreate={() => setDraftOpen(true)}
                  />
                ) : route.kind === 'deck' ? (
                  <TaskDeck
                    active={active}
                    tabs={deck.tabs}
                    tasks={tasks}
                    error={
                      error ||
                      (deckUnsaved
                        ? 'Deck changes are only in this window. Browser storage is unavailable.'
                        : '')
                    }
                    loading={!bootstrap}
                    focus={focus}
                    setFocus={setFocus}
                    spotlight={
                      new URLSearchParams(location.hash.split('?')[1] || '').get('task') || ''
                    }
                    onSelect={selectTab}
                    onAdd={() => openDeck()}
                    onRename={() => {
                      setTabName(active.name);
                      setModal({ kind: 'rename', tabId: active.id });
                    }}
                    onClose={() => setModal({ kind: 'close', tabId: active.id })}
                    onUpdate={(patch) =>
                      setDeck((current) => ({
                        ...current,
                        tabs: current.tabs.map((tab) =>
                          tab.id === active.id ? { ...tab, ...patch } : tab,
                        ),
                      }))
                    }
                    onOpen={(id, tab) => navigate(`#task/${id}/${tab}`)}
                    onCreate={() => setDraftOpen(true)}
                  />
                ) : route.kind === 'tasks' ? (
                  <TasksPage
                    projects={projects}
                    onOpenDeck={openDeck}
                    tasks={tasks}
                    loading={!bootstrap}
                    onOpen={openTask}
                    onCreate={() => setDraftOpen(true)}
                  />
                ) : route.kind === 'inbox' ? (
                  <InboxPage
                    items={inbox.items}
                    loading={!bootstrap || inbox.loading}
                    error={inbox.error}
                    onOpen={openTask}
                  />
                ) : route.kind === 'memory' ? (
                  <MemoryPage tasks={tasks} />
                ) : route.kind === 'settings' || route.kind === 'agents' ? (
                  bootstrap ? (
                    <SettingsPage key={route.kind} mode={route.kind} onSave={updateConfig} />
                  ) : (
                    <p>Loading settings…</p>
                  )
                ) : route.kind === 'relay' ? (
                  <RelayPage key={projectId} projectId={projectId} />
                ) : route.kind === 'repositories' ? (
                  bootstrap ? (
                    <RepositoriesPage
                      config={bootstrap.config}
                      onAdd={editRepository}
                      onEdit={editRepository}
                      onChanged={() => void refresh()}
                    />
                  ) : (
                    <p role="status">{error || 'Loading repository profiles…'}</p>
                  )
                ) : route.kind === 'storage' ? (
                  bootstrap ? (
                    <StoragePage
                      token={bootstrap.token}
                      report={storage.report}
                      loadError={storage.error}
                      refresh={storage.refresh}
                      tasks={tasks}
                    />
                  ) : (
                    <p role="status">{error || 'Loading storage…'}</p>
                  )
                ) : (
                  <TaskPage
                    key={route.id}
                    id={route.id}
                    tab={route.tab}
                    terminalRequest={route.terminalRequest}
                    workflowPreview={bootstrap?.workflowPreview === true}
                    implementationPreview={bootstrap?.implementationPreview === true}
                    debugRecoveryPreview={bootstrap?.debugRecoveryPreview === true}
                    onAction={act}
                    onApprove={approve}
                    onAccept={accept}
                    onResolve={resolve}
                    onTab={(tab, terminalRequest) => {
                      const q = location.hash.split('?')[1];
                      navigate(`#task/${route.id}/${tab}${q ? '?' + q : ''}`, terminalRequest);
                    }}
                    onBack={() => navigate(lastBoard)}
                    onDeck={() =>
                      navigate(
                        `#deck?tab=${encodeURIComponent(deck.active)}&task=${encodeURIComponent(route.id)}`,
                      )
                    }
                  />
                )}
                {route.kind !== 'deck' && error && (
                  <p className="error" role="status">
                    {error}
                  </p>
                )}
              </motion.main>
            </div>
            {/* An operator step waiting on the person stays visible when its chat is closed. */}
            {confirmations > 0 &&
              !relayOpen &&
              route.kind !== 'inbox' &&
              route.kind !== 'relay' && (
                <button
                  type="button"
                  className="confirm-pending-pill"
                  onClick={() => navigate('#inbox')}
                >
                  <Icon name="alert" size={15} />
                  {confirmations === 1
                    ? 'A chat is waiting for your confirmation'
                    : `${confirmations} chat steps are waiting for your confirmation`}
                </button>
              )}
            {/* The task page's conversation renders here, as a column beside the page. */}
            <div id="ask-dock" className="ask-dock-slot" />
            {jumpOpen && (
              <QuickSwitch
                projects={projects}
                visits={visits}
                tasks={tasks}
                pages={[
                  ...workspaceNavigation,
                  ['settings', 'Settings', 'settings'],
                  ['storage', 'Storage', 'repository'],
                ].map(([kind, label, icon]) => ({
                  label: label!,
                  icon: icon!,
                  hash: '#' + kind,
                  detail: 'Workspace',
                }))}
                onClose={() => setJumpOpen(false)}
                onNavigate={navigate}
              />
            )}
            {deckFull && (
              <Modal title="All ten deck tabs are in use" onClose={() => setDeckFull(false)}>
                <p>
                  Close an unused tab in Task deck, then open your selection again. Your existing
                  layouts are unchanged.
                </p>
                <button
                  onClick={() => {
                    setDeckFull(false);
                    navigate('#deck');
                  }}
                >
                  Go to task deck
                </button>
              </Modal>
            )}
            {relayOpen && (
              <Modal
                title="Relay agent"
                variant="drawer"
                className="orchestrator-dialog"
                onClose={() => setRelayOpen(false)}
              >
                <ChatPanel compact persistSelection={false} />
              </Modal>
            )}
            {mobileNavOpen && (
              <Modal title="Workspace" onClose={() => setMobileNavOpen(false)}>
                <nav className="mobile-workspace-menu" aria-label="Mobile workspace">
                  {[...workspaceNavigation, ['settings', 'Settings', 'settings']].map(
                    ([kind, label, icon]) => (
                      <button
                        type="button"
                        key={kind}
                        aria-current={
                          route.kind === kind || (kind === 'tasks' && route.kind === 'task')
                            ? 'page'
                            : undefined
                        }
                        onClick={() => {
                          setMobileNavOpen(false);
                          navigate(
                            kind === 'deck'
                              ? `#deck?tab=${encodeURIComponent(deck.active)}`
                              : '#' + kind,
                          );
                        }}
                      >
                        <Icon name={icon!} />
                        {label}
                      </button>
                    ),
                  )}
                </nav>
              </Modal>
            )}
            {draftOpen && bootstrap && (
              <DraftComposer
                workProjects={projects}
                initialProject={projectId}
                onTalk={(task) => {
                  setDraftOpen(false);
                  setDraftSeed(null);
                  setRelayOpen(false);
                  talk(task);
                }}
                seed={draftSeed}
                config={bootstrap.config}
                workflowPreview={bootstrap.workflowPreview}
                issueImportPreview={bootstrap.issueImportPreview}
                onImport={importTicket}
                onCreate={create}
                onStart={(task) => act(task.id, 'start')}
                onClose={() => {
                  setDraftOpen(false);
                  setDraftSeed(null);
                }}
                onCreated={(task) => {
                  setDraftOpen(false);
                  setDraftSeed(null);
                  setRelayOpen(false);
                  navigate(`#task/${task.id}/overview`);
                }}
              />
            )}
            {repoEditor && (
              <RepositoryEditor
                config={repoEditor.config}
                revision={repoEditor.revision}
                profile={repoEditor.profile}
                onSave={updateConfig}
                onClose={() => setRepoEditor(null)}
              />
            )}
            {modal && (
              <Modal
                title={modal.kind === 'rename' ? 'Rename workspace' : 'Close workspace?'}
                onClose={() => setModal(null)}
                onSubmit={
                  modal.kind === 'rename'
                    ? (event) => {
                        event.preventDefault();
                        const name = tabName.trim();
                        if (!name) return;
                        setDeck((current) => ({
                          ...current,
                          tabs: current.tabs.map((tab) =>
                            tab.id === modal.tabId ? { ...tab, name } : tab,
                          ),
                        }));
                        setModal(null);
                      }
                    : undefined
                }
                footer={
                  <>
                    <button type="button" onClick={() => setModal(null)}>
                      Cancel
                    </button>
                    {modal.kind === 'rename' ? (
                      <button className="primary" type="submit">
                        Save name
                      </button>
                    ) : (
                      <button
                        className="danger"
                        type="button"
                        onClick={() => {
                          let next = '';
                          setDeck((current) => {
                            const remaining = current.tabs.filter((tab) => tab.id !== modal.tabId);
                            if (!remaining.length || remaining.length === current.tabs.length)
                              return current;
                            next = remaining[0]!.id;
                            return { tabs: remaining, active: next };
                          });
                          setModal(null);
                          if (!next) return;
                          setFocus('');
                          history.pushState(null, '', `#deck?tab=${encodeURIComponent(next)}`);
                        }}
                      >
                        Close workspace
                      </button>
                    )}
                  </>
                }
              >
                {modal.kind === 'rename' ? (
                  <label className="field" htmlFor="workspace-name">
                    Workspace name
                    <input
                      id="workspace-name"
                      value={tabName}
                      onChange={(event) => setTabName(event.target.value)}
                      maxLength={60}
                      required
                      autoFocus
                    />
                  </label>
                ) : (
                  <p>Its layout will be removed. Tasks and agents keep running.</p>
                )}
              </Modal>
            )}
          </div>
        </MotionConfig>
      </Appearance.Provider>
    </SessionProvider>
  );
}
