import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';

// Interleave real editor input with deliberately slow responses. All API calls stay in the page.
export async function auditChatDrafts(parent, origin) {
  const page = await parent
    .context()
    .browser()
    .newPage({
      viewport: { width: 1280, height: 860 },
      reducedMotion: 'reduce',
    });
  page.setDefaultTimeout(10000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  const chats = ['First conversation', 'Second conversation'].map((name) => ({
    id: randomUUID(),
    name,
    revision: 1,
    messages: [],
  }));
  const [first, second] = chats;
  first.orchestrator = true;
  const input = page.getByRole('textbox', { name: 'Message Relay', exact: true });
  const select = async ({ name }) => {
    await page.locator('.chat-list').getByText(name, { exact: true }).click();
    await page.getByRole('heading', { name, exact: true }).waitFor();
  };
  const sent = [];
  const release = Promise.withResolvers();
  const releasePoll = Promise.withResolvers();
  try {
    await page.route('**/api/**', (route) => route.fulfill({ json: { items: [] } }));
    await page.route('**/api/bootstrap', (route) =>
      route.fulfill({
        json: {
          token: 'a'.repeat(64),
          configRevision: 'b'.repeat(64),
          config: { repositories: [] },
        },
      }),
    );
    const tasks = ['CASE-1', 'CASE-2'].map((ticket) => ({
      id: randomUUID(),
      title: 'Duplicate task',
      ticket,
      status: 'running',
      repository: { id: 'client', name: 'Client' },
    }));
    await page.route('**/api/setup', (route) => route.fulfill({ json: [] }));
    await page.route('**/api/tasks', (route) => route.fulfill({ json: tasks }));
    await page.route('**/api/chats', (route) => route.fulfill({ json: chats }));
    for (const chat of chats) {
      await page.route('**/api/chats/' + chat.id, (route) => route.fulfill({ json: chat }));
      await page.route('**/api/chats/' + chat.id + '/send', async (route) => {
        sent.push([chat.id, route.request().postDataJSON().question]);
        if (chat === first) {
          await release.promise;
        }
        await route.fulfill({ json: {} });
      });
    }
    await page.goto(origin + '/#relay?chat=' + first.id);
    await page.getByRole('heading', { name: first.name, exact: true }).waitFor();
    await input.fill('@CASE-2');
    await page.getByRole('option').filter({ hasText: 'Duplicate task' }).click();
    assert.ok((await input.inputValue()).includes('#task/' + tasks[1].id + '/overview'));
    await input.fill('Keep my research notes');
    await select(second);
    assert.equal(await input.inputValue(), '');
    await input.fill('Independent work');
    await select(first);
    assert.equal(await input.inputValue(), 'Keep my research notes');
    const pending = page.waitForRequest((request) => request.url().endsWith(first.id + '/send'));
    await input.press('Enter');
    await pending;
    await select(second);
    assert.equal(await input.inputValue(), 'Independent work');
    await input.press('Enter');
    await page.waitForFunction(
      () => document.querySelector('.chat-composer textarea')?.value === '',
    );
    await input.fill('More work while sending');
    const response = page.waitForResponse((response) =>
      response.url().endsWith(first.id + '/send'),
    );
    release.resolve();
    await response;
    await select(first);
    await page.waitForFunction(
      () => document.querySelector('.chat-composer textarea')?.value === '',
    );
    await select(second);
    assert.equal(await input.inputValue(), 'More work while sending');
    assert.deepEqual(sent, [
      [first.id, 'Keep my research notes'],
      [second.id, 'Independent work'],
    ]);

    // A slow list poll returns the old snapshot after creation. It must not
    // redirect the composer to the existing workspace orchestrator.
    const created = { id: randomUUID(), name: 'New conversation', revision: 1, messages: [] };
    let stale = true;
    await page.route('**/api/chats', async (route) => {
      if (route.request().method() === 'POST') {
        chats.push(created);
        return route.fulfill({ json: created });
      }
      const snapshot = [...chats];
      if (stale) {
        stale = false;
        await releasePoll.promise;
      }
      return route.fulfill({ json: snapshot });
    });
    await page.route('**/api/chats/' + created.id, (route) => route.fulfill({ json: created }));
    const poll = page.waitForRequest('**/api/chats');
    await page.evaluate(() => window.dispatchEvent(new Event('relay-data-change')));
    await poll;
    await page.getByRole('button', { name: 'New chat', exact: true }).click();
    await page.getByRole('heading', { name: created.name, exact: true }).waitFor();
    releasePoll.resolve();
    await page.locator('.chat-list .active').getByText(created.name, { exact: true }).waitFor();
    assert.equal(
      new URLSearchParams(new URL(page.url()).hash.split('?')[1]).get('chat'),
      created.id,
    );
    await input.fill('Next draft');
    await select(second);
    assert.equal(await input.inputValue(), 'More work while sending');

    // Another tab queues a message just before Stop reaches the server.
    const message = (question, status) => ({
      id: randomUUID(),
      question,
      status,
      answer: '',
      toolCalls: [],
    });
    const active = message('Long response', 'running'),
      queued = message('First follow-up', 'queued'),
      extra = message('Another follow-up', 'queued');
    created.messages = [active, queued];
    const stops = [];
    await page.route('**/api/chats/' + created.id + '/stop', (route) => {
      stops.push(route.request().postDataJSON());
      if (stops.length === 1) {
        created.messages.push(extra);
        return route.fulfill({ status: 409, json: { error: 'Queue changed' } });
      }
      created.messages = [{ ...active, status: 'interrupted' }];
      return route.fulfill({ json: created });
    });
    await select(created);
    const stop = page.getByRole('button', { name: 'Stop response' });
    await stop.click();
    await page.getByText(extra.question, { exact: true }).waitFor();
    assert.equal(await input.inputValue(), 'Next draft');
    await stop.click();
    await stop.waitFor({ state: 'hidden' });
    assert.equal(
      await input.inputValue(),
      [queued.question, extra.question, 'Next draft'].join('\n\n'),
    );
    assert.deepEqual(stops, [
      { messageId: active.id, queuedIds: [queued.id] },
      { messageId: active.id, queuedIds: [queued.id, extra.id] },
    ]);
    assert.deepEqual(errors, []);
  } finally {
    release.resolve();
    releasePoll.resolve();
    await page.close();
  }
}
