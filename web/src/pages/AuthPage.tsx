import { useEffect, useState } from "react";
import { Loader2 } from "lucide-react";
import { useT } from "../i18n";
import { Link, navigate } from "../router";
import { logIn, signUp, useSession, type AuthError } from "../lib/session";
import type { MessageKey } from "../messages";

const ERR: Record<AuthError, MessageKey> = {
  bad: "auth.bad",
  unconfirmed: "auth.unconfirmed",
  taken: "auth.taken",
  other: "wl.failed",
};

/** 로그인한 뒤 돌아갈 곳: ?next=/jobs 처럼 같은 사이트 경로만. */
function nextPath() {
  const n = new URLSearchParams(location.search).get("next") ?? "";
  return n.startsWith("/") && !n.startsWith("//") ? n : "/dashboard";
}

export function AuthPage({ mode }: { mode: "login" | "signup" }) {
  const t = useT();
  const { session } = useSession();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  // 주소의 ?verified / ?verify=failed 는 같은 페이지 안에서 바뀔 수 있어 매번 읽는다.
  const q = new URLSearchParams(location.search);
  const verified = q.has("verified");
  const linkFailed = q.get("verify") === "failed";

  useEffect(() => {
    if (session) navigate(nextPath());
  }, [session]);

  useEffect(() => {
    setError("");
  }, [mode]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    setNotice("");
    try {
      if (mode === "login") {
        const err = await logIn(email.trim(), password);
        if (err) setError(err === "other" ? t("wl.failed") : t(ERR[err]));
      } else {
        const r = await signUp(email.trim(), password, name.trim());
        if (r.error) setError(r.error === "other" ? r.message || t("wl.failed") : t(ERR[r.error]));
        else if (r.confirm) setNotice(t("auth.check"));
      }
    } finally {
      setBusy(false);
    }
  };

  const keep = location.search.includes("next=") ? `?next=${encodeURIComponent(nextPath())}` : "";

  return (
    <section className="ax-page-section">
      <div className="ax-container ax-auth-wrap">
        <form className="ax-auth" onSubmit={submit}>
          <h1 className="ax-auth-title">{mode === "login" ? t("auth.login.title") : t("auth.signup.title")}</h1>
          <p className="ax-muted">{t("auth.lede")}</p>
          {mode === "signup" && (
            <div className="ax-field">
              <label className="ax-label" htmlFor="auth-name">{t("auth.name")}</label>
              <input id="auth-name" className="ax-input" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} required autoComplete="name" />
            </div>
          )}
          <div className="ax-field">
            <label className="ax-label" htmlFor="auth-email">{t("auth.email")}</label>
            <input id="auth-email" className="ax-input" type="email" value={email} onChange={(e) => setEmail(e.target.value)} required autoComplete="email" />
          </div>
          <div className="ax-field">
            <label className="ax-label" htmlFor="auth-password">{t("auth.password")}</label>
            <input
              id="auth-password"
              className="ax-input"
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              required
              minLength={8}
              autoComplete={mode === "login" ? "current-password" : "new-password"}
            />
            {mode === "signup" && <span className="ax-helper">{t("auth.password.hint")}</span>}
          </div>
          {(notice || (verified && !error)) && <p className="ax-success-inline" role="status">{notice || t("auth.verified")}</p>}
          {error && <p className="ax-error" role="alert">{error}</p>}
          {linkFailed && !error && <p className="ax-error" role="alert">{t("auth.linkFailed")}</p>}
          <button className="ax-btn ax-btn-primary" disabled={busy}>
            {busy ? <><Loader2 size={15} className="ax-spin" /> {t("auth.working")}</> : mode === "login" ? t("auth.login") : t("auth.signup")}
          </button>
          <Link className="ax-auth-switch" href={(mode === "login" ? "/signup" : "/login") + keep}>
            {mode === "login" ? t("auth.toSignup") : t("auth.toLogin")}
          </Link>
        </form>
      </div>
    </section>
  );
}
