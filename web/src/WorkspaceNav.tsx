import { useState } from 'react';
import { Icon } from './UI';
import type { Destination } from './switcher';
import type { Route } from './route';

const work = [
  ['overview', 'Overview', 'grid'],
  ['projects', 'Projects', 'graph'],
  ['tasks', 'All tasks', 'tasks'],
  ['inbox', 'Approval inbox', 'inbox'],
  ['deck', 'Task deck', 'board'],
] as const;
const assistants = [
  ['direct', 'Direct agent', 'terminal'],
  ['relay', 'Relay agent', 'relay'],
  ['memory', 'Memory', 'memory'],
  ['skills', 'Skills', 'skill'],
] as const;
const tools = [
  ['repositories', 'Repositories', 'repository'],
  ['agents', 'Agents', 'bolt'],
  ['settings', 'Settings', 'settings'],
] as const;
export const workspaceNavigation = [...work, ...assistants, ...tools];
type Page = (typeof workspaceNavigation)[number];

export function WorkspaceNav({
  active,
  waiting,
  reviews,
  skillReviews,
  onOpen,
  mobile = false,
  collapsed = false,
  recent = [],
  currentTask,
  connected,
  pressure,
}: {
  active: Route['kind'];
  waiting: number;
  reviews: number;
  skillReviews: number;
  onOpen: (hash: string) => void;
  mobile?: boolean;
  collapsed?: boolean;
  recent?: Destination[];
  currentTask?: string;
  connected?: boolean;
  pressure?: boolean;
}) {
  const [recentOpen, setRecentOpen] = useState(() => {
    try {
      return localStorage.getItem('relay-recent-open') !== 'false';
    } catch {
      return true;
    }
  });
  const destination = ([kind, label, icon]: Page) => {
    const count = { inbox: waiting, memory: reviews, skills: skillReviews }[kind as string] || 0;
    const text = !mobile && !collapsed && kind === 'repositories' ? 'Repos' : label;
    const description =
      kind === 'inbox' ? (count === 1 ? ' needs you' : ' need you') : ' for review';
    const name = count ? text + ' ' + count + description : text;
    return (
      <button
        key={kind}
        type="button"
        aria-label={collapsed ? name : undefined}
        data-hint={collapsed ? name : undefined}
        aria-current={
          active === kind || (active === 'task' && kind === 'tasks') ? 'page' : undefined
        }
        onClick={() => onOpen('#' + kind)}
      >
        <Icon name={icon} size={17} />
        {!collapsed && text}
        {count > 0 && (
          <span
            aria-hidden={collapsed}
            className={
              collapsed ? 'nav-dot' : 'nav-count' + (kind === 'inbox' ? ' is-attention' : '')
            }
          >
            {!collapsed && (
              <>
                {' '}
                {count}
                <span className="sr-only">{description}</span>
              </>
            )}
          </span>
        )}
      </button>
    );
  };
  const links = (
    <>
      {work.map(destination)}
      <div className="nav-divider" aria-hidden="true" />
      {assistants.map(destination)}
    </>
  );
  const storage = pressure && (
    <button
      className="storage-alert"
      aria-label="Low disk space"
      data-hint={collapsed ? 'Low disk space' : undefined}
      onClick={() => onOpen('#storage')}
    >
      <Icon name="alert" size={16} />
      {!collapsed && 'Low disk space'}
    </button>
  );
  if (mobile)
    return (
      <nav className="mobile-workspace-menu" aria-label="Mobile workspace">
        {links}
        <div className="nav-divider" aria-hidden="true" />
        {tools.map(destination)}
        {storage}
      </nav>
    );
  return (
    <>
      <div className="sidebar-scroll">
        <nav className="app-nav" aria-label="Workspace">
          {links}
        </nav>
        {!collapsed && recent.length > 0 && (
          <details
            className="recent-tasks"
            open={recentOpen}
            onToggle={(event) => {
              const open = event.currentTarget.open;
              setRecentOpen(open);
              try {
                localStorage.setItem('relay-recent-open', String(open));
              } catch {}
            }}
          >
            <summary>
              <Icon name="clock" size={14} />
              Recent tasks
              <Icon name="chevron" size={14} />
            </summary>
            <nav aria-label="Recently opened">
              {recent.map((item) => (
                <button
                  key={item.hash}
                  aria-description={item.detail}
                  aria-current={
                    currentTask && item.hash.startsWith('#task/' + currentTask + '/')
                      ? 'page'
                      : undefined
                  }
                  onClick={() => onOpen(item.hash)}
                >
                  <span data-overflow>{item.label}</span>
                </button>
              ))}
            </nav>
          </details>
        )}
      </div>
      <div className="sidebar-bottom">
        {storage}
        <nav className="workspace-tools" aria-label="Workspace tools">
          {tools.map(destination)}
        </nav>
        <div
          className="connection"
          role="status"
          data-hint={collapsed ? (connected ? 'Connected locally' : 'Reconnecting') : undefined}
        >
          <span className={'connection-dot' + (connected ? '' : ' offline')} />
          <span className={collapsed ? 'sr-only' : undefined}>
            {connected ? 'Connected locally' : 'Reconnecting'}
          </span>
        </div>
      </div>
    </>
  );
}
