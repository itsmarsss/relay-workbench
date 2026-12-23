import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { QuickApprove } from './AttentionList';
import {
  afterSeen,
  age,
  groupNames,
  headline,
  onlyTasks,
  rowAction,
  rowSentence,
  unseen,
  type CatchUpItem,
  type CatchUpView,
  type Change,
  type GroupId,
} from './catch-up';
import { ago, stageNames } from './presentation';
import { Notice, request, useResource, useSession } from './Session';
import type { Task } from './types';
import { Icon, providerName } from './UI';
import './catch-up.css';

const undoMs = 10000;
const shown: Record<GroupId, number> = { needsYou: 5, changed: 6, working: 6, quiet: 5 };

type Pending = { at: string; ids: string[] | null };

// "Mark all as seen" shows its effect at once and is saved when the chance to undo has passed, or
// when the page goes away. Until then nothing was written, so undo needs nothing from the server.
function usePendingSeen(onSaved: () => void) {
  const { bootstrap } = useSession();
  const token = bootstrap?.token;
  const [pending, setPending] = useState<Pending | null>(null),
    [error, setError] = useState('');
  const latest = useRef<Pending | null>(null);
  latest.current = pending;
  const save = useCallback(
    async (mark: Pending) => {
      const response = await fetch('/api/catch-up/seen', {
        method: 'POST',
        keepalive: true,
        headers: { 'Content-Type': 'application/json', 'X-Relay-Token': token || '' },
        body: JSON.stringify({ at: mark.at, ...(mark.ids ? { taskIds: mark.ids } : {}) }),
      });
      if (!response.ok) throw new Error('Could not save what you have seen. Try again.');
    },
    [token],
  );
  useEffect(() => {
    if (!pending) return;
    const timer = window.setTimeout(() => {
      save(pending)
        .then(onSaved)
        .catch((failure: unknown) =>
          setError(failure instanceof Error ? failure.message : 'Could not save.'),
        )
        .finally(() => setPending((current) => (current === pending ? null : current)));
    }, undoMs);
    return () => window.clearTimeout(timer);
  }, [pending, save, onSaved]);
  useEffect(() => {
    const flush = () => {
      const mark = latest.current;
      latest.current = null;
      if (mark) void save(mark).catch(() => {});
    };
    window.addEventListener('pagehide', flush);
    return () => {
      window.removeEventListener('pagehide', flush);
      flush();
    };
  }, [save]);
  return {
    pending,
    error,
    mark: (value: Pending) => {
      setError('');
      setPending(value);
    },
    undo: () => setPending(null),
  };
}

function Changes({ changes }: { changes: Change[] }) {
  if (!changes.length) return null;
  return (
    <ul className="catch-up-changes">
      {changes.map((change, index) => (
        <li key={index}>{change.text}</li>
      ))}
    </ul>
  );
}

