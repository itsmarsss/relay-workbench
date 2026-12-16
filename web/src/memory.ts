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
};

export const scopeNames = { global: 'Global', project: 'Repository', task: 'Task' };
export const kindNames = { observation: 'Observation', preference: 'Preference' };

export function memoryState(row: Memory, now: number) {
  if (row.expiresAt !== null && !(Date.parse(row.expiresAt) > now)) return 'expired';
  if (row.status === 'active' && row.approvedRevision !== row.revision) return 'proposed';
  return row.status;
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
