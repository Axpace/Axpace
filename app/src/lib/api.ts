import { createClient, type Session } from "@supabase/supabase-js";
export type { Session };
import { parseProfile, type Profile } from "./profile";
import { redactProfile } from "./redact";

const url = import.meta.env.VITE_SUPABASE_URL as string | undefined;
const key = import.meta.env.VITE_SUPABASE_PUBLISHABLE_KEY as string | undefined;

export const configured = Boolean(url && key);
/** 받는 사람의 에이전트가 번들 파일을 받을 때 쓰는 공개 엔드포인트 (publishable 키는 공개용). */
export const publicApi = configured ? { url: url as string, key: key as string } : undefined;
export const supabase = createClient(url ?? "http://localhost", key ?? "missing", {
  auth: { persistSession: true, autoRefreshToken: true, storageKey: "axpace-auth" },
});

/** 카드 공유 링크. 웹(axpace.app/c/<id>)에서 카드와 세팅 프롬프트가 열린다. */
export const cardLink = (id: string) => `https://axpace.app/c/${id}`;

export type Visibility = "public" | "unlisted" | "private";

export type CardRow = {
  id: string;
  owner_id: string;
  title: string;
  summary: string;
  tags: string[];
  profile: Profile;
  visibility: Visibility;
  created_at: string;
  updated_at: string;
  author?: string;
};

const COLUMNS = "id, owner_id, title, summary, tags, profile, visibility, created_at, updated_at";

function toCard(row: Record<string, unknown>, author?: string): CardRow {
  return { ...(row as unknown as CardRow), profile: parseProfile(row.profile), author };
}

async function authorNames(ids: string[]): Promise<Map<string, string>> {
  const unique = [...new Set(ids)];
  if (!unique.length) return new Map();
  const { data } = await supabase.from("profiles").select("id, display_name").in("id", unique);
  return new Map((data ?? []).map((r) => [r.id as string, r.display_name as string]));
}

export async function getSession(): Promise<Session | null> {
  const { data } = await supabase.auth.getSession();
  return data.session;
}

export async function signIn(email: string, password: string) {
  const { error } = await supabase.auth.signInWithPassword({ email, password });
  if (error) throw error;
}

export async function signUp(email: string, password: string, displayName: string) {
  const { data, error } = await supabase.auth.signUp({
    email,
    password,
    options: { data: { display_name: displayName } },
  });
  if (error) throw error;
  return { needsConfirmation: !data.session };
}

export async function signOut() {
  await supabase.auth.signOut();
}

export async function publishCard(input: {
  id?: string;
  profile: Profile;
  visibility: Visibility;
}): Promise<CardRow> {
  const session = await getSession();
  if (!session) throw new Error("로그인이 필요합니다.");
  const profile = redactProfile(parseProfile(input.profile));
  const row = {
    owner_id: session.user.id,
    title: profile.title || "이름 없는 작업환경",
    summary: profile.summary,
    tags: profile.tags,
    profile,
    visibility: input.visibility,
  };
  const q = input.id
    ? supabase.from("env_cards").update(row).eq("id", input.id).select(COLUMNS).single()
    : supabase.from("env_cards").insert(row).select(COLUMNS).single();
  const { data, error } = await q;
  if (error) throw error;
  return toCard(data);
}

export async function listPublic(search: string): Promise<CardRow[]> {
  let q = supabase.from("env_cards").select(COLUMNS).eq("visibility", "public").order("updated_at", { ascending: false }).limit(60);
  const s = search.trim();
  if (s.startsWith("#")) {
    q = q.contains("tags", [s.slice(1).toLowerCase()]);
  } else if (s) {
    const safe = s.replace(/[%,()]/g, " ");
    q = q.or(`title.ilike.%${safe}%,summary.ilike.%${safe}%`);
  }
  const { data, error } = await q;
  if (error) throw error;
  const names = await authorNames((data ?? []).map((r) => r.owner_id as string));
  return (data ?? []).map((r) => toCard(r, names.get(r.owner_id as string)));
}

