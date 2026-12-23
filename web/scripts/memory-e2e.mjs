import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import { rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import axe from 'axe-core';

// Use the disposable audit server's real memory store and tasks. A separate context
// keeps the phone viewport, theme, browser history and preferences local to this test.
export async function auditMemory(page, origin) {
  const { token, config } = await (await fetch(origin + '/api/bootstrap')).json();
  const [first, second] = await (await fetch(origin + '/api/tasks')).json();
  const project = config.repositories[0];
  assert(first && second && project, 'Create the audit fixtures before testing memory.');
  const prefix = 'Audit ' + randomUUID().slice(0, 8) + ' ';
  const shared = prefix + 'Shared';
  const privateNote = prefix + 'Task';
  const captured = prefix + 'Capture';
  const cited = prefix + 'Cited';
  assert(project.path.includes('relay-ui-audit-'), 'Only write to a disposable repository.');
  const guide = 'memory-guide.md';
  const guidePath = join(project.path, guide);
  async function api(method, body, id = '') {
    const response = await fetch(origin + '/api/memories' + (id ? '/' + id : ''), {
      method,
      headers: { 'X-Relay-Token': token, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    assert(response.ok, 'Memory request failed with HTTP ' + response.status);
    return response.json();
  }
  const tab = await page
    .context()
    .browser()
    .newPage({ viewport: { width: 1280, height: 940 }, reducedMotion: 'reduce' });
  tab.setDefaultTimeout(10000);
  const errors = [];
  tab.on('pageerror', (e) => errors.push(e.message));
  const button = (name, root = tab) => root.getByRole('button', { name, exact: true });
  const entry = (title) =>
    tab
      .locator('.memory-entry')
      .filter({ has: tab.getByRole('heading', { name: title, exact: true }) });
  const dialog = tab.getByRole('dialog');
  const titleField = dialog.getByRole('textbox', { name: 'Title', exact: true });
  async function check(label) {
    // Measure settled colors and geometry after theme and dialog transitions.
    await tab.evaluate(() =>
      Promise.all(
        document
          .getAnimations()
          .filter((a) => a.effect?.getComputedTiming().iterations !== Infinity)
          .map((a) => a.finished.catch(() => {})),
      ),
    );
    const wide = await tab.evaluate(() =>
      Array.from(document.querySelectorAll('.memory-library,.memory-entry,.editor-modal-body,main'))
        .filter((el) => el.scrollWidth > el.clientWidth + 1)
        .map((el) => el.className),
    );
    assert.deepEqual(wide, [], label + ' fits the viewport');
    await tab.evaluate(axe.source);
    const issues = await tab.evaluate(async () =>
      (
        await axe.run(
          document.querySelector('dialog[open]') || document.querySelector('.memory-library'),
        )
      ).violations.map((x) => ({ rule: x.id, target: x.nodes[0]?.target })),
    );
    assert.deepEqual(issues, [], label + ' accessibility');
  }
  try {
    await api('POST', {
      title: shared,
      content: 'Prefer focused checks.',
      status: 'proposed',
      scope: 'global',
    });
    const note = await api('POST', {
      title: privateNote,
      content: 'Round at the end.',
      evidence: 'Rounding fixture',
      scope: 'task',
      targetId: first.id,
    });
    await tab.goto(origin + '/#memory');
    await entry(privateNote).waitFor();
    await check('Desktop memory library');
    await button('Review suggestion', entry(shared)).click();
    await button('Approve memory').click();
    await button('Disable', entry(shared)).click();
    await button('Enable', entry(shared)).click();
    await button('Enable memory').click();
    await button('Disable', entry(shared)).waitFor();

    // A cited file changes, a person confirms, then the file goes missing.
    await writeFile(guidePath, 'one');
    await api('POST', {
      title: cited,
      content: 'Follow the guide.',
      evidence: 'Seen in ' + guide + ':1',
      scope: 'project',
      targetId: project.id,
    });
    const refresh = () => tab.evaluate(() => dispatchEvent(new Event('relay-data-change')));
    await refresh();
    await entry(cited)
      .getByText(/^Checked · no change since .* in memory-guide\.md$/)
      .waitFor();
    await writeFile(guidePath, 'two');
    await refresh();
    await entry(cited)
      .getByText(/^memory-guide\.md changed since /)
      .waitFor();
    await check('Changed memory');
    if (process.env.RELAY_TEST_ARTIFACTS)
      await tab.screenshot({ path: join(process.env.RELAY_TEST_ARTIFACTS, 'memory-changed.png') });
    await button('Confirm', entry(cited)).click();
    await tab.getByText('Memory confirmed.', { exact: true }).waitFor();
    await entry(cited)
      .getByText(/^Checked · no change since /)
      .waitFor();
    await rm(guidePath);
    await refresh();
    await entry(cited).getByText('memory-guide.md is missing', { exact: true }).waitFor();
    await button('Confirm', entry(cited)).click();
    await tab.getByText(/Relay still cannot check memory-guide\.md/).waitFor();
    await button('Disable', entry(cited)).click();
    await button('Enable', entry(cited)).waitFor();

    await button('Edit', entry(privateNote)).click();
    await titleField.fill('Unsaved draft');
    await api('PATCH', { revision: note.revision, content: 'New evidence.' }, note.id);
    await tab.evaluate(() => dispatchEvent(new Event('relay-data-change')));
    await dialog.getByRole('alert').waitFor();
    assert(await button('Save memory').isDisabled());
    assert.equal(await titleField.inputValue(), 'Unsaved draft');
    await button('Cancel').click();
    await tab.goto(origin + '/#memory?task=' + first.id + '&add=1');
    await titleField.fill(captured);
    await dialog
      .getByRole('textbox', { name: 'Content', exact: true })
      .fill('Keep invoice precision.');
    await button('Save memory').click();
    await entry(captured).waitFor();
    await entry(privateNote).waitFor();
    await entry(shared).waitFor();
    const saved = (await api('GET')).find((row) => row.title === captured);
    assert.equal(saved.scope, 'task');
    assert.equal(saved.targetId, first.id);

    await tab.getByRole('button', { name: /^Preview for task:/ }).click();
    await tab.getByRole('combobox', { name: 'Search Preview for task' }).fill(second.id);
    await tab.getByRole('option').first().click();
    await tab.waitForURL(origin + '/#memory?task=' + second.id);
    await entry(shared).waitFor();
    assert.equal(await entry(privateNote).count(), 0);
    assert.equal(await entry(captured).count(), 0);
    await tab.setViewportSize({ width: 375, height: 800 });
    await tab.evaluate(() => localStorage.setItem('relay-theme', 'dark'));
    await tab.reload();
    await entry(shared).waitFor();
    await check('Mobile task preview');
    await button('Add memory').click();
    await dialog.waitFor();
    await check('Mobile memory editor');
    await button('Cancel').click();
    await tab.goto(origin + '/#memory');
    await button('Promote', entry(captured)).click();
    await tab.getByRole('button', { name: /^Memory repository:/ }).click();
    await tab.getByRole('option', { name: project.name, exact: true }).click();
    await button('Move memory').click();
    await entry(captured).getByText(project.name, { exact: true }).waitFor();
    const moved = (await api('GET')).find((row) => row.id === saved.id);
    assert.equal(moved.scope, 'project');
    assert.equal(moved.targetId, project.id);
    await button('Delete', entry(captured)).click();
    await button('Delete memory').click();
    await entry(captured).waitFor({ state: 'detached' });
    await tab.getByRole('searchbox', { name: 'Search memories' }).fill('Rounding fixture');
    await entry(privateNote).waitFor();
    assert.equal(await entry(shared).count(), 0);
    await check('Filtered mobile library');
    assert.deepEqual(errors, []);
  } finally {
    await tab.close();
    await rm(guidePath, { force: true });
    for (const row of await api('GET')) {
      if (row.title.startsWith(prefix)) await api('DELETE', { revision: row.revision }, row.id);
    }
  }
}
