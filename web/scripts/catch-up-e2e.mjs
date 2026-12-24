// Catching up and steering in a real browser. Synthetic tasks are served over a disposable Relay, so
// every state is on screen at once and nothing reaches an agent.
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdir, mkdtemp, rm } from 'node:fs/promises';
import net from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import axe from 'axe-core';
import { chromium } from 'playwright';

const artifacts = process.env.RELAY_TEST_ARTIFACTS;
const ago = (minutes) => new Date(Date.now() - minutes * 60000).toISOString();
const id = (n) => `0a1b2c3d-0000-4000-8000-${String(n).padStart(12, '0')}`;
const web = { id: 'web', name: 'storefront' },
  api = { id: 'api', name: 'orders-api' };

const task = (n, title, status, stage, repository, extra = {}) => ({
  id: id(n),
  title,
  status,
  stage,
  repository,
  repositories: [{ repository }],
  updatedAt: ago(4),
  taskRevision: String(n % 10).repeat(64),
  ...extra,
});
const run = (stage, harness, minutes) => ({
  id: 'run-' + stage,
  stage,
  harness,
  model: 'fixture',
  status: 'running',
  startedAt: ago(minutes),
});
const row = (source, extra) => ({
  taskId: source.id,
  title: source.title,
  repositories: [source.repository.name],
  status: source.status,
  stage: source.stage,
  updatedAt: source.updatedAt,
  taskRevision: source.taskRevision,
  state: '',
  changes: [],
  ...extra,
});
const change = (kind, text, minutes) => ({ kind, text, at: ago(minutes) });

const plan = task(
  1,
  'Retry failed webhook deliveries without duplicates',
  'awaiting_plan',
  'plan',
  api,
);
const blocked = task(2, 'Round order totals the same way everywhere', 'blocked', 'verify', api);
const review = task(3, 'Load the product gallery lazily', 'awaiting_final', 'review', web);
const paused = task(4, 'Remove the old address form', 'paused', 'implement', web);
const merged = task(5, 'Fix keyboard focus in the cart drawer', 'completed', 'review', web);
const moving = task(6, 'Search orders by customer note', 'running', 'review', api, {
  currentRun: run('review', 'codex', 12),
});
const working = task(7, 'Speed up the checkout summary query', 'running', 'implement', api, {
  currentRun: run('implement', 'claude', 34),
  chosenApproach: {
    id: 'a',
    title: 'Add a covering index and drop the per-row lookup',
    description: 'Add one index, then read line totals in the same query.',
    tradeoffs: 'Pro: No new cache to keep in step.\nCon: Slightly slower writes.',
  },
  attempts: [
    {
      id: 'run-plan',
      stage: 'plan',
      status: 'complete',
      finishedAt: ago(90),
      handoff: { summary: 'Two approaches.' },
    },
    { id: 'run-implement', stage: 'implement', status: 'running', startedAt: ago(34) },
  ],
});
const queued = task(8, 'Document the refund states', 'queued', 'investigate', api);
const stuck = task(9, 'Upgrade the image library', 'running', 'verify', web, {
  currentRun: run('verify', 'codex', 51),
});
const quiet = task(10, 'Move email templates to the new layout', 'running', 'implement', web, {
  currentRun: run('implement', 'pi', 38),
});
const finished = task(11, 'Explain why nightly exports are slow', 'completed', 'investigate', api, {
  preset: 'investigate',
  attempts: [
    {
      id: 'run-old',
      stage: 'investigate',
      status: 'complete',
      finishedAt: ago(3000),
      handoff: {
        verdict: 'complete',
        summary: 'Exports read every order twice. The second read is only used for a count.',
      },
    },
  ],
});
const draft = task(12, 'Add a size guide to product pages', 'draft', 'triage', web);
const tasks = [
  plan,
  blocked,
  review,
  paused,
  merged,
  moving,
  working,
  queued,
  stuck,
  quiet,
  finished,
  draft,
];

