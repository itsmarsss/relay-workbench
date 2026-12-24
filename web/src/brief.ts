// Types and logic for a task's brief and its direction ledger. They mirror go/internal/brief and
// go/internal/direction.
import { asObject, asText } from './task-data.ts';

export type Note = {
  id: string;
  text: string;
  evidence?: string;
  why?: string;
  at: string;
  stage?: string;
  // The task this one continues, for a note carried over from it.
  fromTask?: string;
};
export type Decision = {
  id?: string;
  by: 'person' | 'relay' | 'agent';
  text: string;
  why?: string;
  rejected?: string;
  at: string;
  stage?: string;
};
export type Direction = {
  number: number;
  id: string;
  text: string;
  at: string;
  when: 'now' | 'next';
  standing?: boolean;
  state: 'queued' | 'shown' | 'addressed' | 'partly' | 'declined' | 'ended';
  shownAt?: string;
  attemptId?: string;
  live?: boolean;
  note?: string;
  endedAt?: string;
  earlier?: { outcome: string; note?: string };
};
export type Brief = {
  revision: number;
  goal: string;
  approach?: string;
  state: string;
  next: string;
  updatedAt?: string;
  stage?: string;
  derived?: boolean;
  facts: Note[];
  ruledOut: Note[];
  decisions: Decision[];
  questions: Note[];
  directions: Direction[];
  dropped?: number;
};

const rows = (value: unknown) =>
  Array.isArray(value) ? value.map(asObject).filter((row) => row !== null) : [];

// The ledger from the task itself, for a Relay that does not serve briefs yet.
export function directionsOf(task: unknown): Direction[] {
  const messages = asObject(task)?.messages;
  if (!Array.isArray(messages)) return [];
  return messages.flatMap((value, index) => {
    const message = asObject(value);
    if (!message || message.role !== 'user') return [];
    const outcome = asText(message.outcome),
      shownAt = asText(message.shownAt),
      endedAt = asText(message.endedAt);
    return [
      {
        number: index + 1,
        id: asText(message.id),
        text: asText(message.text, 20000),
        at: asText(message.at),
        when: message.when === 'now' ? ('now' as const) : ('next' as const),
        standing: message.standing === true,
        state: endedAt
          ? 'ended'
          : outcome === 'addressed' || outcome === 'partly' || outcome === 'declined'
            ? outcome
            : shownAt || ['delivered', 'included'].includes(asText(message.delivery))
              ? 'shown'
              : 'queued',
        shownAt,
        attemptId: asText(message.attemptId),
        live: message.live === true,
        note: asText(message.note),
        endedAt,
      } satisfies Direction,
    ];
  });
}

export type Receipt = { label: string; detail: string; tone: 'waiting' | 'open' | 'done' | 'no' };
// What is known about one direction, in words. Being shown a direction says nothing about whether
// an agent followed it, so only the agent's own answer is reported as an outcome.
export function receipt(entry: Direction, task: unknown): Receipt {
  const run = asObject(asObject(task)?.currentRun),
    running = run?.status === 'running';
  const attempt = rows(asObject(task)?.attempts).find((row) => row.id === entry.attemptId);
  switch (entry.state) {
    case 'queued':
      return {
        label: 'Waiting',
        tone: 'waiting',
        detail:
          entry.when === 'now' && running && !['verify', 'triage'].includes(asText(run?.stage))
            ? 'The agent gets it after its current step.'
            : 'The next run gets it.',
      };
    case 'shown':
      // Runs from before receipts never recorded when they were given a direction, or an answer.
      if (!entry.shownAt)
        return {
          label: 'Included in an earlier run',
          tone: 'open',
          detail: 'No answer was recorded.',
        };
      return {
        label: 'Shown to the agent, no answer yet',
        tone: 'open',
        detail:
          attempt && attempt.status !== 'running' && attempt.stage !== 'triage'
            ? 'That run ended without saying what it did. The next run gets it again.'
            : entry.earlier
              ? `An earlier run said ${{ addressed: 'done', partly: 'partly done' }[entry.earlier.outcome] || entry.earlier.outcome}. ${entry.earlier.note || ''}`.trim()
              : '',
      };
    case 'addressed':
      return { label: 'Done, the agent says', tone: 'done', detail: entry.note || '' };
    case 'partly':
      return { label: 'Partly done, the agent says', tone: 'open', detail: entry.note || '' };
    case 'declined':
      return { label: 'Declined by the agent', tone: 'no', detail: entry.note || '' };
    case 'ended':
      return { label: 'Ended', tone: 'no', detail: 'Later runs do not get it.' };
  }
}

