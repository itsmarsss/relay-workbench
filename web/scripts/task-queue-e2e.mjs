import assert from 'node:assert/strict';
import { join } from 'node:path';
import { randomUUID } from 'node:crypto';

// Use a fresh browser context so the audit retains its own layout, tabs and saved views.
export async function auditTaskQueue(parent, origin) {
  const page = await parent
    .context()
    .browser()
    .newPage({
      viewport: { width: 1280, height: 860 },
      reducedMotion: 'reduce',
    });
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  const site = { id: 'site', name: 'Website' };
  const api = { id: 'api', name: 'Service' };
  const tasks = Array.from({ length: 24 }, (_, i) => ({
    id: randomUUID(),
    title: `Queue item ${i}`,
    repository: i % 2 ? api : site,
    repositories: i % 2 ? [{ repository: api }] : [{ repository: site }, { repository: api }],
    status: 'awaiting_plan',
    taskRevision: 'a'.repeat(64),
    stage: 'plan',
    currentRun: { id: randomUUID(), harness: i % 2 ? 'codex' : 'claude', status: 'complete' },
    updatedAt: new Date(Date.now() - i * 60000).toISOString(),
  }));
  const button = (name) => page.getByRole('button', { name, exact: typeof name === 'string' });
  const choose = async (field, option) => {
    await button(field).click();
    await page.getByRole('option', { name: option }).click();
  };
  try {
    await page.route('**/api/tasks', (route) => route.fulfill({ json: tasks }));
    let fullReads = 0;
    page.on('request', (req) => {
      if (/^\/api\/tasks\/[a-f0-9-]{36}$/.test(new URL(req.url()).pathname)) fullReads++;
    });
    const items = tasks.map((task, index) => ({
      id: 'plan:' + task.id,
      kind: 'plan',
      taskId: task.id,
      taskRevision: index === 0 ? 'b'.repeat(64) : task.taskRevision,
      plan: {
        planAttemptId: 'plan-' + index,
        recommended: { id: 'one', title: 'Option ' + index },
      },
    }));
    await page.route('**/api/inbox', (route) => route.fulfill({ json: { items } }));
    await page.route('**/api/catch-up', (route) =>
      route.fulfill({
        json: {
          at: new Date().toISOString(),
          groups: [
            {
              id: 'needsYou',
              items: tasks.map((task) => ({
                taskId: task.id,
                title: task.title,
                repositories: [],
                status: task.status,
                state: '',
                changes: [],
                asks: [{ kind: 'plan', question: 'Choose an approach.', ifNothing: '', since: '' }],
              })),
            },
          ],
        },
      }),
    );
    await page.goto(origin + '/#overview');
    const focus = page.getByRole('group', { name: 'Focus on a repository' });
    const website = focus.getByRole('button', { name: /Website/ });
    await website.click();
    await page.waitForURL('**/#overview?repo=site');
    await page.reload();
    await focus.locator('[aria-pressed=true]').filter({ hasText: 'Website' }).waitFor();
    // Catch-up narrows with the filter, and leads to the same tasks on the board.
    await page.getByRole('region', { name: 'Needs you 12' }).waitFor();
    await page.getByRole('link', { name: 'All waiting tasks' }).click();
    await page.locator('.task-card').nth(11).waitFor();
    assert.equal(await page.locator('.task-card').count(), 12);
    await page.goBack();
    await focus.locator('[aria-pressed=true]').filter({ hasText: 'Website' }).waitFor();
    await button('All repositories').click();
    await page.waitForURL('**/#overview');
    await page.goto(origin + '/#tasks?view=list');
    await page.locator('.task-card').nth(23).waitFor();
    await button('Board').click();
    await button('Approve recommended').nth(22).waitFor();
    assert.equal(await button('Approve recommended').count(), 23, 'No shortcut for a stale plan');
    assert.equal(fullReads, 0, 'Listing plans uses the inbox without loading every task history');
    await button('List').click();
    await choose(/^Filter repository:/, 'Website');
    assert.equal(await page.locator('.task-card').count(), 12);
    await choose(/^Filter repository:/, 'Service');
    assert.equal(await page.locator('.task-card').count(), 24);
    await page.getByLabel('Cross-repo only').check();
    assert.equal(await page.locator('.task-card').count(), 12);
    await choose(/^Filter agent:/, /Claude/);
    await button('Save view').click();
    await page.getByLabel('View name').fill('Release review');
    await page.getByRole('dialog').getByRole('button', { name: 'Save view' }).click();
    await button('Manage view').waitFor();
    await page.reload();
    await page.locator('.task-card').nth(11).waitFor();
    await button('Clear filters').click();
    await page.getByLabel('Select Queue item 1 for deck', { exact: true }).check();
    await choose(/^Saved views:/, 'Release review');
    assert.equal(await page.locator('.task-card').count(), 12);
    assert.equal(await page.locator('.task-pick input:checked').count(), 0);
    await button('Select first 7').click();
    await button('Board').click();
    assert.equal(await page.locator('.task-pick input:checked').count(), 7);
    assert.equal(await page.locator('.task-pick input:disabled').count(), 5);
    for (const width of [320, 768, 1280]) {
      await page.setViewportSize({ width, height: 860 });
      assert.ok(
        await page.locator('main').evaluate((main) => main.scrollWidth <= main.clientWidth + 1),
        'Selection fits at ' + width,
      );
    }
    await button('Open in deck').click();
    await page.locator('.monitor-tile').nth(7).waitFor();
    const selected = await page
      .locator('.monitor-tile')
      .evaluateAll((els) => els.map((el) => el.dataset.taskId));
    assert.deepEqual(
      selected,
      [
        tasks[1].id,
        ...tasks
          .filter((_, i) => i % 2 === 0)
          .slice(0, 7)
          .map((t) => t.id),
      ],
      'Pinned selection retains a pick across filter changes',
    );
    // Exercise recent tasks in a crowded workspace, including a narrow, short window.
    const labels = [
      'Keep unsaved comments when switching between two open reviews in the same workspace',
      'Review release notes',
      'Restore the last selected project after a restart',
      'Update installation guide',
    ];
    labels.forEach((label, i) => (tasks[i].title = label));
    const visits = tasks.slice(0, 4).map(({ id }) => ({ id, tab: 'overview' }));
    await page.evaluate(
      (items) => localStorage.setItem('relay-visits', JSON.stringify(items)),
      visits,
    );
    await page.goto(origin + '/#tasks?view=list');
    await page.reload();
    const recent = page.locator('.recent-tasks button');
    await recent.nth(3).waitFor();
    const hint = page.locator('.text-hint');
    const capture = async (name) => {
      if (process.env.RELAY_TEST_ARTIFACTS)
        await page.screenshot({ path: join(process.env.RELAY_TEST_ARTIFACTS, name + '.png') });
    };
    await recent.first().locator('span').hover();
    await hint.waitFor();
    assert.equal(await hint.textContent(), labels[0]);
    assert.equal(await recent.first().getAttribute('title'), null);
    const bounds = await hint.boundingBox();
    assert.ok(
      bounds.width <= 320 && bounds.x >= (await page.locator('.sidebar').boundingBox()).width,
    );
    await capture('recent-preview');
    await page.keyboard.press('Escape');
    await hint.waitFor({ state: 'hidden' });
    await recent.nth(1).locator('span').hover();
    await page.waitForTimeout(550);
    assert.ok(await hint.isHidden(), 'Short labels need no preview');
    await page.setViewportSize({ width: 960, height: 460 });
    await page.getByRole('separator', { name: 'Resize sidebar' }).press('Home');
    await recent.last().scrollIntoViewIfNeeded();
    const tools = page.locator('.workspace-tools');
    const last = await recent.last().boundingBox();
    const footer = await tools.boundingBox();
    assert.ok(last.y + last.height <= footer.y + 1 && footer.y + footer.height <= 460);
    await capture('recent-short');
    const clipped = page.locator('.task-card-copy strong').first();
    await clipped.hover();
    await hint.waitFor();
    const cardHint = await hint.boundingBox();
    assert.ok(cardHint.x + cardHint.width <= 960 && cardHint.y + cardHint.height <= 460);
    await page.keyboard.press('Escape');
    await page.locator('.recent-tasks summary').click();
    await button('Collapse sidebar').click();
    await button('Expand sidebar').waitFor();
    await page.keyboard.press('Tab');
    await hint.waitFor();
    assert.equal(await hint.textContent(), 'Overview');
    await capture('recent-collapsed');
    await button('Expand sidebar').click();
    await page.locator('.recent-tasks summary').waitFor();
    assert.ok(await recent.first().isHidden(), 'Keep the recent list folded');
    await page.setViewportSize({ width: 390, height: 844 });
    await button(/^Filters/).click();
    await page.getByLabel('Cross-repo only').check();
    await button(/^Filters/).click();
    assert.ok(await page.getByLabel('Cross-repo only').isHidden());
    assert.equal(await page.locator('.task-card').count(), 12);
    await button('Filters (1)').waitFor();
    await button('Clear filters').click();
    assert.equal(await page.locator('.task-card').count(), 24);
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
}
