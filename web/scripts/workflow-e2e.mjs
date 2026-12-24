import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdtemp, mkdir, readFile, realpath, rm, writeFile } from 'node:fs/promises';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import axe from 'axe-core';
import { chromium } from 'playwright';

const webRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const goRoot = resolve(webRoot, '..', 'go');
const temporary = await mkdtemp(join(tmpdir(), 'relay-react-go-e2e-'));
let server, browser;
let serverOutput = '';
const gitEnv = {
  ...process.env,
  // Keep the interactive fixture independent of the developer's shell and plugins.
  SHELL: '/bin/sh',
  ENV: '/dev/null',
  GIT_CONFIG_GLOBAL: '/dev/null',
  GIT_CONFIG_NOSYSTEM: '1',
  GIT_AUTHOR_NAME: 'Fixture',
  GIT_AUTHOR_EMAIL: 'fixture@example.invalid',
  GIT_COMMITTER_NAME: 'Fixture',
  GIT_COMMITTER_EMAIL: 'fixture@example.invalid',
};
function run(command, args, cwd) {
  const result = spawnSync(command, args, { cwd, env: gitEnv, encoding: 'utf8', timeout: 120000 });
  if (result.status !== 0 || result.error)
    throw new Error(
      `${command} failed: ${result.stderr || result.error?.message || result.stdout}`,
    );
}
async function port() {
  const listener = net.createServer();
  await new Promise((resolve, reject) => {
    listener.once('error', reject);
    listener.listen(0, '127.0.0.1', resolve);
  });
  const value = listener.address().port;
  await new Promise((resolve, reject) =>
    listener.close((error) => (error ? reject(error) : resolve())),
  );
  return value;
}
async function until(fn, label, timeout = 30000) {
  const end = Date.now() + timeout;
  let error;
  while (Date.now() < end) {
    try {
      const value = await fn();
      if (value) return value;
    } catch (failure) {
      error = failure;
    }
    if (server?.exitCode !== null) throw new Error(`Preview exited: ${serverOutput}`);
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`Timed out waiting for ${label}: ${error?.message || serverOutput}`);
}
try {
  const repo = join(temporary, 'repo'),
    binary = join(temporary, 'relay-go');
  await mkdir(repo);
  run('git', ['init', '-q'], repo);
  await writeFile(join(repo, 'source.txt'), 'base\n');
  run('git', ['add', 'source.txt'], repo);
  run('git', ['commit', '-q', '-m', 'test: fixture'], repo);
  await writeFile(join(repo, 'source.txt'), 'local work stays here\n');
  run('go', ['build', '-o', binary, './cmd/relay-go'], goRoot);
  const agent = join(temporary, 'fake-agent'),
    marker = join(temporary, 'started'),
    failedOnce = join(temporary, 'failed-once'),
    debugMarker = join(temporary, 'debugged'),
    decisionRelease = join(temporary, 'decision-release');
  const issueProvider = join(temporary, 'issue-provider');
  const importedIssue = {
    title: 'Imported title',
    body: 'Imported issue body',
    url: 'https://example.test/issues/42',
    author: { login: 'reporter' },
    comments: [{ body: 'Full discussion context', author: { login: 'reviewer' } }],
  };
  await writeFile(
    issueProvider,
    `#!/usr/bin/env node\nrequire('node:child_process').spawnSync('/bin/sleep', ['0.2']);\nprocess.stdout.write(${JSON.stringify(JSON.stringify(importedIssue))});\n`,
    { mode: 0o700 },
  );
  const handoff = {
    memorySuggestions: [],
    summary: 'Fixture investigation complete',
    details: 'Reviewed the fixture.',
    files: ['source.txt'],
    evidence: ['Inspected fixture'],
    risks: [],
    options: [
      {
        id: 'a',
        title: 'Small change',
        description: 'Change the affected behavior.',
        tradeoffs: 'A focused change.',
      },
    ],
    recommendedOptionId: 'a',
    recommendationReason: 'It is the simplest complete option.',
    findings: [],
    verdict: 'complete',
    routing: { investigate: 'codex', plan: 'codex', implement: 'codex', review: 'codex' },
  };
  const agentProgram = `#!/usr/bin/env node
const fs = require('node:fs');
const { spawnSync } = require('node:child_process');
const prompt = fs.readFileSync(0, 'utf8');
const handoff = ${JSON.stringify(handoff)};
const debugging = prompt.includes('You are a debugger.');
if (prompt.includes('You are the follow-up agent for a task')) { handoff.followUpAction = 'complete'; handoff.summary = 'Follow-up answered from retained workspace'; }
const diagnosis = prompt.includes('"title":"Needs diagnosis"');
const decision = prompt.includes('"title":"Needs decision"');
if (debugging && (diagnosis || decision)) spawnSync('/bin/sleep', ['1']);
if (diagnosis && !debugging && !fs.existsSync(process.env.RELAY_E2E_DEBUG_MARKER)) {
  fs.writeFileSync(process.env.RELAY_E2E_DEBUG_MARKER, 'blocked');
  handoff.verdict = 'blocked'; handoff.summary = 'Specialist could not resolve the blocker';
}
if (decision && !fs.existsSync(process.env.RELAY_E2E_DECISION_RELEASE)) {
  handoff.verdict = 'blocked'; handoff.summary = 'A decision is required';
}
if (debugging && diagnosis) handoff.summary = 'Debugger identified a workable path';
const blip = process.env.RELAY_E2E_MARKER + '.blip';
if (prompt.includes('"title":"Provider blip"') && !fs.existsSync(blip)) {
  fs.writeFileSync(blip, 'failed');
  process.stderr.write('Error: stream disconnected before completion: 529 Overloaded\\n');
  process.exit(3);
}
if (prompt.includes('"title":"Malformed reply"') && prompt.includes('Find out what is true before anyone plans this task')) {
  console.log(JSON.stringify({ type: 'item.completed', item: { type: 'agent_message', text: 'I looked into it and everything is fine.' } }));
  process.exit(0);
}
if (prompt.includes('Implement the approved approach')) fs.writeFileSync('source.txt', fs.existsSync(process.env.RELAY_E2E_MARKER + '.rework') ? 'implemented\\nreview feedback addressed\\n' : 'implemented\\n');
if (prompt.includes('SUPERVISED CHECKS')) {
  const helper = JSON.parse(prompt.split('\\n').find((line) => line.startsWith('{"arguments":')));
  const cwd = fs.realpathSync(process.cwd());
  const command = process.execPath;
  const repair = prompt.includes('"title":"Repair loop"');
  const persistent = prompt.includes('"title":"Persistent failure"');
  const failing = persistent || (repair && !fs.existsSync(process.env.RELAY_E2E_FAILED_ONCE));
  if (failing && repair) fs.writeFileSync(process.env.RELAY_E2E_FAILED_ONCE, 'failed');
  const args = ['-e', failing ? 'process.exit(7)' : 'console.log("checked the changed surface")'];
  const check = spawnSync(helper.executable, [...helper.prefix, '--repository', 'fixture', '--cwd', cwd, '--', command, ...args], { encoding: 'utf8' });
  if (check.stdout) process.stdout.write(check.stdout);
  if (check.stderr) process.stderr.write(check.stderr);
  if (check.status !== (failing ? 7 : 0)) process.exit(check.status || 1);
  handoff.verification = { checks: [{ repositoryId: 'fixture', cwd, command, args, code: check.status, summary: failing ? 'Focused check failed' : 'Focused check passed' }], requirements: [{ repositoryId: 'fixture', source: 'fixture instructions', requirement: 'Check changed behavior', checkIndices: [0] }], reuse: [] };
}
console.log(JSON.stringify({ type: 'item.started', item: { type: 'command_execution', command: "inspect __init__.py --glob '*[test]*'" } }));
console.log(JSON.stringify({ type: 'item.completed', item: { type: 'agent_message', text: JSON.stringify(handoff) } }));
`;
  await writeFile(agent, agentProgram, { mode: 0o700 });
  const listenPort = await port(),
    base = `http://127.0.0.1:${listenPort}`;
  function startServer() {
    server = spawn(
      binary,
      [
        '--data-dir',
        join(temporary, 'state'),
        '--web-dir',
        join(webRoot, 'dist'),
        '--port',
        String(listenPort),
      ],
      {
        cwd: goRoot,
        env: {
          ...gitEnv,
          RELAY_E2E_MARKER: marker,
          RELAY_E2E_FAILED_ONCE: failedOnce,
          RELAY_E2E_DEBUG_MARKER: debugMarker,
          RELAY_E2E_DECISION_RELEASE: decisionRelease,
        },
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    );
    server.stdout.on('data', (value) => {
      serverOutput += value;
    });
    server.stderr.on('data', (value) => {
      serverOutput += value;
    });
  }
  startServer();
  await until(async () => (await fetch(`${base}/api/health`)).ok, 'preview server');
  const bootstrap = await (await fetch(`${base}/api/bootstrap`)).json();
  assert.equal(bootstrap.workflowPreview, true);
  assert.equal(bootstrap.implementationPreview, true);
  assert.equal(bootstrap.debugRecoveryPreview, true);
  assert.equal(bootstrap.issueImportPreview, true);
  const headers = { 'Content-Type': 'application/json', 'X-Relay-Token': bootstrap.token };
  const storage = await (await fetch(`${base}/api/storage/pressure`)).json();
  const storageSave = await fetch(`${base}/api/storage/policy`, {
    method: 'PUT',
    headers: { ...headers, 'If-Match': storage.revision },
    body: JSON.stringify({
      ...storage.policy,
      warningPercent: 0,
      criticalPercent: 0,
      warningBytes: 4 * 1024 ** 3,
      criticalBytes: 2 * 1024 ** 3,
    }),
  });
  assert.equal(storageSave.status, 200, await storageSave.text());
  const config = bootstrap.config;
  config.harnesses.codex.command = agent;
  config.harnesses.claude.enabled = false;
  config.harnesses.pi.enabled = false;
  config.repositories = [
    {
      id: 'fixture',
      name: 'Fixture',
      path: repo,
      cwd: '.',
      strategy: 'worktree',
      verificationMode: 'agent',
      checks: [],
      setup: [{ command: '/bin/sh', args: ['-c', 'printf setup > setup.txt'] }],
      instructions: '',
      issueCommand: { command: issueProvider, args: ['{ticket}'] },
    },
  ];
  let response = await fetch(`${base}/api/config`, {
    method: 'PUT',
    headers: { ...headers, 'If-Match': bootstrap.configRevision },
    body: JSON.stringify(config),
  });
  assert.equal(response.status, 200, await response.text());
  async function draft(title) {
    const result = await fetch(`${base}/api/tasks`, {
      method: 'POST',
      headers,
      body: JSON.stringify({
        title,
        repositoryId: 'fixture',
        routing: { investigate: 'codex', plan: 'codex', implement: 'codex', review: 'codex' },
      }),
    });
    assert.equal(result.status, 201, await result.clone().text());
    return result.json();
  }
  const first = await draft('Preview workflow');
  browser = await chromium.launch({
    headless: true,
    ...(process.env.RELAY_CHROME ? { executablePath: process.env.RELAY_CHROME } : {}),
  });
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await page.goto(`${base}/#tasks`);
  await page.getByRole('button', { name: 'New task', exact: true }).click();
  const composer = page.getByRole('dialog', { name: 'New task' });
  await composer.getByLabel('Title', { exact: true }).fill('Keep my title');
  await composer.getByLabel('Description', { exact: true }).fill('Keep my note');
  await composer.getByLabel('Issue link or reference').fill('42');
  await composer.getByRole('checkbox', { name: /Fixture/ }).check();
  await composer.getByRole('button', { name: 'Import issue context' }).click();
  await until(
    async () =>
      (await composer.getByLabel('Description', { exact: true }).inputValue()).includes(
        'Full discussion context',
      ),
    'issue context import',
  );
  const importedDescription = await composer
    .getByLabel('Description', { exact: true })
    .inputValue();
  assert.ok(
    importedDescription.includes('Keep my note') &&
      importedDescription.includes('Filed by: **reporter**'),
  );
  assert.equal(await composer.getByLabel('Title', { exact: true }).inputValue(), 'Keep my title');
  await composer.getByRole('button', { name: 'Import issue context' }).click();
  await composer.getByRole('button', { name: 'Importing…' }).waitFor();
  await composer.getByRole('button', { name: 'Import issue context' }).waitFor();
  assert.equal(
    await composer.getByLabel('Description', { exact: true }).inputValue(),
    importedDescription,
  );
  await composer.getByLabel('Attach images', { exact: true }).setInputFiles({
    name: 'fixture.png',
    mimeType: 'image/png',
    buffer: Buffer.from(
      'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jR1sAAAAASUVORK5CYII=',
      'base64',
    ),
  });
  await until(
    async () =>
      (await composer.getByLabel('Description', { exact: true }).inputValue()).includes(
        '/api/attachments/',
      ),
    'image upload',
  );
  await composer.getByRole('button', { name: 'Preview', exact: true }).click();
  await composer.getByRole('button', { name: 'Enlarge image: fixture.png' }).click();
  await page.getByRole('dialog', { name: 'fixture.png', exact: true }).press('Escape');
  await page.getByRole('dialog', { name: 'fixture.png', exact: true }).waitFor({ state: 'hidden' });
  assert.ok(await composer.isVisible(), 'Closing an image preserves the unsaved task dialog');
  await composer.getByRole('button', { name: 'Enlarge image: fixture.png' }).click();
  await page
    .getByRole('dialog', { name: 'fixture.png', exact: true })
    .getByRole('button', { name: 'Close dialog' })
    .click();
  await composer.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.goto(`${base}/#task/${first.id}/overview`);
  await page.getByRole('button', { name: 'Start investigation' }).click();
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
  assert.equal(await page.getByRole('heading', { name: /Small change/ }).count(), 1);
  assert.equal(await page.getByText('Recommended', { exact: true }).count(), 1);
  response = await fetch(`${base}/api/tasks/${first.id}/approve-plan`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ optionId: 'a' }),
  });
  assert.equal(response.status, 403, 'approval must require the local session token');
  const firstTask = await (await fetch(`${base}/api/tasks/${first.id}`)).json();
  const planAttempt = firstTask.attempts.findLast((attempt) => attempt.stage === 'plan');
  response = await fetch(`${base}/api/tasks/${first.id}/approve-plan`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      optionId: 'a',
      planAttemptId: planAttempt.id,
      taskRevision: firstTask.taskRevision,
      automation: true,
    }),
  });
  assert.equal(response.status, 400, 'approval cannot inject automation authority');
  assert.equal(firstTask.status, 'awaiting_plan');
  assert.equal(firstTask.approvals.length, 0);
  assert.equal(await readFile(join(repo, 'source.txt'), 'utf8'), 'local work stays here\n');

  assert.ok(
    (await realpath(firstTask.workspaceRoot)).startsWith(await realpath(join(temporary, 'state'))),
  );
  await page.getByRole('button', { name: 'Activity', exact: true }).click();
  const activity = page.getByLabel('Task activity', { exact: true });
  await activity
    .getByText('Fixture investigation complete', { exact: true })
    .first()
    .waitFor({ timeout: 10000 });
  const validatedHandoffs = firstTask.attempts.filter((attempt) => attempt.handoff).length;
  assert.equal(
    await activity.getByText('Fixture investigation complete', { exact: true }).count(),
    validatedHandoffs,
    'Each provider result must appear once after its handoff is saved',
  );
  // Runs of tool calls are folded into one timeline item.
  for (const group of await activity.locator('details.activity-tools > summary').all())
    await group.click();
  await activity
    .getByText("Running: inspect __init__.py --glob '*[test]*'", { exact: true })
    .first()
    .waitFor();

  await page
    .getByRole('navigation', { name: 'Task views', exact: true })
    .getByRole('button', { name: 'Overview', exact: true })
    .click();
  await page.getByRole('radio', { name: 'Select Small change' }).check();
  await page.getByRole('button', { name: 'Approve approach' }).click();
  await page.getByRole('heading', { name: 'Ready for your review' }).waitFor({ timeout: 45000 });
  await page.getByRole('button', { name: 'View changes' }).click();
  await page
    .locator('.diff-code .addition')
    .filter({ hasText: '+implemented' })
    .waitFor({ timeout: 10000 });
  const reviewed = await (await fetch(`${base}/api/tasks/${first.id}`)).json();
  assert.equal(reviewed.status, 'awaiting_final');
  assert.ok(reviewed.verifiedFingerprint);
  assert.equal(reviewed.reviewedFingerprint, reviewed.verifiedFingerprint);
  assert.ok(
    reviewed.attempts.some((run) => run.stage === 'verify' && run.verificationEvidence?.length),
  );
  await page.getByRole('button', { name: 'Comment on source.txt:1', exact: true }).last().click();
  const commentDialog = page.getByRole('dialog', { name: 'Comment on source.txt:1', exact: true });
  await commentDialog
    .getByLabel('Review comment', { exact: true })
    .fill('Please confirm this changed behavior.');
  const commentPosted = page.waitForResponse(
    (r) => r.url().endsWith('/review-comment') && r.request().method() === 'POST',
  );
  await commentDialog.getByRole('button', { name: 'Add comment', exact: true }).click();
  const commentResult = await commentPosted;
  if (!commentResult.ok()) throw Error('Review comment failed: ' + (await commentResult.text()));
  await page
    .locator('.review-comment')
    .getByRole('button', { name: 'Resolve', exact: true })
    .click();
  await page
    .locator('.review-comment')
    .getByRole('button', { name: 'Reopen', exact: true })
    .waitFor();
  const acceptance = page.waitForResponse(
    (r) => r.url() === `${base}/api/tasks/${first.id}/accept` && r.request().method() === 'POST',
  );
  await page.getByRole('button', { name: 'Accept result' }).click();
  const accepted = await (await acceptance).json();
  const retained = await (await fetch(`${base}/api/tasks/${first.id}`)).json();
  assert.equal(retained.status, 'completed');
  assert.equal(accepted.taskRevision, retained.taskRevision, 'Ready for immediate follow-up');
  assert.notEqual(accepted.taskRevision, reviewed.taskRevision);
  assert.equal(await readFile(join(repo, 'source.txt'), 'utf8'), 'local work stays here\n');

  await page
    .getByRole('navigation', { name: 'Task views', exact: true })
    .getByRole('button', { name: 'Overview', exact: true })
    .click();
  await page.getByLabel('Agent direction', { exact: true }).fill('Explain the changed behavior.');
  await page.getByRole('button', { name: 'Run agent', exact: true }).click();
  const followed = await until(async () => {
    const value = await (await fetch(`${base}/api/tasks/${first.id}`)).json();
    return value.deliveryRuns?.some((run) => run.stage === 'followup' && run.status === 'complete')
      ? value
      : null;
  }, 'follow-up completion');
  assert.equal(followed.status, 'completed');
  assert.equal(followed.reviewedFingerprint, reviewed.reviewedFingerprint);

  await writeFile(agent, `#!/bin/sh\ntouch "$RELAY_E2E_MARKER"\nsleep 30\n`, {
    mode: 0o700,
  });
  const second = await draft('Pause and resume');
  await page.goto(`${base}/#task/${second.id}/overview`);
  await page.getByRole('button', { name: 'Start investigation' }).click();
  await until(async () => {
    try {
      await readFile(marker);
      return true;
    } catch {
      return false;
    }
  }, 'agent start');

  // Steer the running agent through the real endpoints: a standing direction for now, a brief it
  // writes meanwhile, ending the direction, then stopping the run to redirect it.
  const read = async (path) => (await fetch(`${base}/api/tasks/${second.id}${path}`)).json();
  const steer = page.getByRole('region', { name: 'Steer the agent' });
  await page.getByLabel('Agent direction', { exact: true }).fill('Keep the public names.');
  await steer.getByRole('radio', { name: 'Now', exact: true }).check();
  await steer.getByRole('checkbox', { name: 'Keep for all later runs' }).check();
  await steer.getByRole('button', { name: 'Send', exact: true }).click();
  await steer
    .getByText('The agent gets it after its current step.', { exact: false })
    .last()
    .waitFor();
  const [direction] = (await read('/brief')).directions;
  assert.equal(direction.when, 'now');
  assert.equal(direction.standing, true);
  assert.equal(direction.state, 'queued', 'Sent is not shown');
  const written = await fetch(`${base}/api/tasks/${second.id}/brief`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      state: 'Reading the parser.',
      next: 'Reproduce the failure.',
      facts: [{ text: 'The parser is generated.', evidence: 'source.txt:1' }],
    }),
  });
  assert.equal(written.status, 200, await written.text());
  const standing = page.getByRole('region', { name: 'Where it stands' });
  await standing.getByText('Reading the parser.', { exact: true }).waitFor();
  await standing.getByText('source.txt:1', { exact: true }).waitFor();
  await steer.getByRole('button', { name: 'End direction 1', exact: true }).click();
  await steer.getByText('Ended', { exact: true }).waitFor();
  const stoppedRun = (await read('')).attempts.at(-1).id;
  await page.getByLabel('Agent direction', { exact: true }).fill('Look at the tests first.');
  await steer.getByRole('radio', { name: 'Stop and redirect', exact: true }).check();
  const redirect = page.waitForResponse((r) => r.url().endsWith('/redirect'));
  await steer.getByRole('button', { name: 'Stop and redirect', exact: true }).click();
  assert.equal((await redirect).status(), 202);
  const redirected = await until(async () => {
    const value = await read('');
    return value.attempts.at(-1).id !== stoppedRun && value.status === 'running' ? value : null;
  }, 'redirected run');
  assert.notEqual(redirected.attempts.find((run) => run.id === stoppedRun).status, 'complete');
  await steer.getByText('Shown to the agent, no answer yet', { exact: true }).waitFor();
  // Catch-up reads the same brief and never calls a running task unanswered.
  const caught = await (await fetch(`${base}/api/catch-up`, { headers })).json();
  const steered = caught.groups.flatMap((g) => g.items.map((item) => ({ ...item, group: g.id })));
  const caughtUp = steered.find((item) => item.taskId === second.id);
  assert.equal(caughtUp.state, 'Reading the parser.');
  assert.equal(caughtUp.group, 'working', 'A run the person stopped is neither news nor a failure');

  await page.getByRole('button', { name: 'Pause', exact: true }).click();
  await page.getByRole('button', { name: 'Resume', exact: true }).waitFor({ timeout: 15000 });
  const paused = await (await fetch(`${base}/api/tasks/${second.id}`)).json();
  assert.equal(paused.status, 'paused');
  await writeFile(join(paused.workspaceRoot, 'setup.txt'), 'preserve changes');
  await writeFile(agent, agentProgram, { mode: 0o700 });
  await page.getByRole('button', { name: 'Resume', exact: true }).click();
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
  const resumed = await (await fetch(`${base}/api/tasks/${second.id}`)).json();
  assert.equal(resumed.workspaceRoot, paused.workspaceRoot);
  assert.equal(
    await readFile(join(resumed.workspaceRoot, 'setup.txt'), 'utf8'),
    'preserve changes',
  );

  // Take over from the browser, type into the PTY, then return control.
  await page.getByRole('button', { name: 'Terminal', exact: true }).click();
  // An interrupted stream must visibly disconnect, then reconnect to the same
  // session. Refreshing the snapshot alone must not leave the old viewer mounted.
  await page.route(
    `**/api/tasks/${second.id}/terminal-stream?*`,
    async (route) => {
      await route.fulfill({
        contentType: 'text/event-stream',
        body: `data: ${JSON.stringify({ type: 'snapshot', cols: 120, rows: 30, data: '' })}\n\n`,
      });
    },
    { times: 1 },
  );
  await page.getByRole('button', { name: 'New terminal', exact: true }).click();
  const terminalDialog = page.getByRole('dialog', { name: 'New terminal' });
  await terminalDialog.getByRole('button', { name: /^How: / }).click();
  await page.getByRole('option', { name: /^Take control/ }).click();
  await terminalDialog.getByRole('button', { name: 'Open terminal' }).click();
  await page
    .getByText('Terminal disconnected. Reconnect to resume.', { exact: true })
    .waitFor({ timeout: 15000 });
  let reopened = 0;
  const countStreams = (request) => {
    if (request.url().includes(`/api/tasks/${second.id}/terminal-stream?`)) reopened++;
  };
  page.on('request', countStreams);
  await page.getByRole('button', { name: 'Reconnect', exact: true }).click();
  await page.getByText('You have control', { exact: true }).waitFor({ timeout: 15000 });
  assert.equal(reopened, 1, 'Reconnect must open exactly one new stream');
  page.off('request', countStreams);
  await page.getByLabel('Interactive terminal', { exact: true }).focus();
  await page.keyboard.type('printf terminal-ok > manual.txt');
  await page.keyboard.press('Enter');
  await until(async () => {
    try {
      return (await readFile(join(resumed.workspaceRoot, 'manual.txt'), 'utf8')) === 'terminal-ok';
    } catch {
      return false;
    }
  }, 'browser terminal input');
  // The terminal is sized to the room it has: no row or column hangs past its card.
  await until(
    () =>
      page.evaluate(() => {
        const host = document.querySelector('.live-terminal-screen').getBoundingClientRect(),
          rows = document
            .querySelector('.live-terminal-screen .xterm-screen')
            .getBoundingClientRect();
        return (
          rows.height > 100 &&
          rows.bottom <= host.bottom + 0.5 &&
          rows.right <= host.right + 0.5 &&
          host.bottom - rows.bottom < 40 &&
          // and the card ends inside the window, so the last row needs no page scrolling
          host.bottom <= innerHeight
        );
      }),
    'terminal rows fit their card',
  );
  // Escape belongs to the program in the terminal, not to the page.
  assert.equal(
    await page.evaluate(() => document.activeElement?.getAttribute('aria-label')),
    'Interactive terminal',
    'Resizing leaves focus on the live terminal',
  );
  await page.keyboard.type('cat -v > escape.txt');
  await page.keyboard.press('Enter');
  // Only once cat is reading (its output file is open) does Escape go to it; before that the
  // shell's own line editor would take it.
  await until(async () => {
    try {
      await readFile(join(resumed.workspaceRoot, 'escape.txt'));
      return true;
    } catch {
      return false;
    }
  }, 'cat is running');
  const sizes = [];
  const recordResize = (request) => {
    if (!request.url().endsWith('/terminal-input')) return;
    const body = request.postDataJSON();
    if (body?.type === 'resize') sizes.push([body.cols, body.rows]);
  };
  page.on('request', recordResize);
  await new Promise((resolve) => setTimeout(resolve, 300));
  page.off('request', recordResize);
  assert.ok(sizes.length <= 1, 'An idle terminal repeatedly resized: ' + JSON.stringify(sizes));
  await page.keyboard.press('Escape');
  await page.keyboard.press('Enter');
  await page.keyboard.press('Control+d');
  await until(async () => {
    try {
      return (await readFile(join(resumed.workspaceRoot, 'escape.txt'), 'utf8')) === '^[\n';
    } catch {
      return false;
    }
  }, 'Escape reaches the terminal');
  assert.equal(
    await page.evaluate(() => document.activeElement?.getAttribute('aria-label')),
    'Interactive terminal',
    'Escape leaves focus in the terminal',
  );
  await page.keyboard.press('Control+k');
  assert.equal(
    await page.locator('dialog[open]').count(),
    0,
    'The terminal keeps its line editing shortcuts',
  );
  // A second terminal opens beside the first, takes the typing, and closes on its own tab.
  const tabs = page.getByRole('tablist', { name: 'Terminals' }).getByRole('tab');
  assert.equal(await tabs.count(), 1);
  await page.getByRole('button', { name: 'New terminal', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'New terminal' })
    .getByRole('button', { name: 'Open terminal' })
    .click();
  await until(async () => (await tabs.count()) === 2, 'second terminal tab');
  assert.equal(await tabs.nth(1).getAttribute('aria-selected'), 'true');
  await page.getByLabel('Interactive terminal', { exact: true }).focus();
  await page.keyboard.type('printf second-ok > second.txt');
  await page.keyboard.press('Enter');
  await until(async () => {
    try {
      return (await readFile(join(resumed.workspaceRoot, 'second.txt'), 'utf8')) === 'second-ok';
    } catch {
      return false;
    }
  }, 'second terminal input');
  await tabs.nth(0).click();
  await until(
    async () => (await tabs.nth(0).getAttribute('aria-selected')) === 'true',
    'first terminal chosen',
  );
  await page.getByRole('button', { name: 'Close Shell terminal', exact: true }).click();
  await until(async () => (await tabs.count()) === 1, 'second terminal closed');
  // Closing the last terminal ends the session but keeps control, and another can be opened.
  await page.getByRole('button', { name: 'Close Shell terminal', exact: true }).click();
  await page.getByText('No terminals open', { exact: true }).waitFor({ timeout: 20000 });
  assert.equal((await (await fetch(`${base}/api/tasks/${second.id}`)).json()).status, 'manual');
  // Hold task refreshes after reopening. Return control must use the revision
  // from the takeover response even if no background GET has finished yet.
  const detailPath = `**/api/tasks/${second.id}`;
  const detailReady = Promise.withResolvers();
  let reopening = false;
  const waitingDetails = [];
  const holdDetail = (route) => {
    if (!reopening || route.request().method() !== 'GET') return route.continue();
    const pending = detailReady.promise.then(() => route.continue());
    waitingDetails.push(pending);
    return pending;
  };
  const watchReopen = (request) => {
    if (request.url().endsWith('/takeover') && request.method() === 'POST') reopening = true;
  };
  page.on('request', watchReopen);
  await page.route(detailPath, holdDetail);
  try {
    await page.getByRole('button', { name: 'New terminal', exact: true }).click();
    await page
      .getByRole('dialog', { name: 'New terminal' })
      .getByRole('button', { name: 'Open terminal' })
      .click();
    await until(async () => (await tabs.count()) === 1, 'terminal reopened');
    await page.getByRole('button', { name: 'Close Shell terminal', exact: true }).click();
    await page.getByText('No terminals open', { exact: true }).waitFor({ timeout: 20000 });
    const handBack = page.waitForResponse(
      (r) => r.url().endsWith('/return-control') && r.request().method() === 'POST',
    );
    // The banner offers it too; the task needs no open terminal to be handed back.
    await page
      .getByRole('region', { name: 'Current status', exact: true })
      .getByRole('button', { name: 'Return control', exact: true })
      .click();
    const handBackResponse = await handBack;
    assert.equal(handBackResponse.status(), 200, await handBackResponse.text());
    assert.match((await handBackResponse.json()).taskRevision, /^[a-f0-9]{64}$/);
  } finally {
    page.off('request', watchReopen);
    reopening = false;
    detailReady.resolve();
    await Promise.all(waitingDetails);
    await page.unroute(detailPath, holdDetail);
  }
  await until(
    async () =>
      (await (await fetch(`${base}/api/tasks/${second.id}`)).json()).status === 'awaiting_plan',
    'manual release',
  );
  // Control was taken at the plan gate with no approach approved, so it comes back to that
  // same decision, plan intact, instead of rerunning investigation.
  const returned = await (await fetch(`${base}/api/tasks/${second.id}`)).json();
  assert.equal(returned.stage, resumed.stage);
  assert.equal(returned.attempts.length, resumed.attempts.length);
  assert.equal(await readFile(join(resumed.workspaceRoot, 'manual.txt'), 'utf8'), 'terminal-ok');

  // Your own terminal beside a task waiting at its plan gate: the task keeps its state and no stage starts while
  // it is open. Force a slow first snapshot while a user starts typing immediately.
  const ready = Promise.withResolvers();
  let delayed = false;
  await page.route(
    `**/api/tasks/${second.id}/terminal-stream?*`,
    async (route) => {
      delayed = true;
      await ready.promise;
      await route.continue();
    },
    { times: 1 },
  );
  await page.getByRole('button', { name: 'New terminal', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'New terminal' })
    .getByRole('button', { name: 'Open terminal' })
    .click();
  await page
    .getByText('Relay runs no stage on this task while it is open', { exact: false })
    .waitFor({ timeout: 20000 });
  await until(async () => (await tabs.count()) === 1, 'agent terminal opened');
  await page.getByLabel('Interactive terminal', { exact: true }).focus();
  await until(() => delayed, 'delayed terminal stream');
  await page.keyboard.type('printf agent-ok > agent.txt');
  await page.keyboard.press('Enter');
  ready.resolve();
  await until(async () => {
    try {
      return (await readFile(join(resumed.workspaceRoot, 'agent.txt'), 'utf8')) === 'agent-ok';
    } catch {
      return false;
    }
  }, 'agent terminal input');
  const beside = await (await fetch(`${base}/api/tasks/${second.id}`)).json();
  assert.equal(beside.status, 'awaiting_plan');
  const refused = await fetch(`${base}/api/tasks/${second.id}/resume`, {
    method: 'POST',
    headers,
    body: '{}',
  });
  assert.notEqual(refused.status, 202, 'a stage started under an open agent terminal');
  await page.getByRole('button', { name: 'Close Shell terminal', exact: true }).click();
  await page.getByText('No terminals open', { exact: true }).waitFor({ timeout: 20000 });
  async function approveTask(title) {
    const created = await draft(title);
    await page.goto(`${base}/#task/${created.id}/overview`);
    await page.getByRole('button', { name: 'Start investigation' }).click();
    await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
    await page.getByRole('radio', { name: 'Select Small change' }).check();
    await page.getByRole('button', { name: 'Approve approach' }).click();
    return created.id;
  }
  const repairID = await approveTask('Repair loop');
  await page.getByRole('heading', { name: 'Ready for your review' }).waitFor({ timeout: 45000 });
  const repaired = await (await fetch(`${base}/api/tasks/${repairID}`)).json();
  assert.equal(repaired.round, 1);
  assert.equal(repaired.attempts.filter((attempt) => attempt.stage === 'implement').length, 2);
  assert.equal(repaired.attempts.filter((attempt) => attempt.stage === 'verify').length, 2);
  assert.equal(
    repaired.attempts.some((attempt) => attempt.role === 'debug'),
    false,
  );

  const failingID = await approveTask('Persistent failure');
  const blocked = await until(
    async () => {
      const task = await (await fetch(`${base}/api/tasks/${failingID}`)).json();
      return task.status === 'blocked' ? task : null;
    },
    'bounded repair',
    45000,
  );
  assert.match(blocked.error, /Repair limit reached/);
  assert.equal(blocked.round, 4);
  assert.equal(blocked.attempts.filter((attempt) => attempt.stage === 'verify').length, 4);
  assert.equal(
    blocked.attempts.some((attempt) => attempt.role === 'debug'),
    false,
  );
  // The repair limit is a decision, not a dead end: the failed check can be waived with a reason.
  assert.equal(blocked.blockerDecision?.kind, 'repair_limit');
  await page.goto(`${base}/#task/${failingID}/overview`);
  const limitCard = page.getByRole('region', { name: 'Blocker decision', exact: true });
  await limitCard.getByRole('heading', { name: 'Repair rounds used up' }).waitFor();
  const waive = limitCard.getByRole('button', { name: 'Waive as environmental', exact: true });
  assert.equal(await waive.isDisabled(), true, 'a waiver needs a reason');
  await limitCard
    .getByLabel('Direction (to mark a failed check environmental, say why)')
    .fill('It fails on main too; the fixture check always exits 7.');
  await waive.click();
  await page.getByRole('heading', { name: 'Ready for your review' }).waitFor({ timeout: 45000 });
  await page
    .getByText('Waived as environmental: It fails on main too; the fixture check always exits 7.')
    .waitFor();
  assert.equal(
    await page.locator('.result-evidence .gate', { hasText: 'Verified · current files' }).count(),
    0,
    'a waived check is not shown as verified',
  );
  const waived = await (await fetch(`${base}/api/tasks/${failingID}`)).json();
  assert.ok(waived.approvals.some((approval) => approval.type === 'verification_waiver'));
  // Once the review job has wound down, deciding again says there is nothing to decide.
  await until(async () => {
    const again = await fetch(`${base}/api/tasks/${failingID}/resolve-blocker`, {
      method: 'POST',
      headers,
      body: JSON.stringify({
        taskRevision: waived.taskRevision,
        decisionId: blocked.blockerDecision.id,
        resolution: 'environmental',
        note: 'It fails on main too, again.',
      }),
    });
    assert.equal(again.status, 409);
    return /no open decision/.test((await again.json()).error);
  }, 'no open decision');

  // A provider failure is retried with backoff and recorded; the work goes on by itself.
  const flaky = await draft('Provider blip');
  await page.goto(`${base}/#task/${flaky.id}/overview`);
  await page.getByRole('button', { name: 'Start investigation' }).click();
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 60000 });
  const retried = await (await fetch(`${base}/api/tasks/${flaky.id}`)).json();
  assert.equal(retried.attempts[0].status, 'failed');
  assert.match(retried.attempts[0].error, /529 Overloaded/);
  assert.equal(retried.attempts[1].stage, 'investigate');
  const flakyEvents = await (await fetch(`${base}/api/tasks/${flaky.id}/events?limit=200`)).json();
  assert.ok(
    flakyEvents.some((event) => event.type === 'recovery' && /retrying in/.test(event.summary)),
    'the retry is recorded',
  );

  // A reply that is not the structured handoff is asked for once more before anything blocks.
  const malformed = await draft('Malformed reply');
  await page.goto(`${base}/#task/${malformed.id}/overview`);
  await page.getByRole('button', { name: 'Start investigation' }).click();
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
  const restated = await (await fetch(`${base}/api/tasks/${malformed.id}`)).json();
  assert.equal(restated.attempts[0].status, 'complete');
  assert.equal(restated.attempts[0].finalMessage, undefined);

  const diagnosis = await draft('Needs diagnosis');
  await page.goto(`${base}/#task/${diagnosis.id}/overview`);
  await page.getByRole('button', { name: 'Start investigation' }).click();
  await page.getByText(/Debugger running/).waitFor({ timeout: 20000 });
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
  const diagnosed = await (await fetch(`${base}/api/tasks/${diagnosis.id}`)).json();
  assert.equal(diagnosed.attempts[0].handoff.verdict, 'blocked');
  assert.equal(diagnosed.attempts[1].role, 'debug');
  assert.equal(diagnosed.attempts[2].stage, 'investigate');
  assert.equal(diagnosed.attempts[3].stage, 'plan');

  const decisionTask = await draft('Needs decision');
  await page.goto(`${base}/#task/${decisionTask.id}/overview`);
  await page.getByRole('button', { name: 'Start investigation' }).click();
  await page.getByRole('heading', { name: 'Needs your decision' }).waitFor({ timeout: 45000 });
  await page.getByRole('radio', { name: 'Select Small change' }).check();
  await page.getByLabel('Direction (optional)').fill('Use the newly available capability.');
  await writeFile(decisionRelease, 'ready');
  await page.getByRole('button', { name: /^(Try again|Continue with this choice)$/ }).click();
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
  const resolved = await (await fetch(`${base}/api/tasks/${decisionTask.id}`)).json();
  assert.ok(resolved.attempts.filter((attempt) => attempt.role === 'debug').length >= 3);
  assert.ok(
    resolved.messages.some(
      (message) =>
        message.text.includes('newly available capability') && message.delivery === 'delivered',
    ),
  );
  // Restore a plan choice into a separate task without losing later edits.
  await page.goto(`${base}/#task/${first.id}/overview`);
  const originalFinal = await (await fetch(`${base}/api/tasks/${first.id}`)).json();
  await writeFile(join(originalFinal.workspaceRoot, 'source.txt'), 'preserve later edits\n');
  await page.getByRole('button', { name: 'Execution history', exact: true }).click();
  await page.getByRole('button', { name: /^Checkpoints/ }).click();
  const checkpointDialog = page.getByRole('dialog', { name: 'Continue from a checkpoint' });
  await checkpointDialog.getByRole('button', { name: /^Continue with:/ }).click();
  await page
    .getByRole('option', { name: 'Choose a different saved approach', exact: true })
    .click();
  await checkpointDialog.getByRole('button', { name: 'Create continuation' }).click();
  await until(
    async () => /#task\/(?!${first.id})/.test(page.url()) && !page.url().includes(first.id),
    'continuation navigation',
  );
  await page.getByRole('heading', { name: 'Proposed approaches' }).waitFor({ timeout: 45000 });
  const forkID = page.url().match(/#task\/([^/]+)/)[1];
  const restored = await until(async () => {
    const t = await (await fetch(`${base}/api/tasks/${forkID}`)).json();
    return t.checkpointRestore?.status === 'complete' ? t : null;
  }, 'checkpoint restore');
  assert.notEqual(restored.workspaceRoot, originalFinal.workspaceRoot);
  assert.equal(
    await readFile(join(originalFinal.workspaceRoot, 'source.txt'), 'utf8'),
    'preserve later edits\n',
  );
  assert.equal(restored.verifiedFingerprint, undefined);
  assert.equal(restored.chosenApproach, null);
  // Auto is an explicit task-scoped delegation, separate from ordinary approval.
  const automatic = await draft('Automatic fixture');
  await page.goto(`${base}/#task/${automatic.id}/overview`);
  await page.getByRole('button', { name: 'Auto: off', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Authorize Auto mode' })
    .getByRole('button', { name: 'Authorize for this task' })
    .click();
  await page.getByRole('button', { name: 'Auto: on', exact: true }).waitFor();
  await page.getByRole('button', { name: 'Start investigation' }).click();
  const automated = await until(
    async () => {
      const t = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
      return t.status === 'completed' ? t : null;
    },
    'delegated workflow',
    45000,
  );
  assert.equal(automated.approvals.length, 2);
  assert.ok(automated.approvals.every((a) => a.automation?.authorizationId));

  // Publishing shows exactly what will be pushed and opened, and publishes that. The repository's
  // pull request command is a stand-in GitHub CLI; the remote is a local bare repository.
  const remote = join(temporary, 'remote.git'),
    ghState = join(temporary, 'gh-state'),
    fakeGh = join(temporary, 'gh');
  await mkdir(ghState);
  run('git', ['init', '-q', '--bare', remote], temporary);
  run('git', ['remote', 'add', 'origin', remote], repo);
  run('git', ['push', '-q', 'origin', 'HEAD:refs/heads/main'], repo);
  await writeFile(
    fakeGh,
    `#!/usr/bin/env node
const fs = require('node:fs'), path = require('node:path');
const dir = ${JSON.stringify(ghState)}, args = process.argv.slice(2);
fs.appendFileSync(path.join(dir, 'log'), JSON.stringify(args) + '\\n');
const flag = (name) => args[args.indexOf(name) + 1];
const state = () => { try { return JSON.parse(fs.readFileSync(path.join(dir, 'pr.json'), 'utf8')); } catch { return null; } };
const save = (value) => fs.writeFileSync(path.join(dir, 'pr.json'), JSON.stringify(value));
const url = 'https://github.com/fixture/repo/pull/3';
if (args[0] === 'pr' && args[1] === 'list') { console.log('[]'); process.exit(0); }
if (args[0] === 'pr' && args[1] === 'create') {
  save({ title: flag('--title'), head: flag('--head'), base: flag('--base'), draft: args.includes('--draft'), body: fs.readFileSync(0, 'utf8') });
  console.log(url); process.exit(0);
}
if (args[0] === 'pr' && args[1] === 'ready') { save({ ...state(), draft: false }); process.exit(0); }
if (args[0] === 'pr' && args[1] === 'view') {
  const pr = state();
  console.log(JSON.stringify({ number: 3, url, title: pr.title, state: 'OPEN', isDraft: pr.draft, reviewDecision: 'REVIEW_REQUIRED', statusCheckRollup: [{ __typename: 'CheckRun', name: 'ci', status: 'COMPLETED', conclusion: 'SUCCESS' }], headRefName: pr.head, headRefOid: '', baseRefName: pr.base, reviews: [] }));
  process.exit(0);
}
console.error('unsupported ' + args.join(' ')); process.exit(1);
`,
    { mode: 0o700 },
  );
  const current = await (await fetch(`${base}/api/bootstrap`)).json();
  current.config.repositories[0].prCommand = { command: fakeGh, args: [] };
  response = await fetch(`${base}/api/config`, {
    method: 'PUT',
    headers: { ...headers, 'If-Match': current.configRevision },
    body: JSON.stringify(current.config),
  });
  assert.equal(response.status, 200, await response.text());
  // The publication agent only commits, with the confirmed message; Relay pushes and opens.
  await writeFile(
    agent,
    `#!/usr/bin/env node
const fs = require('node:fs'), { spawnSync } = require('node:child_process');
const prompt = fs.readFileSync(0, 'utf8');
const context = JSON.parse(prompt.slice(prompt.indexOf('TASK CONTEXT:\\n') + 14).split('\\n')[0]);
spawnSync('git', ['add', '-A']);
spawnSync('git', ['-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.invalid', 'commit', '-q', '-m', context.confirmed.commitMessage]);
const handoff = { ...${JSON.stringify(handoff)}, summary: 'Committed', evidence: ['git commit'], options: [], preparation: null, publication: { url: '', number: '', title: '', state: 'not_created', draft: null, checks: 'unknown', review: 'unknown' } };
console.log(JSON.stringify({ type: 'item.completed', item: { type: 'agent_message', text: JSON.stringify(handoff) } }));
`,
    { mode: 0o700 },
  );
  const publishing = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
  assert.ok(!publishing.publication, 'nothing was published before the person confirmed it');
  {
    await page.goto(`${base}/#task/${automatic.id}/overview`);
    response = await fetch(`${base}/api/tasks/${automatic.id}/publish`, {
      method: 'POST',
      headers,
      body: JSON.stringify({ taskRevision: publishing.taskRevision, repositoryId: 'fixture' }),
    });
    assert.equal(response.status, 400, 'publishing needs a confirmed plan');
    await page.getByRole('button', { name: 'Review and publish…' }).first().click();
    const sheet = page.getByRole('dialog', { name: 'Publish pull request' });
    const branchField = sheet.getByLabel('Branch', { exact: true });
    await branchField.waitFor();
    assert.match(
      await branchField.inputValue(),
      new RegExp(`^relay/automatic-fixture-${automatic.id.slice(0, 8)}$`),
    );
    assert.equal(
      await sheet.getByLabel('Pull request title', { exact: true }).inputValue(),
      'Automatic fixture',
    );
    assert.equal(await sheet.getByLabel('Base branch', { exact: true }).inputValue(), 'main');
    await sheet.getByText(/\d+ files? · \+\d+ −\d+, committed as one commit/).waitFor();
    await branchField.fill('fixture/confirmed-branch');
    await sheet.getByLabel('Pull request title', { exact: true }).fill('Confirmed title');
    await sheet.getByLabel('Description', { exact: true }).fill('Confirmed description');
    await sheet.getByLabel('Commit message', { exact: true }).fill('fix: confirmed commit');
    await sheet.getByRole('button', { name: 'Push and open draft PR' }).click();
    const published = await until(async () => {
      const t = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
      return t.publication?.url ? t : null;
    }, 'confirmed publication');
    const created = JSON.parse(await readFile(join(ghState, 'pr.json'), 'utf8'));
    assert.deepEqual(created, {
      title: 'Confirmed title',
      head: 'fixture/confirmed-branch',
      base: 'main',
      draft: true,
      body: 'Confirmed description',
    });
    const pushed = spawnSync(
      'git',
      ['-C', remote, 'log', '-1', '--format=%B', 'refs/heads/fixture/confirmed-branch'],
      { encoding: 'utf8' },
    );
    assert.equal(pushed.stdout.trim(), 'fix: confirmed commit');
    assert.equal(published.remoteBranch, 'fixture/confirmed-branch');
    assert.equal(published.publicationMonitor.enabled, true, 'watching starts with publication');
    await page.getByRole('button', { name: 'Mark ready for review' }).click();
    await page.getByText('Marked ready for review').waitFor({ timeout: 30000 });
    await page.getByText('Ready for review', { exact: true }).waitFor();
    assert.equal(JSON.parse(await readFile(join(ghState, 'pr.json'), 'utf8')).draft, false);

    // Review feedback comes back: the work is changed, verified, reviewed and accepted again, and
    // the update goes to the open pull request's branch through its sheet, never forced.
    await writeFile(agent, agentProgram, { mode: 0o700 });
    await writeFile(marker + '.rework', 'yes');
    let current = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
    response = await fetch(`${base}/api/tasks/${automatic.id}/automation`, {
      method: 'POST',
      headers,
      body: JSON.stringify({
        taskRevision: current.taskRevision,
        enabled: false,
        scope: 'reviewed',
      }),
    });
    assert.equal(response.status, 200, await response.text());
    current = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
    response = await fetch(`${base}/api/tasks/${automatic.id}/request-changes`, {
      method: 'POST',
      headers,
      body: JSON.stringify({
        taskRevision: current.taskRevision,
        message: 'A reviewer asked for one more line.',
      }),
    });
    assert.equal(response.status, 200, await response.text());
    const reworked = await until(
      async () => {
        const t = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
        return t.status === 'awaiting_final' ? t : null;
      },
      'reworked result awaiting acceptance',
      60000,
    );
    response = await fetch(`${base}/api/tasks/${automatic.id}/accept`, {
      method: 'POST',
      headers,
      body: JSON.stringify({ taskRevision: reworked.taskRevision }),
    });
    assert.ok(response.ok, await response.text());
    const reaccepted = await until(async () => {
      const t = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
      return t.status === 'completed' ? t : null;
    }, 're-acceptance');
    response = await fetch(`${base}/api/tasks/${automatic.id}/push-update`, {
      method: 'POST',
      headers,
      body: JSON.stringify({ taskRevision: reaccepted.taskRevision, repositoryId: 'fixture' }),
    });
    assert.equal(response.status, 400, 'pushing an update needs a confirmed plan');
    const inbox = await (await fetch(`${base}/api/inbox`)).json();
    assert.ok(
      inbox.items.some((item) => item.kind === 'push-update' && item.taskId === automatic.id),
      'the inbox offers the update',
    );
    const remoteHead = (ref) =>
      spawnSync('git', ['-C', remote, 'log', '-1', '--format=%H%n%P%n%B', ref], {
        encoding: 'utf8',
      })
        .stdout.trim()
        .split('\n');
    const [remoteBefore] = remoteHead('refs/heads/fixture/confirmed-branch');
    await page.goto(`${base}/#task/${automatic.id}/overview`);
    await page.getByRole('button', { name: 'Review and push update…' }).first().click();
    const pushSheet = page.getByRole('dialog', { name: 'Push update to pull request' });
    const message = pushSheet.getByLabel('Commit message', { exact: true });
    await message.waitFor();
    assert.match(await message.inputValue(), /^Address review feedback/);
    await pushSheet.getByText('fixture/confirmed-branch').first().waitFor();
    await pushSheet.getByText(/1 file · \+\d+ −\d+/).waitFor();
    await message.fill('fix: address review feedback');
    if (process.env.RELAY_E2E_SHOTS) {
      const description = pushSheet.getByLabel('Update the pull request description');
      await page.screenshot({ path: join(process.env.RELAY_E2E_SHOTS, 'push-update-sheet.png') });
      await description.check();
      await page.screenshot({
        path: join(process.env.RELAY_E2E_SHOTS, 'push-update-sheet-description.png'),
      });
      await description.uncheck();
    }
    await pushSheet.getByRole('button', { name: 'Push update' }).click();
    const updated = await until(
      async () => {
        const t = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
        return ['complete', 'failed'].includes(t.pushUpdate?.status) ? t : null;
      },
      'pushed update',
      45000,
    );
    assert.equal(updated.pushUpdate.status, 'complete', updated.pushUpdate.summary);
    const [pushedCommit, parent, ...body] = remoteHead('refs/heads/fixture/confirmed-branch');
    assert.equal(pushedCommit, updated.pushUpdate.commit, 'the remote branch has the new commit');
    assert.equal(parent, remoteBefore, 'one commit on top of what the pull request had');
    assert.equal(body.join('\n'), 'fix: address review feedback');
    assert.equal(updated.publication.updates.length, 1);
    assert.equal(updated.pushedFingerprint, updated.acceptedFingerprint);
    const refreshed = await until(async () => {
      const t = await (await fetch(`${base}/api/tasks/${automatic.id}`)).json();
      return t.publicationMonitor?.status === 'complete' &&
        t.publicationMonitor.finishedAt > updated.pushUpdate.finishedAt
        ? t
        : null;
    }, 'pull request read again after the push');
    assert.equal(refreshed.publication.updates.length, 1, 'the refresh kept the pushed updates');
    await page.getByText(/Last update pushed/).waitFor({ timeout: 20000 });
    assert.equal(await page.getByRole('button', { name: 'Review and push update…' }).count(), 0);
  }
  // A host Relay has no tool for: one agent writes a status script, a person reads and approves it,
  // and checks run it with no agent.
  {
    const settings = await (await fetch(`${base}/api/bootstrap`)).json();
    delete settings.config.repositories[0].prCommand;
    response = await fetch(`${base}/api/config`, {
      method: 'PUT',
      headers: { ...headers, 'If-Match': settings.configRevision },
      body: JSON.stringify(settings.config),
    });
    assert.equal(response.status, 200, await response.text());
    const agentRuns = join(temporary, 'script-agent-runs'),
      scriptBroken = join(temporary, 'script-broken'),
      linkedURL = 'https://code.example/fixture/repo/pull/9';
    const statusScript = `#!${process.execPath}
// Reads one pull request and prints what it saw.
const fs = require('node:fs');
if (fs.existsSync(${JSON.stringify(scriptBroken)})) { console.error('the answer changed shape'); process.exit(3); }
const publication = { url: process.argv[2], number: '9', title: 'Watched by a script', state: 'open', draft: false, checks: 'passing', review: 'required' };
console.log(JSON.stringify({ publication, feedback: [] }));
`;
    const written = {
      ...handoff,
      summary: 'Reads the pull request with the fixture tool.',
      options: [],
      script: statusScript,
    };
    await writeFile(
      agent,
      `#!/usr/bin/env node
const fs = require('node:fs');
fs.readFileSync(0, 'utf8');
fs.appendFileSync(${JSON.stringify(agentRuns)}, 'run\\n');
console.log(JSON.stringify({ type: 'item.completed', item: { type: 'agent_message', text: ${JSON.stringify(JSON.stringify(written))} } }));
`,
      { mode: 0o700 },
    );
    const runs = async () => (await readFile(agentRuns, 'utf8')).trim().split('\n').length;
    const task = async () => (await fetch(`${base}/api/tasks/${forkID}`)).json();
    response = await fetch(`${base}/api/tasks/${forkID}/pull-request`, {
      method: 'POST',
      headers,
      body: JSON.stringify({
        taskRevision: (await task()).taskRevision,
        repositoryId: 'fixture',
        url: linkedURL,
        state: 'open',
        draft: false,
      }),
    });
    assert.equal(response.status, 200, await response.text());
    await page.goto(`${base}/#task/${forkID}/overview`);
    const panel = page.locator('.publication-panel');
    await panel.getByText(/Feedback & automation/).click();
    await panel.getByLabel(/Watch PR status \(runs a script you approve/).click();
    const card = panel.getByRole('group', { name: 'Status script' });
    await card.getByText('Needs your approval').waitFor({ timeout: 45000 });
    const scriptPath = `${base}/api/status-script?repositoryId=fixture&taskId=${forkID}`;
    const proposal = (await (await fetch(scriptPath, { headers })).json()).script.proposed;
    assert.equal(proposal.text, statusScript);
    // The session token alone, which is what an agent's tools have, does not approve.
    response = await fetch(`${base}/api/status-script`, {
      method: 'POST',
      headers,
      body: JSON.stringify({
        action: 'approve',
        repositoryId: 'fixture',
        taskId: forkID,
        hash: proposal.hash,
      }),
    });
    assert.equal(response.status, 403, 'only the page approves a script');
    const waiting = await (await fetch(`${base}/api/inbox`)).json();
    assert.ok(
      waiting.items.some((item) => item.kind === 'status-script' && item.taskId === forkID),
      'the inbox offers the script',
    );
    await card.getByRole('button', { name: 'Review script…' }).click();
    const sheet = page.getByRole('dialog', { name: 'Pull request status script' });
    assert.equal(
      (await sheet.getByLabel('Script text').textContent()).trim(),
      statusScript.trim(),
      'the person reads the exact text',
    );
    await sheet.getByText('Open · ready for review · checks passing · review required.').waitFor();
    const viewport = page.viewportSize();
    await page.evaluate(axe.source);
    for (const width of [viewport.width, 390]) {
      await page.setViewportSize({ width, height: viewport.height });
      await page.waitForTimeout(500);
      if (process.env.RELAY_E2E_SHOTS)
        await page.screenshot({
          path: join(process.env.RELAY_E2E_SHOTS, `status-script-${width}.png`),
        });
      assert.ok(
        await sheet.evaluate((el) =>
          [el, ...el.querySelectorAll('pre, footer button')].every((node) => {
            const box = node.getBoundingClientRect();
            return (
              box.left >= 0 && box.right <= innerWidth + 1 && node.scrollWidth <= box.width + 1
            );
          }),
        ),
        `the whole script is in view at ${width}px`,
      );
      const problems = await page.evaluate(async () =>
        (
          await axe.run(document.querySelector('dialog[open]'), {
            runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] },
          })
        ).violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(', ')}`),
      );
      assert.deepEqual(problems, []);
    }
    await page.setViewportSize(viewport);
    await sheet.getByRole('button', { name: 'Approve this script' }).click();
    await card.getByText(/use no AI\. Last result/).waitFor({ timeout: 30000 });
    const watched = await until(async () => {
      const t = await task();
      return t.publicationMonitor?.tool === 'script' && t.publicationMonitor.status === 'complete'
        ? t
        : null;
    }, 'scheduled script check');
    assert.equal(watched.pullRequestLink.title, 'Watched by a script');
    assert.ok(watched.publicationMonitor.nextCheckAt, 'the next check is scheduled');
    assert.equal(await runs(), 1, 'one agent run wrote the script');
    await writeFile(scriptBroken, '');
    await panel.getByRole('button', { name: 'Refresh', exact: true }).click();
    await card.getByText(/failing.*the answer changed shape.*It last worked/).waitFor();
    if (process.env.RELAY_E2E_SHOTS)
      await panel.screenshot({ path: join(process.env.RELAY_E2E_SHOTS, 'status-script-card.png') });
    await card.getByRole('button', { name: 'View script…' }).click();
    await sheet.getByRole('button', { name: 'Remove…' }).click();
    await sheet.getByRole('button', { name: 'Remove script' }).click();
    await card.getByText(/You removed it\./).waitFor();
    assert.equal(await runs(), 1, 'neither a check nor a failure started an agent');
  }
  // A Relay restart stops running work and says so; nothing resumes until a person asks.
  const restartMarker = join(temporary, 'restart-started');
  await writeFile(agent, `#!/bin/sh\ntouch "${restartMarker}"\nsleep 30\n`, { mode: 0o700 });
  const restarting = await draft('Interrupted by restart');
  response = await fetch(`${base}/api/tasks/${restarting.id}/start`, {
    method: 'POST',
    headers,
    body: '{}',
  });
  assert.equal(response.status, 202, await response.text());
  await until(async () => {
    try {
      await readFile(restartMarker);
      return true;
    } catch {
      return false;
    }
  }, 'agent start before restart');
  const stopping = server;
  await new Promise((resolve) => {
    stopping.once('exit', resolve);
    stopping.kill('SIGTERM');
  });
  assert.match(serverOutput, /Received SIGTERM, shutting down/);
  await writeFile(agent, agentProgram, { mode: 0o700 });
  startServer();
  await until(async () => (await fetch(`${base}/api/health`)).ok, 'restarted server');
  const interrupted = await (await fetch(`${base}/api/tasks/${restarting.id}`)).json();
  assert.equal(interrupted.status, 'interrupted');
  assert.equal(interrupted.interruption?.reason, 'restart');
  const freshToken = (await (await fetch(`${base}/api/bootstrap`)).json()).token;
  headers['X-Relay-Token'] = freshToken;
  await page.goto(`${base}/#tasks`);
  const restartBanner = page.getByRole('region', { name: 'Relay restarted', exact: true });
  await restartBanner
    .getByRole('heading', { name: 'Relay restarted — 1 task interrupted' })
    .waitFor({ timeout: 20000 });
  await restartBanner.getByText('Interrupted by restart', { exact: true }).waitFor();
  assert.equal(
    (await (await fetch(`${base}/api/tasks/${restarting.id}`)).json()).status,
    'interrupted',
    'nothing resumed on its own',
  );
  await restartBanner.getByRole('button', { name: 'Resume all', exact: true }).click();
  await until(
    async () =>
      (await (await fetch(`${base}/api/tasks/${restarting.id}`)).json()).status === 'awaiting_plan',
    'resumed after restart',
    45000,
  );
  await restartBanner.waitFor({ state: 'detached', timeout: 20000 });
  assert.deepEqual(errors, []);
  console.log(
    'React/Go workflow: issue import, approval, verification, repair, debugger recovery, blocker decisions, review, diff, acceptance, pause and resume, confirmed publication, mark ready, pushing a re-accepted update and an approved status script passed.',
  );
} catch (error) {
  const page = browser?.contexts()[0]?.pages()[0];
  if (page && !page.isClosed()) {
    const terminal = await page
      .locator('.live-terminal-screen .xterm-accessibility-tree, .terminal-status')
      .allTextContents();
    if (terminal.length)
      console.error(
        'Terminal state',
        terminal.map((text) => text.slice(-500)),
      );
  }
  if (serverOutput) console.error(serverOutput);
  throw error;
} finally {
  await browser?.close();
  if (server && server.exitCode === null) {
    server.kill('SIGTERM');
    await new Promise((resolve) => {
      const timer = setTimeout(() => {
        if (!server.kill('SIGKILL')) resolve();
      }, 10000);
      server.once('exit', () => {
        clearTimeout(timer);
        resolve();
      });
    });
  }
  await rm(temporary, { recursive: true, force: true });
}
