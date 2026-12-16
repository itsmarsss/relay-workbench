import { currentStage, plainSummary, stageNames } from './presentation.ts';
import { pushUpdatePending } from './publish.ts';
import {
  asObject,
  asText,
  currentBlocker,
  pendingDirections,
  type ObjectValue,
} from './task-data.ts';
import type { FullTask } from './TaskExtras.tsx';

const records = (value: unknown) =>
  Array.isArray(value) ? value.map(asObject).filter((r): r is ObjectValue => r !== null) : [];
function excerpt(value: unknown) {
  const text = plainSummary(asText(value, 1000)).replace(/\s+/g, ' ').trim();
  const chars = [...text];
  return chars.length > 140 ? chars.slice(0, 139).join('').trimEnd() + '…' : text;
}
const label = (run: ObjectValue) =>
  run.role === 'debug' ? 'Debugger' : stageNames[asText(run.stage)] || 'Run';
const runLabel = (run: ObjectValue) =>
  [label(run), asText(run.id).slice(0, 8)].filter(Boolean).join(' · ');

// A delivery points at a specific run. Its timestamp or position in the
// message list alone cannot establish which run received it.
function directions(task: FullTask, runs: ObjectValue[]) {
  const byId = new Map(runs.filter((r) => asText(r.id)).map((r) => [r.id, r]));
  const pending = pendingDirections(task)
    .reverse()
    .map((message) => {
      const run = message.state === 'delivering' && message.id && byId.get(task.currentRun?.id);
      return {
        state: run ? 'In current run' : 'Queued',
        run: run ? runLabel(run) : '',
        text: excerpt(message.text),
      };
    });
  const delivered = records(task.messages)
    .reverse()
    .filter((message) => message.delivery === 'delivered')
    .map((message) => {
      const run = byId.get(message.attemptId);
      const matched =
        !!asText(message.id) &&
        run?.status === 'complete' &&
        (!Array.isArray(run.messageIds) || run.messageIds.includes(message.id));
      return {
        state: matched ? 'Delivered' : 'Unconfirmed',
        run: matched ? runLabel(run) : '',
        text: excerpt(message.text),
      };
    });
  const all = [...pending, ...delivered];
  const counts = new Map<string, number>();
  for (const item of all) counts.set(item.state, (counts.get(item.state) || 0) + 1);
  const summary = [...counts].map(([name, count]) => count + ' ' + name.toLowerCase()).join(' · ');
  return { summary, recent: all.slice(0, 5), total: all.length, pending: pending.length };
}

function latestReport(task: FullTask, runs: ObjectValue[]) {
  let last = -Infinity;
  let report;
  for (const run of runs) {
    if (run.stage === 'monitor' || run.status === 'running' || run.status === 'queued') continue;
    const finished = asText(run.finishedAt);
    const time = Date.parse(finished || asText(run.startedAt)) || 0;
    if (time < last) continue;
    const handoff = asObject(run.handoff);
    const evidence = Array.isArray(handoff?.evidence)
      ? handoff.evidence.find((item) => typeof item === 'string' && item.trim())
      : '';
    const checks = records(run.verificationEvidence).filter(
      (check) =>
        check.status === 'complete' &&
        check.purpose !== 'diagnostic' &&
        Number.isInteger(check.code),
    );
    const failed = checks.filter((check) => check.code !== 0).length;
    const result = checks.length
      ? failed
        ? failed + ' of ' + checks.length + ' checks failed'
        : checks.length + ' ' + (checks.length === 1 ? 'check' : 'checks') + ' passed'
      : '';
    const detail = excerpt(run.error) || result || excerpt(evidence) || excerpt(handoff?.summary);
    if (!detail) continue;
    const updated = Date.parse(asText(asObject(task.updatedSinceVerification)?.at));
    const beforeUpdate = Number.isFinite(updated) && Date.parse(finished) <= updated;
    report = {
      stage: label(run),
      run: runLabel(run),
      detail,
      finished,
      beforeUpdate,
      simulated: task.demo || run.simulated === true,
    };
    last = time;
  }
  return report;
}

