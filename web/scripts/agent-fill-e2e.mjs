// Render the four real forms with a mock provider. Advance the stream only
// after checking what a person can see and do between fields.
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';
import { build } from 'esbuild';
import { chromium } from 'playwright';

const bundle = await build({
  stdin: {
    resolveDir: fileURLToPath(new URL('../src/', import.meta.url)),
    loader: 'tsx',
    contents: `
    import {createRoot} from 'react-dom/client';
    import {DraftComposer} from './DraftComposer';
    import {DirectPage} from './DirectPage';
    import {MemoryEditor} from './MemoryEditor';
    import {ProjectsPage} from './ProjectsPage';
    import {SessionProvider} from './Session';
    import './styles.css';
    const config = {
      workspaceAgent: {provider: 'codex'},
      repositories: [{id:'repo',name:'Example',path:'/example',cwd:'.',strategy:'worktree'}],
    };
    const unexpected = () => {window.submitted = true};
    const props = {
      config, projects: [], tasks: [], loading: false, error: '', projectId: '',
      onCreate: unexpected, onTalk: unexpected, onSaved: unexpected, onNavigate: unexpected,
    };
    createRoot(document.querySelector('main')).render(
      <SessionProvider value={{bootstrap: {config, token: 'fixture'}, refresh: async () => {}}}>
        {location.hash === '#task' ? <DraftComposer {...props} /> :
          location.hash === '#memory' ?
            <MemoryEditor edit={{}} tasks={[]} taskOptions={[]} repos={[]} current={[]} taskId="" onSave={unexpected} /> :
          location.hash === '#project' ? <ProjectsPage {...props} /> : <DirectPage {...props} />}
      </SessionProvider>
    );
    `,
  },
  bundle: true,
  write: false,
  outdir: 'unused',
  jsx: 'automatic',
  define: { 'process.env.NODE_ENV': '"production"' },
});

function mockProvider() {
  window.calls = [];
  window.modelRequests = 0;
  window.fetch = async (input, init) => {
    const request = new Request(input, init);
    if (request.method === 'GET' && request.url === 'http://fixture.invalid/api/models') {
      window.modelRequests++;
      return Response.json({ codex: { models: [] } });
    }
    // The new task form reads the skills a task can require.
    if (request.method === 'GET' && request.url === 'http://fixture.invalid/api/skills')
      return Response.json({ entries: [], proposals: [], defaultStyle: '' });
    const call = {
      path: request.url,
      method: request.method,
      token: request.headers.get('X-Relay-Token'),
      contentType: request.headers.get('Content-Type')?.split(';')[0],
    };
    window.calls.push(call);
    call.body = await request.json().catch(() => null);
    return new Response(
      new ReadableStream({
        start(controller) {
          request.signal.addEventListener('abort', () => {
            call.aborted = true;
            controller.error(request.signal.reason);
          });
          window.send = (row) => {
            const bytes = new TextEncoder().encode(JSON.stringify(row) + '\n');
            // Split inside a multibyte character or the JSON key.
            const split = bytes.findIndex((byte) => byte >= 128) + 1 || 3;
            controller.enqueue(bytes.slice(0, split));
            controller.enqueue(bytes.slice(split));
            if (row.done || row.error) controller.close();
          };
        },
      }),
      { headers: { 'Content-Type': 'application/x-ndjson' } },
    );
  };
}

