import { useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { send } from './api';
import type { Language } from './i18n';

export function SignUp({ language }: { language: Language }) {
  const en = language === 'en';
  const [busy, setBusy] = useState(false), [sent, setSent] = useState(false), [error, setError] = useState('');
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const element = event.currentTarget;
    const form = new FormData(element);
    const resend = (event.nativeEvent as SubmitEvent).submitter?.getAttribute('value') === 'resend';
    setBusy(true); setError('');
    try {
      const email = String(form.get('email'));
      await send(resend ? '/auth/resend' : '/auth/signup', resend ? { email } : {
        email, password: String(form.get('password')), display_name: String(form.get('display_name')),
      });
      setSent(true);
      const password = element.elements.namedItem('password') as HTMLInputElement | null;
      if (password) password.value = '';
    } catch (e) { setError((e as Error).message); }
    finally { setBusy(false); }
  }
  return <main className="login-main" style={{ minHeight: '100vh' }}><div className="login-form-wrap">
    <h2>{en ? 'Create your Axpace account' : 'Axpace 회원가입'}</h2>
    <p>{en ? 'Use this account to sign in to Axpace and Terrarium.' : '하나의 계정으로 Axpace와 Terrarium에 각각 로그인하세요.'}</p>
    <form className="login-form" onSubmit={submit}>
      <label className="field"><span className="field-label">{en ? 'Email' : '이메일'}</span><input name="email" type="email" autoComplete="email" required maxLength={320} disabled={busy}/></label>
      {!sent && <>
        <label className="field"><span className="field-label">{en ? 'Display name' : '표시 이름'}</span><input name="display_name" autoComplete="nickname" required maxLength={100} disabled={busy}/></label>
        <label className="field"><span className="field-label">{en ? 'Password (12+ characters)' : '비밀번호 (12자 이상)'}</span><input name="password" type="password" autoComplete="new-password" required minLength={12} maxLength={256} disabled={busy}/></label>
      </>}
      {error && <p role="alert" className="inline-error">{error}</p>}
      {sent && <p role="status">{en ? 'If confirmation is needed, an email will arrive. Check your inbox and spam, or sign in if already registered.' : '인증이 필요한 경우 메일이 발송됩니다. 받은편지함과 스팸함을 확인하세요. 이미 가입했다면 로그인하세요.'}</p>}
      <button className="button primary" value={sent ? 'resend' : 'signup'} disabled={busy}>{busy ? (en ? 'Processing…' : '처리 중…') : sent ? (en ? 'Resend confirmation' : '인증 메일 다시 받기') : (en ? 'Sign up' : '회원가입')}</button>
    </form>
    <p><Link to="/auth/login">{en ? 'Back to sign in' : '로그인으로 돌아가기'}</Link></p>
  </div></main>;
}
