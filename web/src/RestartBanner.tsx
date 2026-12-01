import { useState } from 'react';
import { asObject, asText, restartInterrupted } from './task-data';
import { stageNames } from './presentation';
import type { Task } from './types';

const dismissedKey = 'relay-restart-dismissed';

function clock(value: string): string {
  const at = Date.parse(value);
  return Number.isFinite(at)
    ? new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    : '';
}

// After a Relay restart, the work it stopped waits here: nothing resumes on its own, and one
// click resumes it all or one task at a time.
export function RestartBanner({
  tasks,
  onResume,
  onOpen,
}: {
  tasks: Task[];
  onResume: (id: string) => Promise<unknown>;
  onOpen: (id: string) => void;
}) {
  const interrupted = restartInterrupted(tasks);
  const latest = asText(asObject(interrupted.at(-1)?.interruption)?.at);
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(dismissedKey) || '';
    } catch {
      return '';
    }
  });
  const [busy, setBusy] = useState<string[]>([]);
  const [failures, setFailures] = useState<Record<string, string>>({});
  if (!interrupted.length || (latest && dismissed === latest)) return null;
  async function resume(ids: string[]) {
    setBusy((current) => [...current, ...ids]);
    // One at a time, so a refusal on one task does not hide the others' results.
    for (const id of ids) {
      try {
        await onResume(id);
        setFailures(({ [id]: _, ...rest }) => rest);
      } catch (failure) {
        setFailures((current) => ({
          ...current,
          [id]: failure instanceof Error ? failure.message : 'Could not resume.',
        }));
      }
    }
    setBusy((current) => current.filter((id) => !ids.includes(id)));
    window.dispatchEvent(new Event('relay-data-change'));
  }
  const when = clock(latest);
  return (
    <section className="restart-banner" aria-label="Relay restarted">
      <div className="restart-banner-heading">
        <div>
          <h2>
            Relay restarted — {interrupted.length} {interrupted.length === 1 ? 'task' : 'tasks'}{' '}
            interrupted
          </h2>
          <p>
            {when
              ? `Interrupted by a Relay restart at ${when}. `
              : 'Interrupted by a Relay restart. '}
            Workspaces and activity are kept; nothing resumes on its own.
          </p>
        </div>
        <div className="task-page-actions">
          <button
            onClick={() => {
              setDismissed(latest);
              try {
                localStorage.setItem(dismissedKey, latest);
              } catch {}
            }}
          >
            Dismiss
          </button>
          <button
            className="primary"
            disabled={busy.length > 0}
            onClick={() => void resume(interrupted.map((task) => task.id))}
          >
            {busy.length > 1 ? 'Resuming…' : 'Resume all'}
          </button>
        </div>
      </div>
      <ul>
        {interrupted.map((task) => {
          const interruption = asObject(task.interruption);
          const stage = stageNames[asText(interruption?.stage) || task.stage || ''];
          return (
            <li key={task.id}>
              <button className="link" onClick={() => onOpen(task.id)}>
                {task.title}
              </button>
              <span className="muted">
                {[stage, clock(asText(interruption?.at)) && `at ${clock(asText(interruption?.at))}`]
                  .filter(Boolean)
                  .join(' · ')}
              </span>
              {failures[task.id] && (
                <span className="error" role="alert">
                  {failures[task.id]}
                </span>
              )}
              <button disabled={busy.includes(task.id)} onClick={() => void resume([task.id])}>
                {busy.includes(task.id) ? 'Resuming…' : 'Resume'}
              </button>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
