// What Relay keeps about a repository's pull request status script, and what to say about it.
// Pure helpers; the components are in StatusScript.tsx.
export type ScriptTest = {
  url: string;
  at: string;
  ok: boolean;
  summary?: string;
  error?: string;
  output?: string;
};
export type ScriptVersion = {
  text: string;
  hash: string;
  summary?: string;
  reason?: string;
  writtenAt: string;
  approvedAt?: string;
  test?: ScriptTest;
};
export type ScriptCheck = { at: string; url: string; summary: string };
export type ScriptView = {
  repositoryId: string;
  // A task without its workspace cannot have an agent write one.
  canWrite: boolean;
  // Relay reads this repository's pull requests itself, so there is no script.
  direct?: boolean;
  // The stored text is no longer the text that was approved.
  changed?: boolean;
  repairAfter?: string;
  script: {
    approved?: ScriptVersion;
    proposed?: ScriptVersion;
    rejected?: ScriptVersion;
    run?: { status: string; reason: string; startedAt: string; error?: string };
    wanted?: string;
    removedAt?: string;
    failures?: number;
    errors?: ScriptCheck[];
    lastGood?: ScriptCheck;
  };
};
export type ScriptState = {
  key: 'writing' | 'review' | 'changed' | 'failing' | 'working' | 'missing';
  label: string;
  detail: string;
  tone: '' | 'attention' | 'blocked' | 'done' | 'running';
};

export const statusScriptPath = (repositoryId: string, taskId: string) =>
  `/api/status-script?${new URLSearchParams({ repositoryId, taskId })}`;

// A script that failed its test is shown, but there is nothing to approve.
export const awaitingApproval = (view: ScriptView) => view.script.proposed?.test?.ok === true;

const sentence = (text = '') => (/[.!?…]$/.test(text.trim()) ? text.trim() : `${text.trim()}.`);

// scriptState is the one line that says where the repository's script stands.
export function scriptState(view: ScriptView, ago: (at?: string) => string): ScriptState {
  const { approved, proposed, run, rejected, errors, failures, lastGood, removedAt, wanted } =
    view.script;
  const good = lastGood ? ` It last worked ${ago(lastGood.at).toLowerCase()}.` : '';
  if (run?.status === 'running')
    return {
      key: 'writing',
      tone: 'running',
      label: 'Being written',
      detail: `An agent is ${run.reason === 'repair' ? 'repairing' : 'writing'} the status script. You approve it before Relay runs it on its own.`,
    };
  const broken =
    approved && !view.changed && failures
      ? `The approved script is failing: ${sentence(errors?.at(-1)?.summary)}${good}`
      : '';
  if (awaitingApproval(view))
    return {
      key: 'review',
      tone: 'attention',
      label: 'Needs your approval',
      detail: broken
        ? `${broken} A repaired one is ready for you to read.`
        : `Read the script and its test result. ${approved ? 'The current one keeps running until you decide.' : 'Nothing runs on a schedule until you approve it.'}`,
    };
  if (view.changed)
    return {
      key: 'changed',
      tone: 'blocked',
      label: 'Stopped',
      detail:
        'The saved script is no longer the text you approved, so Relay does not run it. Remove it or ask for a new one.',
    };
  if (broken)
    return {
      key: 'failing',
      tone: 'blocked',
      label: 'Failing',
      detail: `${broken} ${
        wanted === 'repair'
          ? 'One agent will repair it.'
          : view.repairAfter
            ? 'It was already repaired in the last day; ask for a new one if it cannot wait.'
            : 'Relay tries again, and asks one agent to repair it if it keeps failing.'
      }`,
    };
  if (approved)
    return {
      key: 'working',
      tone: 'done',
      label: 'Approved',
      detail: `Checks run the script you approved and use no AI.${lastGood ? ` Last result, ${ago(lastGood.at).toLowerCase()}: ${sentence(lastGood.summary)}` : ' It has not run on its own yet.'}`,
    };
  const why = proposed
    ? `The script an agent wrote failed its test: ${sentence(proposed.test?.error)}`
    : run?.error && run.status !== 'complete'
      ? `The last try to write one stopped: ${sentence(run.error)}`
      : rejected
        ? 'You rejected the last one.'
        : removedAt
          ? 'You removed it.'
          : '';
  return {
    key: 'missing',
    tone: why && !rejected && !removedAt ? 'blocked' : '',
    label: 'No script',
    detail: `${why ? why + ' ' : ''}Without an approved script Relay does not check this pull request on its own.${
      wanted === 'first' ? ' An agent will write one shortly.' : ''
    }`,
  };
}