const cases = [
  ['task', 'Title', 'description', 'Description'],
  ['project', 'Project name', 'goal', 'Goal'],
  ['memory', 'Title', 'content', 'Content'],
  ['direct', 'Session name', 'description', 'Task description'],
];
const browser = await chromium.launch({
  headless: true,
  ...(process.env.RELAY_CHROME ? { executablePath: process.env.RELAY_CHROME } : {}),
});
try {
  for (const [view, name, field, label] of cases) {
    const page = await browser.newPage({ viewport: { width: 390, height: 820 } });
    page.setDefaultTimeout(5000);
    const failures = [];
    page.on('pageerror', (error) => failures.push(error.message));
    await page.route('**/*', (route) => {
      if (
        route.request().isNavigationRequest() &&
        route.request().url() === 'http://fixture.invalid/'
      )
        return route.fulfill({ contentType: 'text/html', body: '<!doctype html><main></main>' });
      failures.push(route.request().url());
      return route.abort();
    });
    await page.goto('http://fixture.invalid/#' + view);
    await page.evaluate(mockProvider);
    await page.addStyleTag({
      content: bundle.outputFiles.find((f) => f.path.endsWith('.css')).text,
    });
    await page.addScriptTag({
      content: bundle.outputFiles.find((f) => f.path.endsWith('.js')).text,
    });
    const button = (name) => page.getByRole('button', { name, exact: true });
    const textbox = (name) => page.getByRole('textbox', { name, exact: true });
    const send = (row) => page.evaluate((row) => window.send(row), row);
    const title = textbox(name);
    const source = textbox('Context to autofill');
    const open = button('Start with AI');
    const link = 'https://example.org/issues/42';
    const input = 'Plan the café update.\n' + link;
    const manual = view === 'project' || view === 'direct';
    if (view === 'project') await button('New project').click();
    if (manual) await title.fill('Keep this name');
    await open.click();
    await source.fill(input);
    const form = page.locator('form').filter({ has: source });
    assert.equal(await form.getByRole('textbox').count(), 1);
    assert.match(await form.innerText(), /codex/i);
    assert.deepEqual(await page.evaluate(() => window.calls), []);
    assert.equal(await page.evaluate(() => window.modelRequests), 0);
    const fill = button('Fill with AI');
    const stop = button('Stop filling');
    let attempts = 0;
    async function start(shortcut = false) {
      if (shortcut) await source.press('Control+Enter');
      else await fill.click();
      await stop.waitFor();
      await page.waitForFunction((n) => window.calls[n - 1]?.body !== undefined, ++attempts);
      assert.deepEqual(await page.evaluate(() => window.calls.at(-1)), {
        method: 'POST',
        path: 'http://fixture.invalid/api/form-fill',
        token: 'fixture',
        contentType: 'application/json',
        body: { kind: view === 'direct' ? 'task' : view, source: input },
      });
    }
    if (view === 'task' || view === 'memory') {
      await start();
      await send({ field, value: 'Incomplete draft' });
      await page.getByText('Incomplete draft').waitFor();
      if (view === 'memory') await page.keyboard.press('Escape');
      else await stop.click();
      await page.waitForFunction(() => window.calls[0].aborted);
      assert.equal(
        await page.evaluate(() => window.calls.length),
        1,
        'Cancel restarted the request',
      );
      if (view === 'memory') {
        await open.waitFor();
        assert.equal(await textbox(label).inputValue(), '');
      } else await fill.waitFor();
      assert.equal(await source.inputValue(), input);
      assert.ok(await source.isEditable());
      if (view === 'memory') await open.click();
    }
    if (view === 'task') {
      await start();
      await send({ error: 'Provider unavailable' });
      await page.getByText(/Provider unavailable/).waitFor();
      assert.equal(await source.inputValue(), input);
      assert.ok(await source.isEditable());
    }
    await start(view === 'memory');
    const detail =
      'Check the café layout on mobile.' + (view === 'project' ? ' More details.'.repeat(80) : '');
    await send({ field, value: detail });
    await page.getByText(detail).waitFor();
    assert.ok(await stop.isVisible());
    assert.equal(await form.getByRole('textbox').count(), 1);
    await send({ field: view === 'project' ? 'name' : 'title', value: 'Generated name' });
    await form.getByText(manual ? 'Keeping your entry' : 'Generated name').waitFor();
    if (view === 'project') {
      await page.addScriptTag({
        path: fileURLToPath(new URL('../node_modules/axe-core/axe.min.js', import.meta.url)),
      });
      const issues = await page
        .locator('.context-modal[open]')
        .evaluate(async (dialog) => (await window.axe.run(dialog)).violations.map((v) => v.id));
      assert.deepEqual(issues, []);
    }
    await send({ done: true });
    await page.getByRole('dialog', { name: /with AI/ }).waitFor({ state: 'hidden' });
    await open.waitFor();
    assert.equal(await title.inputValue(), manual ? 'Keep this name' : 'Generated name');
    assert.equal(await textbox(label).inputValue(), detail);
    const reference =
      { project: 'Agent notes', memory: 'Evidence' }[view] || 'Issue link or reference';
    assert.ok((await textbox(reference).inputValue()).includes(link));
    await page.getByText('Original input', { exact: true }).click();
    await page.locator('details[open]').getByText(input, { exact: true }).waitFor();
    await textbox(label).fill('Reviewed and edited');
    if (view === 'task') {
      await page.getByText('Agents and execution', { exact: true }).click();
      await page.getByRole('spinbutton', { name: /Stage budget/ }).waitFor();
      await page.waitForFunction(() => window.modelRequests > 0);
      assert.equal(await page.evaluate(() => window.modelRequests), 1);
    }
    assert.equal(await page.evaluate(() => window.calls.length), attempts);
    assert.equal(await page.evaluate(() => window.submitted), undefined);
    assert.deepEqual(failures, []);
    await page.close();
  }
} finally {
  await browser.close();
}