function nextMove(task: FullTask, pending: number) {
  const move = (owner: string, action: string, blocker = '') => ({ owner, action, blocker });
  if (task.status === 'imported' || asObject(task.migration)?.readOnly === true)
    return move('History', 'Read-only import');
  if (task.status === 'cancelled') return move('Stopped', 'Task cancelled');
  if (task.directTerminal || task.status === 'manual')
    return move('You', 'Continue in the terminal');
  if (task.status === 'blocked' || task.status === 'failed')
    return move(
      'You',
      'Review the blocker',
      excerpt(currentBlocker(task)?.summary) || excerpt(task.error),
    );
  if (task.status === 'paused' || task.status === 'interrupted')
    return move('You', 'Inspect before resuming', excerpt(task.error));
  const entries =
    Array.isArray(task.repositories) && task.repositories.length > 1
      ? records(task.repositories)
      : [task];
  const updates = entries.flatMap((entry) => [
    asObject(entry.branchUpdate),
    asObject(entry.pushUpdate),
  ]);
  if (updates.some((row) => row?.status === 'review'))
    return move('You', 'Review the branch update');
  if (task.status === 'queued' || task.currentRun?.status === 'queued' || task.waitingFor)
    return move('Relay', 'Waiting to run', excerpt(task.waitingFor?.reason));
  if (task.status === 'running' || task.currentRun?.status === 'running')
    return move('Relay', stageNames[currentStage(task)] || 'Running');
  if (updates.some((row) => row?.status === 'running' || row?.status === 'queued'))
    return move('Relay', 'Updating the branch');
  const comments = records(task.reviewComments).filter(
    (c) => c.status === 'open' || c.resolved === false,
  ).length;
  if (task.status === 'awaiting_plan')
    return pending
      ? move('You', 'Request a revised plan', 'Direction is still pending')
      : move('You', 'Choose an approach');
  if (task.status === 'awaiting_final') {
    const issues = [
      pending && 'Direction is still pending',
      comments && comments + ' open ' + (comments === 1 ? 'comment' : 'comments'),
    ]
      .filter(Boolean)
      .join(' · ');
    return move(
      'You',
      pending ? 'Request changes' : comments ? 'Review open comments' : 'Review the result',
      issues,
    );
  }
  if (task.status === 'draft') return move('You', 'Start when ready');
  if (entries.some((entry) => pushUpdatePending(task, entry)))
    return move('You', 'Review the update before pushing');
  if (
    task.status === 'completed' &&
    !task.demo &&
    task.preset !== 'investigate' &&
    entries.some(
      (entry) => !asObject(entry.publication)?.url && !asObject(entry.pullRequestLink)?.url,
    )
  )
    return move('You', 'Review publication options');
  if (task.status === 'completed' || task.status === 'finished')
    return move('Next', 'No decision pending');
  return move('You', 'Check task status');
}

export function taskHandoff(task: FullTask) {
  const runs = [...records(task.attempts), ...records(task.deliveryRuns)];
  const direction = directions(task, runs);
  const report = latestReport(task, runs);
  const next = nextMove(task, direction.pending);
  const copied = [
    task.title,
    'Task ' + task.id,
    next.owner + ' · ' + next.action,
    next.blocker,
    report &&
      [
        report.simulated && 'Simulated',
        report.run,
        report.finished,
        report.beforeUpdate && 'Before branch update',
        report.detail,
      ]
        .filter(Boolean)
        .join(' · '),
    direction.summary && 'Direction · ' + direction.summary,
    ...direction.recent.map((item) =>
      [item.state, item.run, item.text].filter(Boolean).join(' · '),
    ),
  ]
    .filter(Boolean)
    .join('\n');
  return { next, report, direction, copied };
}
