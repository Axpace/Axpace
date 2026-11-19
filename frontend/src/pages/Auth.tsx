import {useState, type ReactNode} from 'react';
import {ArrowLeftIcon, EnvelopeIcon, CheckCircleIcon} from '@heroicons/react/24/outline';
import {Center} from '@astryxdesign/core/Center';
import {VStack, HStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Button} from '@astryxdesign/core/Button';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Card} from '@astryxdesign/core/Card';
import {Link} from '@astryxdesign/core/Link';
import {Icon} from '@astryxdesign/core/Icon';
import {Banner} from '@astryxdesign/core/Banner';
import {ApiError, authRequest, me, send} from '../lib/api';
import {useAuth} from '../lib/auth';
import {navigate, useLocation} from '../lib/router';
import {safeNext} from '../lib/text';
import {t} from '../lib/i18n';
import {Logo} from '../components/Logo';

function Frame({title, back = '/', children, footer}: {title: string; back?: string; children: ReactNode; footer?: ReactNode}) {
  return (
    <Center axis="both" padding={6} minHeight="100dvh">
      <VStack gap={4} width="100%" maxWidth={400}>
        <HStack hAlign="between" vAlign="center">
          <IconButton label={t.back} tooltip={t.back} icon={<Icon icon={ArrowLeftIcon} />} variant="ghost" href={back} />
          <Logo size={32} />
          <Center width={36}>{null}</Center>
        </HStack>
        <Card padding={8} width="100%">
          <VStack gap={5} hAlign="stretch">
            <Heading level={1} justify="center">
              {title}
            </Heading>
            {children}
          </VStack>
        </Card>
        {footer && (
          <HStack gap={4} hAlign="center" wrap="wrap">
            {footer}
          </HStack>
        )}
      </VStack>
    </Center>
  );
}

function message(error: unknown, fallback = t.failed) {
  if (error instanceof ApiError && error.status === 429) return t.tooMany;
  return fallback;
}

function Notice({text}: {text: string}) {
  return (
    <VStack gap={3} hAlign="center">
      <Icon icon={EnvelopeIcon} size="lg" color="accent" />
      <Text color="secondary" justify="center">
        {text}
      </Text>
    </VStack>
  );
}

export function Login() {
  const {signIn} = useAuth();
  const {query} = useLocation();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    if (busy) return;
    setError('');
    setBusy(true);
    try {
      await signIn(email, password);
      navigate(safeNext(query.get('next')), true);
    } catch (reason) {
      setError(message(reason, t.loginFailed));
      setBusy(false);
    }
  };
  return (
    <Frame
      title={t.signIn}
      footer={
        <>
          <Link href="/auth/password" type="supporting" color="secondary">
            {t.forgot}
          </Link>
          <Link href="/auth/signup" type="supporting">
            {t.signUp}
          </Link>
        </>
      }>
      <form
        onSubmit={event => {
          event.preventDefault();
          void submit();
        }}>
        <VStack gap={3} hAlign="stretch">
          <TextInput label={t.email} type="email" value={email} onChange={setEmail} autoComplete="email" size="lg" hasAutoFocus />
          <TextInput
            label={t.password}
            type="password"
            value={password}
            onChange={setPassword}
            autoComplete="current-password"
            size="lg"
           
            status={error ? {type: 'error', message: error} : undefined}
          />
          <Button label={t.signIn} variant="primary" size="lg" type="submit" width="100%" isLoading={busy} isDisabled={!email || !password} />
        </VStack>
      </form>
    </Frame>
  );
}