export async function listMine(): Promise<CardRow[]> {
  const session = await getSession();
  if (!session) return [];
  const { data, error } = await supabase
    .from("env_cards")
    .select(COLUMNS)
    .eq("owner_id", session.user.id)
    .order("updated_at", { ascending: false });
  if (error) throw error;
  return (data ?? []).map((r) => toCard(r));
}

export async function getCard(id: string): Promise<CardRow | null> {
  const { data, error } = await supabase.rpc("get_env_card", { card_id: id });
  if (error) throw error;
  const row = (data as Record<string, unknown>[] | null)?.[0];
  if (!row) return null;
  const names = await authorNames([row.owner_id as string]);
  return toCard(row, names.get(row.owner_id as string));
}

export async function setVisibility(id: string, visibility: Visibility) {
  const { error } = await supabase.from("env_cards").update({ visibility }).eq("id", id);
  if (error) throw error;
}

export async function deleteCard(id: string) {
  const { error } = await supabase.from("env_cards").delete().eq("id", id);
  if (error) throw error;
}

import type { BundleSummary } from "./setupPrompt";
import type { LocalBundle } from "./local";
import { redactDeep, redactText } from "./redact";

const BUNDLE_PATH = /^(skills|ade|hooks)\/[A-Za-z0-9._ -]+(\/[A-Za-z0-9._ -]+)*$/;

/** 올리기 전에 번들을 거른다: 경로 규칙, 비밀값 제거. 걸러진 것은 skipped 로. */
export function sanitizeBundle(b: LocalBundle): LocalBundle {
  const skipped = [...b.skipped];
  const files = b.files.flatMap((f) => {
    if (!BUNDLE_PATH.test(f.path) || f.path.split("/").includes("..")) {
      skipped.push({ path: f.path, reason: "경로에 쓸 수 없는 문자" });
      return [];
    }
    return [{ path: f.path, content: redactText(f.content) }];
  });
  const mcp = b.mcp.map((m) => ({ ...m, command: redactText(m.command), args: m.args.map(redactText), url: redactText(m.url) }));
  const hooks = b.hooks.map((h) => ({ ...h, definition: redactDeep(h.definition) }));
  return { files, skipped, mcp, hooks, size: files.reduce((n, f) => n + new Blob([f.content]).size, 0) };
}

export async function publishBundle(cardId: string, b: LocalBundle) {
  const session = await getSession();
  if (!session) throw new Error("로그인이 필요합니다.");
  const owner_id = session.user.id;
  const { error: e1 } = await supabase
    .from("env_bundles")
    .upsert({ card_id: cardId, owner_id, mcp: b.mcp, hooks: b.hooks, size: b.size, updated_at: new Date().toISOString() });
  if (e1) throw e1;
  const { error: e2 } = await supabase.from("env_bundle_files").delete().eq("card_id", cardId);
  if (e2) throw e2;
  // 요청 하나가 너무 커지지 않게 약 1MB 씩 나눠 올린다.
  let batch: { card_id: string; owner_id: string; path: string; content: string }[] = [];
  let bytes = 0;
  const flush = async () => {
    if (!batch.length) return;
    const { error } = await supabase.from("env_bundle_files").insert(batch);
    if (error) throw error;
    batch = [];
    bytes = 0;
  };
  for (const f of b.files) {
    const n = new Blob([f.content]).size;
    if (bytes + n > 1_000_000) await flush();
    batch.push({ card_id: cardId, owner_id, path: f.path, content: f.content });
    bytes += n;
  }
  await flush();
}

export async function getBundle(cardId: string): Promise<BundleSummary | null> {
  const { data, error } = await supabase.rpc("get_env_bundle", { card_id: cardId });
  if (error) throw error;
  return (data as BundleSummary | null) ?? null;
}