// Standing directions stay on top until they end. The rest read newest first.
export function ledger(entries: Direction[]) {
  const pinned = entries.filter((entry) => entry.standing && entry.state !== 'ended');
  return {
    pinned,
    rest: entries.filter((entry) => !pinned.includes(entry)).reverse(),
  };
}

export type SteerMode = 'now' | 'next' | 'redirect' | 'replan' | 'changes' | 'followup';
export type SteerOption = { mode: SteerMode; label: string; hint: string; submit: string };
const option = (mode: SteerMode, label: string, submit: string, hint: string): SteerOption => ({
  mode,
  label,
  submit,
  hint,
});
const nextRun = (hint: string) => option('next', 'Next run', 'Send', hint);

// Ways a direction can reach this task right now, the most useful first. live is whether this Relay
// can reach a running agent.
export function steerOptions(
  task: { status: string; currentRun?: { status?: string; stage?: string; harness?: string } },
  live: boolean,
): SteerOption[] {
  const run = task.currentRun?.status === 'running' ? task.currentRun : null;
  switch (task.status) {
    case 'running': {
      if (run?.stage === 'verify')
        return [nextRun('Checks are running and cannot take direction. The next run gets this.')];
      if (run?.stage === 'triage')
        return [nextRun('Relay is choosing agents. The first agent that does the work gets this.')];
      const redirect = option(
        'redirect',
        'Stop and redirect',
        'Stop and redirect',
        'Stops this run, drops its unfinished turn and starts the stage again with your direction.',
      );
      if (run?.harness === 'pi')
        return [
          nextRun('Pi cannot take direction while it works. The next run gets this.'),
          ...(live ? [redirect] : []),
        ];
      const next = nextRun(
        run
          ? 'The running agent will not see it. The run after this one gets it.'
          : 'The next run gets this.',
      );
      return live && run
        ? [
            option('now', 'Now', 'Send', 'The agent sees it after its current step.'),
            next,
            redirect,
          ]
        : [next];
    }
    case 'queued':
      return [nextRun('The run about to start gets this.')];
    case 'manual':
      return [nextRun('Agents get this once you return control.')];
    case 'draft':
      return [nextRun('The first run gets this.')];
    case 'awaiting_plan':
      return [option('replan', 'Plan again', 'Plan again', 'Drops this plan and makes a new one.')];
    case 'completed':
      return [
        option(
          'followup',
          'Follow up',
          'Run agent',
          'An agent works in the kept workspace. Changed code goes back through checks and review.',
        ),
      ];
    case 'awaiting_final':
      return [
        option(
          'changes',
          'Change the result',
          'Run agent',
          'Keeps the approved approach, then checks and reviews the change.',
        ),
      ];
  }
  const start = option(
    'changes',
    'Start now',
    'Run agent',
    'Goes back to implementation with this, then checks and reviews the change.',
  );
  const later = nextRun('Saved for when you resume the task.');
  return asObject(asObject(task)?.chosenApproach) ? [later, start] : [later];
}

// The brief as text to paste elsewhere.
export function briefText(title: string, id: string, brief: Brief): string {
  const section = (name: string, lines: string[]) =>
    lines.length ? [name, ...lines.map((line) => '- ' + line)].join('\n') : '';
  const join = (...parts: (string | undefined)[]) => parts.filter(Boolean).join(' · ');
  return [
    `${title}\nTask ${id}`,
    brief.state && `Where it stands: ${brief.state}`,
    brief.next && `Next: ${brief.next}`,
    brief.approach && `Approach: ${brief.approach}`,
    section(
      'Key facts',
      brief.facts.map((note) => join(note.text, note.evidence)),
    ),
    section(
      'Ruled out',
      brief.ruledOut.map((note) => join(note.text, note.why)),
    ),
    section(
      'Decisions',
      brief.decisions.map((row) =>
        join(
          `${{ person: 'You', relay: 'Relay', agent: 'Agent' }[row.by]}: ${row.text}`,
          row.why,
          row.rejected && `Instead of: ${row.rejected}`,
        ),
      ),
    ),
    section(
      'Open questions',
      brief.questions.map((note) => note.text),
    ),
    section(
      'Directions',
      brief.directions.map((row) => join(`${row.number}. ${row.text}`, row.state, row.note)),
    ),
  ]
    .filter(Boolean)
    .join('\n\n');
}
