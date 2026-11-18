import { useState, type FormEvent } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { request as apiRequest } from './client';
import { parseAuthLink } from './auth-link';
import type { Language } from './i18n';

// Capture once before React StrictMode mounts, then remove secrets from history.
const link = parseAuthLink(window.location.hash, window.location.search);
const confirmation = window.location.pathname === '/auth/confirm' || link.type === 'signup';
if (link.present) window.history.replaceState(null, '', confirmation ? '/auth/confirm' : '/auth/password');

export function PasswordAccess({ language }: { language: Language }) {
  const confirmation = useLocation().pathname === '/auth/confirm';
  const en = language === 'en';
  const [token, setToken] = useState(link.type && !link.error ? link.accessToken : '');
  const [verified, setVerified] = useState(false);
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  const [sent, setSent] = useState(false);
  const [invalid, setInvalid] = useState(link.error || !link.type);
  const [error, setError] = useState(link.error ? (en ? 'This link has expired or was already used. Request a new email below.' : '만료됐거나 이미 사용된 링크입니다. 아래에서 새 메일을 요청하세요.') : '');
  const canVerify = !invalid && (token || link.tokenHash);
  async function request(path: string, body?: object, method = 'POST', access = '') {
    const r = await apiRequest('/auth/' + path, {
      method, credentials: 'include',
      headers: { 'Content-Type': 'application/json', ...(access ? { Authorization: 'Bearer ' + access } : {}) },
      body: body ? JSON.stringify(body) : undefined,
    });
    if (!r.ok) throw new Error(r.status === 429
      ? (en ? 'Too many requests. Please wait a few minutes.' : '요청이 너무 많습니다. 잠시 후 다시 시도하세요.')
      : confirmation ? (en ? 'Confirmation failed. Request a new email or try again later.' : '이메일 인증에 실패했습니다. 새 메일을 요청하거나 잠시 후 다시 시도하세요.')
      : (en ? 'The request failed. Check your connection or request a new link. Passwords must be different from the old one and at least 12 characters.' : '요청에 실패했습니다. 연결을 확인하거나 새 링크를 요청하세요. 비밀번호는 기존과 다르게 12자 이상으로 입력하세요.'));
    return r.status === 204 ? {} : r.json();
  }
  async function verify() {
    setBusy(true); setError('');
    try {
      const access = token || (await request('verify-link', { token_hash: link.tokenHash, type: link.type })).access_token;
      setToken(access); link.tokenHash = ''; link.accessToken = '';
      // Verify legacy implicit links too, without consuming any link on page load.
      const r = await apiRequest('/me', { headers: { Authorization: 'Bearer ' + access } });
      if (!r.ok) throw new Error(en ? 'This link is no longer valid. Request a new email.' : '유효하지 않은 링크입니다. 새 메일을 요청하세요.');
      if (confirmation) { setToken(''); setDone(true); } else setVerified(true);
    } catch (e) { setError((e as Error).message); setInvalid(true); setToken(''); }
    finally { setBusy(false); }
  }
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault(); const data = new FormData(e.currentTarget);
    setError('');
    if (verified && data.get('password') !== data.get('confirm')) {
      setError(en ? 'Passwords do not match.' : '비밀번호가 일치하지 않습니다.'); return;
    }
    setBusy(true);
    try {
      if (verified) {
        await request('password', { password: data.get('password') }, 'PUT', token);
        setToken(''); setDone(true);
      } else {
        await request(confirmation ? 'resend' : 'recover', { email: data.get('email') }); setSent(true);
      }
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  }
  return <main className="login-main" style={{ minHeight: '100vh' }}>
    <div className="login-form-wrap">
      <h2>{confirmation ? (en ? 'Confirm your email' : '이메일 인증') : (en ? 'Set your password' : '비밀번호 설정')}</h2>
      {done ? <><p role="status">{confirmation ? (en ? 'Email confirmed. Sign in to continue.' : '이메일 인증을 완료했습니다. 로그인하세요.') : (en ? 'Password saved. Sign in with your new password.' : '비밀번호를 저장했습니다. 새 비밀번호로 로그인하세요.')}</p><Link className="button primary" to="/auth/login">{en ? 'Sign in' : '로그인하기'}</Link></> : <>
        <p>{verified ? (en ? 'Choose a password with at least 12 characters.' : '12자 이상의 새 비밀번호를 입력하세요.') : (en ? 'Continue from your email link, or request a new one.' : '메일 링크를 확인하거나 새 설정 메일을 요청하세요.')}</p>
        {error && <p className="inline-error" role="alert">{error}</p>}
        {canVerify && !verified ? <button className="button primary" disabled={busy} onClick={verify}>{confirmation ? (en ? 'Confirm email' : '이메일 인증하기') : (en ? 'Continue to password setup' : '비밀번호 설정 계속하기')}</button> :
          <form className="login-form" onSubmit={submit}>
            {verified ? <>{['password','confirm'].map((name,i) => <label className="field" key={name}><span className="field-label">{i ? (en ? 'Confirm password' : '비밀번호 확인') : (en ? 'New password' : '새 비밀번호')}</span><input name={name} type="password" autoComplete="new-password" minLength={12} maxLength={256} required disabled={busy}/></label>)}</> : <label className="field"><span className="field-label">{en ? 'Email' : '이메일'}</span><input name="email" type="email" autoComplete="email" required maxLength={320} disabled={busy}/></label>}
            <button className="button primary login-submit" disabled={busy}>{busy ? (en ? 'Processing…' : '처리 중…') : verified ? (en ? 'Save password' : '비밀번호 저장') : (confirmation ? (en ? 'Resend confirmation' : '인증 메일 다시 받기') : (en ? 'Send reset email' : '재설정 메일 보내기'))}</button>
            {sent && <p role="status">{en ? 'Email requested. Use only the newest message. Check spam too.' : '메일을 요청했습니다. 가장 최근 메일을 사용하고 스팸함도 확인하세요.'}</p>}
          </form>}
        <p><Link to="/auth/login">{en ? 'Back to sign in' : '로그인으로 돌아가기'}</Link></p>
      </>}
    </div>
  </main>;
}
