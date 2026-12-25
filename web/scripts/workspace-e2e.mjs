import { auditProjects } from './projects-e2e.mjs';
import { auditContinuity } from './continuity-e2e.mjs';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdtemp, writeFile, rm, mkdir } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import net from 'node:net';
import { chromium } from 'playwright';
// Relay does not trust programs in a shared temporary folder, which is what tmpdir() is on Linux.
const tools = await mkdtemp(join(import.meta.dirname, '../node_modules/.relay-e2e-tools-'));
const directory = await mkdtemp(join(tmpdir(), 'relay-workspace-e2e-')),
  root = resolve('..'),
  binary = join(directory, 'relay-go');
let server, browser, failurePage;
let output = '';
async function capture(page, name) {
  if (!process.env.RELAY_TEST_ARTIFACTS) return;
  await mkdir(process.env.RELAY_TEST_ARTIFACTS, { recursive: true });
  await page.waitForTimeout(250);
  await page.screenshot({ path: join(process.env.RELAY_TEST_ARTIFACTS, name + '.png') });
}
async function until(fn, label) {
  const end = Date.now() + 15000;
  while (Date.now() < end) {
    try {
      if (await fn()) return;
    } catch {}
    await new Promise((r) => setTimeout(r, 50));
  }
  throw Error('Timed out: ' + label + ' ' + output);
}
// Old tabs reconnect independently after a service restart. Saturate the
// HTTP/1.1 pool before opening a new workspace in the same browser.
async function checkNavigation(browser, origin) {
  const context = await browser.newContext();
  context.setDefaultTimeout(6000);
  try {
    const old = await context.newPage();
    await old.goto(origin + '/api/health');
    await old.evaluate(() => {
      window.feeds = Array.from({ length: 6 }, () => new EventSource('/api/events'));
      window.opened = 0;
      for (const feed of window.feeds) feed.onopen = () => window.opened++;
    });
    await old.waitForFunction(() => window.opened >= 6);
    const page = await context.newPage();
    const paths = [];
    page.on('request', (r) => paths.push(new URL(r.url()).pathname));
    await page.goto(origin + '/#memory', { waitUntil: 'domcontentloaded' });
    await page.locator('.memory-library button.primary:enabled').first().waitFor();
    await page.waitForFunction(
      () => !document.querySelector('.memory-library').textContent.includes('Loading memories'),
    );
    await page.locator('.workspace-tools').getByRole('button', { name: 'Agents' }).click();
    await page.locator('.agent-profile input').first().waitFor();
    await page
      .locator('.app-nav')
      .getByRole('button', { name: /^Memory/ })
      .click();
    await page.locator('.memory-library').waitFor();
    await page.locator('.workspace-tools').getByRole('button', { name: 'Agents' }).click();
    await page.locator('.agent-profile input').first().waitFor();
    assert.equal(paths.filter((path) => path === '/api/memories').length, 1);
    assert.equal(paths.filter((path) => path === '/api/models').length, 1);
    assert(!paths.includes('/api/outcomes'), 'Collapsed routing history should not load');
  } finally {
    await context.close();
  }
}
try {
  const build = spawnSync('go', ['build', '-o', binary, './cmd/relay-go'], {
    cwd: join(root, 'go'),
    encoding: 'utf8',
  });
  assert.equal(build.status, 0, build.stderr);
  const listener = net.createServer();
  await new Promise((r) => listener.listen(0, '127.0.0.1', r));
  const port = listener.address().port;
  await new Promise((r) => listener.close(r));
  const origin = 'http://127.0.0.1:' + port;
  const agent = join(directory, 'agent');
  await writeFile(
    agent,
    `#!/usr/bin/env node
let input='';process.stdin.on('data',d=>input+=d);process.stdin.on('end',()=>{
 if(process.argv.includes('--input-format')){console.log(JSON.stringify({type:'control_response',response:{request_id:'models',subtype:'success',response:{models:[{value:'fixture-model',displayName:'Fixture model'}]}}}));return}
 const decide=/DECIDE-TEST ([0-9a-f,-]+)/.exec(input);
 if(decide){
  // An operator turn that approves several plans: one run_task_action call, which Relay's hook
  // shows as one grouped confirmation; then the call itself, over Relay's MCP bridge.
  const {spawnSync}=require('node:child_process');
  const settings=JSON.parse(process.argv[process.argv.indexOf('--settings')+1]);
  const hook=settings.hooks.PreToolUse[0].hooks[0].command;
  const mcp=JSON.parse(process.argv[process.argv.indexOf('--mcp-config')+1]).mcpServers.relay;
  const args={action:'approve_plan',taskIds:decide[1].split(',')};
  const call={type:'tool_use',id:'decide-'+Date.now(),name:'mcp__relay__run_task_action',input:args};
  console.log(JSON.stringify({type:'assistant',message:{content:[call]}}));
  const out=spawnSync('/bin/sh',['-c',hook],{input:JSON.stringify({hook_event_name:'PreToolUse',tool_name:call.name,tool_input:args,tool_use_id:call.id,cwd:process.cwd()}),encoding:'utf8'}).stdout.trim();
  const denied=out?JSON.parse(out).hookSpecificOutput.permissionDecisionReason:'';
  let result=denied;
  if(!denied){
   const reply=spawnSync(mcp.command,mcp.args,{input:JSON.stringify({jsonrpc:'2.0',id:1,method:'tools/call',params:{name:'run_task_action',arguments:args}})+'\\n',encoding:'utf8'}).stdout.trim();
   result=JSON.parse(reply).result.content[0].text;
  }
  console.log(JSON.stringify({type:'user',message:{content:[{type:'tool_result',tool_use_id:call.id,content:result,is_error:!!denied}]}}));
  console.log(JSON.stringify({type:'result',is_error:false,result:denied?'Decision denied.':'Decision done: '+result}));
  return;
 }
 const request=input.slice(input.lastIndexOf('REQUEST:'));
 if(/(PUSH|CLEAN|TOOL)-TEST/.test(request)){
  // An operator turn that pushes: ask Relay's PreToolUse hook (from --settings) first, as Claude does.
  const settings=JSON.parse(process.argv[process.argv.indexOf('--settings')+1]);
  const hook=settings.hooks.PreToolUse[0].hooks[0].command;
  const call={type:'tool_use',id:'push-'+Date.now(),name:'Bash',input:{command:request.includes('CLEAN')?'rm -r node_modules':request.includes('TOOL')?'fixturetool report --fast':'git push origin feature'}};
  console.log(JSON.stringify({type:'stream_event',event:{type:'content_block_delta',delta:{type:'text_delta',text:'Working on it.'}}}));
  console.log(JSON.stringify({type:'assistant',message:{content:[call]}}));
  const {spawnSync}=require('node:child_process');
  const out=spawnSync('/bin/sh',['-c',hook],{input:JSON.stringify({hook_event_name:'PreToolUse',tool_name:'Bash',tool_input:call.input,tool_use_id:call.id,cwd:process.cwd()}),encoding:'utf8'}).stdout.trim();
  const denied=out?JSON.parse(out).hookSpecificOutput.permissionDecisionReason:'';
  console.log(JSON.stringify({type:'user',message:{content:[{type:'tool_result',tool_use_id:call.id,content:denied||'pushed',is_error:!!denied}]}}));
  console.log(JSON.stringify({type:'result',is_error:false,result:(request.includes('CLEAN')?'Cleanup ':request.includes('TOOL')?'Report ':'Push ')+(denied?'denied: '+denied:'allowed.')}));
  return;
 }
 console.log(JSON.stringify({type:'stream_event',event:{type:'content_block_delta',delta:{type:'text_delta',text:'Streaming answer'}}}));
 setTimeout(()=>console.log(JSON.stringify({type:'assistant',message:{content:[{type:'tool_use',id:'tool',name:'mcp__relay__list_tasks',input:{}}]}})),100);
 setTimeout(()=>console.log(JSON.stringify({type:'result',is_error:false,result:'**Finished answer** with a [task link](#tasks).'})),300);
});`,
    { mode: 0o700 },
  );
  // A program Relay has no rules for.
  await writeFile(join(tools, 'fixturetool'), '#!/bin/sh\n', { mode: 0o700 });
  server = spawn(
    binary,
    ['--data-dir', join(directory, 'state'), '--web-dir', resolve('dist'), '--port', String(port)],
    {
      cwd: root,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, PATH: tools + ':' + process.env.PATH },
    },
  );
  for (const stream of [server.stdout, server.stderr]) stream.on('data', (d) => (output += d));
  await until(async () => (await fetch(origin + '/api/health')).ok, 'server');
  const bootstrap = await (await fetch(origin + '/api/bootstrap')).json(),
    headers = { 'Content-Type': 'application/json', 'X-Relay-Token': bootstrap.token };
  const api = async (path, body, method = 'POST') => {
    const r = await fetch(origin + path, { method, headers, body: JSON.stringify(body) });
    const value = await r.json();
    assert.ok(r.ok, JSON.stringify(value));
    return value;
  };
  bootstrap.config.harnesses.claude.command = agent;
  bootstrap.config.harnesses.codex.enabled = false;
  bootstrap.config.harnesses.pi.enabled = false;
  {
    const r = await fetch(origin + '/api/config', {
      method: 'PUT',
      headers: { ...headers, 'If-Match': bootstrap.configRevision },
      body: JSON.stringify(bootstrap.config),
    });
    assert.ok(r.ok, await r.text());
  }
  const task = await api('/api/tasks', {
    title: 'Workspace fixture',
    description: 'Full **Markdown** context',
    demo: true,
  });
  browser = await chromium.launch({ executablePath: process.env.RELAY_CHROME, headless: true });
  await checkNavigation(browser, origin);
  await auditContinuity(browser, origin, task);
  for (const [asset, contentType] of [
    ['theme.js', 'text/javascript'],
    ['relay.svg', 'image/svg+xml'],
  ]) {
    const response = await fetch(origin + '/' + asset);
    assert.equal(response.status, 200, asset + ' must be served');
    assert.ok(response.headers.get('Content-Type').startsWith(contentType));
  }
  const page = await browser.newPage({ viewport: { width: 1440, height: 950 } });
  failurePage = page;
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.goto(origin + '/#relay');
  const input = page.getByRole('textbox', { name: 'Message Relay' });
  await input.fill('First line');
  await input.press('Shift+Enter');
  await input.type('Second line');
  assert.equal(await input.inputValue(), 'First line\nSecond line');
  assert.ok((await input.boundingBox()).height < 100);
  await input.press('Enter');
  await page.getByText('Finished answer', { exact: true }).waitFor();
  await page.reload();
  await page.getByText('Finished answer', { exact: true }).waitFor();
  await page.getByRole('button', { name: 'Draft task', exact: true }).first().click();
  const chatDraft = page.getByRole('dialog', { name: 'New task' });
  await chatDraft.waitFor();
  assert(
    await chatDraft
      .locator('textarea')
      .evaluateAll((fields) => fields.some((f) => f.value.includes('Finished answer'))),
    'Conversation context is editable before creating a task',
  );
  await chatDraft.getByRole('checkbox', { name: 'Keep a recovery copy in this tab' }).uncheck();
  await chatDraft.getByRole('button', { name: 'Cancel' }).click();
  await chatDraft.waitFor({ state: 'hidden' });
  // Images: drop one on the composer's edge (not the text box) and paste a screenshot.
  const imageInput = page.getByRole('textbox', { name: 'Message Relay' });
  const attach = async (how) =>
    page.evaluate(async (how) => {
      const bytes = Uint8Array.from(
        atob(
          'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAwS2OUAAAAABJRU5ErkJggg==',
        ),
        (c) => c.charCodeAt(0),
      );
      const data = new DataTransfer();
      data.items.add(
        new File([bytes], how === 'drop' ? 'dropped.png' : 'image.png', { type: 'image/png' }),
      );
      const composer = document.querySelector('.chat-composer');
      if (how === 'drop') {
        for (const type of ['dragenter', 'dragover', 'drop'])
          composer.dispatchEvent(
            new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer: data }),
          );
      } else {
        document
          .querySelector('.chat-composer textarea')
          .dispatchEvent(
            new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: data }),
          );
      }
    }, how);
  await attach('drop');
  await until(
    async () => (await imageInput.inputValue()).includes('![dropped.png](/api/attachments/'),
    'dropped image attached',
  );
  await attach('paste');
  await until(
    async () => (await imageInput.inputValue()).includes('![Pasted image](/api/attachments/'),
    'pasted image attached',
  );
  assert.equal(await page.locator('[data-image-drop="over"]').count(), 0, 'drop highlight cleared');
  await imageInput.fill('');
  await page.getByRole('button', { name: 'Edit', exact: true }).click();
  assert.equal(await input.inputValue(), 'First line\nSecond line');
  await page.getByRole('button', { name: 'Cancel edit' }).click();
  await input.fill('@Workspace');
  await page.getByRole('option').filter({ hasText: 'Workspace fixture' }).click();
  assert.match(await input.inputValue(), /#task\//);
  await input.fill('');
  await page.goto(origin + '/#tasks');
  await page.locator('.task-list').getByText('Workspace fixture', { exact: true }).waitFor();
  assert.equal(await page.getByRole('button', { name: 'New task', exact: true }).count(), 1);
  const scopes = page.getByRole('navigation', { name: 'Task status filters' });
  await scopes.getByRole('button', { name: /^Backlog/ }).click();
  assert.match(page.url(), /scope=backlog/);
  await page.reload();
  await scopes.getByRole('button', { name: /^Backlog/ }).waitFor();
  assert.equal(
    await scopes.getByRole('button', { name: /^Backlog/ }).getAttribute('aria-pressed'),
    'true',
  );
  await scopes.getByRole('button', { name: /^All tasks/ }).click();
  await page.getByRole('button', { name: 'Board', exact: true }).click();
  assert.match(page.url(), /view=board/);
  assert.equal(await page.locator('.task-lane').count(), 1, 'Board starts with populated stages');
  await page.getByRole('checkbox', { name: 'Empty stages', exact: true }).uncheck();
  assert.equal(await page.locator('.task-lane').count(), 1, 'Empty stages can be hidden');
  await page.getByRole('checkbox', { name: 'Empty stages', exact: true }).check();
  assert.equal(await page.locator('.task-lane').count(), 10);
  await page.reload();
  await page.getByRole('checkbox', { name: 'Empty stages', exact: true }).waitFor();
  assert.ok(await page.getByRole('checkbox', { name: 'Empty stages', exact: true }).isChecked());
  await page
    .locator('.task-board .task-card')
    .first()
    .dragTo(page.getByLabel('Investigation & design column', { exact: true }));
  await until(
    async () =>
      (await (await fetch(origin + '/api/tasks/' + task.id)).json()).statusOverride?.lane ===
      'discovery',
    'drag between workflow columns',
  );
  assert.equal(
    (await (await fetch(origin + '/api/tasks/' + task.id)).json()).status,
    'draft',
    'Dragging never advances workflow approval',
  );
  await page.getByRole('button', { name: 'Actions for Workspace fixture', exact: true }).click();
  await page.getByRole('button', { name: 'Follow workflow status', exact: true }).click();
  await until(
    async () => !(await (await fetch(origin + '/api/tasks/' + task.id)).json()).statusOverride,
    'restore workflow presentation',
  );
  // With empty stages hidden, a held card reaches every stage from the dock and the board
  // keeps its shape.
  await page.getByRole('checkbox', { name: 'Empty stages', exact: true }).uncheck();
  assert.equal(await page.locator('.task-lane').count(), 1);
  await page.locator('.task-board .task-card').first().hover();
  await page.mouse.down();
  await page.mouse.move(640, 420, { steps: 4 });
  const dock = page.getByRole('group', { name: 'Move to stage', exact: true });
  await dock.waitFor();
  assert.equal(await page.locator('.task-lane').count(), 1, 'Board does not reflow mid-drag');
  assert.equal(await dock.locator('.stage-dock-target').count(), 12);
  assert.equal(
    await dock.getByLabel('Move to Backlog', { exact: true }).getAttribute('aria-current'),
    'true',
  );
  await dock.getByLabel('Move to In review', { exact: true }).hover();
  await dock.locator('.stage-dock-target.drop-target').waitFor();
  await page.mouse.up();
  await until(
    async () =>
      (await (await fetch(origin + '/api/tasks/' + task.id)).json()).statusOverride?.lane ===
      'review',
    'drop on a dock stage',
  );
  assert.equal(await dock.count(), 0, 'Dock leaves with the drop');
  assert.equal(
    (await (await fetch(origin + '/api/tasks/' + task.id)).json()).status,
    'draft',
    'Dock drops never advance workflow approval',
  );
  await page.getByRole('button', { name: 'Actions for Workspace fixture', exact: true }).click();
  await page.getByRole('button', { name: 'Follow workflow status', exact: true }).click();
  await until(
    async () => !(await (await fetch(origin + '/api/tasks/' + task.id)).json()).statusOverride,
    'restore workflow presentation after dock drop',
  );
  await page.getByRole('checkbox', { name: 'Empty stages', exact: true }).check();
  await page.locator('.task-board .task-card-open').first().click();
  await page
    .getByRole('navigation', { name: 'Breadcrumb', exact: true })
    .getByRole('link', { name: 'Tasks', exact: true })
    .click();
  await page.getByRole('region', { name: 'Task board', exact: true }).waitFor();
  // Explicit bookmarks also become the remembered view without a filter click.
  await page.goto(origin + '/#tasks?view=list');
  await page.getByRole('button', { name: 'List', exact: true }).waitFor();
  await page.goto(origin + '/#tasks?view=board');
  await capture(page, 'completed-board');
  await page.locator('.task-board .task-card-open').first().click();
  await page
    .getByRole('navigation', { name: 'Breadcrumb', exact: true })
    .getByRole('link', { name: 'Tasks', exact: true })
    .click();
  await page.getByRole('region', { name: 'Task board', exact: true }).waitFor();
  assert.equal(
    await page.getByRole('button', { name: 'Board', exact: true }).getAttribute('aria-pressed'),
    'true',
    'Returning from a task keeps the board',
  );
  await page.goto(origin + '/#repositories');
  await page
    .getByRole('navigation', { name: 'Workspace', exact: true })
    .getByRole('button', { name: /^All tasks/ })
    .click();
  await page.getByRole('region', { name: 'Task board', exact: true }).waitFor();
  await page.getByRole('button', { name: 'List', exact: true }).click();
  const sidebarResize = page.getByRole('separator', { name: 'Resize sidebar' });
  await sidebarResize.focus();
  await sidebarResize.press('End');
  await until(
    async () => (await page.locator('.sidebar').boundingBox()).width === 340,
    'sidebar keyboard resize',
  );
  await page.reload();
  await until(
    async () => (await page.locator('.sidebar').boundingBox()).width === 340,
    'saved sidebar width',
  );
  await page.getByRole('button', { name: 'Collapse sidebar', exact: true }).click();
  await until(
    async () => (await page.locator('.sidebar').boundingBox()).width === 64,
    'collapsed sidebar',
  );
  await page.getByRole('button', { name: 'Expand sidebar', exact: true }).click();
  await until(
    async () => (await page.locator('.sidebar').boundingBox()).width === 340,
    'restored sidebar width',
  );
  await sidebarResize.dblclick();
  await until(
    async () => (await page.locator('.sidebar').boundingBox()).width === 232,
    'reset sidebar width',
  );
  await capture(page, 'task-list');
  await page.getByRole('button', { name: 'Actions for Workspace fixture' }).click();
  await page.getByRole('button', { name: /^Move to column:/ }).click();
  await page.getByRole('option', { name: 'Shipped', exact: true }).click();
  await until(
    async () =>
      (await (await fetch(origin + '/api/tasks/' + task.id)).json()).statusOverride?.value ===
      'finished',
    'board override',
  );
  assert.equal((await (await fetch(origin + '/api/tasks/' + task.id)).json()).status, 'draft');
  // Shipped work leaves All tasks for its own tab, and a search there points to it.
  await scopes.getByRole('button', { name: /^Archived\s*1$/ }).waitFor();
  assert.equal(await page.locator('.task-card').count(), 0);
  await page.getByRole('searchbox', { name: 'Search tasks' }).fill('Workspace fixture');
  await page.getByRole('button', { name: 'Show 1 archived task', exact: true }).click();
  await page.locator('.task-card').waitFor();
  await page.goto(origin + '/#tasks?view=board&scope=archived');
  const cardIsVisible = () =>
    page.locator('.task-board .task-card').evaluate((card) => {
      const region = card.closest('.task-board').getBoundingClientRect(),
        r = card.getBoundingClientRect();
      return r.left >= region.left && r.right <= region.right;
    });
  await until(cardIsVisible, 'Board opens at populated stages');
  assert.equal(
    await page.getByRole('navigation', { name: 'Board stages', exact: true }).count(),
    0,
    'No duplicate stage scroll strip',
  );
  assert.ok(
    await page.evaluate(
      () =>
        document.documentElement.scrollWidth <= innerWidth &&
        document.querySelector('main').scrollWidth <=
          document.querySelector('main').clientWidth + 1,
    ),
    'Board never moves the page sideways',
  );
  await page.locator('main').evaluate((el) => {
    el.scrollTop = 100;
  });
  const scrollPosition = await page.locator('main').evaluate((el) => el.scrollTop);
  await page.evaluate(() => dispatchEvent(new Event('relay-data-change')));
  assert.equal(
    await page.locator('main').evaluate((el) => el.scrollTop),
    scrollPosition,
    'Refresh preserves page position',
  );
  await page.goto(origin + '/#tasks?view=list&scope=archived');
  await page.getByRole('button', { name: 'Actions for Workspace fixture' }).click();
  await page.getByRole('button', { name: 'Delete task' }).click();
  await page.getByRole('dialog', { name: 'Delete task?' }).waitFor();
  assert.match(page.url(), /#tasks/);
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  await page.goto(origin + '/#memory');
  await page.getByRole('button', { name: 'Add memory', exact: true }).click();
  await page.getByRole('textbox', { name: 'Title', exact: true }).fill('Scope memory');
  await page.getByRole('button', { name: /^Memory kind:/ }).click();
  await page.getByRole('option', { name: 'How you like things done', exact: true }).click();
  await page.getByRole('textbox', { name: 'Content', exact: true }).fill('Prefer focused tests');
  await page.getByRole('button', { name: 'Save memory', exact: true }).click();
  await page.getByRole('heading', { name: 'Scope memory' }).waitFor();
  await page.goto(origin + '/#task/' + task.id + '/overview');
  await page.getByRole('button', { name: 'Ask Relay', exact: true }).click();
  assert.match(page.url(), /ask=1/);
  // With the dock open the page is narrower; the task header must stay compact, not stretch.
  await page.waitForTimeout(600);
  const headerHeight = await page
    .locator('.task-page-heading')
    .evaluate((el) => el.getBoundingClientRect().height);
  assert.ok(headerHeight < 260, `task header is ${headerHeight}px tall with the dock open`);
  await page.getByRole('textbox', { name: 'Ask Relay about this task' }).fill('Inspect this task');
  await page.getByRole('textbox', { name: 'Ask Relay about this task' }).press('Enter');
  await page.getByText('Finished answer', { exact: true }).waitFor();
  await page.getByRole('button', { name: 'Save to memory', exact: true }).first().click();
  const captureMemory = page.getByRole('dialog', { name: 'Add memory' });
  await captureMemory.getByRole('button', { name: /^Memory scope: Task/ }).waitFor();
  assert.match(
    await captureMemory.getByRole('textbox', { name: 'Content', exact: true }).inputValue(),
    /Finished answer/,
  );
  await captureMemory.getByRole('button', { name: 'Cancel' }).click();
  // A second conversation on the task: the dock's switcher reaches the first one again.
  await page.getByRole('button', { name: 'New side conversation' }).click();
  await page.getByText('Finished answer', { exact: true }).waitFor({ state: 'detached' });
  await page.getByRole('button', { name: /^Conversation: / }).click();
  await page.getByRole('option', { name: /Inspect this task/ }).click();
  await page.getByText('Finished answer', { exact: true }).waitFor();
  await page.getByRole('button', { name: 'Activity', exact: true }).click();
  assert.match(page.url(), /ask=1/);
  // The conversation is a column beside the page: dragging its edge widens it and the page yields.
  const askDock = page.locator('.ask-dock');
  await until(
    () => askDock.evaluate((el) => Math.abs(el.getBoundingClientRect().right - innerWidth) < 1),
    'Ask Relay finishes opening',
  );
  const handle = await page.getByRole('separator', { name: 'Resize Ask Relay' }).boundingBox(),
    docked = await askDock.boundingBox();
  await page.mouse.move(handle.x + 4, handle.y + 200);
  await page.mouse.down();
  await page.mouse.move(handle.x - 26, handle.y + 180, { steps: 5 });
  await page.mouse.up();
  const widened = await askDock.boundingBox(),
    shell = await page.locator('.main-shell').boundingBox();
  assert.equal(widened.width, docked.width + 30, 'Ask Relay follows its resize handle');
  assert.equal(widened.x + widened.width, 1440, 'Ask Relay stays on the right edge');
  assert.ok(Math.abs(shell.x + shell.width - widened.x) <= 1, 'The page sits beside Ask Relay');
  await page.goto(origin + '/#repositories');
  await page.getByRole('button', { name: 'Add repository', exact: true }).click();
  const profileEditor = page.getByRole('dialog', { name: 'Add repository', exact: true });
  await profileEditor.getByRole('textbox', { name: 'Name', exact: true }).fill('Portable project');
  await profileEditor
    .getByRole('textbox', { name: 'Repository path', exact: true })
    .fill(directory);
  await profileEditor.getByRole('tab', { name: 'Checks & setup', exact: true }).click();
  await profileEditor.getByRole('radio', { name: 'Required commands', exact: true }).check();
  const commands = profileEditor
    .locator('.command-list-editor')
    .filter({ has: page.getByRole('heading', { name: 'Required checks', exact: true }) });
  await commands.getByRole('button', { name: 'Add command', exact: true }).click();
  await profileEditor
    .getByRole('textbox', { name: 'Required checks 1 executable', exact: true })
    .fill('fixture-check');
  await commands.getByRole('button', { name: 'Add argument', exact: true }).click();
  const literal = 'literal; $(never-execute)';
  await profileEditor
    .getByRole('textbox', { name: 'Required checks 1 argument 1', exact: true })
    .fill(literal);
  await capture(page, 'repository-checks');
  await profileEditor.getByRole('tab', { name: 'General', exact: true }).click();
  await profileEditor.getByRole('button', { name: 'Save repository', exact: true }).click();
  await page.getByRole('heading', { name: 'Portable project', exact: true }).waitFor();
  const profile = (await (await fetch(origin + '/api/bootstrap')).json()).config.repositories.find(
    (profile) => profile.name === 'Portable project',
  );
  assert.deepEqual(profile.checks, [{ command: 'fixture-check', args: [literal] }]);
  assert.equal(profile.verificationMode, 'commands');
  await page.goto(origin + '/#settings');
  // Save appears only with a change; saving twice in a row must not conflict.
  assert.equal(await page.getByRole('button', { name: 'Save settings', exact: true }).count(), 0);
  const concurrency = page.getByRole('spinbutton', { name: 'Concurrent tasks' });
  for (const value of ['3', '2']) {
    await concurrency.fill(value);
    await page.getByRole('button', { name: 'Save settings', exact: true }).click();
    await page.getByText('Settings saved.', { exact: true }).waitFor();
  }
  await page.getByRole('checkbox', { name: 'Desktop notifications', exact: true }).waitFor();
  // Appearance lives in Settings, persists, and follows the OS in System mode.
  await page.getByRole('checkbox', { name: 'Low motion', exact: true }).check();
  await page.emulateMedia({ colorScheme: 'dark' });
  await until(
    async () => (await page.locator('html').getAttribute('data-theme')) === 'dark',
    'system dark theme',
  );
  await page
    .getByRole('group', { name: 'Theme', exact: true })
    .getByRole('button', { name: 'Light', exact: true })
    .click();
  await page.reload();
  await page.getByRole('heading', { name: 'Preferences', exact: true }).waitFor();
  assert.equal(await page.locator('html').getAttribute('data-theme'), 'light');
  assert.ok(await page.getByRole('checkbox', { name: 'Low motion', exact: true }).isChecked());
  await page
    .getByRole('group', { name: 'Theme', exact: true })
    .getByRole('button', { name: 'System', exact: true })
    .click();
  await until(
    async () => (await page.locator('html').getAttribute('data-theme')) === 'dark',
    'restored system theme',
  );
  await page.emulateMedia({ colorScheme: 'light' });
  await until(
    async () => (await page.locator('html').getAttribute('data-theme')) === 'light',
    'system light theme',
  );
  await capture(page, 'settings');
  await page.goto(origin + '/#agents');
  await page.getByRole('heading', { name: 'Agents', exact: true }).waitFor();
  const routable = page.getByRole('checkbox', { name: /^Enable .* for routing$/ }).last();
  await routable.click();
  await routable.click();
  assert.equal(await page.getByRole('button', { name: 'Save agent settings' }).count(), 0);
  await routable.click();
  await page.getByRole('button', { name: 'Save agent settings', exact: true }).click();
  await page.getByText('Settings saved.', { exact: true }).waitFor();
  await page.getByText('Routing evidence', { exact: true }).click();
  await page
    .getByText('Run workflows to collect evidence. No routing changes are automatic.', {
      exact: true,
    })
    .waitFor();
  await capture(page, 'agents');
  await page.goto(origin + '/#overview');
  await page.getByRole('heading', { name: 'Overview', exact: true }).waitFor();
  await page.goto(origin + '/#tasks?scope=attention');
  await page.getByRole('heading', { name: 'Tasks', exact: true }).waitFor();
  const workspaceURL = page.url();
  await page.getByRole('button', { name: 'Open Relay agent', exact: true }).click();
  const orchestrator = page.getByRole('dialog', { name: 'Relay agent', exact: true });
  await orchestrator
    .getByRole('textbox', { name: 'Message Relay', exact: true })
    .fill('Keep this as a draft');
  await page.keyboard.press('Control+k');
  await orchestrator.waitFor({ state: 'hidden' });
  assert.equal(
    page.url(),
    workspaceURL,
    'Workspace chat leaves the underlying page and selection intact',
  );
  await page.keyboard.press('Control+k');
  await orchestrator.waitFor();
  await page.keyboard.press('Escape');
  await orchestrator.waitFor({ state: 'hidden' });
  await page.locator('main').click({ position: { x: 8, y: 8 } });
  await page.keyboard.press('n');
  const shortcutDraft = page.getByRole('dialog', { name: 'New task', exact: true });
  await shortcutDraft.waitFor();
  await page.keyboard.press('Control+k');
  assert.equal(await orchestrator.count(), 0, 'Shortcut does not open behind another dialog');
  await page.keyboard.press('Escape');
  await shortcutDraft.waitFor({ state: 'hidden' });
  const demo = await api('/api/tasks', { title: 'Workflow demo', demo: true });
  await page.goto(origin + '/#task/' + demo.id + '/overview');
  const moreActions = page.getByRole('button', { name: 'More task actions', exact: true });
  // The lowest item overlaps the sidebar; it must stay clickable above it.
  await moreActions.click();
  await page.getByRole('button', { name: 'Delete task', exact: true }).click();
  const deletion = page.getByRole('dialog', { name: 'Delete task?', exact: true });
  await deletion.getByRole('button', { name: 'Cancel', exact: true }).click();
  await deletion.waitFor({ state: 'hidden' });
  await moreActions.click();
  await page.keyboard.press('Escape');
  assert.equal(await moreActions.getAttribute('aria-expanded'), 'false');
  await moreActions.click();
  await page.getByRole('button', { name: 'Edit task', exact: true }).click();
  const editor = page.getByRole('dialog', { name: 'Edit task', exact: true });
  await editor.waitFor();
  assert.equal(
    await page.evaluate(
      () => getComputedStyle(document.querySelector('.main-shell > main')).overflow,
    ),
    'hidden',
  );
  await editor.getByRole('button', { name: /^Workflow preset:/ }).click();
  await page.getByRole('option', { name: 'Small change', exact: true }).click();
  await editor.getByRole('button', { name: 'Save changes', exact: true }).click();
  await until(
    async () => (await (await fetch(origin + '/api/tasks/' + demo.id)).json()).preset === 'small',
    'editable draft preset',
  );
  await page.getByRole('button', { name: 'Run demo', exact: true }).click();
  await page.getByRole('radio', { name: 'Select Focused repair', exact: true }).waitFor();
  await page.getByRole('radio', { name: 'Select Focused repair', exact: true }).click();
  await page.getByRole('button', { name: 'Approve approach', exact: true }).click();
  await page.getByRole('button', { name: 'Accept result', exact: true }).waitFor();
  await page.getByRole('button', { name: 'Accept result', exact: true }).click();
  await until(
    async () =>
      (await (await fetch(origin + '/api/tasks/' + demo.id)).json()).status === 'completed',
    'demo acceptance',
  );
  assert.equal(
    await page.getByRole('button', { name: 'Review and publish…', exact: true }).count(),
    0,
    'Demos cannot publish real changes',
  );
  assert.equal(
    await page.getByRole('button', { name: 'Run agent', exact: true }).count(),
    0,
    'Demos cannot start live follow-ups',
  );
  await capture(page, 'task-overview');
  await page.getByRole('button', { name: 'Execution history', exact: true }).click();
  await page.getByRole('heading', { name: 'Execution', exact: true }).waitFor();
  await page.getByRole('heading', { name: 'Execution', exact: true }).scrollIntoViewIfNeeded();
  await capture(page, 'execution');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('heading', { name: 'Execution', exact: true }).scrollIntoViewIfNeeded();
  for (const control of await page.locator('.execution-tools > button').all()) {
    const box = await control.boundingBox();
    assert.ok(box.x >= 0 && box.x + box.width <= 390, 'Graph controls remain accessible on mobile');
  }
  await capture(page, 'execution-mobile');
  await page
    .getByRole('dialog', { name: 'Execution history', exact: true })
    .getByRole('button', { name: 'Close dialog', exact: true })
    .click();
  await page.setViewportSize({ width: 1440, height: 950 });
  await page.goto(origin + '/#relay');
  await capture(page, 'relay-light');
  await page.screenshot({ path: join(directory, 'light.png') });
  await page.goto(origin + '/#settings');
  await page
    .getByRole('group', { name: 'Theme', exact: true })
    .getByRole('button', { name: 'Dark', exact: true })
    .click();
  await page.goto(origin + '/#relay');
  await page.getByText('Finished answer', { exact: true }).waitFor();
  const unreadable = await page.evaluate(() => {
    const luminance = (color) => {
      const values = color
        .match(/[\d.]+/g)
        .slice(0, 3)
        .map(Number)
        .map((v) => {
          const c = v / 255;
          return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
        });
      return values[0] * 0.2126 + values[1] * 0.7152 + values[2] * 0.0722;
    };
    return [...document.querySelectorAll('main button:not(:disabled), main a')]
      .filter((element) => {
        if (!element.getBoundingClientRect().width) return false;
        let parent = element;
        let bg;
        while (parent) {
          bg = getComputedStyle(parent).backgroundColor;
          if (!bg.endsWith(', 0)') && bg !== 'transparent') break;
          parent = parent.parentElement;
        }
        const a = luminance(getComputedStyle(element).color),
          b = luminance(bg);
        return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05) < 4.5;
      })
      .map((element) => element.getAttribute('aria-label') || element.textContent);
  });
  assert.deepEqual(unreadable, [], 'Dark controls need readable contrast');
  await capture(page, 'relay-dark');
  await page.screenshot({ path: join(directory, 'dark.png') });
  await page.setViewportSize({ width: 390, height: 844 });
  await until(
    async () =>
      (await page.locator('.sidebar').isHidden()) &&
      (await page.locator('.app-topbar').boundingBox()).height <= 56 &&
      (await page.getByRole('button', { name: 'Menu', exact: true }).isVisible()),
    'compact mobile navigation',
  );
  const composer = await page.getByRole('textbox', { name: 'Message Relay' }).boundingBox();
  assert.ok(
    composer.width >= 250 && composer.y + composer.height <= 844,
    'Mobile composer stays usable within the viewport',
  );
  assert.ok(
    await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    'No page-wide horizontal overflow',
  );
  await capture(page, 'relay-mobile');
  await page.screenshot({ path: join(directory, 'mobile.png') });
  // Inline confirmation: an operator push waits for the person, in the conversation.
  await page.setViewportSize({ width: 1440, height: 950 });
  await page.goto(origin + '/#relay');
  await page.getByRole('button', { name: 'New chat', exact: true }).click();
  // New chats are operator chats.
  await page.getByRole('heading', { name: 'New operator chat', exact: true }).waitFor();
  await page.locator('.chat-header .chat-mode.operator').waitFor();
  const operatorInput = page.getByRole('textbox', { name: 'Message Relay', exact: true });
  await operatorInput.fill('PUSH-TEST once');
  await operatorInput.press('Enter');
  const card = page.getByRole('group', { name: 'Confirm: git push', exact: true });
  await card.waitFor();
  await card.getByText('git push origin feature', { exact: true }).waitFor();
  await page.getByText('Relay is waiting for your confirmation above').waitFor();
  await capture(page, 'operator-confirm');
  await card.getByRole('button', { name: 'Deny', exact: true }).click();
  await card.getByRole('textbox').fill('Run the checks first');
  await card.getByRole('button', { name: 'Deny with reason', exact: true }).click();
  await page.getByText(/Push denied: .*Run the checks first/).waitFor();
  await page.getByText('Denied: Run the checks first', { exact: true }).waitFor();
  await operatorInput.fill('PUSH-TEST again');
  await operatorInput.press('Enter');
  await card.waitFor();
  await card.getByText('Outside this machine', { exact: false }).waitFor();
  assert.equal(
    await card.getByRole('button', { name: /8 hours/ }).count(),
    0,
    'A push offers no lasting answer',
  );
  await card.getByRole('button', { name: 'Allow', exact: true }).click();
  await page.getByText('Push allowed.', { exact: true }).waitFor();
  // The next push asks again. It can be answered from any page with one key.
  await operatorInput.fill('PUSH-TEST third');
  await operatorInput.press('Enter');
  await card.waitFor();
  const openPushChat = async () => {
    await page.goto(origin + '/#relay');
    await page.getByRole('button', { name: /^PUSH-TEST once/ }).click();
    await page.locator('.chat-header').getByText('PUSH-TEST once', { exact: true }).waitFor();
    await page.getByText('Push allowed.', { exact: true }).first().waitFor();
  };
  await page.goto(origin + '/#tasks');
  const bar = page.getByRole('region', { name: 'Waiting for your answer', exact: true });
  await bar.getByText('git push origin feature', { exact: true }).waitFor();
  await capture(page, 'ask-bar');
  await new Promise((done) => setTimeout(done, 900));
  await page.keyboard.press('a');
  await bar.waitFor({ state: 'detached' });
  await openPushChat();
  await until(
    async () => (await page.getByText('Push allowed.', { exact: true }).count()) === 2,
    'a one-key answer',
  );
  // A step that stays on this machine can be let through for a while, and that can be ended.
  const clean = page.getByRole('group', { name: 'Confirm: rm -r', exact: true });
  await operatorInput.fill('CLEAN-TEST once');
  await operatorInput.press('Enter');
  await clean.getByRole('button', { name: 'Allow in this chat for 8 hours', exact: true }).click();
  await page.getByText('Cleanup allowed.', { exact: true }).waitFor();
  await operatorInput.fill('CLEAN-TEST again');
  await operatorInput.press('Enter');
  await until(
    async () => (await page.getByText('Cleanup allowed.', { exact: true }).count()) === 2,
    'remembered answer',
  );
  assert.equal(await clean.count(), 0, 'A remembered step does not ask again');
  await page.goto(origin + '/#settings');
  const end = page.getByRole('button', { name: /^End: Delete folders that tools make again/ });
  await end.waitFor();
  await end.scrollIntoViewIfNeeded();
  await capture(page, 'remembered-permissions');
  await end.click();
  await end.waitFor({ state: 'detached' });
  await openPushChat();
  await operatorInput.fill('CLEAN-TEST after');
  await operatorInput.press('Enter');
  await clean.getByRole('button', { name: 'Deny', exact: true }).click();
  await clean.getByRole('button', { name: 'Deny with reason', exact: true }).click();
  await page.getByText(/Cleanup denied/).waitFor();
  // A program Relay does not know runs. The strict setting asks, and then one click stops the
  // question for exactly this command.
  const report = page.getByRole('group', { name: 'Confirm: fixturetool report', exact: true });
  await operatorInput.fill('TOOL-TEST by default');
  await operatorInput.press('Enter');
  await page.getByText('Report allowed.', { exact: true }).waitFor();
  await page.goto(origin + '/#settings');
  const unfamiliar = page.getByRole('checkbox', {
    name: 'Ask about unfamiliar commands',
    exact: true,
  });
  await until(async () => await unfamiliar.isEnabled(), 'the unfamiliar commands setting');
  assert.equal(await unfamiliar.isChecked(), false, 'Unfamiliar commands run by default');
  assert.equal(await page.getByRole('textbox', { name: 'Command to trust' }).count(), 0);
  await unfamiliar.click();
  await page.getByRole('textbox', { name: 'Command to trust', exact: true }).waitFor();
  await openPushChat();
  await operatorInput.fill('TOOL-TEST once');
  await operatorInput.press('Enter');
  await report
    .getByRole('button', { name: 'Don’t ask again for fixturetool report', exact: true })
    .waitFor();
  await capture(page, 'trust-command');
  await report.getByRole('button', { name: /^Don’t ask again/ }).click();
  await until(
    async () => (await page.getByText('Report allowed.', { exact: true }).count()) === 2,
    'an allowed command',
  );
  await operatorInput.fill('TOOL-TEST again');
  await operatorInput.press('Enter');
  await until(
    async () => (await page.getByText('Report allowed.', { exact: true }).count()) === 3,
    'trusted command',
  );
  assert.equal(await report.count(), 0, 'A trusted command does not ask again');
  await page.goto(origin + '/#settings');
  await page.getByRole('button', { name: 'Edit fixturetool report', exact: true }).click();
  const change = page.getByRole('textbox', { name: 'Change fixturetool report', exact: true });
  await change.fill('fixturetool publish');
  await change.press('Enter');
  await page.getByText(/looks like it changes something elsewhere/).waitFor();
  await change.fill('fixturetool summary');
  await change.press('Enter');
  await page
    .getByRole('textbox', { name: 'Command to trust', exact: true })
    .fill('fixturetool totals');
  await page.getByRole('button', { name: 'Remove fixturetool summary', exact: true }).waitFor();
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await page.getByRole('button', { name: 'Remove fixturetool totals', exact: true }).waitFor();
  await page
    .getByRole('textbox', { name: 'Command to trust', exact: true })
    .scrollIntoViewIfNeeded();
  await capture(page, 'trusted-commands');
  await page.getByRole('button', { name: 'Remove fixturetool summary', exact: true }).click();
  await page.getByRole('button', { name: 'Remove fixturetool totals', exact: true }).click();
  await until(
    async () =>
      (await (await fetch(origin + '/api/permissions', { headers })).json()).trusted.length === 0,
    'an empty list',
  );
  await unfamiliar.click();
  await page
    .getByRole('textbox', { name: 'Command to trust', exact: true })
    .waitFor({ state: 'detached' });
  // Decisions: plans waiting for approval are in the inbox with their recommendation inline.
  const taskState = async (id) => (await (await fetch(origin + '/api/tasks/' + id)).json()).status;
  const batch = [];
  for (const title of ['Batch plan A', 'Batch plan B']) {
    const created = await api('/api/tasks', { title, description: 'Batch fixture', demo: true });
    await api(`/api/tasks/${created.id}/start`, {});
    batch.push(created.id);
  }
  for (const id of batch)
    await until(async () => (await taskState(id)) === 'awaiting_plan', 'plan gate ' + id);
  await page.goto(origin + '/#inbox');
  const planCard = (title) => page.locator('.inbox-card', { hasText: title });
  await planCard('Batch plan A').getByRole('button', { name: 'Approve recommended' }).waitFor();
  await planCard('Batch plan B').getByRole('button', { name: 'Approve recommended' }).waitFor();
  const inboxNav = page
    .getByRole('navigation', { name: 'Workspace', exact: true })
    .getByRole('button', {
      name: /^Approval inbox \d+ needs? you$/,
    });
  const badge = Number(
    await inboxNav.locator('.nav-count').evaluate((el) => el.innerText.match(/\d+/)[0]),
  );
  assert.equal(badge, await page.locator('.inbox-card').count(), 'The badge counts the inbox');
  assert.match(await page.title(), /^\(\d+\) Relay/);
  // Screenshots in both themes; the page keeps its saved theme afterwards.
  const themed = async (name) => {
    for (const theme of ['light', 'dark']) {
      await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
      await capture(page, `${name}-${theme}`);
    }
  };
  await themed('inbox');
  // "Approve these" in an operator chat: one grouped confirmation with a checkbox per task.
  await page.goto(origin + '/#relay');
  await page.getByRole('button', { name: 'New chat', exact: true }).click();
  await page.getByRole('heading', { name: 'New operator chat', exact: true }).waitFor();
  await operatorInput.fill(`DECIDE-TEST ${batch.join(',')}`);
  await operatorInput.press('Enter');
  const decisionCard = page.getByRole('group', {
    name: 'Confirm: relay approve_plan',
    exact: true,
  });
  await decisionCard.getByText('Approve plan · 2 tasks?').waitFor();
  assert.equal(await decisionCard.getByRole('checkbox').count(), 2);
  await decisionCard.getByText('Approve “Focused', { exact: false }).first().waitFor();
  await themed('operator-batch-confirm');
  // With the chat closed, the waiting step shows on every page and in the inbox.
  await page.goto(origin + '/#tasks');
  await bar.getByText('Approve plan needs your decision.', { exact: true }).waitFor();
  await new Promise((done) => setTimeout(done, 900));
  await page.keyboard.press('a');
  assert.equal(await taskState(batch[0]), 'awaiting_plan', 'A key never approves a plan');
  await bar.getByRole('button', { name: 'Review', exact: true }).click();
  await until(async () => (await page.title()).includes('Confirm a step'), 'title shows the step');
  const waitingCard = page.locator('.inbox-card[data-kind="confirmation"]');
  await waitingCard.waitFor();
  await waitingCard.getByRole('checkbox', { name: /Batch plan B/ }).uncheck();
  await themed('inbox-confirmation');
  await waitingCard.getByRole('button', { name: 'Allow 1 selected', exact: true }).click();
  await until(async () => (await taskState(batch[0])) !== 'awaiting_plan', 'first plan approved');
  assert.equal(await taskState(batch[1]), 'awaiting_plan', 'An unchecked task is left alone');
  // The other plan is approved from its inbox card in one click.
  await planCard('Batch plan B').getByRole('button', { name: 'Approve recommended' }).click();
  await until(async () => (await taskState(batch[1])) !== 'awaiting_plan', 'second plan approved');
  // Final approval from the inbox: Accept inline.
  for (const id of batch)
    await until(async () => (await taskState(id)) === 'awaiting_final', 'final gate ' + id);
  await planCard('Batch plan A').getByRole('button', { name: 'Accept', exact: true }).click();
  await until(async () => (await taskState(batch[0])) === 'completed', 'accepted from the inbox');
  await auditProjects(browser, origin, task);
  assert.equal(errors.length, 0, errors.join('\n'));
  console.log(
    'Workspace browser checks passed: persistent streaming chats, mentions, edit, task filters, sidebar resizing, board overrides, context deletion, modal controls, side chat, resizing, saved URL state, repeat settings saves and inline operator confirmations.',
  );
} catch (error) {
  console.error('Workspace fixture output:', output);
  if (failurePage) await capture(failurePage, 'failure').catch(() => {});
  throw error;
} finally {
  await browser?.close();
  if (server && server.exitCode === null) {
    server.kill('SIGTERM');
    await new Promise((r) => server.once('exit', r));
  }
  await rm(directory, { recursive: true, force: true });
  await rm(tools, { recursive: true, force: true });
}
