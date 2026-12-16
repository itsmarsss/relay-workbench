import test from 'node:test';
import assert from 'node:assert/strict';
import { readFormFill } from './agent-fill.ts';
import { mergeFormFill, type ContextFields } from './context-fill.ts';

const first = '{"field":"title","value":"Café"}';
const last = '{"field":"description","value":"Check mobile."}';
const done = '{"done":true}';

test('fields stream individually across UTF-8 boundaries and a final unterminated line', async () => {
  const bytes = new TextEncoder().encode([first, last, done].join('\r\n'));
  const stream = new ReadableStream({
    start(controller) {
      for (const b of bytes) controller.enqueue(Uint8Array.of(b));
      controller.close();
    },
  });
  const previews: ContextFields[] = [];
  const fields = await readFormFill(new Response(stream), 'task', (draft) => previews.push(draft));
  assert.deepEqual(fields, { title: 'Café', description: 'Check mobile.' });
  assert.deepEqual(previews, [{ title: 'Café' }, fields]);
});

test('invalid, incomplete or out-of-scope drafts cannot be applied', async () => {
  for (const data of [
    [first],
    [done],
    [first, ''],
    [first, first, done],
    [first, done, last],
    [first, '{', done],
    [first, 'null'],
    [first, '{"error":"Stopped"}'],
    ['{"field":"scope","value":"global"}', done],
    ['{"field":"__proto__","value":"test"}', done],
    ['{"field":"content","value":"test"}', done],
    ['{"field":"title","value":123}', done],
    ['{"field":"title","value":"test","launch":true}', done],
    [first, ' '.repeat(1 << 20), done],
  ]) {
    await assert.rejects(readFormFill(new Response(data.join('\n')), 'task', () => {}));
  }
  await assert.rejects(readFormFill(new Response(new Uint8Array([255])), 'task', () => {}));
  await assert.rejects(
    readFormFill(Response.json({ error: 'Busy' }, { status: 429 }), 'project', () => {}),
    /Busy/,
  );
});

test('only empty fields receive suggestions and omitted source links', () => {
  const issue = 'https://example.org/issues/9';
  const doc = 'https://example.org/spec';
  const source = 'Read [notes](' + doc + ') before starting ' + issue + '.';
  assert.deepEqual(
    mergeFormFill('task', source, { title: 'Manual' }, { title: 'New', description: 'Plan' }),
    {
      ticket: issue,
      description: 'Plan\n\n' + doc,
    },
  );
  assert.deepEqual(
    mergeFormFill('task', doc, { description: 'Manual' }, { description: 'New' }),
    {},
  );
  assert.deepEqual(mergeFormFill('memory', source, {}, { evidence: issue }), {
    evidence: issue + '\n\n' + doc,
  });
  assert.deepEqual(
    mergeFormFill('project', source, { owner: 'Manual' }, { owner: 'New', notes: source }),
    { notes: source },
  );
  assert.deepEqual(mergeFormFill('project', source, { notes: 'Manual' }, { notes: 'New' }), {});
  const full = '🌷'.repeat(2000);
  assert.deepEqual(mergeFormFill('memory', source, {}, { evidence: full }), { evidence: full });
});