export function SignUp() {
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [sent, setSent] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = async (resend = false) => {
    if (busy) return;
    setError('');
    setBusy(true);
    try {
      await send(resend ? '/auth/resend' : '/auth/signup', resend ? {email: email.trim()} : {email: email.trim(), password, display_name: name.trim()});
      setSent(true);
      setPassword('');
    } catch (reason) {
      setError(message(reason));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Frame title={t.signUp} back="/" footer={<Link href="/auth/login" type="supporting">{t.signIn}</Link>}>
      {sent ? (
        <VStack gap={4} hAlign="stretch">
          <Notice text={t.mailSent} />
          <Button label={t.resend} size="lg" width="100%" clickAction={() => submit(true)} />
        </VStack>
      ) : (
        <form
          onSubmit={event => {
            event.preventDefault();
            void submit();
          }}>
          <VStack gap={3} hAlign="stretch">
            <TextInput label={t.displayName} value={name} onChange={setName} autoComplete="nickname" size="lg" hasAutoFocus />
            <TextInput label={t.email} type="email" value={email} onChange={setEmail} autoComplete="email" size="lg" />
            <TextInput label={t.newPassword} type="password" value={password} onChange={setPassword} autoComplete="new-password" size="lg" />
            {error && <Banner status="error" title={error} />}
            <Button
              label={t.signUp}
              variant="primary"
              size="lg"
              type="submit"
              width="100%"
              isLoading={busy}
              isDisabled={!name.trim() || !email || password.length < 12}
            />
          </VStack>
        </form>
      )}
    </Frame>
  );
}

// Read email-link secrets once, before React mounts twice in StrictMode, then strip them from history.
function parseLink() {
  const params = new URLSearchParams(window.location.hash.replace(/^#/, '') || window.location.search.replace(/^\?/, ''));
  const type = params.get('type');
  return {
    present: ['error', 'error_code', 'access_token', 'token_hash'].some(key => params.has(key)),
    error: params.has('error') || params.has('error_code'),
    type: type === 'recovery' || type === 'invite' || type === 'signup' ? type : null,
    tokenHash: params.get('token_hash') || '',
    accessToken: params.get('access_token') || '',
  };
}
const link = parseLink();
if (link.present) window.history.replaceState(null, '', window.location.pathname === '/auth/confirm' || link.type === 'signup' ? '/auth/confirm' : '/auth/password');

/** Email confirmation and password reset/invite links, plus requesting a new email. */
export function EmailLink({confirmation}: {confirmation: boolean}) {
  const [access, setAccess] = useState(link.type && !link.error ? link.accessToken : '');
  const [verified, setVerified] = useState(false);
  const [done, setDone] = useState(false);
  const [sent, setSent] = useState(false);
  const [invalid, setInvalid] = useState(link.error || (link.present && !link.type));
  const [error, setError] = useState(link.error ? t.linkExpired : '');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const canVerify = !invalid && Boolean(access || link.tokenHash);

  const call = async (path: string, body?: unknown, method = 'POST', token = '') => {
    const response = await authRequest(path, body, method, token);
    if (!response.ok) throw new ApiError(response.status, response.statusText);
    return response.status === 204 ? {} : response.json();
  };
  const verify = async () => {
    setError('');
    try {
      const token = access || ((await call('verify-link', {token_hash: link.tokenHash, type: link.type})) as {access_token: string}).access_token;
      link.tokenHash = '';
      link.accessToken = '';
      if (!(await me(token)).ok) throw new Error();
      if (confirmation) {
        setAccess('');
        setDone(true);
      } else {
        setAccess(token);
        setVerified(true);
      }
    } catch (reason) {
      setError(message(reason, t.linkExpired));
      setInvalid(true);
      setAccess('');
    }
  };
  const save = async () => {
    setError('');
    if (password !== confirm) return setError(t.mismatch);
    try {
      await call('password', {password}, 'PUT', access);
      setAccess('');
      setDone(true);
    } catch (reason) {
      setError(message(reason));
    }
  };
  const request = async () => {
    setError('');
    try {
      await call(confirmation ? 'resend' : 'recover', {email: email.trim()});
      setSent(true);
    } catch (reason) {
      setError(message(reason));
    }
  };

  const title = confirmation ? t.confirmEmail : t.forgot;
  if (done)
    return (
      <Frame title={title} back="/auth/login">
        <VStack gap={4} hAlign="center">
          <Icon icon={CheckCircleIcon} size="lg" color="success" />
          <Text color="secondary" justify="center">
            {t.done}
          </Text>
          <Button label={t.signIn} variant="primary" size="lg" width="100%" href="/auth/login" />
        </VStack>
      </Frame>
    );
  return (
    <Frame title={title} back="/auth/login">
      {error && <Banner status="error" title={error} />}
      {canVerify && !verified ? (
        <Button label={confirmation ? t.confirmEmail : t.continue} variant="primary" size="lg" width="100%" clickAction={verify} />
      ) : verified ? (
        <VStack gap={3} hAlign="stretch">
          <TextInput label={t.newPassword} type="password" value={password} onChange={setPassword} autoComplete="new-password" size="lg" hasAutoFocus />
          <TextInput label={t.confirmPassword} type="password" value={confirm} onChange={setConfirm} autoComplete="new-password" size="lg" />
          <Button label={t.savePassword} variant="primary" size="lg" width="100%" clickAction={save} isDisabled={password.length < 12 || !confirm} />
        </VStack>
      ) : sent ? (
        <Notice text={t.mailSent} />
      ) : (
        <VStack gap={3} hAlign="stretch">
          <TextInput label={t.email} type="email" value={email} onChange={setEmail} autoComplete="email" size="lg" onEnter={() => void request()} />
          <Button label={confirmation ? t.resend : t.sendReset} variant="primary" size="lg" width="100%" clickAction={request} isDisabled={!email} />
        </VStack>
      )}
    </Frame>
  );
}
