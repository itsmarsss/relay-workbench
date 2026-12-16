import { test } from 'node:test';
import assert from 'node:assert/strict';
import { terminalChunk } from './terminal-input.ts';

test('long terminal pastes respect byte limits and preserve non-ASCII text', () => {
  const paste =
    'x'.repeat(4095) + '🌿' + '日'.repeat(8000) + 'é'.repeat(8000) + '🌍'.repeat(5000) + '\r';
  const blocks = [];
  for (let rest = paste; rest;) {
    const block = terminalChunk(rest);
    assert.ok(block.length > 0 && block.length <= 4096);
    assert.ok(Buffer.byteLength(block) <= 8192);
    blocks.push(Buffer.from(block).toString());
    rest = rest.slice(block.length);
  }
  assert.equal(blocks.join(''), paste);
});
