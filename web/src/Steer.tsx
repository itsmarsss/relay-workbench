import { useEffect, useRef, useState } from 'react';
import {
  directionsOf,
  ledger,
  receipt,
  steerOptions,
  type Brief,
  type Direction,
  type SteerMode,
} from './brief';
import { useImageUpload } from './ImageUpload';
import { ago } from './presentation';
import { Notice, request, useMutation, useSession } from './Session';
import { allMerged, type FullTask } from './TaskExtras';
import { asObject, asText } from './task-data';
import { ProviderName } from './UI';
import { EffortSelect, ModelSelect } from './WorkspacePages';
import './brief.css';

const operations: Record<SteerMode, string> = {
  now: 'message',
  next: 'message',
  redirect: 'redirect',
  replan: 'replan',
  changes: 'request-changes',
  followup: 'followup',
};
const sent: Record<SteerMode, string> = {
  now: 'Saved. The agent gets it after its current step.',
  next: 'Saved for the next run.',
  redirect: 'Stopping this run and starting again with your direction.',
  replan: 'Planning again with your direction.',
  changes: 'An agent is starting with your direction.',
  followup: 'An agent is starting with your direction.',
};

function Entry({
  entry,
  task,
  onEnd,
  busy,
}: {
  entry: Direction;
  task: FullTask;
  onEnd?: () => void;
  busy: boolean;
}) {
  const { label, detail, tone } = receipt(entry, task);
  const [open, setOpen] = useState(false);
  const long = entry.text.length > 200 || entry.text.split('\n').length > 2;
  // The record says when a direction was sent and shown, not when it was answered.
  const answered = ['addressed', 'partly', 'declined'].includes(entry.state);
  const at = entry.endedAt || (entry.state === 'shown' && entry.shownAt) || entry.at;
  return (
    <li data-number={entry.number}>
      <span className="direction-number">
        <span aria-hidden="true">{entry.number}</span>
        <span className="sr-only">Direction {entry.number}</span>
      </span>
      <div>
        <p className={long && !open ? 'direction-text clamped' : 'direction-text'}>{entry.text}</p>
        <p className="direction-receipt" data-tone={tone}>
          <strong>{label}</strong>
          {detail && <> {detail}</>}{' '}
          <time dateTime={at}>{(answered ? '· sent ' : '· ') + ago(at).toLowerCase()}</time>
          {long && (
            <button
              type="button"
              className="text-button"
              aria-expanded={open}
              onClick={() => setOpen(!open)}
            >
              {open ? 'Show less' : 'Show all'}
            </button>
          )}
        </p>
      </div>
      {onEnd && (
        <button
          type="button"
          className="text-button"
          disabled={busy}
          aria-label={`${entry.standing ? 'End' : 'Withdraw'} direction ${entry.number}`}
          onClick={onEnd}
        >
          {entry.standing ? 'End' : 'Withdraw'}
        </button>
      )}
    </li>
  );
}

function Ledger({
  entries,
  task,
  live,
  titled,
}: {
  entries: Direction[];
  task: FullTask;
  live: boolean;
  titled: boolean;
}) {
  const mutation = useMutation();
  const [all, setAll] = useState(false),
    [error, setError] = useState(''),
    [ending, setEnding] = useState(false);
  if (!entries.length) return null;
  const { pinned, rest } = ledger(entries);
  // A running task's record moves all the time, so the revision is read as the person decides.
  const end = (entry: Direction) => async () => {
    setError('');
    setEnding(true);
    try {
      const { taskRevision } = await request<{ taskRevision: string }>(`/api/tasks/${task.id}`);
      await mutation.run(`/api/tasks/${task.id}/end-direction`, {
        taskRevision,
        directionId: entry.id,
      });
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not end the direction.');
    } finally {
      setEnding(false);
    }
  };
  const list = (rows: Direction[]) =>
    rows.map((entry) => (
      <Entry
        key={entry.id || entry.number}
        entry={entry}
        task={task}
        busy={ending}
        onEnd={
          live &&
          (entry.standing ||
            ['queued', 'partly'].includes(entry.state) ||
            // An old run that kept no receipt has used it up: no later run gets it.
            (entry.state === 'shown' && !!entry.shownAt)) &&
          entry.state !== 'ended'
            ? end(entry)
            : undefined
        }
      />
    ));
  return (
    <div className="direction-ledger">
      {!!pinned.length && (
        <>
          <h3>For every run</h3>
          <ul>{list(pinned)}</ul>
        </>
      )}
      {!!rest.length && (
        <>
          {/* A closed task's panel is already headed Directions. */}
          {(!titled || !!pinned.length) && (
            <h3>{pinned.length ? 'Other directions' : 'Directions'}</h3>
          )}
          <ul>{list(all ? rest : rest.slice(0, 3))}</ul>
          {rest.length > 3 && (
            <button
              type="button"
              className="text-button"
              aria-expanded={all}
              onClick={() => setAll(!all)}
            >
              {all ? 'Show fewer' : `Show ${rest.length - 3} more`}
            </button>
          )}
        </>
      )}
      {error && <Notice>{error}</Notice>}
    </div>
  );
}

