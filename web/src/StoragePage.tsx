import { useEffect, useRef, useState } from 'react';
import { useWorkspaceSizes, type WorkspaceSize } from './useWorkspaceSizes';
import { Setting } from './UI';
import { statusLabel, type Task } from './types';
import {
  availablePercent,
  formatBytes,
  thresholdText,
  parsePolicyDraft,
  policyDraft,
  saveStoragePolicy,
  scanStorage,
  type StorageDraft,
  type StorageScan,
} from './storage';
import type { StorageReport } from './storage';
// What each task's own directories hold on disk, largest first, so the place to free space is
// plain. Relay only reports these; it never deletes a worktree or its build output.
function TaskWorkspaces({ tasks }: { tasks: Task[] }) {
  const usage = useWorkspaceSizes();
  const rows = tasks
    .map((task) => ({ task, size: usage.sizes[task.id] }))
    .filter((row): row is { task: Task; size: WorkspaceSize } => Boolean(row.size))
    .sort((a, b) => (BigInt(b.size.allocatedBytes) > BigInt(a.size.allocatedBytes) ? 1 : -1));
  const total = rows.reduce((sum, row) => sum + BigInt(row.size.allocatedBytes), 0n);
  if (!rows.length && !usage.measuring.length) return null;
  return (
    <section className="surface">
      <div className="section-heading">
        <h2>Task workspaces</h2>
        {rows.length > 0 && <strong>{formatBytes(total)}</strong>}
      </div>
      <p className="form-note">
        Source and build output. Build output is usually most of it and is safe to delete once the
        work is pushed. Relay never removes these on its own.
      </p>
      <ul className="workspace-sizes">
        {rows.map(({ task, size }) => (
          <li key={task.id}>
            <a href={`#task/${task.id}/overview`}>{task.title}</a>
            <small>{statusLabel(task.status)}</small>
            <span>
              {size.complete ? '' : '≥ '}
              {formatBytes(size.allocatedBytes)}
            </span>
          </li>
        ))}
      </ul>
      {usage.measuring.length > 0 && (
        <p className="form-note" role="status">
          Measuring {usage.measuring.length} more…
        </p>
      )}
    </section>
  );
}
export function StoragePage({
  token,
  report,
  loadError,
  refresh,
  tasks = [],
}: {
  token: string;
  report: StorageReport | null;
  loadError: string;
  refresh: () => Promise<void>;
  tasks?: Task[];
}) {
  const [draft, setDraft] = useState<StorageDraft | null>(null),
    [draftRevision, setDraftRevision] = useState(''),
    [error, setError] = useState(''),
    [busy, setBusy] = useState(false),
    [editing, setEditing] = useState(false);
  const field = (
    label: string,
    key: 'warningPercent' | 'criticalPercent' | 'warningGiB' | 'criticalGiB',
    units: string,
  ) => (
    <>
      <input
        type="number"
        aria-label={`${label} (${units})`}
        min={0}
        max={units === '%' ? 100 : 8388607}
        step={units === '%' ? 1 : 'any'}
        required
        value={draft?.[key] || ''}
        onChange={(event) =>
          setDraft((current) => (current ? { ...current, [key]: event.target.value } : current))
        }
      />
      <span>{units}</span>
    </>
  );
  const [scans, setScans] = useState<Record<string, StorageScan>>({}),
    [scanning, setScanning] = useState<string | null>(null);
  const scanController = useRef<AbortController | null>(null),
    currentReport = useRef(report),
    mounted = useRef(true);
  currentReport.current = report;
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      scanController.current?.abort();
    };
  }, []);
  async function inspect(index: number, path: string) {
    if (!report || scanController.current) return;
    const revision = report.revision,
      controller = new AbortController();
    scanController.current = controller;
    setScanning(path);
    setError('');
    try {
      const result = await scanStorage(token, index, revision, controller.signal);
      if (!mounted.current) return;
      if (
        currentReport.current?.revision !== revision ||
        result.revision !== revision ||
        result.path !== path
      ) {
        setError('Storage paths changed. Refresh and inspect again.');
        return;
      }
      setScans((current) => ({ ...current, [path]: result }));
    } catch (failure) {
      if (mounted.current && !(failure instanceof DOMException && failure.name === 'AbortError'))
        setError(failure instanceof Error ? failure.message : 'Could not inspect path.');
    } finally {
      if (scanController.current === controller) scanController.current = null;
      if (mounted.current) setScanning(null);
    }
  }
  const stale = !!report && editing && draftRevision !== report.revision;
  return (
    <section className="storage-page">
      <div className="page-title">
        <div>
          <h1>Storage</h1>
          {report && <p>{report.scope}. Repositories can be on other volumes.</p>}
        </div>
        <button type="button" onClick={() => void refresh()}>
          Refresh
        </button>
      </div>
      {(error || loadError) && (
        <p className="error" role="status">
          {error || loadError}
        </p>
      )}
      {!report ? (
        <p role="status">Checking the Relay data volume…</p>
      ) : (
        <>
          <div className={`storage-status storage-${report.pressure.state}`}>
            <h2>
              {formatBytes(report.pressure.space.availableBytes)} free{' '}
              <small>of {formatBytes(report.pressure.space.totalBytes)}</small>
            </h2>
            <strong>
              {report.pressure.state === 'critical'
                ? 'Critical'
                : report.pressure.state === 'warning'
                  ? 'Low space'
                  : report.pressure.state === 'disabled'
                    ? 'Warnings off'
                    : 'Healthy'}
            </strong>
            {report.pressure.state !== 'normal' && <p>{report.pressure.message}</p>}
          </div>
          <div
            className="storage-meter"
            data-state={report.pressure.state}
            role="meter"
            aria-label="Available disk space"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={availablePercent(report.pressure.space)}
            aria-valuetext={`${formatBytes(report.pressure.space.availableBytes)} available of ${formatBytes(report.pressure.space.totalBytes)}`}
          >
            <span
              style={{
                width: `${availablePercent(report.pressure.space)}%`,
              }}
            />
          </div>
          <section className="surface storage-card">
            <div className="section-heading">
              <h2>Warning thresholds</h2>
              {!editing && (
                <button
                  onClick={() => {
                    setDraft(policyDraft(report.policy));
                    setDraftRevision(report.revision);
                    setEditing(true);
                    setError('');
                  }}
                >
                  Edit thresholds
                </button>
              )}
            </div>
            {editing && draft ? (
              <form
                onSubmit={async (event) => {
                  event.preventDefault();
                  setError('');
                  try {
                    const policy = parsePolicyDraft(draft);
                    setBusy(true);
                    await saveStoragePolicy(token, draftRevision, policy);
                    setEditing(false);
                    setDraft(null);
                    await refresh();
                  } catch (failure) {
                    setError(
                      failure instanceof Error ? failure.message : 'Could not save storage policy.',
                    );
                  } finally {
                    setBusy(false);
                  }
                }}
              >
                {stale && (
                  <p role="status" className="error">
                    The policy changed while you were editing. Cancel and reopen it to review the
                    latest values.
                  </p>
                )}
                <Setting label="Storage warnings">
                  <input
                    type="checkbox"
                    aria-label="Enable storage warnings"
                    checked={draft.enabled}
                    onChange={(event) => setDraft({ ...draft, enabled: event.target.checked })}
                  />
                </Setting>
                <Setting
                  plain
                  label="Warn below"
                  hint="Relay warns when free space is below both. Enter 0 to leave one unset; each level needs one."
                >
                  {field('Warn below', 'warningPercent', '%')}
                  {field('Warn below', 'warningGiB', 'GiB')}
                </Setting>
                <Setting
                  plain
                  label="Critical below"
                  hint="New work stops when free space is below both."
                >
                  {field('Critical below', 'criticalPercent', '%')}
                  {field('Critical below', 'criticalGiB', 'GiB')}
                </Setting>
                <Setting
                  wide
                  label="Additional paths"
                  hint="Relay checks these volumes before starting work, and a missing path blocks new work. It never deletes anything in them."
                >
                  <textarea
                    rows={2}
                    aria-label="Additional paths to monitor"
                    value={draft.monitoredPaths}
                    onChange={(event) => setDraft({ ...draft, monitoredPaths: event.target.value })}
                    placeholder="One absolute path per line"
                  />
                </Setting>
                <div className="inline-actions">
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => {
                      setEditing(false);
                      setDraft(null);
                      setError('');
                    }}
                  >
                    Cancel
                  </button>
                  <button type="submit" className="primary" disabled={busy || stale}>
                    {busy ? 'Saving…' : 'Save thresholds'}
                  </button>
                </div>
              </form>
            ) : (
              <dl>
                <div className="setting">
                  <dt>Warning</dt>
                  <dd>{thresholdText(report.policy.warningPercent, report.policy.warningBytes)}</dd>
                  <dd>Whichever is less, so a large disk warns only when little room is left.</dd>
                </div>
                <div className="setting">
                  <dt>Critical</dt>
                  <dd>
                    {thresholdText(report.policy.criticalPercent, report.policy.criticalBytes)}
                  </dd>
                  <dd>
                    Critical space blocks new workspace and agent work. Running processes keep their
                    workspace. Cleanup requires a separate action.
                  </dd>
                </div>
                {report.policy.monitoredPaths.length > 0 && (
                  <div className="setting">
                    <dt>Additional paths</dt>
                    <dd>
                      {report.policy.monitoredPaths.map((path) => (
                        <code key={path}>
                          {path}
                          <br />
                        </code>
                      ))}
                    </dd>
                  </div>
                )}
              </dl>
            )}
          </section>
          {report.policy.monitoredPaths.length > 0 && (
            <section className="surface storage-card">
              <h2>Monitored paths</h2>
              <ul className="storage-paths">
                {report.policy.monitoredPaths.map((path, index) => {
                  const result =
                    scans[path]?.revision === report.revision ? scans[path] : undefined;
                  return (
                    <li key={path}>
                      <div>
                        <code>{path}</code>
                        <button
                          type="button"
                          disabled={!!scanning}
                          onClick={() => void inspect(index, path)}
                        >
                          {scanning === path ? 'Inspecting…' : 'Inspect'}
                        </button>
                      </div>
                      {result && (
                        <p>
                          <strong>
                            {formatBytes(result.scan.allocatedBytes)} estimated allocated
                          </strong>{' '}
                          · {result.scan.files} files
                          {!result.scan.complete
                            ? ` · Partial: ${result.scan.reason || 'scan limited'}`
                            : ''}
                          {result.scan.skippedSymlinks
                            ? ` · ${result.scan.skippedSymlinks} symlinks skipped`
                            : ''}
                          {result.scan.skippedHardlinks
                            ? ` · ${result.scan.skippedHardlinks} hard links deduplicated`
                            : ''}
                          {result.pressure
                            ? ` · ${formatBytes(result.pressure.space.availableBytes)} free on volume`
                            : result.spaceError
                              ? ` · ${result.spaceError}`
                              : ''}
                        </p>
                      )}
                    </li>
                  );
                })}
              </ul>
            </section>
          )}
          <TaskWorkspaces tasks={tasks} />
        </>
      )}
    </section>
  );
}