const catchUp = () => ({
  at: new Date().toISOString(),
  lastSeenAt: ago(260),
  groups: [
    {
      id: 'needsYou',
      items: [
        row(blocked, {
          state: 'Totals agree everywhere except refunds.',
          stateFrom: 'brief',
          since: ago(185),
          asks: [
            {
              kind: 'blocker',
              question:
                'Refund totals differ by one cent. Which rounding should win, the invoice or the ledger?',
              detail: 'The finance rules in the repository describe both.',
              ifNothing: 'The task stays stopped. Its work is kept.',
              since: ago(185),
            },
          ],
          changes: [
            change('stage', 'Implementation finished (6 files)', 200),
            change('direction', 'Direction 1 done: Every caller now uses the shared helper.', 200),
          ],
        }),
        row(plan, {
          new: true,
          state: 'The plan is ready.',
          since: ago(95),
          asks: [
            {
              kind: 'plan',
              question:
                'Choose an approach. The planner recommends “Store a delivery key per attempt”.',
              detail: 'It needs no new service.',
              ifNothing: 'Nothing is built until you choose.',
              since: ago(95),
            },
          ],
          changes: [
            change('stage', 'The plan is ready with 3 approaches', 95),
            change('stage', 'Investigation finished', 120),
          ],
        }),
        row(review, {
          state: 'The gallery loads images as they come into view.',
          stateFrom: 'brief',
          since: ago(40),
          asks: [
            {
              kind: 'final',
              question: 'Review the result, then accept it or ask for changes.',
              ifNothing: 'Nothing is published until you accept.',
              since: ago(40),
            },
          ],
          changes: [
            change('stage', 'The independent review passed', 40),
            change('stage', 'Verification passed (9 checks) after 2 runs', 55),
          ],
        }),
        row(paused, {
          state: 'Stopped during implementation.',
          since: ago(4000),
          asks: [
            {
              kind: 'stopped',
              question: 'Paused during implementation. Resume it when you are ready.',
              ifNothing: 'The task stays stopped. Its work is kept.',
              since: ago(4000),
            },
          ],
        }),
      ],
    },
    {
      id: 'changed',
      items: [
        row(moving, {
          state: 'Notes are indexed and searchable. The review is checking access rules.',
          stateFrom: 'brief',
          next: 'Fix anything the review finds.',
          since: ago(12),
          run: { ...run('review', 'codex', 12), lastActivityAt: ago(1) },
          changes: [
            change('stage', 'Verification passed (5 checks) after 2 runs', 12),
            change('direction', 'Direction 2 declined: The export already leaves notes out.', 30),
            change('decision', 'The agent decided: Keep notes out of the public search', 45),
          ],
          moreChanges: [change('stage', 'Implementation finished (11 files) after 2 runs', 30)],
        }),
        row(merged, {
          state: 'Focus stays in the drawer and returns to the cart button.',
          stateFrom: 'brief',
          since: ago(130),
          changes: [change('pull', 'Pull request #482 was merged', 130)],
        }),
      ],
    },
    {
      id: 'working',
      items: [
        row(working, {
          state: 'The index is in place and the summary reads it.',
          stateFrom: 'brief',
          next: 'Measure the query again with a large order.',
          since: ago(34),
          run: { ...run('implement', 'claude', 34), lastActivityAt: ago(2) },
        }),
        row(queued, {
          state: 'Waiting to run.',
          since: ago(3),
          waitingFor: { reason: 'Waiting for an agent slot: 4 of 4 in use', since: ago(3) },
        }),
      ],
    },
    {
      id: 'quiet',
      items: [
        row(stuck, {
          state: 'The new library builds, but two image tests fail.',
          stateFrom: 'brief',
          since: ago(51),
          reasons: [
            'Verification has not succeeded in 3 tries.',
            'The agent saw direction 1 but has not answered it.',
          ],
          run: { ...run('verify', 'codex', 51), lastActivityAt: ago(3) },
          directions: { unanswered: [1] },
        }),
        row(quiet, {
          since: ago(38),
          state: 'The layout is agreed.',
          stateFrom: 'result',
          reasons: ['The agent has shown no activity for 26 minutes.'],
          run: { ...run('implement', 'pi', 38), lastActivityAt: ago(26) },
        }),
      ],
    },
  ],
});

