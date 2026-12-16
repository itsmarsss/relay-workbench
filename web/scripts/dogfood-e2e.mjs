// Exercise Relay on a copy of its own task deck, through the same CLI, Git,
// MCP and browser boundaries as a human handing work between sessions.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { copyFile, mkdir, mkdtemp, readFile, realpath, rm, writeFile } from 'node:fs/promises';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { chromium } from 'playwright';

const directory = await mkdtemp(join(tmpdir(), 'relay-dogfood-'));
const binary = join(directory, 'relay-go');
const executable = join(directory, 'fixture.cjs');
const env = {
  ...process.env,
  GIT_CONFIG_GLOBAL: '/dev/null',
  GIT_CONFIG_NOSYSTEM: '1',
  GIT_AUTHOR_NAME: 'Fixture',
  GIT_AUTHOR_EMAIL: 'fixture@example.invalid',
  GIT_COMMITTER_NAME: 'Fixture',
  GIT_COMMITTER_EMAIL: 'fixture@example.invalid',
};
const command = (cmd, args, cwd = directory, input) =>
  execFileSync(cmd, args, { cwd, env, input, encoding: 'utf8', timeout: 120000 });
let server,
  browser,
  origin,
  output = '';
async function until(fn, label) {
  const deadline = Date.now() + 60000;
  while (Date.now() < deadline) {
    if (server.exitCode !== null) throw Error(output);
    const result = await fn();
    if (result) return result;
    await delay(100);
  }
  throw Error('Timed out waiting for ' + label + ' ' + output);
}
async function start() {
  const listener = net.createServer();
  listener.listen(0, '127.0.0.1');
  await once(listener, 'listening');
  const port = listener.address().port;
  await new Promise((resolve) => listener.close(resolve));
  origin = 'http://127.0.0.1:' + port;
  server = spawn(
    binary,
    ['--data-dir', join(directory, 'state'), '--web-dir', resolve('dist'), '--port', String(port)],
    { cwd: directory, env, stdio: ['ignore', 'pipe', 'pipe'] },
  );
  for (const stream of [server.stdout, server.stderr])
    stream.on('data', (chunk) => (output += chunk));
  await until(
    async () =>
      fetch(origin + '/api/health')
        .then((r) => r.ok)
        .catch(() => false),
    'startup',
  );
}
async function stop() {
  if (server && server.exitCode === null && server.signalCode === null) {
    const stopped = once(server, 'exit');
    server.kill('SIGTERM');
    await stopped;
  }
}
// Each call starts a fresh client. Nothing can depend on the previous client's state.
function tool(name, args, expectError = false) {
  const message = {
    jsonrpc: '2.0',
    method: 'tools/call',
    id: 1,
    params: { name, arguments: args },
  };
  const response = JSON.parse(
    command(binary, ['mcp', '--url', origin], directory, JSON.stringify(message) + '\n'),
  );
  assert.ok(response.result, JSON.stringify(response.error));
  const { content, isError } = response.result;
  assert.equal(!!isError, expectError, name + ' ' + content[0].text);
  return expectError ? content[0].text : JSON.parse(content.at(-1).text);
}
async function state(id, status) {
  return until(async () => {
    const task = await (await fetch(origin + '/api/tasks/' + id)).json();
    if (['blocked', 'interrupted', 'paused'].includes(task.status))
      throw Error(task.title + ' ' + task.status + ' ' + task.error);
    return task.status === status && task;
  }, status);
}

