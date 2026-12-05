import { createClient, type Session } from "@supabase/supabase-js";
import { parseProfile, type Profile } from "./profile";
import { redactProfile } from "./redact";

const url = import.meta.env.VITE_SUPABASE_URL as string | undefined;
const key = import.meta.env.VITE_SUPABASE_PUBLISHABLE_KEY as string | undefined;

export const configured = Boolean(url && key);
export const supabase = createClient(url ?? "http://localhost", key ?? "missing", {
  auth: { persistSession: true, autoRefreshToken: true, storageKey: "axpace-auth" },
});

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
