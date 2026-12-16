import test from 'node:test';
import assert from 'node:assert/strict';
import { contextSuggestions, readContextFiles } from './context-fill.ts';

test('mixed notes favor the issue link, keep markdown, and preserve edits', () => {
  const source =
    '# Fix export\nRead [docs](https://example.com/docs).\nIssue: https://example.com/tools/issues/19.';
  const { fields, error } = contextSuggestions('task', source, {});
  assert.equal(error, '');
  assert.deepEqual(fields, {
    title: 'Fix export',
    ticket: 'https://example.com/tools/issues/19',
    description: source,
  });
  assert.deepEqual(
    contextSuggestions('task', source, { title: 'Manual', description: 'Keep this' }).fields,
    { ticket: fields.ticket },
  );
  assert.deepEqual(contextSuggestions('task', source, fields).fields, {});
  assert.equal(
    contextSuggestions('task', 'https://example.com/tools/issues/19', {}).fields.title,
    'tools issue #19',
  );
  assert.equal(
    contextSuggestions('task', '[Export spec](https://example.com/docs)', {}).fields.title,
    'Export spec',
  );
  assert.equal(
    contextSuggestions('task', 'See ABC-123 before merging', {}).fields.ticket,
    'ABC-123',
  );
  assert.equal(
    contextSuggestions('task', 'Issue: javascript:alert(1)', {}).fields.ticket,
    undefined,
  );
  assert.equal(
    contextSuggestions('task', 'https://user:pass@example.com/path', {}).fields.ticket,
    undefined,
  );
});

test('project labels, markdown headings and notes remain local', () => {
  const text =
    'Project: Redesign\n## Goal\nShip a clearer flow\n**Owner:** Quinn\nTeams: Design, QA\nPeople: Robin\n```\nOwner: unrelated\n```';
  const { fields } = contextSuggestions('project', text, { owner: 'Existing' });
  assert.deepEqual(fields, {
    name: 'Redesign',
    goal: 'Ship a clearer flow',
    teams: 'Design, QA',
    people: 'Robin',
    notes: text,
  });
  assert.equal(contextSuggestions('project', text, {}).fields.owner, 'Quinn');
});

test('memory retains complete source and suggests evidence without changing scope', () => {
  const source = '# Build steps\nSee https://example.com/build';
  assert.deepEqual(contextSuggestions('memory', source, {}).fields, {
    title: 'Build steps',
    content: source,
    evidence: 'https://example.com/build',
  });
  assert.match(contextSuggestions('memory', '🌷'.repeat(2001), {}).error, /8,000/);
  assert.match(contextSuggestions('task', 'x'.repeat(50001), {}).error, /50,000/);
  assert.match(contextSuggestions('project', 'x'.repeat(16001), {}).error, /16,000/);
});

test('read multiple text files in order or refuse the entire batch', async () => {
  const first = new File(['# Title'], 'one.MD');
  assert.equal(
    await readContextFiles([first, new File(['Details'], 'two.txt')]),
    '# Title\n\n---\n\nDetails',
  );
  for (const other of [
    new File(['bad'], 'three.png'),
    new File(['a\0b'], 'binary.txt'),
    new File([new Uint8Array([255])], 'invalid.md'),
    new File(['x'.repeat(262145)], 'large.txt'),
  ]) {
    await assert.rejects(readContextFiles([first, other]));
  }
});