const check = `import assert from 'node:assert/strict';
import { liveGroups } from './deck.ts';
const task = { id: 'pending', title: 'Pending change', status: 'queued' };
assert.ok(liveGroups([task],0).some(([, , rows])=>rows.some(t=>t.id===task.id)));
`;
// The deterministic provider writes a regression test in a task worktree.
// Verification invokes the real node executable through Relay's supervised runner.
function fixture(testSource) {
  const fs = require('node:fs');
  const { spawnSync } = require('node:child_process');
  const input = fs.readFileSync(0, 'utf8');
  if (!input.includes('TASK CONTEXT:')) process.exit(0);
  const handoff = {
    summary: 'Reviewed queued work',
    details: 'Run the queued-task regression in the worktree.',
    files: ['deck.ts'],
    evidence: ['Read liveGroups'],
    risks: [],
    findings: [],
    verdict: 'complete',
    options: [
      {
        id: 'a',
        title: 'Exercise the live deck',
        description: 'Add a focused regression.',
        tradeoffs: 'Small test.',
      },
    ],
    recommendedOptionId: 'a',
    recommendationReason: 'Covers a task outside the recent tail.',
    routing: { investigate: 'codex', plan: 'codex', implement: 'codex', review: 'codex' },
    memorySuggestions: [],
  };
  if (input.includes('Investigate the issue') && input.includes('"title":"Cover queued work"')) {
    handoff.memorySuggestions.push({
      scope: 'project',
      repositoryId: 'relay',
      kind: 'preference',
      title: 'Queue coverage',
      content: 'Always exercise a zero-length recent tail.',
      evidence: 'Live deck test',
      expiresAt: '',
    });
  }
  if (input.includes('Implement the approved approach')) {
    if (!input.includes('Always exercise a zero-length recent tail.'))
      throw Error('Missing reviewed project memory');
    fs.writeFileSync('queue.test.mjs', testSource);
    handoff.files.push('queue.test.mjs');
  }
  if (input.includes('SUPERVISED VERIFICATION:')) {
    const helper = JSON.parse(input.slice(input.lastIndexOf('\n') + 1));
    const cwd = fs.realpathSync(process.cwd()),
      command = process.execPath,
      args = ['--test', 'queue.test.mjs'];
    const result = spawnSync(
      helper.executable,
      [...helper.prefix, '--repository', 'relay', '--cwd', cwd, '--', command, ...args],
      { encoding: 'utf8' },
    );
    if (result.stdout) process.stdout.write(result.stdout);
    if (result.status !== 0) throw Error(result.stderr || 'Regression failed');
    handoff.verification = {
      checks: [
        { repositoryId: 'relay', cwd, command, args, code: 0, summary: 'Queue regression passed' },
      ],
      requirements: [
        {
          repositoryId: 'relay',
          source: 'task',
          requirement: 'Cover queued work',
          checkIndices: [0],
        },
      ],
      reuse: [],
    };
  }
  console.log(
    JSON.stringify({
      type: 'item.completed',
      item: { type: 'agent_message', text: JSON.stringify(handoff) },
    }),
  );
}
try {
  command('go', ['build', '-o', binary, './cmd/relay-go'], resolve('../go'));
  await writeFile(
    executable,
    '#!/usr/bin/env node\n(' + fixture.toString() + ')(' + JSON.stringify(check) + ');',
    { mode: 0o700 },
  );
  const repos = [];
  for (const id of ['relay', 'client']) {
    const path = join(directory, id);
    await mkdir(path);
    command('git', ['init', '-q'], path);
    for (const file of ['deck.ts', 'board.ts', 'types.ts'])
      await copyFile(resolve('src', file), join(path, file));
    await writeFile(join(path, 'package.json'), '{"type":"module"}');
    command('git', ['add', '.'], path);
    command('git', ['commit', '-qm', 'test: fixture'], path);
    await writeFile(join(path, 'local.txt'), 'unfinished local work');
    repos.push({ id, path, name: id });
  }
  await start();
  tool('update_config', {
    changes: {
      concurrency: 2,
      repositories: repos,
      harnesses: {
        codex: { command: executable },
        claude: { enabled: false },
        pi: { enabled: false },
      },
    },
  });
  const settings = {
    routing: { investigate: 'codex', plan: 'codex', implement: 'codex', review: 'codex' },
  };
  const create = (title, ids) =>
    tool('create_task', {
      title,
      repositoryIds: ids,
      ticket: 'CASE-31',
      allowDuplicate: true,
      settings,
      ...(ids.length > 1 ? { preset: 'cross-repo' } : {}),
    }).id;
  const first = create('Cover queued work', ['relay']);
  const related = create('Coordinate client support', ['relay', 'client']);
  const unrelated = create('Trace rendering', ['client']);
  for (const taskId of [first, related, unrelated]) tool('start_task', { taskId });
  const [primary, sibling, client] = await Promise.all(
    [first, related, unrelated].map((id) => state(id, 'awaiting_plan')),
  );
  const roots = [
    primary.workspaceRoot,
    ...sibling.repositories.map((r) => r.workspaceRoot),
    client.workspaceRoot,
  ];
  assert.equal(roots.length, 4);
  const checkouts = await Promise.all(roots.map((root) => realpath(root)));
  assert.equal(new Set(checkouts).size, 4);
  for (const { path } of repos) assert.ok(!checkouts.includes(await realpath(path)));
  const brief = (taskId) => tool('task_brief', { taskId });
  const queue = tool('work_queue', {});
  assert.equal(queue.counts.decision, 3);
  assert.ok(queue.overlaps.some((row) => row.shared === 'ticket' && row.count === 3));
  assert.equal(brief(first).memoryCount, 0);
  console.log(
    'Session 1 passed. Three tasks for one ticket reached plan review across four isolated checkouts.',
  );
  await stop();
  await start();
  browser = await chromium.launch({ headless: true, executablePath: process.env.RELAY_CHROME });
  const page = await browser.newPage({ reducedMotion: 'reduce' });
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.goto(origin + '/#memory');
  await page.getByRole('button', { name: 'Review suggestion' }).click();
  await page.getByRole('button', { name: 'Approve memory' }).click();
  await page.getByRole('button', { name: 'Disable', exact: true }).waitFor();
  for (const id of [first, related]) assert.equal(brief(id).memory[0].title, 'Queue coverage');
  assert.equal(brief(unrelated).memoryCount, 0);
  const revision = brief(related).taskRevision;
  tool('send_direction', { taskId: related, message: 'Consider offline mode too.' });
  assert.match(tool('task_brief', { taskId: related, taskRevision: revision }, true), /changed/);
  await page.goto(origin + '/#inbox');
  await page
    .locator('.inbox-card', { hasText: 'Cover queued work' })
    .getByRole('button', { name: 'Approve recommended' })
    .click();
  const reviewed = await state(first, 'awaiting_final');
  const evidence = reviewed.attempts.find((run) => run.stage === 'verify')?.verificationEvidence;
  assert.equal(evidence?.length, 1);
  assert.equal(evidence[0].status, 'complete');
  assert.equal(evidence[0].code, 0);
  assert.deepEqual(evidence[0].args, ['--test', 'queue.test.mjs']);
  assert.equal(await realpath(evidence[0].cwd), checkouts[0]);
  assert.ok(reviewed.verifiedFingerprint);
  assert.equal(reviewed.verifiedFingerprint, reviewed.reviewedFingerprint);
  assert.equal(await readFile(join(reviewed.workspaceRoot, 'queue.test.mjs'), 'utf8'), check);
  console.log(
    'Session 2 passed. Reviewed project context reached only the intended work. The supervised Node regression passed.',
  );
  await page.close();
  await stop();
  await start();
  const review = await browser.newPage();
  review.on('pageerror', (e) => errors.push(e.message));
  await review.goto(origin + '/#inbox');
  await review
    .locator('.inbox-card', { hasText: 'Cover queued work' })
    .getByRole('button', { name: 'Review changes' })
    .click();
  await review
    .getByText(/queue\.test\.mjs/)
    .first()
    .waitFor();
  await review.getByRole('button', { name: 'Accept result', exact: true }).click();
  await state(first, 'completed');
  assert.equal(brief(related).pendingDirectionCount, 1);
  assert.equal(brief(unrelated).status, 'awaiting_plan');
  for (const { path } of repos) {
    assert.equal(await readFile(join(path, 'local.txt'), 'utf8'), 'unfinished local work');
    assert.equal(command('git', ['status', '--porcelain'], path), '?? local.txt\n');
  }
  assert.deepEqual(errors, []);
  console.log(
    'Session 3 passed. Accepted just one result, preserved direction, other tasks and local work.',
  );
} finally {
  await browser?.close();
  await stop();
  await rm(directory, { recursive: true, force: true });
}
