import { useEffect, useState } from "react";
// 앱과 같은 Supabase 클라이언트·데이터 함수를 쓴다 (같은 계정, 같은 규칙).
import { supabase, type Session } from "../../../app/src/lib/api";

export { supabase };

export function useSession() {
  const [session, setSession] = useState<Session | null>(null);
  const [ready, setReady] = useState(false);
  useEffect(() => {
    supabase.auth.getSession().then(({ data }) => {
      setSession(data.session);
      setReady(true);
    });
    const { data } = supabase.auth.onAuthStateChange((_e, s) => setSession(s));
    return () => data.subscription.unsubscribe();
  }, []);
  return { session, ready };
}

export function displayName(s: Session | null) {
  if (!s) return "";
  return (s.user.user_metadata?.display_name as string | undefined) || s.user.email?.split("@")[0] || "";
}

export type AuthError = "bad" | "unconfirmed" | "taken" | "other";

function classify(message: string): AuthError {
  const m = message.toLowerCase();
  if (m.includes("invalid login")) return "bad";
  if (m.includes("not confirmed")) return "unconfirmed";
  if (m.includes("already registered") || m.includes("already been registered")) return "taken";
  return "other";
}

export async function logIn(email: string, password: string): Promise<AuthError | null> {
  const { error } = await supabase.auth.signInWithPassword({ email, password });
  return error ? classify(error.message) : null;
}

export async function signUp(email: string, password: string, name: string): Promise<{ error: AuthError | null; message?: string; confirm: boolean }> {
  const { data, error } = await supabase.auth.signUp({
    email,
    password,
    // 메일 템플릿이 이 주소 뒤에 ?token_hash=... 를 붙이므로 쿼리 없이 넘긴다.
    options: { data: { display_name: name }, emailRedirectTo: `${location.origin}/login` },
  });
  if (error) return { error: classify(error.message), message: error.message, confirm: false };
  // 이미 가입된 이메일이면 identities 가 비어 온다.
  if (data.user && !data.user.identities?.length) return { error: "taken", confirm: false };
  return { error: null, confirm: !data.session };
}

export const logOut = () => supabase.auth.signOut();

/**
 * 인증 메일 링크(…?token_hash=…&type=signup)로 들어오면 토큰을 확인해 로그인시킨다.
 * 앱·웹 어느 쪽에서 가입했든 링크는 사이트 주소로 오므로 어느 페이지에서나 처리한다.
 */
export async function consumeEmailLink(): Promise<"verified" | "failed" | null> {
  const q = new URLSearchParams(location.search);
  const token_hash = q.get("token_hash");
  const type = q.get("type");
  if (!token_hash || !type) return null;
  const allowed = ["signup", "email", "invite", "magiclink", "recovery", "email_change"] as const;
  if (!(allowed as readonly string[]).includes(type)) return "failed";
  const { error } = await supabase.auth.verifyOtp({ token_hash, type: type as (typeof allowed)[number] });
  return error ? "failed" : "verified";
}
