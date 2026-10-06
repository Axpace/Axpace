import type { User } from "./types";
const BASE = import.meta.env.VITE_API_URL || "/api/v1";
let token: string | null = null;
let refreshing: Promise<string | null> | null = null;
export const setToken = (value: string | null) => {
  token = value;
};
function errorText(body: unknown, fallback: string): string {
  if (!body || typeof body !== "object") return fallback;
  const detail =
    (body as Record<string, unknown>).detail ??
    (body as Record<string, unknown>).message;
  if (typeof detail === "string") return detail;
  if (Array.isArray(detail))
    return detail
      .map((x) =>
        typeof x === "object" && x
          ? `${(x.loc || []).slice(1).join(".")}: ${x.msg}`
          : String(x),
      )
      .join("\n");
  return fallback;
}
export async function refresh(): Promise<string | null> {
  if (!refreshing)
    refreshing = fetch(`${BASE}/auth/refresh`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    })
      .then(async (r) => {
        if (!r.ok) {
          token = null;
          return null;
        }
        const data = await r.json();
        token = data.access_token;
        return token;
      })
      .catch(() => null)
      .finally(() => {
        refreshing = null;
      });
  return refreshing;
}
export async function api<T>(
  path: string,
  options: RequestInit = {},
  retry = true,
): Promise<T> {
  const headers = new Headers(options.headers);
  if (token) headers.set("Authorization", `Bearer ${token}`);
  if (options.body && !(options.body instanceof FormData))
    headers.set("Content-Type", "application/json");
  const response = await fetch(`${BASE}${path}`, {
    ...options,
    headers,
    credentials: "include",
  });
  if (response.status === 401 && retry && !path.startsWith("/auth/")) {
    if (await refresh()) return api<T>(path, options, false);
  }
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(
      errorText(body, `${response.status} ${response.statusText}`),
    );
  }
  if (response.status === 204) return undefined as T;
  return response.json();
}
export const send = <T>(path: string, body: unknown, method = "POST") =>
  api<T>(path, { method, body: JSON.stringify(body) });
async function downloadPath(
  path: string,
  filename: string,
  retry = true,
): Promise<void> {
  const response = await fetch(`${BASE}${path}`, {
    headers: token ? { Authorization: `Bearer ${token}` } : {},
    credentials: "include",
  });
  if (response.status === 401 && retry && (await refresh()))
    return downloadPath(path, filename, false);
  if (!response.ok)
    throw new Error(
      errorText(
        await response.json().catch(() => null),
        String(response.status),
      ),
    );
  if (response.headers.get("content-type")?.includes("application/json")) {
    const data = await response.json();
    if (data.url) {
      window.open(data.url, "_blank", "noopener,noreferrer");
      return;
    }
    throw new Error("Missing download URL");
  }
  const url = URL.createObjectURL(await response.blob()),
    link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
export const download = (id: string, filename: string) =>
  downloadPath(`/files/${encodeURIComponent(id)}/download`, filename);
export const downloadSkill = () =>
  downloadPath("/skills/axpace-connect.zip", "axpace-connect.zip");
export async function login(email: string, password: string) {
  const result = await send<{ access_token: string; user: User }>(
    "/auth/login",
    { email, password },
  );
  setToken(result.access_token);
  return result.user;
}
export async function logout() {
  try {
    await send("/auth/logout", {});
  } finally {
    setToken(null);
  }
}
export function rows<T>(
  data: T[] | { items: T[] } | Record<string, T[]>,
  key?: string,
): T[] {
  if (Array.isArray(data)) return data;
  const result =
    (key ? (data as Record<string, T[]>)[key] : undefined) ?? data.items;
  return Array.isArray(result) ? result : [];
}