// Everything the row leaves out, for one task at a time.
function Details({ item, group, task }: { item: CatchUpItem; group: GroupId; task?: Task }) {
  const [ask, ...others] = item.asks || [];
  const state = rowSentence(item, group) === item.state ? '' : item.state;
  const directions = [
    item.directions?.waiting && `${item.directions.waiting} waiting for an agent`,
    item.directions?.unanswered?.length &&
      `no answer to ${item.directions.unanswered.map((n) => '#' + n).join(', ')}`,
  ].filter(Boolean);
  const run = item.run;
  const rows: [string, React.ReactNode][] = [
    ['Why', group === 'needsYou' && ask?.detail],
    ['If you wait', group === 'needsYou' && ask?.ifNothing],
    ['Also', others.length > 0 && others.map((other) => other.question).join(' ')],
    [item.stateFrom === 'result' ? 'Last result' : 'Where it stands', state],
    ['Next', item.next],
    [
      'Agent',
      run &&
        [
          providerName(run.harness || ''),
          stageNames[run.stage] || run.stage,
          item.round ? `repair round ${item.round}` : '',
          run.lastActivityAt && `last active ${ago(run.lastActivityAt).toLowerCase()}`,
        ]
          .filter(Boolean)
          .join(' · '),
    ],
    ['Directions', directions.join(' · ')],
    [
      'Earlier',
      !!item.moreChanges?.length && (
        <ul>
          {item.moreChanges.map((change, index) => (
            <li key={index}>
              {change.text} <time dateTime={change.at}>{ago(change.at).toLowerCase()}</time>
            </li>
          ))}
        </ul>
      ),
    ],
    ['Repository', item.repositories.join(', ')],
  ];
  return (
    <div className="catch-up-details" id={'catch-up-' + item.taskId}>
      <dl>
        {rows
          .filter(([, value]) => !!value)
          .map(([label, value]) => (
            <div key={label}>
              <dt>{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
      </dl>
      {task?.status === 'awaiting_plan' && (
        <QuickApprove task={task} className="" label="Approve the recommendation" />
      )}
    </div>
  );
}

function Row({
  item,
  group,
  task,
  now,
}: {
  item: CatchUpItem;
  group: GroupId;
  task?: Task;
  now: number;
}) {
  const [open, setOpen] = useState(false);
  const sentence = rowSentence(item, group),
    action = rowAction(item, group),
    href = `#task/${item.taskId}/overview`;
  const stage =
    (group === 'changed' || group === 'working') && item.run
      ? stageNames[item.run.stage] || item.run.stage
      : '';
  return (
    <li className="catch-up-row" data-task={item.taskId}>
      <button
        type="button"
        className="catch-up-expand icon-button"
        aria-expanded={open}
        aria-controls={open ? 'catch-up-' + item.taskId : undefined}
        aria-label={`Details for ${item.title}`}
        onClick={() => setOpen(!open)}
      >
        <Icon name="chevron" size={14} />
      </button>
      <div className="catch-up-copy">
        <a className="catch-up-title" href={href}>
          {item.title}
        </a>
        {(stage || sentence) && (
          <p>
            {stage && (
              <span className="catch-up-stage">
                {sentence ? stage + ' · ' : stage + ' is running.'}
              </span>
            )}
            {sentence}
          </p>
        )}
        <Changes changes={item.changes} />
      </div>
      <time dateTime={item.since}>{age(item, group, now)}</time>
      <a
        className="catch-up-action"
        href={href + (group === 'quiet' ? '?steer' : '')}
        aria-label={`${action}: ${item.title}`}
      >
        {action}
      </a>
      {open && <Details item={item} group={group} task={task} />}
    </li>
  );
}

function Group({
  id,
  items,
  tasks,
  now,
  link,
}: {
  id: GroupId;
  items: CatchUpItem[];
  tasks: Map<string, Task>;
  now: number;
  link?: { href: string; label: string };
}) {
  const [all, setAll] = useState(false);
  if (!items.length) return null;
  const limit = shown[id];
  return (
    <section className="catch-up-group" aria-labelledby={'catch-up-' + id} data-group={id}>
      <header>
        <h3 id={'catch-up-' + id}>
          {groupNames[id]} <span>{items.length}</span>
        </h3>
        {link && <a href={link.href}>{link.label}</a>}
      </header>
      <ul>
        {(all ? items : items.slice(0, limit)).map((item) => (
          <Row key={item.taskId} item={item} group={id} task={tasks.get(item.taskId)} now={now} />
        ))}
      </ul>
      {items.length > limit && (
        <button type="button" className="text-button" onClick={() => setAll(!all)}>
          {all ? 'Show fewer' : `Show all ${items.length}`}
        </button>
      )}
    </section>
  );
}

// What waits on the person, what changed, what is running and what is stuck, for the tasks in view.
// narrowed is whether a project or repository filter is on.
export function CatchUp({
  tasks,
  narrowed,
  boardLink,
}: {
  tasks: Task[];
  narrowed: boolean;
  boardLink: string;
}) {
  const { data, error, refresh } = useResource<CatchUpView>('/api/catch-up');
  const refreshRef = useRef(refresh);
  refreshRef.current = refresh;
  const saved = useCallback(() => void refreshRef.current(), []);
  const seen = usePendingSeen(saved);
  const byId = useMemo(() => new Map(tasks.map((task) => [task.id, task])), [tasks]);
  const heading = useRef<HTMLHeadingElement>(null),
    undo = useRef<HTMLButtonElement>(null);
  const { pending } = seen;
  const wasPending = useRef(false);
  useEffect(() => {
    // Keep keyboard focus nearby as the button that was pressed gives way to the next one.
    if (pending) undo.current?.focus();
    else if (wasPending.current && document.activeElement === document.body)
      heading.current?.focus({ preventScroll: true });
    wasPending.current = !!pending;
  }, [pending]);
  // Ages keep up with the clock even when nothing else changes.
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30000);
    return () => window.clearInterval(timer);
  }, []);
  const known = useMemo(() => new Set(byId.keys()), [byId]);
  const scoped = data && (narrowed ? onlyTasks(data, known) : data);
  const view =
    scoped && pending ? afterSeen(scoped, pending.at, pending.ids && new Set(pending.ids)) : scoped;
  const news = view ? unseen(view).length : 0;
  return (
    <section className="catch-up" aria-labelledby="catch-up-heading" aria-busy={!data && !error}>
      <div className="catch-up-heading">
        <div>
          <h2 id="catch-up-heading" ref={heading} tabIndex={-1}>
            Since you last looked
            {data?.lastSeenAt && (
              <time dateTime={data.lastSeenAt}>{ago(data.lastSeenAt).toLowerCase()}</time>
            )}
          </h2>
          <p>
            {view ? headline(view) : error ? '' : 'Loading…'}
            {data && !data.lastSeenAt && news > 0 && ' · showing the last two days'}
          </p>
        </div>
        {pending ? (
          <div className="catch-up-undo">
            <span role="status">Marked as seen.</span>
            <button type="button" ref={undo} onClick={seen.undo}>
              Undo
            </button>
          </div>
        ) : (
          news > 0 &&
          scoped && (
            <button
              type="button"
              onClick={() =>
                seen.mark({
                  at: scoped.at,
                  ids: narrowed
                    ? scoped.groups.flatMap((group) => group.items.map((item) => item.taskId))
                    : null,
                })
              }
            >
              Mark all as seen
            </button>
          )
        )}
      </div>
      {(seen.error || (error && !data)) && <Notice>{seen.error || error}</Notice>}
      {view?.groups.map((group) => (
        <Group
          key={group.id}
          id={group.id}
          items={group.items}
          tasks={byId}
          now={now}
          link={
            group.id === 'needsYou'
              ? { href: boardLink, label: 'All waiting tasks' }
              : group.id === 'working'
                ? { href: '#deck', label: 'Task deck' }
                : undefined
          }
        />
      ))}
    </section>
  );
}

// Opening a task is looking at it. Only what this page has loaded and shown counts, so the time sent
// is the loaded task's own, and nothing is sent while the page is in the background.
export function useTaskSeen(id: string, updatedAt?: string) {
  const { bootstrap } = useSession();
  const token = bootstrap?.token,
    sent = useRef('');
  useEffect(() => {
    if (!token || !updatedAt) return;
    const mark = () => {
      if (document.hidden || sent.current === id + updatedAt) return;
      sent.current = id + updatedAt;
      // Missing this only means the task is reported once more.
      void request('/api/catch-up/seen', token, { taskIds: [id], at: updatedAt }).catch(() => {});
    };
    const timer = window.setTimeout(mark, 1000);
    document.addEventListener('visibilitychange', mark);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', mark);
    };
  }, [id, token, updatedAt]);
}