// The one place to tell a task's agents something, with a receipt for everything already said.
// Folded while a plan waits: the plan's own note asks for another approach, and this adds an agent
// choice and images.
export function Steer({
  task,
  brief,
  folded = false,
}: {
  task: FullTask;
  brief: Brief | null;
  folded?: boolean;
}) {
  const { bootstrap } = useSession(),
    mutation = useMutation();
  const live = !!brief;
  const [message, setMessage] = useState(''),
    [chosen, setChosen] = useState<SteerMode | ''>(''),
    [standing, setStanding] = useState(false),
    [notice, setNotice] = useState(''),
    [provider, setProvider] = useState(asText(asObject(task.routing)?.implement) || 'codex'),
    [model, setModel] = useState(''),
    [effort, setEffort] = useState('');
  const uploads = useImageUpload((text) => setMessage((value) => value + text));
  const field = useRef<HTMLTextAreaElement>(null);
  const [open, setOpen] = useState(!folded || location.hash.endsWith('?steer'));
  useEffect(() => {
    if (!folded) setOpen(true);
  }, [folded]);
  // "Steer" on the overview leads straight to the text box.
  useEffect(() => {
    if (!location.hash.endsWith('?steer')) return;
    field.current?.scrollIntoView({ block: 'center' });
    field.current?.focus({ preventScroll: true });
  }, []);
  const entries = brief?.directions ?? directionsOf(task);
  const options = steerOptions(task, live);
  const selected = options.find((item) => item.mode === chosen) || options[0]!;
  const starts = ['replan', 'changes', 'followup'].includes(selected.mode);
  const keeps = live && ['now', 'next', 'redirect'].includes(selected.mode);
  const followupBusy =
    Array.isArray(task.deliveryRuns) &&
    task.deliveryRuns.some((item) => {
      const run = asObject(item);
      return run?.stage === 'followup' && ['queued', 'running'].includes(String(run.status));
    });
  const removed = asObject(task.workspaceCleanup)?.status === 'removed';
  // Merged work has landed and imported or simulated work has no agent to reach.
  const closed =
    removed || allMerged(task) || task.demo || asObject(task.migration)?.readOnly === true;
  if (closed && !entries.length && !removed) return null;
  const blocked = mutation.busy || followupBusy || uploads.busy || !message.trim();
  function send() {
    if (blocked) return;
    setNotice('');
    const { mode } = selected;
    void mutation
      .run(`/api/tasks/${task.id}/${operations[mode]}`, {
        // Work that starts from what the page shows is pinned to it. A direction to a running agent
        // is not: its record changes with every step.
        ...(starts ? { taskRevision: task.taskRevision } : {}),
        message,
        ...(mode === 'now' ? { when: 'now' } : {}),
        ...(keeps && standing ? { standing: true } : {}),
        ...(starts ? { provider, model, effort } : {}),
      })
      .then(() => {
        setMessage('');
        setStanding(false);
        setNotice(sent[mode]);
      })
      .catch(() => {});
  }
  return (
    <section className="surface steer" aria-labelledby="steer-heading">
      <div className="section-heading">
        <h2 id="steer-heading">{closed ? 'Directions' : 'Steer the agent'}</h2>
        {!closed && folded && (
          <button className="text-button" aria-expanded={open} onClick={() => setOpen(!open)}>
            {open ? 'Hide' : 'Plan again with another agent or images'}
          </button>
        )}
      </div>
      {removed && (
        <p className="muted">
          The workspace was removed. To reopen this work, continue from a checkpoint in Execution
          history.
        </p>
      )}
      {!closed && open && (
        <form
          {...uploads.zone}
          onSubmit={(event) => {
            event.preventDefault();
            send();
          }}
        >
          <textarea
            ref={field}
            aria-label="Agent direction"
            aria-describedby="steer-hint"
            onPaste={uploads.onPaste}
            placeholder={
              selected.mode === 'followup'
                ? 'Ask a question, request an edit, or update the pull request…'
                : selected.mode === 'replan'
                  ? 'What should the plan do instead?'
                  : 'What should the agent do or change?'
            }
            value={message}
            onChange={(event) => {
              setMessage(event.target.value);
              setNotice('');
            }}
            onKeyDown={(event) => {
              if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
                event.preventDefault();
                send();
              }
            }}
            rows={2}
            required
            maxLength={20000}
          />
          {options.length > 1 && (
            <fieldset className="steer-when">
              <legend className="sr-only">When it reaches the agent</legend>
              {options.map((item) => (
                <label key={item.mode}>
                  <input
                    type="radio"
                    name="steer-when"
                    checked={item.mode === selected.mode}
                    onChange={() => setChosen(item.mode)}
                  />
                  {item.label}
                </label>
              ))}
            </fieldset>
          )}
          {starts && (
            <details className="steer-agent">
              <summary>Agent and model</summary>
              <div className="agent-composer-options">
                <div className="segmented">
                  {['codex', 'claude', 'pi'].map((id) => (
                    <button
                      type="button"
                      key={id}
                      aria-pressed={provider === id}
                      disabled={
                        asObject(asObject(bootstrap?.config.harnesses)?.[id])?.enabled === false
                      }
                      onClick={() => {
                        setProvider(id);
                        setModel('');
                        setEffort('');
                      }}
                    >
                      <ProviderName provider={id} size={22} />
                    </button>
                  ))}
                </div>
                <ModelSelect provider={provider} value={model} onChange={setModel} />
                <EffortSelect provider={provider} value={effort} onChange={setEffort} />
              </div>
            </details>
          )}
          {mutation.error && <Notice>{mutation.error}</Notice>}
          <div className="steer-footer">
            {keeps && (
              <label className="check-row">
                <input
                  type="checkbox"
                  checked={standing}
                  onChange={(event) => setStanding(event.target.checked)}
                />
                Keep for all later runs
              </label>
            )}
            {uploads.control}
            <span className="steer-hint" id="steer-hint">
              {selected.hint}
            </span>
            <button
              className={selected.mode === 'redirect' ? 'danger' : 'primary'}
              disabled={blocked}
            >
              {followupBusy ? 'Agent working…' : mutation.busy ? 'Sending…' : selected.submit}
            </button>
          </div>
          <p className="steer-sent" role="status">
            {notice}
          </p>
        </form>
      )}
      <Ledger entries={entries} task={task} live={live && !closed} titled={closed} />
    </section>
  );
}
