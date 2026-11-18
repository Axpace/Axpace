import { createInterface } from 'node:readline';
import { spawn } from 'node:child_process';

const descendant = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
const send = message => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...message }) + '\n');
const result = (id, value) => send({ id, result: value });
const update = text => send({ method: 'session/update', params: { sessionId: 'test-session', update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
let promptId;
let requested = false;
for await (const line of createInterface({ input: process.stdin })) {
  const message = JSON.parse(line);
  if (message.method === 'initialize') {
    if (message.params.clientCapabilities?.fs?.readTextFile || message.params.clientCapabilities?.terminal) process.exit(91);
    result(message.id, { protocolVersion: 1, agentCapabilities: {}, authMethods: [{ id: 'browser', name: 'Browser login' }, { type: 'terminal', id: 'terminal', name: 'Terminal login' }], agentInfo: { name: 'test-agent', version: '1' }, _meta: { pid: process.pid, childPid: descendant.pid, secretLeaked: !!process.env.AXPACE_TEST_SECRET } });
  } else if (message.method === 'session/new') {
    result(message.id, { sessionId: 'test-session', modes: { currentModeId: 'read-only', availableModes: [{ id: 'read-only', name: 'Read only' }] } });
  } else if (message.method === 'session/prompt') {
    promptId = message.id;
    const text = message.params.prompt[0].text;
    if (text === 'crash') process.exit(17);
    if (text === 'permission') {
      requested = true;
      send({ id: 'approval', method: 'session/request_permission', params: { sessionId: 'test-session', toolCall: { toolCallId: 'tool-1', title: 'Change file' }, options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }, { optionId: 'reject', name: 'Reject', kind: 'reject_once' }] } });
    } else if (text !== 'hang') {
      process.stderr.write('diagnostic '.repeat(20000));
      update('Hello '); update('world'); result(promptId, { stopReason: 'end_turn' }); promptId = undefined;
    }
  } else if (message.method === 'session/cancel') {
    if (promptId !== undefined) result(promptId, { stopReason: 'cancelled' });
    promptId = undefined;
    if (requested) send({ id: 'late-approval', method: 'session/request_permission', params: { sessionId: 'test-session', toolCall: { toolCallId: 'late', title: 'Stale request' }, options: [{ optionId: 'allow', name: 'Allow', kind: 'allow_once' }] } });
  } else if (message.id === 'approval' && message.result) {
    update(JSON.stringify(message.result));
    if (promptId !== undefined) result(promptId, { stopReason: 'end_turn' });
    promptId = undefined;
  } else if (message.id === 'late-approval' && message.result) {
    update('late:' + message.result.outcome.outcome);
  } else if (message.id !== undefined && message.method) {
    send({ id: message.id, error: { code: -32601, message: 'Unsupported method' } });
  }
}
descendant.kill();