const note = (key, text, extra = {}) => ({
  id: key,
  text,
  at: ago(60),
  stage: 'investigate',
  ...extra,
});
const directions = [
  {
    number: 1,
    id: 'd1',
    text: 'Do not add a cache. We removed one last year.',
    at: ago(300),
    when: 'next',
    standing: true,
    state: 'addressed',
    shownAt: ago(80),
    attemptId: 'run-plan',
    note: 'Both approaches read the database directly.',
  },
  {
    number: 2,
    id: 'd2',
    text: 'Check that archived orders still show a total.',
    at: ago(200),
    when: 'next',
    state: 'declined',
    shownAt: ago(80),
    attemptId: 'run-plan',
    note: 'Archived orders keep a stored total and never run this query.',
  },
  {
    number: 3,
    id: 'd3',
    text: 'Say how large the test order is.',
    at: ago(150),
    when: 'next',
    state: 'shown',
    shownAt: ago(80),
    attemptId: 'run-plan',
  },
  {
    number: 4,
    id: 'd4',
    text: 'Compare against the slowest shop, not the average.',
    at: ago(20),
    when: 'now',
    state: 'shown',
    live: true,
    shownAt: ago(19),
    attemptId: 'run-implement',
  },
  {
    number: 5,
    id: 'd5',
    text: 'Name the index after the table.',
    at: ago(1),
    when: 'now',
    state: 'queued',
  },
];
const fullBrief = {
  revision: 7,
  goal: working.title,
  approach: working.chosenApproach.title,
  state:
    'The index is in place and the summary reads it. The query dropped from 840 ms to 60 ms on the test order.',
  next: 'Measure the query again with a large order, then run the checks.',
  updatedAt: ago(6),
  stage: 'implement',
  facts: [
    note('f1', 'The summary ran one extra query per line item.', {
      evidence: 'orders/summary.go:88',
    }),
    note('f2', 'Line totals never change after payment.', { evidence: 'orders/payment.go:41' }),
    note('f3', 'The orders table has 12 million rows.', {
      evidence: 'Table statistics, read during investigation',
    }),
    note('f4', 'Discounts are stored on the line, not the order.'),
    note('f5', 'The mobile app calls the same endpoint.', { evidence: 'api/routes.go:212' }),
    note('f6', 'The slowest order has 940 lines.'),
  ],
  ruledOut: [
    note('r1', 'Slow network between services.', { why: 'The time is spent in one query.' }),
  ],
  questions: [note('q1', 'Should the old endpoint keep its extra field?')],
  decisions: [
    {
      by: 'person',
      text: 'Approach: ' + working.chosenApproach.title,
      why: 'Keep it boring.',
      rejected: 'Cache the summary; Precompute totals nightly',
      at: ago(85),
    },
    {
      id: 'd7',
      by: 'agent',
      text: 'Build the index without locking the table',
      why: 'Checkout must keep working during the change.',
      at: ago(30),
      stage: 'implement',
    },
  ],
  directions,
};
const derivedBrief = {
  revision: 0,
  goal: finished.title,
  state: 'Exports read every order twice.',
  next: '',
  derived: true,
  updatedAt: ago(3000),
  stage: 'investigate',
  facts: [],
  ruledOut: [],
  questions: [],
  decisions: [],
  directions: [],
};
const emptyBrief = { ...derivedBrief, derived: false, state: '', updatedAt: '', stage: '' };

const directory = await mkdtemp(join(tmpdir(), 'relay-catch-up-'));
let server,
  browser,
  output = '';
