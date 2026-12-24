import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  approvalOutcome,
  askLine,
  approvalText,
  fileHref,
  liveStatus,
  relativePath,
  steps,
  toolSummary,
  type Approval,
  type Call,
} from './chat-transcript.ts';

const call = (id: string, name: string, input: unknown = {}, extra: Partial<Call> = {}): Call => ({
  id,
  name,
  input,
  status: 'complete',
  ...extra,
});

test('steps keep text and tool calls in order and fold runs of calls', () => {
  const calls = [
    call('a', 'Bash'),
    call('b', 'Read'),
    call('c', 'Edit'),
    call('s', 'Read', {}, { parent: 'a' }),
  ];
  const result = steps(
    [
      { type: 'text', text: 'Looking.' },
      { type: 'tool', toolId: 'a' },
      { type: 'tool', toolId: 'b' },
      { type: 'text', text: '  ' },
      { type: 'text', text: 'Fixed it.' },
      { type: 'tool', toolId: 'c' },
      { type: 'tool', toolId: 'missing' },
    ],
    calls,
    'Fixed it.',
  );
  assert.deepEqual(
    result.map((s) => (s.kind === 'text' ? s.text : s.calls.map((c) => c.id).join(','))),
    ['Looking.', 'a,b', 'Fixed it.', 'c'],
  );
  // Without parts: the main agent's calls, then the answer.
  assert.deepEqual(
    steps(undefined, calls, 'Done').map((s) => (s.kind === 'text' ? s.text : s.calls.length)),
    [3, 'Done'],
  );
  assert.deepEqual(steps([], [], ''), []);
});

test('tool calls read as one line', () => {
  assert.deepEqual(toolSummary(call('1', 'Bash', { command: 'git status\ngit diff' })), {
    verb: 'Run',
    detail: 'git status …',
  });
  assert.deepEqual(toolSummary(call('1', 'Read', { file_path: '/w/src/a.ts' })), {
    verb: 'Read',
    detail: '/w/src/a.ts',
    path: '/w/src/a.ts',
  });
  assert.equal(
    toolSummary(call('1', 'Grep', { pattern: 'TODO', path: 'src' })).detail,
    'TODO in src',
  );
  assert.deepEqual(
    toolSummary(call('1', 'mcp__relay__run_task_action', { action: 'update_branch' })),
    {
      verb: 'Relay',
      detail: 'run task action · update branch',
    },
  );
  assert.deepEqual(toolSummary(call('1', 'mcp__github__get_pull_request')), {
    verb: 'github',
    detail: 'get pull request',
  });
  assert.equal(toolSummary(call('1', 'Mystery')).verb, 'Mystery');
});

test('file paths link to the task changes only inside its checkout', () => {
  const roots = ['/work/tree/'];
  assert.equal(relativePath('src/app.ts', roots), 'src/app.ts');
  assert.equal(relativePath('./src/app.ts:12', roots), 'src/app.ts');
  assert.equal(relativePath('/work/tree/go/main.go:3:4', roots), 'go/main.go');
  assert.equal(relativePath('README.md', roots), 'README.md');
  assert.equal(relativePath('/elsewhere/file.ts', roots), null);
  assert.equal(relativePath('../outside.ts', roots), null);
  assert.equal(relativePath('git push', roots), null);
  assert.equal(relativePath('https://example.com/a.ts', roots), null);
  assert.equal(relativePath('1.2.3', roots), null);
  assert.equal(relativePath('main', roots), null);
  const id = '00000000-0000-4000-8000-000000000000';
  assert.equal(fileHref(id, 'src/a b.ts', roots), null);
  assert.equal(fileHref(id, 'src/a+b.ts', roots), `#task/${id}/diff?file=src%2Fa%2Bb.ts`);
  assert.equal(fileHref('not-a-task', 'src/a.ts', roots), null);
});

test('confirmations show exactly what will run and how they ended', () => {
  const base: Approval = {
    id: 'x',
    tool: 'Bash',
    rule: 'git push',
    reason: '',
    status: 'pending',
    createdAt: '',
  };
  assert.equal(approvalText({ ...base, command: 'git push origin main' }), 'git push origin main');
  assert.equal(
    approvalText({ ...base, tool: 'mcp__x__send', input: { to: 'a' } }),
    '{\n  "to": "a"\n}',
  );
  assert.equal(approvalText({ ...base, tool: 'mcp__x__send' }), 'mcp__x__send');
  assert.equal(approvalOutcome({ ...base, status: 'denied', note: 'not yet' }), 'Denied: not yet');
  assert.equal(
    approvalOutcome({ ...base, status: 'allowed', remember: true }),
    'Allowed for a while',
  );
  assert.equal(approvalOutcome({ ...base, status: 'expired' }), 'Not answered in time');
  assert.equal(liveStatus([], [base]), 'Waiting for your confirmation');
  assert.equal(
    liveStatus([call('a', 'Bash', {}, { status: 'running' })], []),
    'Running a command…',
  );
  assert.equal(liveStatus([], []), 'Thinking…');
});

test('an ask says in one line what happens, where, and whether it can be undone', () => {
  const approval = {
    id: 'a',
    tool: 'Bash',
    rule: 'git push',
    reason: 'Pushes main to origin.',
    status: 'pending',
    createdAt: '',
  };
  assert.equal(askLine(approval), 'Pushes main to origin');
  const steps = [
    {
      rule: 'git push',
      what: 'Pushes main to origin',
      where: 'Outside this machine',
      undo: 'Others can see it at once',
    },
    { rule: 'rm -r', what: 'Deletes build' },
  ];
  assert.equal(
    askLine({ ...approval, steps }),
    'Pushes main to origin · Outside this machine · Others can see it at once · and 1 more',
  );
  assert.equal(
    approvalOutcome({ ...approval, status: 'allowed', note: 'Allowed earlier for this task' }),
    'Allowed earlier for this task',
  );
});
