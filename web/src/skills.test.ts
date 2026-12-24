import assert from 'node:assert/strict';
import test from 'node:test';
import {
  byteLength,
  limits,
  newSkill,
  parseSkillFile,
  skillExamples,
  skillPayload,
  slashQuery,
  styleExamples,
  type SkillEntry,
} from './skills.ts';

test('a skill file keeps its text and names what it cannot carry', () => {
  const { draft, notes } = parseSkillFile(
    '\uFEFF---\r\nname: Release Notes\r\ndescription: >-\r\n  Write notes\r\n  for a release\r\nwhen_to_use: "Before a \\"tag\\""\r\nallowed-tools: Bash(git *)\r\nhooks:\r\n  Stop:\r\n    - run\r\n---\r\n\r\n# Steps\n\nSee [the list](references/list.md).\n',
  );
  assert.equal(draft.name, 'release-notes');
  assert.equal(draft.description, 'Write notes for a release Before a "tag"');
  assert.equal(draft.content, '# Steps\n\nSee [the list](references/list.md).');
  assert.equal(draft.enabled, false);
  assert.match(notes.join('\n'), /allowed-tools, hooks/);
  assert.match(notes.join('\n'), /files beside it/);
  const plain = parseSkillFile('Do this.\n---\nThen that.', 'my-skill.md');
  assert.equal(plain.draft.name, 'my-skill');
  assert.equal(plain.draft.content, 'Do this.\n---\nThen that.');
  assert.match(plain.notes[0]!, /no name or description/);
  assert.equal(
    parseSkillFile('---\nname: a\ndescription: b # why\n---\nText', 'x').notes.length,
    0,
  );
});

test('payloads are checked in bytes and carry only what applies', () => {
  const draft = { ...newSkill('skill'), name: 'a-b', description: 'When', content: 'Text' };
  assert.deepEqual(skillPayload(draft), {
    kind: 'skill',
    scope: 'global',
    targetId: '',
    stages: [],
    name: 'a-b',
    description: 'When',
    content: 'Text',
    enabled: true,
  });
  const existing = { revision: 3 } as SkillEntry;
  assert.equal('kind' in skillPayload(draft, existing, 'p'), false);
  assert.equal(skillPayload(draft, existing, 'p').proposalId, 'p');
  assert.throws(() => skillPayload({ ...draft, name: 'A b' }), /lowercase/);
  assert.throws(() => skillPayload({ ...draft, description: ' ' }), /when to use/);
  assert.throws(() => skillPayload({ ...draft, scope: 'repository' }), /repository/);
  const rule = { ...newSkill('instruction'), name: 'Rule', content: 'é'.repeat(2049) };
  assert.throws(() => skillPayload(rule), /4,096 bytes. It has 4,098/);
});

test('examples can be saved as they are', () => {
  for (const example of skillExamples) skillPayload({ ...newSkill('skill'), ...example });
  for (const example of styleExamples) {
    skillPayload({ ...newSkill('style'), content: example.content });
    assert(byteLength(example.content) < limits.style);
    assert(example.sample);
  }
});

test('a slash starts a skill name only at the start of a word', () => {
  assert.equal(slashQuery('/fix-fl'), 'fix-fl');
  assert.equal(slashQuery('please /'), '');
  assert.equal(slashQuery('src/fix'), undefined);
  assert.equal(slashQuery('/tmp/x'), undefined);
});
