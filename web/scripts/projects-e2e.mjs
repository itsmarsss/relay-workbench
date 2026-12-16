import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';

// The caller supplies a throwaway server and an existing demo task. Never start a real agent.
export async function auditProjects(browser, origin, task) {
  const context = await browser.newContext({
    viewport: { width: 1320, height: 900 },
    reducedMotion: 'reduce',
  });
  const page = await context.newPage();
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  const name = 'Release coordination ' + randomUUID().slice(0, 8);
  const main = page.locator('.projects-page');
  const dialog = page.getByRole('dialog');
  const click = (target, label) => target.getByRole('button', { name: label, exact: true }).click();
  const field = (label) => dialog.getByLabel(label, { exact: true });
  const row = main.getByRole('article', { name: task.title, exact: true });
  async function saved(label) {
    await click(dialog, label);
    await dialog.waitFor({ state: 'hidden' });
  }
  async function read() {
    const response = await context.request.get(origin + '/api/projects');
    assert.ok(response.ok());
    const entry = (await response.json()).find((p) => p.name === name);
    assert.ok(entry);
    return entry;
  }
  try {
    await page.goto(origin + '/#projects');
    await click(main, 'New project');
    for (const [label, value] of Object.entries({
      'Project name': name,
      Goal: 'Complete the release across all components',
      Owner: 'Morgan',
      Teams: 'Design, Platform',
      People: 'Riley, Alex',
      'Agent notes': 'Retain keyboard navigation.',
    }))
      await field(label).fill(value);
    await saved('Create project');
    await main.getByRole('heading', { name, exact: true }).waitFor();
    const created = await read();
    assert.ok(page.url().endsWith('#projects?id=' + created.id));
    assert.deepEqual(created.tasks, []);
    await main.getByRole('button', { name: 'Direct agent', exact: true }).waitFor();
    assert.deepEqual(created.teams, ['Design', 'Platform']);
    assert.deepEqual(created.people, ['Riley', 'Alex']);
    assert.equal(created.owner, 'Morgan');
    assert.equal(created.notes, 'Retain keyboard navigation.');
    await click(main, 'Link tasks');
    await field('Search tasks').fill(task.id);
    await dialog.getByRole('checkbox', { name: task.title, exact: true }).check();
    await saved('Link selected');
    await row.locator('.project-assign').click();
    await click(dialog, 'Riley');
    assert.equal(await field('Assignee').inputValue(), 'Riley');
    await saved('Save assignment');
    assert.deepEqual((await read()).tasks, [{ taskId: task.id, assignee: 'Riley' }]);
    await click(main, 'All projects');
    for (const search of ['Riley Platform', 'Morgan Design']) {
      await main.getByLabel('Search projects').fill(search);
      await main.getByText(name, { exact: true }).waitFor();
    }
    await main.getByText(name, { exact: true }).click();
    await click(main, 'Edit project');
    await field('Goal').fill('Keep this local change');
    // A second client saves its own copy after the browser opens the edit form.
    const { id, ...fields } = await read();
    const { token } = await (await context.request.get(origin + '/api/bootstrap')).json();
    const update = await context.request.patch(origin + '/api/projects/' + id, {
      headers: { 'X-Relay-Token': token },
      data: { ...fields, notes: 'Updated from another client.' },
    });
    assert.ok(update.ok(), await update.text());
    const conflict = page.waitForResponse(
      (r) => r.request().method() === 'PATCH' && r.url().endsWith('/api/projects/' + id),
    );
    await click(dialog, 'Save changes');
    assert.equal((await conflict).status(), 409);
    await dialog.getByRole('alert').waitFor();
    assert.equal(await field('Goal').inputValue(), 'Keep this local change');
    assert.equal((await read()).goal, created.goal);
    await click(dialog, 'Review changes');
    await dialog.getByText('Review before saving').waitFor();
    assert.equal(await field('Goal').inputValue(), 'Keep this local change');
    assert.equal(await field('Agent notes').inputValue(), 'Updated from another client.');
    await field('Goal').fill('Reviewed outcome');
    await saved('Save changes');
    assert.equal((await read()).notes, 'Updated from another client.');
    await page.setViewportSize({ width: 375, height: 800 });
    await page.reload();
    await main.getByText('Reviewed outcome', { exact: true }).waitFor();
    await row.getByText('Riley', { exact: true }).waitFor();
    assert.ok(
      await main.evaluate(
        (el) =>
          el.scrollWidth <= el.clientWidth + 1 &&
          document.documentElement.scrollWidth <= innerWidth,
      ),
    );
    await click(main, 'Archive project');
    await main.getByRole('button', { name: 'Restore project' }).waitFor();
    assert.equal((await read()).archived, true);
    assert.equal(await main.getByRole('button', { name: 'Direct agent', exact: true }).count(), 0);
    await click(main, 'All projects');
    await main.getByText(name, { exact: true }).click();
    await click(main, 'Restore project');
    await main.getByRole('button', { name: 'Archive project' }).waitFor();
    assert.equal((await read()).archived, false);
    await click(row, 'Unlink ' + task.title);
    await saved('Unlink task');
    assert.deepEqual((await read()).tasks, []);
    assert.ok((await context.request.get(origin + '/api/tasks/' + task.id)).ok());
    assert.deepEqual(errors, []);
  } finally {
    await context.close();
  }
}
