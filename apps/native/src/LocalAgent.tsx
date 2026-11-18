import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Channel, invoke, isTauri } from '@tauri-apps/api/core';
import { ArrowUp, Cable, Copy, Monitor, Square, X, ShieldCheck } from 'lucide-react';
import { appendEntry, initialSession, receive, type Event } from './session';

const installCommand = 'npm install -g @agentclientprotocol/codex-acp@2.2.2';
type Installation = { executable: string | null; args: string[]; source: 'global' | 'development' | null };

export default function LocalAgent({ platform }: { platform: string }) {
  const [executable, setExecutable] = useState('');
  const [args, setArgs] = useState('[]');
  const [cwd, setCwd] = useState('');
  const [text, setText] = useState('');
  const [state, setState] = useState(initialSession);
  const [connecting, setConnecting] = useState(false);
  const [changingMode, setChangingMode] = useState(false);
  const [checking, setChecking] = useState(true);
  const [installStatus, setInstallStatus] = useState('설치 확인 중…');
  const [copyStatus, setCopyStatus] = useState('');
  const sequence = useRef(0);
  const output = useRef<HTMLDivElement>(null);
  const mobile = platform === 'android';
  async function checkInstallation() {
    setChecking(true);
    try {
      const found = await invoke<Installation>('launch_defaults');
      setExecutable(found.args.length ? found.executable || '' : '');
      setArgs(JSON.stringify(found.args));
      setInstallStatus(!found.executable ? 'Node.js를 찾지 못했어요. Node.js·npm 설치 후 앱을 다시 열어주세요.'
        : !found.args.length ? 'Codex 연결 도구가 없어요. 아래 명령을 터미널에서 실행한 뒤 설치를 확인하세요.'
        : `Codex 연결 도구를 찾았어요.${found.source === 'development' ? ' (개발용)' : ''}`);
    } catch {
      setInstallStatus('설치를 확인하지 못했어요. 다시 확인하거나 직접 설정을 사용하세요.');
    } finally { setChecking(false); }
  }
  async function copyInstallCommand() {
    try { await navigator.clipboard.writeText(installCommand); setCopyStatus('복사했어요. 터미널에 붙여넣어 실행하세요.'); }
    catch { setCopyStatus('복사하지 못했어요. 위 명령을 직접 선택해서 복사하세요.'); }
  }
  useEffect(() => {
    if (!isTauri() || mobile) { setChecking(false); return; }
    void checkInstallation();
    return () => {
      sequence.current++;
      void invoke('disconnect_agent').catch(() => {});
    };
  }, [mobile]);
  useEffect(() => {
    const el = output.current;
    if (el && el.scrollHeight - el.scrollTop - el.clientHeight < 180) el.scrollTop = el.scrollHeight;
  }, [state.entries]);

  async function connect(e: FormEvent) {
    e.preventDefault();
    const generation = ++sequence.current;
    setConnecting(true); setState({ ...initialSession, status: '연결 중' });
    try {
      const parsed: unknown = JSON.parse(args);
      if (!Array.isArray(parsed) || !parsed.every(x => typeof x === 'string')) throw new Error('인자는 문자열의 JSON 배열로 입력하세요.');
      const events = new Channel<Event>();
      events.onmessage = event => {
        if (sequence.current !== generation) return;
        setState(s => receive(s, event));
        if (event.type === 'session' || event.type === 'closed' || event.type === 'initialized') setConnecting(false);
        if (event.type === 'mode' || event.type === 'error' || event.type === 'closed') setChangingMode(false);
      };
      await invoke('connect_agent', { launch: { executable, args: parsed, cwd }, events });
    } catch (error) { setConnecting(false); setState(s => ({ ...s, status: '연결 실패', error: String(error) })); }
  }
  async function command(value: Record<string, unknown>) {
    try { await invoke('agent_command', { command: value }); return true; }
    catch (error) { setState(s => ({ ...s, error: String(error) })); return false; }
  }
  async function send(e: FormEvent) {
    e.preventDefault();
    if (state.busy || !text.trim()) return;
    const prompt = text.trim();
    setState(s => ({ ...s, busy: true, entries: appendEntry(s.entries, { id: crypto.randomUUID(), kind: 'user', text: prompt }) }));
    if (await command({ type: 'prompt', text: prompt })) {
      setText('');
    } else setState(s => ({ ...s, busy: false }));
  }
  async function disconnect() {
    try { await invoke('disconnect_agent'); } catch (error) { setState(s => ({ ...s, error: String(error) })); }
  }

  return <div className="local-agent">
    <div className="workspace">
      <aside className="connection">
        <div className="section-title"><Cable size={20}/><h1>에이전트 연결</h1></div>
        <p className="intro">내 컴퓨터의 Codex와 작업을 시작하세요.</p>
        {mobile ? <div className="notice"><Monitor size={25}/><h2>PC의 작업을 어디서든</h2><p>이 빌드에서는 모바일 화면 실행을 확인할 수 있습니다. 이 탭의 PC 연결·원격 승인은 개발 중입니다. 주문·작업환경은 공통 메뉴에서 이용하세요.</p></div> : <>
          <section className="setup-guide" aria-label="Codex 설치 안내">
            <h2>1. Codex 준비</h2>
            <p className="setup-status" role="status">{installStatus}</p>
            <p>처음이라면 Node.js·npm을 설치한 뒤 터미널에서 이 명령을 실행하세요.</p>
            <code className="install-command" tabIndex={0}>{installCommand}</code>
            <button className="button secondary" onClick={copyInstallCommand}><Copy size={16}/>설치 명령 복사</button>
            <button className="button secondary" onClick={checkInstallation} disabled={checking || connecting || state.connected || !platform || platform === 'browser'}>{checking ? '설치 확인 중…' : '설치 확인'}</button>
            {copyStatus && <p role="status">{copyStatus}</p>}
          </section>
          <form onSubmit={connect} className="connect-form">
            <fieldset disabled={state.connected || connecting || platform === 'browser' || !platform}>
              <h2>2. 작업 폴더 연결</h2>
              <label>작업 폴더<input value={cwd} onChange={e => setCwd(e.target.value)} required placeholder="작업할 폴더의 전체 경로" autoCapitalize="none" spellCheck={false}/></label>
              <details className="manual-setup"><summary>직접 설정</summary>
                <label>실행 파일<input value={executable} onChange={e => setExecutable(e.target.value)} placeholder="Node 또는 ACP 실행 파일의 전체 경로" autoCapitalize="none" spellCheck={false}/></label>
                <label>실행 인자<textarea value={args} onChange={e => setArgs(e.target.value)} rows={3} spellCheck={false}/><small>자동으로 찾지 못한 경우에만 수정하세요. 인자는 문자열의 JSON 배열입니다.</small></label>
              </details>
              <button className="button primary" type="submit" disabled={checking || !executable}><Cable size={17}/>{connecting ? '연결 중…' : 'Codex 연결'}</button>
            </fieldset>
          </form>
          {(state.connected || connecting) && <button className="button secondary" onClick={disconnect}><X size={16}/>연결 종료</button>}
          {state.connected && !state.sessionId && !!state.authMethods.length && <div className="login-guide"><h2>3. Codex 로그인</h2><p>아래 로그인 방법을 선택하고 브라우저에서 완료하세요.</p>{state.authMethods.map(method => <button key={method.id} className="button secondary" disabled={state.busy} onClick={() => command({ type: 'authenticate', method: method.id })}>{method.name}</button>)}</div>}
          {!state.connected && <p className="login-hint">연결 후 필요하면 ChatGPT 로그인 버튼이 나타납니다. 기존 Codex 로그인은 그대로 사용합니다.</p>}
          {!!state.modes.length && <label className="mode-field">실행 권한<select value={state.mode} disabled={state.busy || changingMode || !state.sessionId} onChange={async e => { setChangingMode(true); if (!await command({ type: 'mode', mode: e.target.value })) setChangingMode(false); }}>
            {state.modes.map(mode => <option key={mode.id} value={mode.id}>{mode.name}</option>)}
          </select><small>{state.modes.find(x => x.id === state.mode)?.description}</small></label>}
          <div className="safety-note"><ShieldCheck size={17}/><p>신뢰하는 에이전트만 연결하세요. 실행 권한에 따라 폴더 밖의 파일과 명령에도 접근할 수 있습니다.</p></div>
          <p className="prototype-note">이 대화는 현재 PC에서 실행됩니다. 웹 주문 자동 수신·결과 제출은 아직 연결하지 않았습니다.</p>
        </>}
      </aside>
      <section className="conversation" aria-label="에이전트 대화">
        <div className="conversation-header"><div><h2>Codex</h2><p>로컬 작업 공간</p></div><span className={`connection-status ${state.connected ? 'online' : ''}`} role="status"><i/>{state.status}</span></div>
        {platform === 'browser' && <p className="banner">브라우저 미리보기입니다. 에이전트 연결은 Axpace 데스크톱 앱에서 사용할 수 있습니다.</p>}
        {state.error && <div className="error" role="alert">{state.error}<button aria-label="오류 닫기" onClick={() => setState(s => ({ ...s, error: '' }))}><X size={16}/></button></div>}
        <div className="transcript" ref={output} role="log" aria-label="대화 기록" aria-live="polite" aria-relevant="additions">
          {!state.entries.length && <div className="empty"><div className="empty-mark"><Monitor size={30}/></div><h2>{mobile ? '연결된 PC에서 실행합니다' : state.sessionId ? 'Codex가 준비됐습니다' : '작업 폴더부터 선택하세요'}</h2><p>{mobile ? '모바일에서는 진행 상황을 확인하고 필요한 승인을 처리하게 됩니다.' : state.sessionId ? '아래에 작업을 입력하세요. 응답과 도구 실행 상황이 이곳에 표시됩니다.' : '왼쪽에서 Codex를 연결하면 이곳에 응답과 도구 실행 상황이 표시됩니다.'}</p></div>}
          {state.entries.map(entry => <article key={entry.id} className={`message ${entry.kind}`}><strong>{entry.kind === 'user' ? '나' : entry.kind === 'agent' ? 'Codex' : '도구 실행'}</strong><p>{entry.text}</p></article>)}
        </div>
        {!!state.permissions.length && <div className="approvals" aria-label="승인 요청">{state.permissions.map(permission => <section key={permission.id} className="approval"><h3>실행 전 확인</h3><p>{permission.request.toolCall.title}</p>{permission.request.toolCall.rawInput != null && <details><summary>요청 내용</summary><pre>{JSON.stringify(permission.request.toolCall.rawInput, null, 2).slice(0, 8000)}</pre></details>}<div className="approval-actions"><button className="button secondary" onClick={() => command({ type: 'permission', id: permission.id, option: null })}>거부</button>{permission.request.options.map(option => <button className="button secondary" key={option.optionId} onClick={() => command({ type: 'permission', id: permission.id, option: option.optionId })}>{option.name}</button>)}</div><small>5분 안에 응답하지 않으면 취소됩니다.</small></section>)}</div>}
        {!mobile && <form className="composer" onSubmit={send}><label className="sr-only" htmlFor="prompt">Codex에게 보낼 메시지</label><textarea id="prompt" value={text} onChange={e => setText(e.target.value)} placeholder="Codex에게 작업을 요청하세요" rows={3} disabled={!state.sessionId || state.busy} maxLength={16000}/><div className="composer-actions"><small>응답 완료 후 파일을 직접 확인하세요.</small>{state.busy ? <button type="button" className="button secondary" disabled={state.status === '중단 확인 중'} onClick={() => command({ type: 'cancel' })}><Square size={14}/>중단 요청</button> : <button className="button primary" disabled={!state.sessionId || changingMode || !text.trim()} aria-label="메시지 보내기"><ArrowUp size={19}/></button>}</div></form>}
      </section>
    </div>
  </div>;
}
