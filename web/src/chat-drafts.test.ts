import { test } from 'node:test';
import assert from 'node:assert/strict';
import { chatDraft, assignChatDraft, forgetChatDraft } from './chat-drafts.ts';

test('a pending first message follows its new conversation and can be retried', () => {
  const draft = chatDraft('scope', '');
  draft.change('First question');
  const { text } = draft.read();
  assert.ok(draft.start(text));
  assert.equal(draft.start(text), false);
  assignChatDraft('scope', 'first', draft);
  assert.equal(chatDraft('scope', '').read().text.draft, '');
  assert.equal(chatDraft('', 'first').read().text.draft, '');
  assert.equal(chatDraft('scope', 'first'), draft);
  draft.finish(text, 'Try again');
  assert.equal(draft.read().text.draft, 'First question');
  assert.equal(draft.read().error, 'Try again');
  assert.ok(draft.start(text));
  draft.finish(text);
  assert.equal(draft.read().text.draft, '');
  assert.equal(draft.read().error, '');
});

test('typing again during a send preserves newer input, even the same text', () => {
  const draft = chatDraft('', 'same');
  draft.change('Hello');
  const { text } = draft.read();
  assert.ok(draft.start(text));
  draft.change('');
  draft.change('Hello');
  draft.finish(text);
  assert.equal(draft.read().text.draft, 'Hello');
  forgetChatDraft('', 'same');
  draft.change((value) => value + ' late attachment');
  assert.equal(chatDraft('', 'same').read().text.draft, '');
});

test('editing a saved question keeps the unfinished message on cancel and send', () => {
  const draft = chatDraft('', 'edit');
  draft.change('Keep this');
  draft.edit('saved', 'Old question');
  draft.change('New question');
  draft.cancelEdit();
  assert.equal(draft.read().text.draft, 'Keep this');
  draft.edit('saved', 'New question');
  const { text } = draft.read();
  assert.ok(draft.start(text));
  draft.finish(text);
  assert.equal(draft.read().text.draft, 'Keep this');
  assert.equal(draft.read().text.editing, '');
});
