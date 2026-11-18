import assert from 'node:assert/strict';
import { test } from 'node:test';
import { appendEntry, initialSession, receive, type Session } from './session.ts';

test('cancel is pending until the agent confirms; closing invalidates permissions and session', () => {
  let state: Session = { ...initialSession, connected: true, sessionId: 'one', busy: true };
  state = receive(state, { type: 'permission', id: '1', request: { toolCall: { title: 'Write file' }, options: [{ optionId: 'yes', name: 'Allow', kind: 'allow_once' }] } });
  state = receive(state, { type: 'cancelling' });
  assert.equal(state.busy, true);
  assert.deepEqual(state.permissions, []);
  state = receive(state, { type: 'complete', response: { stopReason: 'cancelled' } });
  assert.equal(state.status, '중단됨');
  state = receive(state, { type: 'closed' });
  assert.equal(state.sessionId, null);
  assert.equal(state.connected, false);
});
test('streaming joins text and caps retained output', () => {
  let state = initialSession;
  for (const text of ['Hello ', 'world']) state = receive(state, { type: 'update', notification: { update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
  assert.equal(state.entries[0].text, 'Hello world');
  let entries = state.entries;
  for (let i = 0; i < 200; i++) entries = appendEntry(entries, { id: String(i), kind: 'tool', text: 'a'.repeat(40000) });
  assert.ok(entries.length <= 150);
  assert.ok(entries.reduce((n, x) => n + x.text.length, 0) <= 128000);
});
