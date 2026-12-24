import { useState, type ReactNode } from 'react';
import { briefText, type Brief, type Decision, type Note } from './brief';
import { Markdown } from './Markdown';
import { ago, stageNames } from './presentation';
import { useResource } from './Session';
import { asObject, asText } from './task-data';
import type { FullTask } from './TaskExtras';
import { CopyButton } from './UI';
import './brief.css';

// null while loading and on a Relay that does not serve briefs: the page works without one.
export function useBrief(id: string): Brief | null {
  const { data } = useResource<Brief>(`/api/tasks/${id}/brief`);
  return data && Array.isArray(data.directions) ? data : null;
}

// A long list shows its first few rows. The count says what is left.
function Few<T>({
  items,
  limit = 4,
  ordered,
  className,
  children,
}: {
  items: T[];
  limit?: number;
  ordered?: boolean;
  className?: string;
  children: (item: T, index: number) => ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const List = ordered ? 'ol' : 'ul',
    more = items.length - limit;
  return (
    <>
      <List className={className}>{(open ? items : items.slice(0, limit)).map(children)}</List>
      {more > 0 && (
        <button
          type="button"
          className="text-button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {open ? 'Show fewer' : `Show ${more} more`}
        </button>
      )}
    </>
  );
}

function Notes({ notes, detail }: { notes: Note[]; detail: 'evidence' | 'why' }) {
  // The newest notes describe the task as it is now.
  return (
    <Few items={[...notes].reverse()}>
      {(note) => (
        <li key={note.id}>
          {note.text}
          {note[detail] && <small>{note[detail]}</small>}
          {note.fromTask && (
            <small>
              From <a href={`#task/${note.fromTask}/overview`}>the earlier task</a>
            </small>
          )}
        </li>
      )}
    </Few>
  );
}

const deciders: Record<Decision['by'], string> = { person: 'You', relay: 'Relay', agent: 'Agent' };

export function BriefPanel({ task, brief }: { task: FullTask; brief: Brief }) {
  const approach = asObject(task.chosenApproach);
  const approval = brief.decisions.findLast((row) => row.text.startsWith('Approach: '));
  // The approach row says who chose it. While a new plan waits there is no such row, and the old
  // choice is one line of history.
  const decisions = brief.decisions.filter((row) => !brief.approach || row !== approval);
  const description = asText(approach?.description),
    tradeoffs = asText(approach?.tradeoffs);
  const attempts = Array.isArray(task.attempts) ? task.attempts.map(asObject) : [];
  // The view clips a long result. The page has all of it.
  const result = brief.derived
    ? asText(
        asObject(attempts.findLast((run) => asObject(run?.handoff)?.summary)?.handoff)?.summary,
      )
    : '';
  const written = [
    brief.derived && 'From the last result',
    brief.updatedAt && ago(brief.updatedAt).toLowerCase(),
    brief.stage && (stageNames[brief.stage] || brief.stage),
  ].filter(Boolean);
  const rows: [string, ReactNode][] = [
    ['Next', brief.next],
    [
      'Approach',
      !!brief.approach && (
        <>
          {brief.approach}
          {approval && (
            <small>
              {deciders[approval.by]} chose this {ago(approval.at).toLowerCase()}
            </small>
          )}
          {(description || tradeoffs || approval?.why || approval?.rejected) && (
            <details>
              <summary>Reason and tradeoffs</summary>
              {approval?.why && <Markdown text={approval.why} />}
              {approval?.rejected && <p>Instead of: {approval.rejected}</p>}
              {description && <Markdown text={description} />}
              {tradeoffs && <Markdown text={tradeoffs} />}
            </details>
          )}
        </>
      ),
    ],
    ['Open questions', !!brief.questions.length && <Notes notes={brief.questions} detail="why" />],
    ['Key facts', !!brief.facts.length && <Notes notes={brief.facts} detail="evidence" />],
    ['Ruled out', !!brief.ruledOut.length && <Notes notes={brief.ruledOut} detail="why" />],
    [
      'Decisions',
      !!decisions.length && (
        <Few items={[...decisions].reverse()} ordered className="brief-decisions">
          {(row, index) => (
            <li key={row.id || index}>
              <span className="brief-by">{deciders[row.by]}</span>
              <div>
                {row.text}
                {row !== approval && row.why && <small>{row.why}</small>}
                {row !== approval && row.rejected && <small>Instead of: {row.rejected}</small>}
              </div>
              <time dateTime={row.at}>{ago(row.at).toLowerCase()}</time>
            </li>
          )}
        </Few>
      ),
    ],
  ];
  const filled = rows.filter(([, value]) => !!value);
  return (
    <section className="surface brief" aria-labelledby="brief-heading">
      <div className="section-heading">
        <h2 id="brief-heading">Where it stands</h2>
        <span
          className="brief-written"
          title={brief.derived ? 'No agent has written a brief for this task yet' : undefined}
        >
          {brief.state && written.join(' · ')}
          <CopyButton label="Copy brief" text={briefText(task.title, task.id, brief)} />
        </span>
      </div>
      {brief.derived ? (
        <div className="brief-state">
          <Markdown text={result || brief.state} />
        </div>
      ) : (
        <p className="brief-state">
          {brief.state ||
            (task.status === 'draft'
              ? 'Not started. Agents keep this up to date once work begins.'
              : 'Nothing recorded yet. The first finished run writes this.')}
        </p>
      )}
      {!!filled.length && (
        <dl>
          {filled.map(([label, value]) => (
            <div key={label}>
              <dt>{label}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {!!brief.dropped && (
        <p className="brief-source">
          {brief.dropped} older {brief.dropped === 1 ? 'note' : 'notes'} left out to keep this
          short. The run that wrote them has them in its report.
        </p>
      )}
    </section>
  );
}