try {
  const root = resolve('..'),
    binary = join(directory, 'relay-go');
  const built = spawnSync('go', ['build', '-o', binary, './cmd/relay-go'], {
    cwd: join(root, 'go'),
    encoding: 'utf8',
  });
  assert.equal(built.status, 0, built.stderr);
  const listener = net.createServer();
  await new Promise((r) => listener.listen(0, '127.0.0.1', r));
  const port = listener.address().port;
  await new Promise((r) => listener.close(r));
  const origin = 'http://127.0.0.1:' + port;
  server = spawn(
    binary,
    ['--data-dir', join(directory, 'state'), '--web-dir', resolve('dist'), '--port', String(port)],
    { stdio: ['ignore', 'pipe', 'pipe'] },
  );
  for (const stream of [server.stdout, server.stderr]) stream.on('data', (d) => (output += d));
  for (let tries = 0; ; tries++) {
    if (
      await fetch(origin + '/api/health').then(
        (r) => r.ok,
        () => false,
      )
    )
      break;
    assert.ok(tries < 200, 'The server starts');
    await new Promise((r) => setTimeout(r, 50));
  }

  browser = await chromium.launch({ executablePath: process.env.RELAY_CHROME, headless: true });
  const page = await browser.newPage({
    viewport: { width: 1360, height: 1000 },
    reducedMotion: 'reduce',
  });
  page.setDefaultTimeout(10000);
  const errors = [],
    seen = [],
    posts = [];
  let briefs = true,
    marked = false;
  page.on('pageerror', (e) => {
    errors.push(e.message);
    output += e.stack + '\n';
  });
  await page.route('**/api/bootstrap', async (route) => {
    const response = await route.fetch(),
      session = await response.json();
    session.config.repositories = [web, api].map((repository) => ({
      ...repository,
      path: directory,
      cwd: '.',
      strategy: 'worktree',
      verificationMode: 'agent',
      checks: [],
      setup: [],
      instructions: '',
    }));
    return route.fulfill({ response, json: session });
  });
  await page.route('**/api/tasks', (route) => route.fulfill({ json: tasks }));
  await page.route('**/api/catch-up', (route) => {
    const view = catchUp();
    if (marked)
      for (const group of view.groups) {
        if (group.id === 'changed') group.items = [];
        for (const item of group.items) Object.assign(item, { new: false, changes: [] });
      }
    return route.fulfill({ json: view });
  });
  await page.route('**/api/catch-up/seen', (route) => {
    const body = route.request().postDataJSON();
    seen.push(body);
    if (!body.taskIds) marked = true;
    return route.fulfill({ json: { at: body.at, seen: 1 } });
  });
  await page.route(/\/api\/tasks\/0a1b2c3d-[^/]+$/, (route) =>
    route.fulfill({ json: tasks.find((item) => route.request().url().endsWith(item.id)) }),
  );
  await page.route(/\/api\/tasks\/0a1b2c3d-[^/]+\/[a-z-]+/, (route) => {
    const [taskId, operation] = new URL(route.request().url()).pathname.split('/').slice(3);
    if (operation === 'brief') {
      const brief =
        taskId === working.id ? fullBrief : taskId === finished.id ? derivedBrief : emptyBrief;
      return briefs
        ? route.fulfill({ json: { ...brief, taskRevision: 'a'.repeat(64) } })
        : route.fulfill({ status: 404, json: { error: 'Endpoint not found' } });
    }
    if (route.request().method() === 'POST') {
      posts.push({ taskId, operation, body: route.request().postDataJSON() });
      return route.fulfill({ json: tasks.find((item) => item.id === taskId) });
    }
    return route.fulfill({
      json:
        operation === 'history' ? { checkpoints: [], forks: [] } : operation === 'events' ? [] : {},
    });
  });

  const button = (name) => page.getByRole('button', { name, exact: typeof name === 'string' });
  const group = (name) => page.getByRole('region', { name });
  async function check(name, scope = 'main') {
    await page.evaluate(() => document.fonts.ready);
    const wide = await page.evaluate(() => {
      const limit = document.documentElement.clientWidth + 1;
      // Tab and filter strips scroll sideways on a phone by design. The page itself must not.
      const strip = (el) =>
        el.tagName !== 'MAIN' &&
        (['auto', 'scroll'].includes(getComputedStyle(el).overflowX) ||
          (el.parentElement && strip(el.parentElement)));
      return [...document.querySelectorAll('main *')]
        .filter((el) => el.offsetParent && !strip(el) && el.getBoundingClientRect().right > limit)
        .slice(0, 5)
        .map((el) => el.tagName + '.' + el.className);
    });
    assert.deepEqual(wide, [], name + ' fits the viewport');
    await page.evaluate(axe.source);
    const issues = await page.evaluate(
      async (scope) =>
        (await axe.run(document.querySelector(scope))).violations.map((v) => ({
          rule: v.id,
          nodes: v.nodes.map((n) => n.target + ' ' + n.failureSummary),
        })),
      scope,
    );
    assert.deepEqual(issues, [], name + ' is accessible');
    if (!artifacts) return;
    await mkdir(artifacts, { recursive: true });
    // The page scrolls inside main, so grow the window to its content for the picture.
    const size = page.viewportSize();
    const height = await page.evaluate(() => {
      const main = document.querySelector('main');
      return Math.ceil(main.scrollHeight + main.getBoundingClientRect().top);
    });
    await page.setViewportSize({ width: size.width, height: Math.max(size.height, height) });
    await page.waitForTimeout(150);
    await page.screenshot({ path: join(artifacts, name + '.png') });
    await page.setViewportSize(size);
  }
  const taskPage = async (source, query = '') => {
    await page.goto(`${origin}/#task/${source.id}/overview${query}`);
    await page.getByRole('heading', { name: source.title, level: 1 }).waitFor();
  };

  // Overview: one row per task, the question in full, and one action.
  await page.goto(origin + '/#overview');
  await group('Needs you 4').waitFor();
  await page
    .getByText('4 need you · 2 changed · 2 being worked on · 2 look stuck', { exact: true })
    .waitFor();
  assert.equal(await page.locator('.catch-up-row').count(), 10);
  for (const item of await page.locator('.catch-up-row').all())
    assert.equal(await item.locator('.catch-up-action').count(), 1, 'One action per row');
  assert.equal(await page.getByRole('heading', { name: /^Agent queue/ }).count(), 0);
  await group('Needs you 4').getByText('Which rounding should win', { exact: false }).waitFor();
  assert.equal(await page.getByText('The layout is agreed.').count(), 0, 'Old results stay folded');
  await page.getByText('Waiting for an agent slot: 4 of 4 in use', { exact: true }).waitFor();

  const details = button('Details for ' + blocked.title);
  await details.focus();
  await page.keyboard.press('Enter');
  assert.equal(await details.getAttribute('aria-expanded'), 'true');
  await page.getByText('The task stays stopped. Its work is kept.', { exact: true }).waitFor();
  await page.keyboard.press('Enter');

  // Mark all as seen: at once, undoable, and saved as the view that was on screen.
  await button('Mark all as seen').click();
  await button('Undo').waitFor();
  assert.ok(await button('Undo').evaluate((el) => el === document.activeElement), 'Focus follows');
  assert.equal(await page.getByRole('region', { name: /^Changed/ }).count(), 0);
  await group('Needs you 4').waitFor();
  await group('Being worked on 3').waitFor();
  await button('Undo').click();
  await group('Changed 2').waitFor();
  assert.deepEqual(seen, [], 'Undo leaves nothing to take back');
  await button('Mark all as seen').click();
  await page.getByRole('link', { name: 'Open: ' + working.title, exact: true }).click();
  await page.getByRole('heading', { name: working.title, level: 1 }).waitFor();
  assert.equal(seen.length, 1, 'Leaving the page saves it');
  assert.deepEqual(Object.keys(seen[0]), ['at']);
  assert.ok(Date.parse(seen[0].at) <= Date.now());

  // Opening a task marks it seen, up to what the page has loaded.
  await page.waitForFunction(() => document.querySelector('.brief'));
  await page.waitForTimeout(1200);
  assert.deepEqual(seen[1], { taskIds: [working.id], at: working.updatedAt });

  // The brief and the ledger.
  const brief = page.getByRole('region', { name: 'Where it stands' });
  await brief.getByText('The query dropped from 840 ms', { exact: false }).waitFor();
  // Why, and what was turned down, open under the approach.
  await brief.getByText('Reason and tradeoffs', { exact: true }).click();
  await brief.getByText('Instead of: Cache the summary; Precompute totals nightly').waitFor();
  await brief.getByRole('button', { name: 'Show 2 more' }).click();
  await brief.getByText('The summary ran one extra query per line item.').waitFor();
  assert.equal(await page.getByText('Approved approach', { exact: true }).count(), 0);
  const steer = page.getByRole('region', { name: 'Steer the agent' });
  await steer.getByRole('heading', { name: 'For every run' }).waitFor();
  const receipts = steer.locator('.direction-receipt');
  assert.match(await receipts.nth(0).innerText(), /^Done, the agent says Both approaches/);
  assert.match(
    await receipts.nth(1).innerText(),
    /^Waiting The agent gets it after its current step/,
  );
  assert.match(await receipts.nth(2).innerText(), /^Shown to the agent, no answer yet/);
  assert.match(await receipts.nth(3).innerText(), /ended without saying what it did/);
  await steer.getByRole('button', { name: 'Show 1 more' }).click();
  assert.match(await receipts.nth(4).innerText(), /^Declined by the agent Archived orders/);
  const ended = page.waitForRequest((request) => request.url().endsWith('/end-direction'));
  await steer.getByRole('button', { name: 'End direction 1', exact: true }).click();
  await (await ended).response();
  assert.deepEqual(posts.pop(), {
    taskId: working.id,
    operation: 'end-direction',
    body: { taskRevision: working.taskRevision, directionId: 'd1' },
  });

  // Each way to steer a running agent sends what it says.
  const field = page.getByLabel('Agent direction', { exact: true });
  async function send(text, mode, submit) {
    await field.fill(text);
    if (mode) await steer.getByRole('radio', { name: mode, exact: true }).check();
    await steer.getByRole('button', { name: submit, exact: true }).click();
    await page.waitForFunction(() => document.querySelector('.steer textarea').value === '');
    const { operation, body } = posts.pop();
    return [operation, body];
  }
  assert.deepEqual(await send('Use the slow shop', '', 'Send'), [
    'message',
    { message: 'Use the slow shop', when: 'now' },
  ]);
  await steer.getByText('Saved. The agent gets it after its current step.').waitFor();
  await steer.getByRole('checkbox', { name: 'Keep for all later runs' }).check();
  assert.deepEqual(await send('Never add a cache', 'Next run', 'Send'), [
    'message',
    { message: 'Never add a cache', standing: true },
  ]);
  assert.deepEqual(await send('Start over', 'Stop and redirect', 'Stop and redirect'), [
    'redirect',
    { message: 'Start over' },
  ]);

  // Verification and Pi cannot take direction mid-run, and the page says so.
  await page.goto(origin + '/#overview');
  await page.getByRole('link', { name: 'Steer: ' + stuck.title, exact: true }).click();
  await page
    .getByText('Checks are running and cannot take direction. The next run gets this.')
    .waitFor();
  assert.ok(
    await field.evaluate((el) => el === document.activeElement),
    'Steer opens the text box',
  );
  assert.equal(await steer.getByRole('radio').count(), 0);
  await taskPage(quiet);
  await page
    .getByText('Pi cannot take direction while it works. The next run gets this.')
    .waitFor();
  assert.equal(await steer.getByRole('radio', { name: 'Now', exact: true }).count(), 0);

  // A brief made from the last result says so, and is not repeated below.
  await taskPage(finished);
  await page.getByText('From the last result', { exact: false }).waitFor();
  assert.equal(await page.getByText('The second read is only used for a count.').count(), 1);

  // A Relay without briefs still shows directions and offers only what it can do.
  briefs = false;
  working.messages = [
    { id: 'old', role: 'user', text: 'Keep the name', at: ago(200), delivery: 'delivered' },
  ];
  await taskPage(working);
  await page.reload();
  await page.getByText('The running agent will not see it.', { exact: false }).waitFor();
  await page.getByText('Included in an earlier run', { exact: true }).waitFor();
  assert.equal(await page.getByRole('region', { name: 'Where it stands' }).count(), 0);
  assert.equal(await steer.getByRole('radio').count(), 0);
  briefs = true;
  marked = false;

  for (const theme of ['light', 'dark']) {
    await page.evaluate((theme) => localStorage.setItem('relay-theme', theme), theme);
    for (const [name, width, height] of [
      ['desktop', 1360, 1000],
      ['mobile', 390, 844],
      ['narrow', 320, 700],
    ]) {
      await page.setViewportSize({ width, height });
      await page.goto(origin + '/#overview');
      await page.reload();
      await group('Changed 2').waitFor();
      await button('Details for ' + moving.title).click();
      await check(`${theme}-${name}-overview`);
      await taskPage(working);
      await brief.waitFor();
      await check(`${theme}-${name}-task`);
      await taskPage(finished);
      await brief.waitFor();
      await check(`${theme}-${name}-derived`);
    }
  }
  assert.deepEqual(errors, [], 'No browser exceptions');
  console.log('Catch-up passed: overview, undo, brief, ledger and steering in both themes.');
} catch (error) {
  console.error(output);
  for (const open of browser?.contexts().flatMap((context) => context.pages()) || [])
    console.error(
      open.url(),
      (
        await open
          .locator('main')
          .innerText()
          .catch(() => '')
      ).slice(0, 1500),
    );
  throw error;
} finally {
  await browser?.close();
  if (server && server.exitCode === null) {
    server.kill('SIGTERM');
    await new Promise((r) => server.once('exit', r));
  }
  await rm(directory, { recursive: true, force: true });
}
