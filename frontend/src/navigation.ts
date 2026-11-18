import { parseAuthLink } from './auth-link.ts';

export function safeReturnTo(value: unknown): string {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//') || /[\\\r\n]/.test(value)) return '/app';
  const url = new URL(value, 'https://axpace.app');
  if (url.origin !== 'https://axpace.app' || url.pathname === '/' || url.pathname.startsWith('/auth/')) return '/app';
  return url.pathname + url.search;
}

export async function landingDestination(location: { hash: string; search: string }, fetcher: typeof fetch = fetch) {
  const link = parseAuthLink(location.hash, location.search);
  if (link.present) return (link.type === 'signup' ? '/auth/confirm' : '/auth/password') + location.search + location.hash;
  try {
    const response = await fetcher('/api/v1/auth/refresh', {
      method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' },
      body: '{}', signal: AbortSignal.timeout(5000),
    });
    if (!response.ok) return null;
    const data = await response.json();
    return typeof data.access_token === 'string' && data.access_token ? '/app' : null;
  } catch { return null; }
}
