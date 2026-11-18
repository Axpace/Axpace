export type Permission = { id: string; request: { toolCall: { title: string; rawInput?: unknown }; options: { optionId: string; name: string; kind: string }[] } };
export type Entry = { id: string; kind: 'user' | 'agent' | 'tool'; text: string };
export type Session = {
  connected: boolean; sessionId: string | null; busy: boolean; status: string; error: string;
  entries: Entry[]; permissions: Permission[];
  authMethods: { id: string; name: string }[];
  modes: { id: string; name: string; description?: string }[]; mode: string;
};
export const initialSession: Session = { connected: false, sessionId: null, busy: false, status: '연결 전', error: '', entries: [], permissions: [], authMethods: [], modes: [], mode: '' };

// Keep streaming output bounded; full transcripts are not persisted or uploaded in the prototype.
export function appendEntry(entries: Entry[], entry: Entry, append = false): Entry[] {
  const existing = entries.find(x => x.id === entry.id);
  const next = { ...entry, text: ((append ? existing?.text || '' : '') + entry.text).slice(-32000) };
  const result = existing ? entries.map(x => x.id === entry.id ? next : x) : [...entries, next];
  let chars = 0;
  return result.slice(-150).reverse().filter(x => { chars += x.text.length; return chars <= 128000; }).reverse();
}

export type Event =
  | { type: 'initialized'; response: { authMethods?: Session['authMethods'] } }
  | { type: 'session'; session: { sessionId: string; modes?: { currentModeId: string; availableModes: Session['modes'] } } }
  | { type: 'permission'; id: string; request: Permission['request'] }
  | { type: 'permissionResolved'; id: string }
  | { type: 'mode'; mode: string }
  | { type: 'error'; message: string }
  | { type: 'update'; notification: { update: { sessionUpdate: string; content?: { type: string; text?: string }; toolCallId?: string; title?: string; status?: string; currentModeId?: string } } }
  | { type: 'complete'; response: { stopReason: string } }
  | { type: 'working' | 'idle' | 'cancelling' | 'authenticating' | 'closed' };

export function receive(state: Session, event: Event): Session {
  switch (event.type) {
    case 'initialized': return { ...state, connected: true, status: '세션 준비 중', authMethods: event.response.authMethods || [] };
    case 'session': return { ...state, sessionId: event.session.sessionId, status: '연결됨', error: '', modes: event.session.modes?.availableModes || [], mode: event.session.modes?.currentModeId || '' };
    case 'working': return { ...state, busy: true, status: '작업 중', error: '' };
    case 'authenticating': return { ...state, busy: true, status: '브라우저에서 로그인하세요', error: '' };
    case 'idle': return { ...state, busy: false };
    case 'cancelling': return { ...state, status: '중단 확인 중', permissions: [] };
    case 'closed': return { ...state, connected: false, sessionId: null, busy: false, permissions: [], authMethods: [], status: '연결 종료' };
    case 'error': return { ...state, error: event.message };
    case 'mode': return { ...state, mode: event.mode };
    case 'permission': return { ...state, permissions: [...state.permissions, { id: event.id, request: event.request }] };
    case 'permissionResolved': return { ...state, permissions: state.permissions.filter(x => x.id !== event.id) };
    case 'complete': return { ...state, busy: false, permissions: [], status: event.response.stopReason === 'cancelled' ? '중단됨' : '응답 완료' };
    case 'update': {
      const update = event.notification.update;
      if (update.sessionUpdate === 'current_mode_update' && update.currentModeId) return { ...state, mode: update.currentModeId };
      if (update.sessionUpdate === 'agent_message_chunk' && update.content?.type === 'text') {
        const last = state.entries.at(-1);
        const id = last?.kind === 'agent' ? last.id : `agent-${crypto.randomUUID()}`;
        return { ...state, entries: appendEntry(state.entries, { id, kind: 'agent', text: update.content.text || '' }, true) };
      }
      if ((update.sessionUpdate === 'tool_call' || update.sessionUpdate === 'tool_call_update') && update.toolCallId) {
        const id = `tool-${update.toolCallId}`;
        const previous = state.entries.find(x => x.id === id)?.text.split('\n')[0];
        return { ...state, entries: appendEntry(state.entries, { id, kind: 'tool', text: `${update.title || previous || '도구 실행'}\n${update.status || 'pending'}` }) };
      }
      return state;
    }
  }
}
