import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';

// No real repositories, agent runs or server writes during this scenario.
export async function auditDraftRecovery(parent, origin) {
  const page = await parent
    .context()
    .browser()
    .newPage({ viewport: { width: 1280, height: 860 }, reducedMotion: 'reduce' });
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  let moved = false;
  const created = [];
  const dialog = page.getByRole('dialog', { name: 'New task', exact: true });
  const open = async () => {
    await page.getByRole('button', { name: 'New task', exact: true }).click();
    await dialog.waitFor();
  };
  const field = (name) => dialog.getByLabel(name, { exact: true });
  const button = (name) => dialog.getByRole('button', { name, exact: true });
  const close = async () => {
    await page.keyboard.press('Escape');
    await dialog.waitFor({ state: 'hidden' });
  };
  const pending = (name) => dialog.getByRole('group', { name, exact: true });
  try {
    await page.route('**/api/**', (route) => route.fulfill({ json: { items: [] } }));
    await page.route('**/api/bootstrap', async (route) => {
      const repositories = ['Website', 'Service'].map((name) => ({
        id: name.toLowerCase(),
        name,
        path: '/example/' + (moved && name === 'Service' ? 'replacement' : name),
        cwd: '.',
        strategy: 'worktree',
        verificationMode: 'agent',
        instructions: '',
        checks: [],
        setup: [],
      }));
      await route.fulfill({
        json: {
          token: 'a'.repeat(64),
          configRevision: 'b'.repeat(64),
          config: { repositories },
          workflowPreview: true,
        },
      });
    });
    await page.route('**/api/tasks', async (route) => {
      if (route.request().method() !== 'POST') return route.fulfill({ json: [] });
      const body = route.request().postDataJSON();
      created.push(body);
      if (created.length === 1)
        return route.fulfill({ status: 409, json: { error: 'Try again later' } });
      await route.fulfill({ json: { id: randomUUID(), title: body.title, status: 'draft' } });
    });
    await page.route('**/api/tasks/**', (route) => route.fulfill({ json: {} }));
    await page.route('**/api/models', (route) => route.fulfill({ json: {} }));
    await page.goto(origin + '/#tasks');
    await open();
    await field('Title').fill('Review search filters');
    await field('Description').fill('Preserve **Markdown**');
    await field('Issue link or reference').fill('WEB-100');
    await dialog.getByRole('checkbox', { name: /Website/ }).check();
    await dialog.getByRole('radio', { name: 'Small change' }).check();
    await dialog.getByText('Agents and execution', { exact: true }).click();
    await dialog.getByLabel(/recommend specialists/).check();
    await field('Automatic repair rounds').fill('5');
    await close();
    await open();
    assert.equal(await field('Title').inputValue(), '');
    await field('Title').fill('Other project');
    await dialog.getByRole('checkbox', { name: /Service/ }).check();
    moved = true;
    await page.reload();
    await open();
    assert.equal(await field('Title').inputValue(), '');
    assert.equal(
      await page.evaluate(() => JSON.stringify(localStorage).includes('Review search filters')),
      false,
    );
    await pending('Other project').getByRole('button', { name: 'Restore' }).click();
    await dialog.getByText(/Repository profiles changed/).waitFor();
    assert.equal(await dialog.locator('.repository-choice input:checked').count(), 0);
    assert.equal(await button('Create draft').isDisabled(), true);
    await close();
    await open();
    await pending('Review search filters').getByRole('button', { name: 'Restore' }).click();
    assert.equal(await field('Title').inputValue(), 'Review search filters');
    assert.equal(await field('Description').inputValue(), 'Preserve **Markdown**');
    assert.equal(await field('Issue link or reference').inputValue(), 'WEB-100');
    assert.equal(await dialog.getByRole('checkbox', { name: /Website/ }).isChecked(), true);
    assert.equal(await dialog.getByRole('radio', { name: 'Small change' }).isChecked(), true);
    assert.equal(created.length, 0);
    await button('Create draft').click();
    await dialog.getByText('Try again later', { exact: true }).waitFor();
    await close();
    await open();
    await pending('Review search filters').getByRole('button', { name: 'Restore' }).click();
    await button('Create draft').click();
    await dialog.waitFor({ state: 'hidden' });
    assert.equal(created.length, 2);
    assert.equal(created[1].smartRouting, true);
    assert.equal(created[1].execution.maxRepairRounds, 5);
    assert.equal(created[1].repositoryId, 'website');
    await open();
    assert.equal(await pending('Review search filters').count(), 0);
    await pending('Other project').getByRole('button', { name: 'Discard' }).click();
    await page.reload();
    await open();
    assert.equal(await button('Restore').count(), 0);
    await field('Title').fill('Private draft');
    await field('Keep a recovery copy in this tab').uncheck();
    await close();
    await open();
    assert.equal(await button('Restore').count(), 0, 'Opting out removes the current copy');
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
}
