import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { join } from 'node:path';
import axe from 'axe-core';

// Runs inside the UI audit, against its disposable server and fake agent.
export async function auditSkills(page, origin) {
  const { token, config } = await (await fetch(origin + '/api/bootstrap')).json();
  const [task] = await (await fetch(origin + '/api/tasks')).json();
  const repository = config.repositories[0];
  assert(repository.path.includes('relay-ui-audit-'), 'Only use a disposable server.');
  async function api(method, path, body, status = 0) {
    const response = await fetch(origin + path, {
      method,
      headers: { 'X-Relay-Token': token, 'Content-Type': 'application/json' },
      ...(body ? { body: JSON.stringify(body) } : {}),
    });
    if (status) assert.equal(response.status, status);
    else assert(response.ok, path + ' failed with HTTP ' + response.status);
    return response.json();
  }
  const tab = await page
    .context()
    .browser()
    .newPage({ viewport: { width: 1280, height: 940 }, reducedMotion: 'reduce' });
  tab.setDefaultTimeout(10000);
  const errors = [];
  let chat;
  tab.on('pageerror', (error) => errors.push(error.message));
  const button = (name, root = tab) => root.getByRole('button', { name, exact: true });
  const dialog = tab.getByRole('dialog');
  const entry = (name) =>
    tab
      .locator('.memory-entry')
      .filter({ has: tab.getByRole('heading', { name, exact: true }) })
      .first();
  async function check(label, shot) {
    await tab.evaluate(() =>
      Promise.all(
        document
          .getAnimations()
          .filter((a) => a.effect?.getComputedTiming().iterations !== Infinity)
          .map((a) => a.finished.catch(() => {})),
      ),
    );
    const wide = await tab.evaluate(() =>
      [...document.querySelectorAll('.skills-page,.memory-entry,.editor-modal-body,main')]
        .filter((el) => el.scrollWidth > el.clientWidth + 1)
        .map((el) => el.className),
    );
    assert.deepEqual(wide, [], label + ' fits the viewport');
    await tab.evaluate(axe.source);
    const issues = await tab.evaluate(async () =>
      (
        await axe.run(document.querySelector('dialog[open]') || document.querySelector('main'))
      ).violations.map((x) => ({ rule: x.id, target: x.nodes[0]?.target })),
    );
    assert.deepEqual(issues, [], label + ' accessibility');
    if (shot && process.env.RELAY_TEST_ARTIFACTS) {
      await mkdir(process.env.RELAY_TEST_ARTIFACTS, { recursive: true });
      await tab.screenshot({ path: join(process.env.RELAY_TEST_ARTIFACTS, shot + '.png') });
    }
  }
  try {
    await tab.goto(origin + '/#skills');
    await tab.getByText('Relay’s built-in style', { exact: true }).waitFor();
    await check('Empty skills page', 'skills-empty');

    // The writing style: start from an example, see its effect, then go back to the default.
    await button('Write your own').click();
    await dialog.getByRole('button', { name: /^Example:/ }).click();
    await tab.getByRole('option', { name: /^Answer first/ }).click();
    await dialog.getByText('Example of a result in this style').waitFor();
    await check('Writing style editor', 'skills-style');
    await button('Save style', dialog).click();
    await entry('Your style').getByText('On', { exact: true }).waitFor();
    await button('Use Relay’s default').click();
    await entry('Your style').getByText('Off', { exact: true }).waitFor();
    await button('Turn on How agents write to you').click();
    await entry('Your style').getByText('On', { exact: true }).waitFor();

    await button('Add instruction').click();
    await dialog.getByRole('textbox', { name: 'Title' }).fill('Ask before new dependencies');
    await dialog
      .getByRole('textbox', { name: 'Instruction' })
      .fill('Never add a dependency without asking me first.');
    await dialog.getByRole('checkbox', { name: 'Solution design' }).check();
    await dialog.getByRole('checkbox', { name: 'Implementation' }).check();
    await dialog.getByRole('checkbox', { name: 'Chats' }).check();
    await check('Instruction editor', 'skills-instruction');
    await button('Save instruction', dialog).click();
    await entry('Ask before new dependencies')
      .getByText('Solution design, Implementation, Chats')
      .waitFor();

    await button('Add skill').click();
    await dialog.getByRole('button', { name: /^Example:/ }).click();
    await tab.getByRole('option', { name: /^fix-flaky-test/ }).click();
    await button('Preview', dialog).click();
    await dialog.locator('.markdown-preview li').first().waitFor();
    await check('Skill editor', 'skills-skill');
    await button('Save skill', dialog).click();
    await entry('fix-flaky-test').waitFor();

    // An imported file stays off until the person turns it on, and says what it left behind.
    await tab.locator('input[type=file]').setInputFiles({
      name: 'SKILL.md',
      mimeType: 'text/markdown',
      buffer: Buffer.from(
        '---\nname: release-notes\ndescription: Use when writing release notes.\nallowed-tools: Bash(git *)\n---\n\nRead [the template](template.md).\n',
      ),
    });
    await dialog.getByText(/^Not carried over: allowed-tools/).waitFor();
    assert.equal(await dialog.getByRole('checkbox', { name: 'Turned on' }).isChecked(), false);
    await check('Import', 'skills-import');
    await button('Save skill', dialog).click();
    await entry('release-notes').getByText('Off', { exact: true }).waitFor();

    // A suggested version leaves the current one in place until the exact text is approved.
    await api('POST', '/api/skill-proposals', {
      name: 'fix-flaky-test',
      description: 'Use when a test fails now and then.',
      content: 'Measure first. Then find the shared state.',
      reason: 'The shorter list was enough to fix two tests.',
      taskId: task.id,
    });
    await tab.evaluate(() => dispatchEvent(new Event('relay-data-change')));
    await tab.getByText('New version of your skill').waitFor();
    await tab.getByRole('button', { name: /^Skills 1/ }).waitFor();
    await check('Suggestion', 'skills-suggestion');
    let library = await api('GET', '/api/skills');
    let skill = library.entries.find((row) => row.name === 'fix-flaky-test');
    assert.equal(skill.version, 1);
    await button('Review fix-flaky-test').click();
    await dialog.getByText('Compare with your version 1').click();
    await check('Suggestion review', 'skills-review');
    await button('Approve this text', dialog).click();
    await tab.getByText('New version of your skill').waitFor({ state: 'detached' });
    library = await api('GET', '/api/skills');
    skill = library.entries.find((row) => row.name === 'fix-flaky-test');
    assert.equal(skill.version, 2);
    assert.equal(skill.content, 'Measure first. Then find the shared state.');

    // Require it on a task and read the exact text the next stage gets.
    await tab.goto(origin + '/#task/' + task.id + '/overview');
    await tab.getByRole('button', { name: /^Require a skill:/ }).click();
    await tab.getByRole('option', { name: /^fix-flaky-test/ }).click();
    await button('Stop requiring fix-flaky-test').waitFor();
    await tab.locator('.task-skills').scrollIntoViewIfNeeded();
    await check('Task skills', 'skills-task');
    await tab.goto(origin + '/#skills?task=' + task.id);
    await tab.getByText(/The person asked for these on this work/).waitFor();
    await tab.getByRole('button', { name: /^Stage:/ }).click();
    await tab.getByRole('option', { name: 'Solution design' }).click();
    await tab.getByText(/Never add a dependency without asking/).waitFor();
    await check('Preview', 'skills-preview');

    // Ask for a skill by name in a chat; the answer says what it was given.
    chat = await api('POST', '/api/chats', { name: 'Skill audit', mode: 'operator' });
    await tab.goto(origin + '/#relay?chat=' + chat.id);
    await tab.getByRole('heading', { name: 'Skill audit', exact: true }).waitFor();
    const composer = tab.getByRole('textbox', { name: 'Message Relay' });
    await composer.fill('/fix');
    await tab.getByRole('option', { name: /^fix-flaky-test/ }).waitFor();
    await check('Skill suggestions in chat', 'skills-chat-name');
    await composer.press('Enter');
    assert.equal(await composer.inputValue(), '/fix-flaky-test ');
    await tab.waitForFunction(() => document.activeElement?.selectionStart === 16);
    await composer.pressSequentially('on the export test');
    await composer.press('Enter');
    await tab.getByText(/^Given 3 of your/).click();
    await tab.getByText('fix-flaky-test · version 2 · asked for by name').waitFor();
    await tab.getByText('Audit answer', { exact: true }).last().waitFor();
    await check('Chat receipt', 'skills-chat');
    await tab.goto(origin + '/#skills');
    await entry('fix-flaky-test')
      .getByText(/^Last used/)
      .click();
    await entry('fix-flaky-test')
      .getByText(/asked for by name/)
      .waitFor();
    await check('Skills page', 'skills-page');

    await tab.evaluate(() => localStorage.setItem('relay-theme', 'dark'));
    await tab.reload();
    await entry('fix-flaky-test').waitFor();
    await tab.setViewportSize({ width: 390, height: 844 });
    await check('Phone skills page', 'skills-phone');
    await button('Edit Ask before new dependencies').click();
    await dialog.waitFor();
    await check('Phone editor', 'skills-phone-editor');
    await button('Cancel', dialog).click();
    await button('Delete release-notes').click();
    await button('Delete', dialog).click();
    await entry('release-notes').waitFor({ state: 'detached' });
    assert.deepEqual(errors, []);
  } finally {
    if (process.env.RELAY_TEST_ARTIFACTS)
      await tab
        .screenshot({ path: join(process.env.RELAY_TEST_ARTIFACTS, 'skills-last.png') })
        .catch(() => {});
    await tab.close();
    if (chat) {
      const { revision } = await api('GET', '/api/chats/' + chat.id);
      await api('DELETE', '/api/chats/' + chat.id, { revision });
    }
    await api('PUT', '/api/tasks/' + task.id + '/skills', { required: [] });
    for (const row of (await api('GET', '/api/skills')).entries)
      await api('DELETE', '/api/skills/' + row.id, { revision: row.revision });
  }
}
