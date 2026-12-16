import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';

// A real task detail and a large queue of synthetic summaries. Both windows share
// the browser profile, just as two projects open side by side would.
export async function auditContinuity(browser, origin, task) {
  const context = await browser.newContext({
    viewport: { width: 1280, height: 840 },
    reducedMotion: 'reduce',
  });
  context.setDefaultTimeout(8000);
  const problems = [];
  const check = (ok, issue) => {
    if (!ok) problems.push(issue);
  };
  const projects = Array.from({ length: 24 }, (_, i) => ({
    id: 'repo-' + i,
    name: 'Project ' + i,
  }));
  const work = Array.from({ length: 300 }, (_, i) => ({
    id: randomUUID(),
    title: 'Review change ' + i,
    repository: projects[i % projects.length],
    ticket: 'ISSUE-' + (1000 + i),
    status: i < 284 ? 'completed' : i < 288 ? 'running' : 'queued',
    updatedAt: new Date(Date.now() - i * 60000).toISOString(),
  }));
  const linked = work[299];
  linked.repositories = [
    { repository: linked.repository },
    { repository: { id: 'mobile', name: 'Mobile client' } },
  ];
  linked.waitingFor = { reason: 'Waiting for a checkout' };
  const target = { ...task, repository: projects[0], repositories: [{ repository: projects[0] }] };
  const tasks = [target, ...work];
  await context.route('**/api/tasks', (route) => route.fulfill({ json: tasks }));
  const button = (page, name) => page.getByRole('button', { name, exact: true });
  try {
    const first = await context.newPage(),
      second = await context.newPage();
    for (const page of [first, second])
      page.on('pageerror', (error) => problems.push(error.message));
    const board = '#tasks?repo=repo-0&view=list&sort=title';
    await first.goto(origin + '/' + board);
    const row = first.locator('[data-task="' + task.id + '"]');
    await row.getByRole('checkbox').check();
    await row.locator('.task-card-open').click();
    await first.locator('.task-page h1').waitFor();
    await first.reload();
    await first.locator('.task-page h1').waitFor();
    const breadcrumb = first
      .getByRole('navigation', { name: 'Breadcrumb' })
      .getByRole('link', { name: 'Tasks' });
    check(
      (await breadcrumb.getAttribute('href')) === board,
      'Reload lost the project, layout or sort',
    );
    await breadcrumb.click();
    await row.waitFor();
    check(
      await row.getByRole('checkbox').isChecked(),
      'Reading a task discarded the deck selection',
    );
    await first.goto(origin + '/#deck');
    await first.locator('.monitor-tile').first().waitFor();
    const shown = await first
      .locator('.monitor-tile')
      .evaluateAll((nodes) => nodes.map((n) => n.dataset.taskId));
    check(
      work.slice(284).every((t) => shown.includes(t.id)),
      'Live deck dropped active work behind recent history',
    );
    check(
      (await first.locator('.deck-title').innerText()).includes('12 queued'),
      'Queued work omitted from totals',
    );
    await second.goto(origin + '/#tasks?view=list&repo=mobile');
    await second.locator('.task-card').first().waitFor();
    await first.goto(origin + '/' + board);
    await row.getByRole('checkbox').check();
    await button(first, 'Open in deck').click();
    await first.locator('.monitor-tile[data-task-id="' + task.id + '"]').waitFor();
    const selectedTab = first.url();
    await second.locator('.task-pick input').first().check();
    await button(second, 'Open in deck').click();
    await second.locator('.monitor-tile[data-task-id="' + linked.id + '"]').waitFor();
    await first.reload();
    await first.locator('.monitor-tile').first().waitFor();
    check(
      first.url() === selectedTab &&
        (await first.locator('.monitor-tile[data-task-id="' + task.id + '"]').count()) === 1,
      'Another window overwrote the first pinned deck',
    );
    check(
      (await first.locator('.workspace-tabs button[aria-current]').innerText()) === 'Selection 1' &&
        (await first.locator('.workspace-tabs button').count()) === 4,
      'Expected the live workspace and both pinned decks',
    );
    const picker = second.getByRole('combobox', { name: 'Add task to grid' });
    for (const term of ['ISSUE-1299', 'Mobile client']) {
      await picker.fill(term);
      check(
        (await second.getByRole('option').filter({ hasText: linked.title }).count()) === 1,
        'Picker missed ' + term,
      );
      await picker.press('Escape');
    }
    await first.evaluate(() => {
      const save = Storage.prototype.setItem;
      Storage.prototype.setItem = function (key, value) {
        if (key === 'relay-react-deck-v1') {
          Storage.prototype.setItem = save;
          throw new DOMException('Full', 'QuotaExceededError');
        }
        return save.call(this, key, value);
      };
    });
    await button(first, 'Add workspace').click();
    await first.getByText(/Deck changes are only in this window/).waitFor();
    await button(first, 'Add workspace').click();
    await first.reload();
    await first.locator('.workspace-tabs').waitFor();
    check(
      (await first.locator('.workspace-tabs button').count()) === 6,
      'Retrying a deck save lost the earlier change',
    );
    assert.deepEqual(problems, []);
  } finally {
    await context.close();
  }
}
