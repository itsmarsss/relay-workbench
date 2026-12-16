// Exercise creation forms in memory, with all network requests intercepted.
import assert from 'node:assert/strict';
import { build } from 'esbuild';
import { chromium } from 'playwright';
import { fileURLToPath } from 'node:url';

const src = fileURLToPath(new URL('../src/', import.meta.url));
const bundle = await build({
  stdin: {
    resolveDir: src,
    loader: 'tsx',
    contents: `
    import {createRoot} from 'react-dom/client';
    import {DraftComposer} from './DraftComposer';
    import {DirectPage} from './DirectPage';
    import {MemoryEditor} from './MemoryEditor';
    import {ProjectsPage} from './ProjectsPage';
    import './styles.css';
    const config={repositories:[{id:'repo',name:'Example',path:'/example',cwd:'.',strategy:'worktree'}]};
    const create=async data=>{window.saved=data;await new Promise(resolve=>window.finishCreate=resolve);return {id:'test'}};
    const props={config,projects:[],tasks:[],loading:false,error:'',projectId:'',onCreate:create,onTalk:()=>{window.opened=true},onNavigate:()=>{}};
    createRoot(document.querySelector('main')).render(location.hash==='#task' ? <DraftComposer {...props} /> :
      location.hash==='#memory' ? <MemoryEditor edit={{}} tasks={[]} taskOptions={[]} repos={[]} current={[]} taskId="" /> :
      location.hash==='#project' ? <ProjectsPage {...props} /> : <DirectPage {...props}/>);
  `,
  },
  bundle: true,
  write: false,
  outdir: 'unused',
  jsx: 'automatic',
  define: { 'process.env.NODE_ENV': '"production"' },
});
const browser = await chromium.launch({
  headless: true,
  ...(process.env.RELAY_CHROME ? { executablePath: process.env.RELAY_CHROME } : {}),
});
try {
  for (const kind of ['task', 'project', 'memory', 'direct']) {
    const page = await browser.newPage({ viewport: { width: 390, height: 820 } });
    page.setDefaultTimeout(4000);
    const requests = [],
      errors = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.route('**/*', (route) => {
      if (route.request().isNavigationRequest())
        return route.fulfill({ contentType: 'text/html', body: '<!doctype html><main></main>' });
      requests.push(route.request().url());
      return route.abort();
    });
    await page.goto('http://fixture.invalid/#' + kind);
    await page.addStyleTag({
      content: bundle.outputFiles.find((f) => f.path.endsWith('.css')).text,
    });
    await page.addScriptTag({
      content: bundle.outputFiles.find((f) => f.path.endsWith('.js')).text,
    });
    if (kind === 'project')
      await page.getByRole('button', { name: 'New project', exact: true }).click();
    const source = page.getByLabel('Context to autofill');
    const name = page.getByRole('textbox', {
      name: kind === 'project' ? 'Project name' : kind === 'direct' ? 'Session name' : 'Title',
      exact: true,
    });
    await name.fill('Manual title');
    await source.evaluate((el) => {
      const transfer = new DataTransfer();
      transfer.items.add(
        new File(
          ['# A second title\nGoal: Keep details\nhttps://example.org/issues/8'],
          'notes.md',
          { type: 'text/markdown' },
        ),
      );
      el.dispatchEvent(
        new DragEvent('drop', { dataTransfer: transfer, bubbles: true, cancelable: true }),
      );
    });
    await page.getByRole('button', { name: 'Fill empty fields' }).click();
    assert.equal(await name.inputValue(), 'Manual title');
    const field = {
      task: 'Description',
      project: 'Agent notes',
      memory: 'Content',
      direct: 'Task description',
    }[kind];
    assert.match(
      await page.getByRole('textbox', { name: field, exact: true }).inputValue(),
      /Keep details/,
    );
    if (kind === 'project')
      assert.equal(await page.getByLabel('Goal', { exact: true }).inputValue(), 'Keep details');
    assert.equal(await page.evaluate(() => window.saved), undefined);
    if (kind === 'direct') {
      await page.getByRole('button', { name: 'Choose agent', exact: true }).click();
      assert.equal(
        (await page.evaluate(() => window.saved)).ticket,
        'https://example.org/issues/8',
      );
      await page.evaluate(() => {
        location.hash = 'projects';
        window.finishCreate();
      });
      await page.getByRole('button', { name: 'Choose agent', exact: true }).waitFor();
      assert.equal(await page.evaluate(() => window.opened), undefined);
    }
    assert.deepEqual(errors, []);
    assert.deepEqual(requests, []);
    assert.ok(
      await page.evaluate(
        () => document.querySelector('.context-drop').getBoundingClientRect().right <= innerWidth,
      ),
    );
    await page.close();
  }
} finally {
  await browser.close();
}
