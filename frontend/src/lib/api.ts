import type {User} from './types';

const base = import.meta.env.VITE_API_URL || '/api/v1';
let token: string | null = null;
let refreshing: Promise<User | null> | null = null;
let generation = 0;

export class ApiError extends Error {
  constructor(readonly status: number, message: string) {
    super(message);
  }
}

function detail(body: unknown, fallback: string) {
  const value = body && typeof body === 'object' ? (body as {detail?: unknown}).detail : null;
  if (typeof value === 'string') return value;
  if (Array.isArray(value)) return value.map(item => (item && typeof item === 'object' ? String((item as {msg?: string}).msg) : String(item))).join('\n');
  return fallback;
}

function setToken(value: string | null) {
  generation++;
  token = value;
}

/** Restore a session from the HttpOnly refresh cookie. Concurrent callers share one request. */
export function refresh(): Promise<User | null> {
  const started = generation;
  refreshing ??= fetch(`${base}/auth/refresh`, {method: 'POST', credentials: 'include', headers: {'Content-Type': 'application/json'}, body: '{}'})
    .then(async response => {
      if (started !== generation) return null;
      if (!response.ok) {
        token = null;
        return null;
      }
      const data = (await response.json()) as {access_token: string; user: User};
      if (started !== generation) return null;
      token = data.access_token;
      return data.user;
    })
    .catch(() => null)
    .finally(() => {
      refreshing = null;
    });
  return refreshing;
}

export async function api<T>(path: string, options: RequestInit = {}, retry = true): Promise<T> {
  const headers = new Headers(options.headers);
  if (token) headers.set('Authorization', `Bearer ${token}`);
  if (options.body && !(options.body instanceof FormData)) headers.set('Content-Type', 'application/json');
  const response = await fetch(base + path, {...options, headers, credentials: 'include'});
  if (response.status === 401 && retry && !path.startsWith('/auth/') && (await refresh())) return api<T>(path, options, false);
  if (!response.ok) throw new ApiError(response.status, detail(await response.json().catch(() => null), response.statusText));
  return response.status === 204 ? (undefined as T) : ((await response.json()) as T);
}

export const send = <T>(path: string, body: unknown, method = 'POST') => api<T>(path, {method, body: JSON.stringify(body)});

export async function login(email: string, password: string) {
  const result = await send<{access_token: string; user: User}>('/auth/login', {email: email.trim(), password});
  setToken(result.access_token);
  return result.user;
}

export async function logout() {
  try {
    await send('/auth/logout', {});
  } finally {
    setToken(null);
  }
}

/** Authenticated binary download (skill archives). */
export async function download(path: string, filename: string, retry = true): Promise<void> {
  const response = await fetch(base + path, {headers: token ? {Authorization: `Bearer ${token}`} : {}, credentials: 'include'});
  if (response.status === 401 && retry && (await refresh())) return download(path, filename, false);
  if (!response.ok) throw new ApiError(response.status, response.statusText);
  saveBlob(await response.blob(), filename);
}

export function saveBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename.split('/').pop() || 'download';
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/** Raw request for auth-link flows that carry their own one-time access token. */
export function authRequest(path: string, body?: unknown, method = 'POST', access = '') {
  return fetch(`${base}/auth/${path}`, {
    method,
    credentials: 'include',
    headers: {'Content-Type': 'application/json', ...(access ? {Authorization: `Bearer ${access}`} : {})},
    body: body ? JSON.stringify(body) : undefined,
  });
}

export const me = (access: string) => fetch(`${base}/me`, {headers: {Authorization: `Bearer ${access}`}});
