// Types and logic for "Since you last looked". They mirror go/internal/catchup.
export type Ask = {
  kind: 'plan' | 'final' | 'blocker' | 'stopped' | 'branch-update' | 'push-update' | 'publish';
  repositoryId?: string;
  question: string;
  detail?: string;
  ifNothing: string;
  since: string;
};
export type Change = { kind: string; text: string; at: string };
export type CatchUpItem = {
  taskId: string;
  title: string;
  repositories: string[];
  status: string;
  stage?: string;
  updatedAt?: string;
  taskRevision?: string;
  new?: boolean;
  seenAt?: string;
  state: string;
  stateFrom?: '' | 'brief' | 'result';
  next?: string;
  since?: string;
  asks?: Ask[];
  changes: Change[];
  moreChanges?: Change[];
  reasons?: string[];
  run?: {
    id: string;
    stage: string;
    role?: string;
    harness?: string;
    startedAt?: string;
    lastActivityAt?: string;
  };
  round?: number;
  waitingFor?: { reason?: string; since?: string };
  directions?: { waiting?: number; unanswered?: number[] };
};
export type GroupId = 'needsYou' | 'changed' | 'working' | 'quiet';
export type CatchUpView = {
  at: string;
  lastSeenAt?: string;
  groups: { id: GroupId; items: CatchUpItem[] }[];
};

export const groupNames: Record<GroupId, string> = {
  needsYou: 'Needs you',
  changed: 'Changed',
  working: 'Being worked on',
  quiet: 'Quiet or stuck',
};

const filterItems = (view: CatchUpView, keep: (item: CatchUpItem) => boolean): CatchUpView => ({
  ...view,
  groups: view.groups.map((group) => ({ ...group, items: group.items.filter(keep) })),
});

// The overview's project and repository filters narrow catch-up to the same tasks.
export const onlyTasks = (view: CatchUpView, ids: ReadonlySet<string>) =>
  filterItems(view, (item) => ids.has(item.taskId));

export const unseen = (view: CatchUpView) =>
  view.groups.flatMap((group) => group.items).filter((item) => item.new || item.changes.length);

// What the page shows between "Mark all as seen" and saving it: news up to that view is gone, but
// a decision still waits and running work is still running.
export function afterSeen(
  view: CatchUpView,
  at: string,
  ids?: ReadonlySet<string> | null,
): CatchUpView {
  const covered = (item: CatchUpItem) => !ids || ids.has(item.taskId);
  const cleared = view.groups.map((group) => ({
    ...group,
    items: group.items.map((item) =>
      covered(item)
        ? {
            ...item,
            new: false,
            changes: item.changes.filter((change) => change.at > at),
            moreChanges: item.moreChanges?.filter((change) => change.at > at),
          }
        : item,
    ),
  }));
  const settled = (item: CatchUpItem) => covered(item) && !item.changes.length;
  const changed = cleared.find((group) => group.id === 'changed')?.items ?? [];
  const running = changed.filter((item) => settled(item) && (item.run || isWaiting(item)));
  return {
    ...view,
    groups: cleared.map((group) =>
      group.id === 'changed'
        ? { ...group, items: group.items.filter((item) => !settled(item)) }
        : group.id === 'working'
          ? { ...group, items: [...running, ...group.items] }
          : group,
    ),
  };
}

const isWaiting = (item: CatchUpItem) => ['queued', 'running'].includes(item.status);

export const counts = (view: CatchUpView) =>
  Object.fromEntries(view.groups.map((group) => [group.id, group.items.length])) as Record<
    GroupId,
    number
  >;

// The page's one-line answer to "how are things?".
export function headline(view: CatchUpView): string {
  const n = counts(view);
  return (
    [
      n.needsYou && `${n.needsYou} ${n.needsYou === 1 ? 'needs' : 'need'} you`,
      n.changed && `${n.changed} changed`,
      n.working && `${n.working} being worked on`,
      n.quiet && `${n.quiet} ${n.quiet === 1 ? 'looks' : 'look'} stuck`,
    ]
      .filter(Boolean)
      .join(' · ') || 'Nothing needs you and nothing changed'
  );
}

// How long, without "ago": it follows a word such as "waiting" or "quiet".
export function span(since: string | undefined, now: number): string {
  const time = Date.parse(since || '');
  if (!Number.isFinite(time)) return '';
  const minutes = Math.max(0, Math.floor((now - time) / 60000));
  return minutes < 1
    ? 'under 1m'
    : minutes < 60
      ? `${minutes}m`
      : minutes < 1440
        ? `${Math.floor(minutes / 60)}h`
        : `${Math.floor(minutes / 1440)}d`;
}

export function age(item: CatchUpItem, group: GroupId, now: number): string {
  const long = span(item.since, now);
  if (!long) return '';
  return group === 'needsYou'
    ? `waiting ${long}`
    : group === 'changed'
      ? `${long} ago`
      : item.run
        ? `running ${long}`
        : `queued ${long}`;
}

// The one sentence of a row: the question when something waits, why it looks stuck when it does,
// otherwise where the task stands.
export function rowSentence(item: CatchUpItem, group: GroupId): string {
  if (group === 'needsYou' && item.asks?.[0]) return item.asks[0].question;
  if (group === 'quiet' && item.reasons?.length) return item.reasons.join(' ');
  if (item.waitingFor?.reason) return item.waitingFor.reason;
  // Another run is under way, so the last result is history, not where the task is now.
  return item.stateFrom === 'result' && item.run ? '' : item.state;
}

export function rowAction(item: CatchUpItem, group: GroupId): string {
  if (group === 'quiet') return 'Steer';
  if (group !== 'needsYou') return 'Open';
  switch (item.asks?.[0]?.kind) {
    case 'plan':
      return 'Choose';
    case 'final':
      return 'Review';
    case 'blocker':
      return 'Decide';
    case 'branch-update':
      return 'Review';
    case 'push-update':
    case 'publish':
      return 'Publish';
  }
  return 'Open';
}
