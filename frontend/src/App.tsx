import {lazy, Suspense, useEffect} from 'react';
import {Center} from '@astryxdesign/core/Center';
import {Spinner} from '@astryxdesign/core/Spinner';
import {useAuth} from './lib/auth';
import {navigate, useLocation} from './lib/router';
import {Shell} from './components/Shell';
import {Landing} from './pages/Landing';
import {EmailLink, Login, SignUp} from './pages/Auth';
import {Browse} from './pages/Browse';
import {t} from './lib/i18n';

// Heavier screens (markdown, code highlighting, dialogs) load on first visit.
const Harness = lazy(() => import('./pages/Harness').then(m => ({default: m.Harness})));
const Mine = lazy(() => import('./pages/Mine').then(m => ({default: m.Mine})));
const Agents = lazy(() => import('./pages/Agents').then(m => ({default: m.Agents})));

function Loading() {
  return (
    <Center axis="both" minHeight="60dvh">
      <Spinner size="lg" />
    </Center>
  );
}

const TITLES: Record<string, () => string> = {'/app': () => t.browse, '/app/mine': () => t.mine, '/app/agents': () => t.agents, '/auth/login': () => t.signIn, '/auth/signup': () => t.signUp};

function Redirect({to}: {to: string}) {
  useEffect(() => navigate(to, true), [to]);
  return null;
}

export function App() {
  const {user, ready} = useAuth();
  const {path} = useLocation();
  useEffect(() => {
    const title = TITLES[path]?.();
    document.title = title ? `${title} · Axpace` : 'Axpace';
  }, [path]);

  if (path === '/auth/confirm') return <EmailLink confirmation />;
  if (path === '/auth/password') return <EmailLink confirmation={false} />;
  // Public screens render at once; a restored session redirects when it arrives (the refresh call is slow on a cold Worker).
  if (path === '/auth/login') return user ? <Redirect to="/app" /> : <Login />;
  if (path === '/auth/signup') return user ? <Redirect to="/app" /> : <SignUp />;
  if (path === '/') return user ? <Redirect to="/app" /> : <Landing />;
  if (!ready) return <Loading />;
  if (!path.startsWith('/app')) return <Redirect to={user ? '/app' : '/'} />;
  if (!user) return <Redirect to={`/auth/login?next=${encodeURIComponent(path)}`} />;

  const detail = path.match(/^\/app\/h\/([\w-]+)$/);
  const page = detail ? <Harness key={detail[1]} id={detail[1]} /> : path === '/app/mine' ? <Mine /> : path === '/app/agents' ? <Agents /> : path === '/app' ? <Browse /> : <Redirect to="/app" />;
  return (
    <Shell>
      <Suspense fallback={<Loading />}>{page}</Suspense>
    </Shell>
  );
}
