import assert from 'node:assert/strict';
import test from 'node:test';
import {
  awaitingApproval,
  scriptState,
  statusScriptPath,
  type ScriptView,
} from './status-script.ts';

const at = '2026-12-01T09:00:00Z';
const version = (ok = true) => ({
  text: '#!/bin/sh\n',
  hash: 'a',
  writtenAt: at,
  test: { url: 'https://code.example/pull/7', at, ok, error: ok ? '' : 'it printed nothing' },
});
const view = (script: ScriptView['script'], extra: Partial<ScriptView> = {}): ScriptView => ({
  repositoryId: 'r',
  canWrite: true,
  script,
  ...extra,
});
const say = (value: ScriptView) => scriptState(value, () => '5m ago');

test('each script state says what happens next', () => {
  assert.equal(
    say(view({ run: { status: 'running', reason: 'repair', startedAt: at } })).key,
    'writing',
  );
  const review = say(view({ proposed: version() }));
  assert.equal(review.key, 'review');
  assert.match(review.detail, /Nothing runs on a schedule until you approve it/);
  const working = say(view({ approved: version(), lastGood: { at, url: '', summary: 'Open.' } }));
  assert.equal(working.key, 'working');
  assert.match(working.detail, /use no AI\. Last result, 5m ago: Open\./);
  const failing = view({
    approved: version(),
    failures: 3,
    errors: [{ at, url: '', summary: 'it exited with code 3' }],
    lastGood: { at, url: '', summary: 'Open.' },
  });
  assert.equal(say(failing).key, 'failing');
  assert.match(say(failing).detail, /exited with code 3\. It last worked 5m ago\./);
  // A repaired script waits for approval, and the failure stays in view.
  failing.script.proposed = version();
  assert.equal(say(failing).key, 'review');
  assert.match(say(failing).detail, /failing.*repaired one is ready/);
  assert.equal(say(view({ approved: version() }, { changed: true })).key, 'changed');
  assert.match(say(view({})).detail, /does not check this pull request on its own/);
  assert.match(say(view({ removedAt: at })).detail, /You removed it/);
});

test('a script that failed its test is not offered for approval', () => {
  const failed = view({
    proposed: version(false),
    run: { status: 'complete', reason: 'first', startedAt: at },
  });
  assert.equal(awaitingApproval(failed), false);
  assert.equal(say(failed).key, 'missing');
  assert.match(say(failed).detail, /failed its test: it printed nothing\./);
  assert.equal(statusScriptPath('a b', 't'), '/api/status-script?repositoryId=a+b&taskId=t');
});
