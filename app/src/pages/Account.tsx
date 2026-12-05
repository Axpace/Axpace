import { useState } from "react";
import type { Session } from "@supabase/supabase-js";
import { LogOut } from "lucide-react";
import { signIn, signOut, signUp } from "../lib/api";
import { Avatar, Button, PageHeader } from "../components/ui";

export function Account({ session }: { session: Session | null }) {
  const [mode, setMode] = useState<"in" | "up">("in");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");

  if (session) {
    const display = (session.user.user_metadata?.display_name as string) || session.user.email?.split("@")[0] || "";
    return (
      <div className="page">
        <PageHeader title="계정" />
        <div className="page-body center">
          <div className="auth-card">
            <div className="who">
              <Avatar name={display} size={40} />
              <div>
                <div className="who-name">{display}</div>
                <div className="who-mail">{session.user.email}</div>
              </div>
            </div>
            <Button icon={LogOut} onClick={() => signOut()} className="wide">로그아웃</Button>
          </div>
        </div>
      </div>
    );
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    setMsg("");
    try {
      if (mode === "in") await signIn(email, password);
      else {
        const r = await signUp(email, password, name.trim());
        if (r.needsConfirmation) setMsg("인증 메일을 보냈습니다. 메일의 링크를 누른 뒤 로그인하세요.");
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="page">
      <PageHeader title="계정" />
      <div className="page-body center">
        <form className="auth-card" onSubmit={submit}>
          <div className="auth-title">{mode === "in" ? "로그인" : "회원가입"}</div>
          <p className="auth-lede">카드를 올리고 관리하려면 계정이 필요합니다.</p>
          {mode === "up" && (
            <label className="field">
              <span className="field-label">이름</span>
              <input value={name} onChange={(e) => setName(e.target.value)} maxLength={60} required />
            </label>
          )}
          <label className="field">
            <span className="field-label">이메일</span>
            <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} required autoComplete="email" />
          </label>
          <label className="field">
            <span className="field-label">비밀번호</span>
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              required
              minLength={8}
              autoComplete={mode === "in" ? "current-password" : "new-password"}
            />
          </label>
          {msg && <p className="msg msg-ok">{msg}</p>}
          {error && <p className="msg msg-error">{error}</p>}
          <Button variant="primary" className="wide" disabled={busy}>
            {busy ? "잠시만요…" : mode === "in" ? "로그인" : "가입하기"}
          </Button>
          <button type="button" className="text-link center-link" onClick={() => setMode(mode === "in" ? "up" : "in")}>
            {mode === "in" ? "계정이 없나요? 회원가입" : "이미 계정이 있나요? 로그인"}
          </button>
        </form>
      </div>
    </div>
  );
}
