import { ago } from './presentation';
import { taskHandoff } from './task-handoff';
import type { FullTask } from './TaskExtras';
import { CopyButton, Icon } from './UI';
import './task-handoff.css';

export function TaskHandoff({ task }: { task: FullTask }) {
  const { next, report, direction, copied } = taskHandoff(task);
  if (task.status === 'draft' && !report && !direction.total) return null;
  return (
    <section className="surface task-handoff" aria-label="Task handoff">
      <div className="section-heading">
        <h2>Handoff</h2>
        <CopyButton text={copied} />
      </div>
      <p className="handoff-next">
        <strong>{next.owner}</strong> · {next.action}
      </p>
      {next.blocker && <p className="handoff-blocker">{next.blocker}</p>}
      {report && (
        <div className="handoff-record">
          <a href={'#task/' + task.id + '/handoffs'} title={'Open reports for ' + report.run}>
            {report.simulated && 'Simulated '}
            {report.stage}
            {report.finished && Number.isFinite(Date.parse(report.finished)) && (
              <time dateTime={report.finished}> · {ago(report.finished).toLowerCase()}</time>
            )}
            <Icon name="arrow" size={13} />
          </a>
          {report.detail !== next.blocker && <p>{report.detail}</p>}
          {report.beforeUpdate && <small>Recorded before the branch update</small>}
        </div>
      )}
      {direction.total > 0 && (
        <details>
          <summary>Direction · {direction.summary}</summary>
          <ul>
            {direction.recent.map((item, i) => (
              <li key={i}>
                <strong>
                  {item.state}
                  {item.run && ' · ' + item.run}
                </strong>
                <p>{item.text}</p>
              </li>
            ))}
          </ul>
          {direction.total > direction.recent.length && (
            <p>
              Showing {direction.recent.length} of {direction.total}, pending first.
            </p>
          )}
          <p>Delivery records which run received the message. Check the report for the outcome.</p>
        </details>
      )}
    </section>
  );
}
