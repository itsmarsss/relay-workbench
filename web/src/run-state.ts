import { asObject, asText, type ObjectValue } from './task-data.ts';

// A run that finished without doing its job is not "complete" to the person reading the list, and
// one that was stopped did not fail.
export function runState(run: ObjectValue | null): { key: string; label: string } {
  const verdict = asText(asObject(run?.handoff)?.verdict),
    status = asText(run?.status);
  if (status === 'running') return { key: 'running', label: 'Running' };
  if (status === 'queued') return { key: 'pending', label: 'Queued' };
  if (status === 'interrupted') return { key: 'paused', label: 'Stopped' };
  if (status === 'paused') return { key: 'paused', label: 'Paused' };
  if (status === 'failed' || run?.error) return { key: 'failed', label: 'Failed' };
  if (verdict === 'blocked' || status === 'blocked') return { key: 'failed', label: 'Blocked' };
  if (['changes_requested', 'repair_requested'].includes(verdict))
    return { key: 'failed', label: 'Changes requested' };
  if (status === 'complete') return { key: 'complete', label: 'Complete' };
  return { key: 'pending', label: 'Pending' };
}
// What became of a task's failed runs, given where the task is now.
export const failureNote = (status: string): string =>
  ['completed', 'finished', 'awaiting_final'].includes(status)
    ? 'Recovered'
    : ['running', 'queued'].includes(status)
      ? 'Recovering'
      : ['cancelled', 'imported'].includes(status)
        ? ''
        : 'Needs you';
