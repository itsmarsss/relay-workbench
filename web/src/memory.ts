export type Memory = {
  id: string;
  revision: number;
  approvedRevision: number;
  scope: 'global' | 'project' | 'task';
  targetId: string;
  kind: 'observation' | 'preference';
  status: 'active' | 'proposed' | 'disabled';
  title: string;
  content: string;
  evidence: string;
  expiresAt: string | null;
  updatedAt: string;
  source?: { type?: string; taskId?: string; provider?: string; stage?: string };
  citations?: { path: string; line?: number }[];
  // Worked out by the server on every read. Never sent back.
  check?: {
    state: 'checked' | 'changed' | 'old';
    files: { path: string; problem: 'changed' | 'missing' | 'unreadable' }[];
    since: string;
    days: number;
  };
};

export const scopeNames = { global: 'Global', project: 'Repository', task: 'Task' };
export const kindNames = { observation: 'Observation', preference: 'Preference' };

export function memoryState(row: Memory, now: number) {
  if (row.expiresAt !== null && !(Date.parse(row.expiresAt) > now)) return 'expired';
  if (row.status === 'active' && row.approvedRevision !== row.revision) return 'proposed';
  return row.status;
}

// Say in one line whether this can still be trusted, naming the file when one is why.
export function checkText({ check, citations, kind, status }: Memory) {
  if (!check) return '';
  const time = new Date(check.since);
  const since = Number.isFinite(time.getTime())
    ? 'since ' + time.toLocaleDateString(undefined, { dateStyle: 'medium' })
    : 'since it was saved';
  if (check.files.length)
    return check.files
      .map(({ path, problem }) =>
        problem === 'changed'
          ? path + ' changed ' + since
          : path + (problem === 'missing' ? ' is missing' : ' could not be checked'),
      )
      .join(' · ');
  if (check.state === 'old') return 'Not checked in ' + check.days + ' days';
  if (citations?.length)
    return 'Checked · no change ' + since + ' in ' + citations.map((c) => c.path).join(', ');
  if (status === 'proposed') return 'The evidence names no file Relay can check';
  if (kind === 'preference') return '';
  return check.days
    ? 'Checked ' + check.days + (check.days === 1 ? ' day ago' : ' days ago')
    : 'Checked today';
}

// Confirming cannot vouch for a file that is gone or unreadable.
export function confirmedText(row: Memory) {
  const blocked = row.check?.files.filter((file) => file.problem !== 'changed') || [];
  return blocked.length
    ? 'Memory confirmed, but Relay still cannot check ' +
        blocked.map((file) => file.path).join(', ') +
        '. Edit the evidence to name another file.'
    : 'Memory confirmed.';
}

// Rows are immutable API snapshots. Index their long text only when a search
// actually needs it. The page replaces this lookup when target names change.
export function memorySearchText(
  target: (row: Memory) => string,
  titles: ReadonlyMap<string, string>,
) {
  const index = new WeakMap<Memory, string>();
  return (row: Memory) => {
    let text = index.get(row);
    if (text === undefined) {
      text = [
        row.title,
        row.content,
        row.evidence,
        kindNames[row.kind],
        target(row),
        row.targetId,
        row.source?.provider,
        row.source?.stage,
        row.source?.taskId && titles.get(row.source.taskId),
      ]
        .join(' ')
        .toLocaleLowerCase();
      index.set(row, text);
    }
    return text;
  };
}

// Count the whole result set, but only materialize the current page. Recheck
// expiry on each pass even if the server hasn't returned a new revision.
export function filterMemories(
  rows: readonly Memory[],
  searchText: (row: Memory) => string,
  filters: {
    query: string;
    scope: string;
    status: 'all' | ReturnType<typeof memoryState>;
    limit: number;
  },
  now: number,
) {
  const { query, scope, status, limit } = filters;
  const words = query.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean);
  const counts = { all: 0, active: 0, proposed: 0, disabled: 0, expired: 0 };
  const visible: { row: Memory; state: ReturnType<typeof memoryState> }[] = [];
  for (const row of rows) {
    if (scope && row.scope !== scope && row.scope + '/' + row.targetId !== scope) continue;
    if (words.length) {
      const text = searchText(row);
      if (!words.every((word) => text.includes(word))) continue;
    }
    const state = memoryState(row, now);
    counts.all++;
    counts[state]++;
    if (visible.length < limit && (status === 'all' || status === state))
      visible.push({ row, state });
  }
  return { counts, visible, remaining: counts[status] - visible.length };
}

export function localExpiry(iso: string | null) {
  if (!iso) return '';
  const time = new Date(iso);
  if (!Number.isFinite(time.getTime())) return '';
  return new Date(time.getTime() - time.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}

export function expiryValue(input: string, previous: string | null) {
  if (!input) return null;
  // Keep the exact expiry (including seconds and DST offset) when editing other fields.
  if (input === localExpiry(previous)) return previous;
  const time = new Date(input);
  if (!Number.isFinite(time.getTime()) || localExpiry(time.toISOString()) !== input)
    throw new Error('Choose a valid date and time in your time zone.');
  return time.toISOString();
}

export type Draft = Pick<Memory, 'scope' | 'targetId' | 'kind' | 'title' | 'content' | 'evidence'>;
export function newDraft(taskId: string): Draft {
  return {
    scope: taskId ? 'task' : 'global',
    targetId: taskId,
    kind: 'observation',
    title: '',
    content: '',
    evidence: '',
  };
}

// Never send server-owned approval or provenance fields back with an edit.
export function memoryPayload(
  draft: Draft,
  expiry: string,
  existing?: Memory,
  activate = false,
  now = Date.now(),
) {
  const { scope, targetId, kind, title, content, evidence } = draft;
  if (scope !== 'global' && !targetId) throw new Error('Select a memory target.');
  if (!title.trim() || !content.trim()) throw new Error('Fill in both title and content.');
  const encoder = new TextEncoder();
  if (
    encoder.encode(title).length > 480 ||
    encoder.encode(content).length > 8000 ||
    encoder.encode(evidence).length > 8000
  )
    throw new Error(
      'Use up to 480 bytes for the title and 8,000 bytes each for content and evidence.',
    );
  const expiresAt = expiryValue(expiry, existing?.expiresAt ?? null);
  if (expiresAt && !(Date.parse(expiresAt) > now))
    throw new Error('Choose a future expiry or clear the date.');
  return {
    ...(existing ? { revision: existing.revision } : {}),
    scope,
    targetId: scope === 'global' ? '' : targetId,
    kind,
    title,
    content,
    evidence,
    expiresAt,
    status:
      !existing || activate
        ? 'active'
        : existing.status === 'active' && existing.approvedRevision !== existing.revision
          ? 'proposed'
          : existing.status,
  };
}
