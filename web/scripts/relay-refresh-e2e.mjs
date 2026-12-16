// Test the real session and inbox hooks without a live Relay instance.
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
      import {useRelay} from './useRelay';
      import {useInbox} from './Inbox';
      import {useResource} from './Session';
      function App() {
        const relay = useRelay();
        useResource('/api/projects', relay.bootstrap?.token);
        const inbox = useInbox(relay.bootstrap?.token);
        window.relay = relay;
        return <main>{relay.tasks[0]?.title}/{inbox.memoryReview}</main>;
      }
      window.root = createRoot(document.querySelector('div'));
      window.root.render(<App/>);
    `,
  },
  bundle: true,
  write: false,
  outdir: 'unused',
  jsx: 'automatic',
  define: { 'process.env.NODE_ENV': '"production"' },
});

function fixture(start) {
  window.EventSource = class {
    constructor() {
      window.stream = this;
      if (start !== 'blocked') queueMicrotask(() => this[start]());
    }
    close() {
      this.closed = true;
    }
  };
  const id = 'abcd1234-1234-1234-1234-123456789abc';
  const task = { id, status: 'draft', title: 'Draft' };
  window.calls = [];
  window.version = 1;
  window.fetch = async (path, { signal, method }) => {
    if (method === 'POST' && path === '/api/tasks') return Response.json(task);
    window.calls.push({ path, signal });
    const payload = {
      '/api/tasks': window.version === 1 ? [] : [task],
      '/api/bootstrap': {
        token: window.token || 'a'.repeat(64),
        configRevision: 'b'.repeat(64),
        config: { repositories: [] },
      },
      '/api/projects': [],
      '/api/inbox': { items: [], memoryReview: window.version },
    }[path];
    // Simulate a body which finishes decoding even after abort.
    if (window.delay === path) {
      window.delay = '';
      await new Promise((resolve) => {
        window.release = resolve;
      });
    }
    return Response.json(payload);
  };
}

const browser = await chromium.launch({
  ...(process.env.RELAY_CHROME ? { executablePath: process.env.RELAY_CHROME } : {}),
});
const script = bundle.outputFiles.find((f) => f.path.endsWith('.js')).text;

async function checkSharedStream() {
  const context = await browser.newContext();
  context.setDefaultTimeout(5000);
  // Use a loopback origin so Web Locks work across these tabs.
  await context.route('**/*', (route) =>
    route.fulfill({ contentType: 'text/html', body: '<!doctype html><div></div>' }),
  );
  const pages = [];
  const errors = [];
  for (let i = 0; i < 8; i++) {
    const page = await context.newPage();
    pages.push(page);
    page.on('pageerror', (error) => errors.push(error.message));
    await page.goto('http://127.0.0.1/');
    await page.evaluate(fixture, 'onopen');
    await page.addScriptTag({ content: script });
    await page.waitForFunction(() => window.relay?.connected);
    await page.getByText('/1', { exact: true }).waitFor();
  }
  async function broadcast(version) {
    const owners = await Promise.all(
      pages.map((page) =>
        page.evaluate((v) => {
          window.version = v;
          return !!window.stream && !window.stream.closed;
        }, version),
      ),
    );
    assert.equal(owners.filter(Boolean).length, 1);
    const owner = pages[owners.indexOf(true)];
    await owner.evaluate(() => window.stream.onmessage());
    await Promise.all(
      pages.map((page) => page.getByText('Draft/' + version, { exact: true }).waitFor()),
    );
    return owner;
  }
  const owner = await broadcast(2);
  pages.splice(pages.indexOf(owner), 1);
  await owner.close();
  await Promise.any(pages.map((page) => page.waitForFunction(() => !!window.stream)));
  await broadcast(3);
  assert.deepEqual(errors, []);
  await context.close();
}

try {
  await checkSharedStream();
  for (const start of ['onopen', 'onerror', 'blocked']) {
    const page = await browser.newPage();
    page.setDefaultTimeout(4000);
    const errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.route('**/*', (route) => route.abort());
    await page.clock.install();
    await page.setContent('<!doctype html><div></div>');
    await page.evaluate(fixture, start);
    await page.addScriptTag({ content: script });
    const check = async (count, text) => {
      await page.clock.runFor(350);
      await page.getByText(text, { exact: true }).waitFor();
      const paths = await page.evaluate(() => window.calls.map(({ path }) => path));
      for (const name of ['tasks', 'bootstrap', 'inbox'])
        assert.equal(paths.filter((path) => path === '/api/' + name).length, count, name);
    };
    await check(1, '/1');
    if (start === 'onopen') {
      await page.evaluate(() => {
        window.delay = '/api/tasks';
        for (let i = 0; i < 10; i++) window.stream.onmessage();
      });
      await page.clock.runFor(350);
      await page.waitForFunction(() => !!window.release);
      await page.evaluate(async () => {
        window.version = 2;
        await window.relay.create({ title: 'Draft' });
        window.release();
      });
      await check(3, 'Draft/2');
      assert.ok(
        await page.evaluate(
          () => window.calls.filter(({ path }) => path === '/api/tasks')[1].signal.aborted,
        ),
      );
      await page.evaluate(() => {
        window.version = 3;
        window.stream.onerror();
        // Local decisions still invalidate the inbox when the stream is down.
        window.dispatchEvent(new Event('relay-data-change'));
      });
      await check(4, 'Draft/3');
      await page.evaluate(() => {
        window.version = 4;
        window.stream.onopen();
      });
      await check(5, 'Draft/4');
      await page.evaluate(() => {
        window.version = 5;
      });
      await page.clock.fastForward(10000);
      await check(6, 'Draft/5');
      // A stalled inbox from the old session must not cover the new session.
      await page.evaluate(() => {
        window.release = null;
        window.delay = '/api/inbox';
        window.stream.onmessage();
      });
      await page.clock.runFor(350);
      await page.waitForFunction(() => !!window.release);
      await page.evaluate(() => {
        window.version = 6;
        window.token = 'c'.repeat(64);
        window.stream.onerror();
        window.stream.onopen();
      });
      await check(8, 'Draft/6');
      assert.ok(
        await page.evaluate(() => {
          window.release();
          return window.calls.filter(({ path }) => path === '/api/inbox')[6].signal.aborted;
        }),
      );
      await check(8, 'Draft/6');
    }
    await page.evaluate(() => {
      window.release = null;
      window.delay = '/api/inbox';
      window.dispatchEvent(new Event('relay-data-change'));
    });
    await page.clock.runFor(350);
    await page.waitForFunction(() => !!window.release);
    assert.ok(
      await page.evaluate(() => {
        window.root.unmount();
        window.release();
        return (
          window.stream.closed &&
          window.calls.filter(({ path }) => path === '/api/inbox').at(-1).signal.aborted
        );
      }),
    );
    assert.deepEqual(errors, []);
    await page.close();
  }
} finally {
  await browser.close();
}
