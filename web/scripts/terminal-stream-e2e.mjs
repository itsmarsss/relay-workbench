// Render the real terminal emulator against in-memory streams only.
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
      import {SessionProvider} from './Session';
      import {Screen} from './TerminalPanel';
      import '@xterm/xterm/css/xterm.css';
      const root = createRoot(document.querySelector('main'));
      const session = {bootstrap: {token: 'test'}, refresh: async () => {}};
      window.unmount = () => root.unmount();
      window.render = ids => root.render(
        <SessionProvider value={session}>
          {ids.map(id => <section key={id} id={id} className="pane">
            <output/>
            <div className="terminal-raw">
              <Screen taskId={id} info={{session: id, interactive: true}}
                output={'\\x1b[32mPreview ' + id + '\\x1b[0m'}
                onWindows={() => {}}
                onStatus={value => document.getElementById(id).querySelector('output').textContent = value}
              />
            </div>
          </section>)}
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

function fixture(fallback) {
  if (fallback) Object.defineProperty(navigator, 'locks', { value: undefined });
  window.streams = new Map();
  window.inputs = [];
  window.fetch = async (path, { signal, body }) => {
    const id = path.split('/')[3];
    if (path.endsWith('/terminal-input')) {
      const msg = JSON.parse(body);
      if (msg.type === 'input') window.inputs.push([id, msg.session, msg.data]);
      return Response.json({});
    }
    if (!path.includes('terminal-stream?session=' + id)) throw new Error('Unexpected request');
    return new Response(
      new ReadableStream({
        start(controller) {
          const snapshot = () =>
            controller.enqueue(
              new TextEncoder().encode(
                'data: ' +
                  JSON.stringify({
                    type: 'snapshot',
                    cols: 80,
                    rows: 20,
                    pane: id,
                    data: btoa('view ' + id),
                  }) +
                  '\n\n',
              ),
            );
          const close = () => {
            if (window.streams.delete(id)) controller.close();
            signal.removeEventListener('abort', close);
          };
          window.streams.set(id, { close, snapshot });
          signal.addEventListener('abort', close);
          if (!window.delay) snapshot();
        },
      }),
    );
  };
}

const browser = await chromium.launch({
  ...(process.env.RELAY_CHROME ? { executablePath: process.env.RELAY_CHROME } : {}),
});
try {
  for (const fallback of [false, true]) {
    const context = await browser.newContext();
    context.setDefaultTimeout(5000);
    const errors = [];
    await context.route('**/*', (route) =>
      route.fulfill({
        contentType: 'text/html',
        body: '<!doctype html><style>.live-terminal-screen{height:270px;width:580px}</style><main></main>',
      }),
    );
    async function open(ids) {
      const page = await context.newPage();
      page.on('pageerror', (err) => errors.push(err.message));
      await page.goto('http://127.0.0.1/');
      await page.evaluate(fixture, fallback);
      for (const file of bundle.outputFiles)
        if (file.path.endsWith('.js')) await page.addScriptTag({ content: file.text });
        else if (file.path.endsWith('.css')) await page.addStyleTag({ content: file.text });
      await page.evaluate((ids) => window.render(ids), ids);
      return page;
    }
    const main = await open(['a', 'b', 'c']);
    const count = (page, n) => page.waitForFunction((n) => window.streams.size === n, n);
    await count(main, 3);
    const other = fallback ? main : await open(['d']);
    if (fallback) await main.evaluate(() => window.render(['a', 'b', 'c', 'd']));
    await other.getByText('Preview d', { exact: true }).waitFor();
    assert.equal(await other.locator('#d textarea').isVisible(), false);
    // A pane covered by the focused pane keeps its emulator and releases its stream.
    await main.evaluate(() => {
      document.querySelector('#a').inert = true;
    });
    await other.locator('#d output').getByText('You have control').waitFor();
    assert.equal(await main.evaluate(() => window.streams.has('a')), false);
    await main.evaluate(() => {
      document.querySelector('#a').inert = false;
    });
    await main.getByText('Preview a', { exact: true }).waitFor();
    await other.evaluate(() => {
      document.querySelector('#d .terminal-raw').hidden = true;
    });
    await main.locator('#a output').getByText('You have control').waitFor();
    // Closed streams release their slot even if the disconnected pane stays mounted.
    await main.evaluate(() => window.streams.get('c').close());
    await main.getByText('Terminal disconnected. Reconnect to resume.').waitFor();
    await other.evaluate(() => {
      document.querySelector('#d .terminal-raw').hidden = false;
    });
    await other.locator('#d output').getByText('You have control').waitFor();
    await other.evaluate(() => window.unmount());
    if (!fallback) await main.evaluate(() => window.unmount());

    const page = await open([]);
    await page.evaluate(() => {
      window.delay = true;
      window.render(['only']);
      window.hide = (state) => {
        Object.defineProperty(document, 'hidden', { configurable: true, value: state });
        document.dispatchEvent(new Event('visibilitychange'));
      };
    });
    await count(page, 1);
    const input = page.getByLabel('Interactive terminal');
    await input.focus();
    await page.keyboard.type('stale');
    await page.evaluate(() => window.hide(true));
    await count(page, 0);
    await page.evaluate(() => window.hide(false));
    await count(page, 1);
    await input.focus();
    await page.keyboard.type('fresh');
    assert.deepEqual(await page.evaluate(() => window.inputs), []);
    await page.evaluate(() => window.streams.get('only').snapshot());
    await page.getByText('You have control').waitFor();
    await page.waitForFunction(() => window.inputs.length);
    assert.deepEqual(await page.evaluate(() => window.inputs), [['only', 'only', 'fresh']]);
    await page.evaluate(() => window.unmount());
    await count(page, 0);
    assert.deepEqual(errors, []);
    await context.close();
  }
} finally {
  await browser.close();
}
