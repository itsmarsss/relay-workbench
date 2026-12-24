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
  if (process.stdin.isTTY && process.argv.includes('--append-system-prompt-file')) {
    const flag = (name) => process.argv[process.argv.indexOf(name) + 1];
    const prompt = fs.readFileSync(flag('--append-system-prompt-file'), 'utf8');
    for (const part of [
      'Follow up with design',
      'Team Blue',
      'Design checklist',
      'example.invalid/review',
      'Waiting on mockups',
    ]) {
      if (!prompt.includes(part)) throw Error('Missing task context ' + part);
    }
    const resumed = process.argv.includes('--resume');
    const mode = resumed ? '--resume' : '--session-id';
    if (!process.argv.includes(mode) || prompt.includes('Trace rendering'))
      throw Error('Invalid launch');
    const client = JSON.parse(flag('--mcp-config')).mcpServers.relay;
    const message = {
      jsonrpc: '2.0',
      method: 'tools/call',
      id: 1,
      params: { name: 'message_agent', arguments: { target: 'relay', message: mode } },
    };
    const reply = spawnSync(client.command, client.args, {
      input: JSON.stringify(message) + '\n',
      encoding: 'utf8',
    });
    if (JSON.parse(reply.stdout).result.isError) throw Error('Agent reply failed');
    fs.writeFileSync(resumed ? 'second.txt' : 'first.txt', flag(mode));
    process.stdin.resume();
    return;
  }
  // The interactive CLI receives a literal opening brief, then reads the
  // person's messages from the PTY without Relay's workflow protocol.
  if (process.stdin.isTTY && process.argv.at(-1)?.includes('Context for this session.')) {
    const opening = process.argv.at(-1);
    if (
      !opening.includes('Release window Thursday') ||
      !opening.includes('Team Blue') ||
      process.argv.includes('--dangerously-bypass-approvals-and-sandbox')
    )
      throw Error('Invalid direct handoff');
    if (fs.existsSync('direct.txt')) {
      if (
        !opening.includes('Review the rollout with design') ||
        opening.includes('Unshared evidence') ||
        opening.includes('Keep this decision local to our launch')
      )
        throw Error('Unexpected content in the new agent brief');
      fs.writeFileSync('resumed.txt', 'selected memory received');
    }
    console.log('Working directly');
    require('node:readline')
      .createInterface({ input: process.stdin })
      .on('line', (line) => {
        fs.writeFileSync('direct.txt', line);
        console.log('Recorded your message');
      });
    return;
  }
  const input = fs.readFileSync(0, 'utf8');
  if (process.argv.includes('--input-format')) {
    console.log(
      JSON.stringify({
        type: 'control_response',
        response: {
          request_id: 'models',
          subtype: 'success',
          response: { models: [{ value: 'fixture-model', displayName: 'Fixture model' }] },
        },
      }),
    );
    return;
  }
  if (process.argv.includes('--print')) {
    const scoped = process.argv.includes('--strict-mcp-config');
    if (!input.includes('Follow up with design') || scoped === input.includes('Trace rendering'))
      throw Error('Unexpected project boundary');
    if (!scoped && !input.includes('--resume')) throw Error('Missing Relay inbox');
    console.log(
      JSON.stringify({
        type: 'result',
        is_error: false,
        result: scoped ? 'Project context received' : 'Workspace context received',
      }),
    );
    return;
  }
  if (!input.includes('TASK CONTEXT:')) process.exit(0);
  const included = input.includes('Release window Thursday');
  if (input.includes('"title":"Trace rendering"') === included)
    throw Error('Management project context crossed a task boundary');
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
  if (
    input.includes('Find out what is true before anyone plans this task') &&
    input.includes('"title":"Cover queued work"')
  ) {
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
  if (input.includes('SUPERVISED CHECKS')) {
    const helper = JSON.parse(input.split('\n').find((line) => line.startsWith('{"arguments":')));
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
  const token = (await (await fetch(origin + '/api/bootstrap')).json()).token;
  const saved = await fetch(origin + '/api/projects', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Relay-Token': token },
    body: JSON.stringify({
      name: 'Live work launch',
      goal: 'Keep busy work visible',
      owner: 'Robin',
      teams: ['Team Blue'],
      people: ['Lee'],
      notes: 'Release window Thursday',
    }),
  });
  assert.ok(saved.ok, await saved.clone().text());
  const project = await saved.json();
  const create = (title, ids, revision) =>
    tool('create_task', {
      title,
      repositoryIds: ids,
      ticket: 'CASE-31',
      allowDuplicate: true,
      ...(revision ? { projectId: project.id, projectRevision: revision } : {}),
      settings,
      ...(ids.length > 1 ? { preset: 'cross-repo' } : {}),
    }).id;
  const first = create('Cover queued work', ['relay'], 1);
  const related = create('Coordinate client support', ['relay', 'client'], 2);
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
  assert.equal(brief(first).projects[0].name, project.name);
  assert.equal(brief(unrelated).projects?.length || 0, 0);
  assert.equal(tool('work_queue', { projectId: project.id }).total, 2);
  assert.equal(tool('list_projects', { query: 'Team Blue' }).projects[0].taskCount, 2);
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
  // A new contributor goes straight from a project to a CLI with no staged run.
  const direct = await browser.newPage({ reducedMotion: 'reduce' });
  direct.setDefaultTimeout(15000);
  direct.on('pageerror', (e) => errors.push(e.message));
  await direct.goto(origin + '/#projects?id=' + project.id);
  await direct.locator('.projects-page').getByRole('button', { name: 'Open board' }).click();
  await direct.locator('.task-card').nth(1).waitFor();
  assert.equal(await direct.locator('.task-card').count(), 2);
  await direct.reload();
  await direct.locator('.task-card').nth(1).waitFor();
  assert.equal(await direct.locator('.task-card').count(), 2);
  await direct.getByRole('link', { name: 'View project' }).click();
  await direct.locator('.projects-page').getByRole('button', { name: 'Direct agent' }).click();
  await direct.getByRole('button', { name: /^Session repository/ }).click();
  await direct.getByRole('option', { name: /^client/ }).click();
  await direct.getByLabel('Session name', { exact: true }).fill('Explore launch options');
  const draftResponse = direct.waitForResponse(
    (r) => r.url().endsWith('/api/tasks') && r.request().method() === 'POST',
  );
  await direct.getByRole('button', { name: 'Choose agent' }).click();
  const draft = await (await draftResponse).json();
  assert.equal(draft.status, 'draft', JSON.stringify(draft.error));
  const dialog = direct.getByRole('dialog', { name: 'New terminal' });
  await dialog.getByRole('checkbox', { name: /Send the task brief/ }).check();
  await dialog.getByRole('button', { name: 'Open terminal' }).click();
  await direct.getByText('You have control', { exact: true }).waitFor({ timeout: 30000 });
  const opened = await state(draft.id, 'draft');
  assert.equal(opened.attempts.length, 0);
  assert.equal(brief(draft.id).projects[0].id, project.id);
  assert.equal(brief(draft.id).directTerminal, 'open');
  assert.deepEqual(brief(draft.id).nextActions, ['task_activity']);
  const occupied = tool('work_queue', { projectId: project.id }).tasks.find(
    (row) => row.id === draft.id,
  );
  assert.equal(occupied.state, 'manual');
  assert.equal(occupied.directTerminal, 'open');
  // Switch away and rejoin the same session without making a second draft.
  await direct.goto(origin + '/#direct?project=' + project.id);
  await direct.getByRole('button', { name: /Explore launch options.*Rejoin terminal/ }).click();
  await direct.getByText('You have control', { exact: true }).waitFor();
  assert.equal(await dialog.count(), 0);
  const cli = direct.getByLabel('Interactive terminal', { exact: true });
  await cli.focus();
  const question = 'Keep this decision local to our launch';
  await direct.keyboard.type(question);
  await direct.keyboard.press('Enter');
  const message = join(opened.workspaceRoot, 'direct.txt');
  await until(
    async () => (await readFile(message, 'utf8').catch(() => '')) === question,
    'direct message',
  );
  await direct.locator('.terminal-panel').getByRole('button', { name: 'Add memory' }).click();
  const editor = direct.getByRole('dialog', { name: 'Add memory' });
  await editor.getByLabel('Title', { exact: true }).fill('Design handoff');
  assert.equal(await editor.getByLabel('Content', { exact: true }).inputValue(), '');
  await editor.getByLabel('Content', { exact: true }).fill('Review the rollout with design');
  await editor.getByLabel('Evidence', { exact: true }).fill('Unshared evidence');
  await editor.getByRole('button', { name: 'Save memory' }).click();
  await editor.waitFor({ state: 'hidden' });
  assert.equal(brief(draft.id).memory[0].title, 'Design handoff');
  assert.ok(!brief(related).memory.some((row) => row.title === 'Design handoff'));
  await direct
    .getByRole('button', { name: /^Close .* terminal$/ })
    .first()
    .click();
  await direct.getByText('No terminals open', { exact: true }).waitFor();
  assert.equal((await state(draft.id, 'draft')).attempts.length, 0);
  assert.equal(brief(draft.id).directTerminal, undefined);
  assert.ok(brief(draft.id).nextActions.includes('start_task'));
  assert.equal(await readFile(message, 'utf8'), question);
  assert.equal(command('git', ['status', '--porcelain'], repos[1].path), '?? local.txt\n');
  await direct.getByRole('button', { name: 'Talk to agent', exact: true }).click();
  await dialog.getByText(/Include approved memories · 0 selected/).click();
  await dialog.getByRole('checkbox', { name: /Design handoff/ }).check();
  await dialog.getByRole('button', { name: 'Open terminal' }).click();
  await until(
    async () =>
      (await readFile(join(opened.workspaceRoot, 'resumed.txt'), 'utf8').catch(() => '')) ===
      'selected memory received',
    'new CLI brief',
  );
  await direct
    .getByRole('button', { name: /^Close .* terminal$/ })
    .first()
    .click();
  await direct.getByText('No terminals open', { exact: true }).waitFor();
  assert.equal((await state(draft.id, 'draft')).attempts.length, 0);
  console.log(
    'Fresh CLI received the selected task memory. Evidence and terminal messages stayed out of its brief.',
  );
  console.log(
    'Direct session passed. The CLI received project context and human input with zero workflow attempts.',
  );
  // Start from a bookmarked board and back out of the chooser without losing the draft.
  await direct.goto(origin + '/#tasks?view=list&project=' + project.id);
  await direct.getByRole('link', { name: 'View project' }).waitFor();
  await direct.getByRole('button', { name: 'New task', exact: true }).first().click();
  const composer = direct.getByRole('dialog', { name: 'New task' });
  await composer.getByRole('button', { name: /^Task project.*Live work launch/ }).waitFor();
  await composer.getByLabel('Title', { exact: true }).fill('Follow up with design');
  await composer.getByRole('checkbox', { name: /^client/ }).uncheck();
  await composer.getByRole('checkbox', { name: /^relay/ }).check();
  const created = direct.waitForResponse(
    (r) => r.url().endsWith('/api/tasks') && r.request().method() === 'POST',
  );
  await composer.getByRole('button', { name: 'Create and chat' }).click();
  const follow = await (await created).json();
  assert.equal(follow.status, 'draft');
  assert.equal(follow.repository.id, 'relay');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await dialog.waitFor({ state: 'hidden' });
  assert.equal(brief(follow.id).projects[0].id, project.id);
  const untouched = await state(follow.id, 'draft');
  assert.equal(untouched.attempts.length, 0);
  assert.ok(!untouched.workspaceRoot);
  console.log('Board session passed. Cancel kept the linked draft without preparing a checkout.');
  tool('update_config', {
    changes: { harnesses: { claude: { command: executable, enabled: true } } },
  });
  tool('message_agent', { target: 'task:' + follow.id, message: 'Waiting on mockups' });
  await direct.reload();
  const notes = direct.getByRole('button', { name: 'Follow up with design notes and links' });
  await notes.click();
  const book = direct.getByRole('dialog', { name: /Notes and links/ });
  await book
    .getByLabel('Markdown notes')
    .fill('**Design checklist** https://example.invalid/design');
  await book.getByLabel('Link to pin').fill('https://example.invalid/review');
  // Follow a link without closing the modal. Each address keeps its own
  // pending draft, including an unfinished link and the original revision.
  await direct.evaluate(() => {
    location.hash = 'projects';
  });
  await book.waitFor({ state: 'hidden' });
  await direct.locator('.topbar-actions .notebook-button').click();
  assert.equal(await book.getByLabel('Markdown notes').inputValue(), '');
  assert.equal(await book.getByLabel('Link to pin').inputValue(), '');
  await direct.keyboard.press('Escape');
  await book.waitFor({ state: 'hidden' });
  await direct.goBack();
  await notes.click();
  assert.match(await book.getByLabel('Markdown notes').inputValue(), /Design checklist/);
  assert.equal(await book.getByLabel('Link to pin').inputValue(), 'https://example.invalid/review');
  await book.getByRole('button', { name: 'Pin link' }).click();
  let release;
  const pending = new Promise((resolve) => {
    release = resolve;
  });
  const hold = async (route) => {
    if (route.request().method() === 'PUT') await pending;
    await route.continue();
  };
  await direct.route('**/api/notebook?*', hold);
  await book.getByRole('button', { name: 'Save notes' }).click();
  try {
    await book.getByText('Saving…', { exact: true }).waitFor();
    assert.ok(await book.getByLabel('Link to pin').isDisabled());
    assert.ok(await book.getByRole('button', { name: 'Unpin', exact: true }).isDisabled());
  } finally {
    release();
  }
  await book.waitFor({ state: 'hidden' });
  await direct.unroute('**/api/notebook?*', hold);
  await notes.click();
  await book.locator('a[href="https://example.invalid/design"]').waitFor();
  await book.locator('a[href="https://example.invalid/review"]').waitFor();
  await book.getByText(/Agent messages · 1/).click();
  await book.getByText('Waiting on mockups').waitFor();
  await direct.keyboard.press('Escape');
  await book.waitFor({ state: 'hidden' });
  let session;
  for (const marker of ['first.txt', 'second.txt']) {
    await direct.getByRole('button', { name: 'Talk to agent', exact: true }).click();
    if (!session) await direct.getByRole('button', { name: 'Open Claude', exact: true }).click();
    await direct.getByText('You have control', { exact: true }).waitFor();
    const current = await state(follow.id, 'draft');
    const id = await until(
      () => readFile(join(current.workspaceRoot, marker), 'utf8').catch(() => ''),
      marker,
    );
    assert.match(id, /^[0-9a-f-]{36}$/);
    if (session) assert.equal(id, session);
    session = id;
    const received = tool('agent_inbox', {}).messages.at(-1);
    assert.equal(received.from, 'task:' + follow.id);
    assert.equal(received.message, marker === 'first.txt' ? '--session-id' : '--resume');
    await direct
      .getByRole('button', { name: /^Close .* terminal$/ })
      .first()
      .click();
    await direct.getByText('No terminals open', { exact: true }).waitFor();
    await direct.reload();
  }
  assert.equal((await state(follow.id, 'draft')).attempts.length, 0);
  console.log('Task agent resumed its conversation, received notes and sent two MCP replies.');
  await direct.goto(origin + '/#projects?id=' + project.id);
  await direct.getByRole('button', { name: 'Project agent', exact: true }).click();
  const chat = direct.getByLabel('Message Relay', { exact: true });
  await chat.fill('Review linked tasks');
  await chat.press('Enter');
  await direct.getByText('Project context received', { exact: true }).first().waitFor();
  await direct.reload();
  await direct.getByText('Project context received', { exact: true }).first().waitFor();
  await direct.goto(origin + '/#relay');
  await chat.fill('Review all projects');
  await chat.press('Enter');
  await direct.getByText('Workspace context received', { exact: true }).first().waitFor();
  assert.equal(await direct.getByText('Project context received', { exact: true }).count(), 0);
  console.log('Project and workspace orchestrators received separate, scoped context.');
  assert.deepEqual(errors, []);
  console.log(
    'Session 3 passed. Accepted just one result, preserved direction, other tasks and local work.',
  );
} finally {
  await browser?.close();
  await stop();
  await rm(directory, { recursive: true, force: true });
}
