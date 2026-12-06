import { useEffect, useState } from "react";
import { ArrowLeft } from "lucide-react";
// 앱과 같은 코드로 카드와 세팅 프롬프트를 그린다 (app/src 에서 가져옴).
import { EnvCardView } from "../../../app/src/a2ui/EnvCardView";
import { InstallPanel } from "../../../app/src/components/InstallPanel";
import { parseProfile, type Profile } from "../../../app/src/lib/profile";
import type { BundleSummary } from "../../../app/src/lib/setupPrompt";
import "./card-shared.css";
import "./card-page.css";
import { useLocale, useT } from "../i18n";
import { Link } from "../router";

const API = {
  url: import.meta.env.VITE_SUPABASE_URL ?? "https://riaskzxshhhaedqdeejy.supabase.co",
  key: import.meta.env.VITE_SUPABASE_PUBLISHABLE_KEY ?? "sb_publishable_M3XKM_ClwcVdWz3OWbkHMw_aJAMZNYY",
};

async function rpc<T>(name: string, body: unknown): Promise<T> {
  const res = await fetch(`${API.url}/rest/v1/rpc/${name}`, {
    method: "POST",
    headers: { apikey: API.key, "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json() as Promise<T>;
}

type Row = { id: string; owner_id: string; title: string; summary: string; profile: unknown; visibility: string; updated_at: string };

type State =
  | { kind: "loading" }
  | { kind: "missing" }
  | { kind: "error"; message: string }
  | { kind: "ok"; card: Row; profile: Profile; author?: string; bundle: BundleSummary | null };

export function CardPage({ id, inShell = false }: { id: string; inShell?: boolean }) {
  const t = useT();
  const { locale } = useLocale();
  const [state, setState] = useState<State>({ kind: "loading" });
  const [view, setView] = useState<"card" | "setup">(() => (location.hash === "#setup" ? "setup" : "card"));

  useEffect(() => {
    (async () => {
      const rows = await rpc<Row[]>("get_env_card", { card_id: id });
      const card = rows[0];
      if (!card) return setState({ kind: "missing" });
      const [bundle, people] = await Promise.all([
        rpc<BundleSummary | null>("get_env_bundle", { card_id: id }).catch(() => null),
        fetch(`${API.url}/rest/v1/profiles?select=display_name&id=eq.${card.owner_id}`, { headers: { apikey: API.key } })
          .then((r) => r.json() as Promise<{ display_name: string }[]>)
          .catch(() => []),
      ]);
      const profile = parseProfile(card.profile);
      setState({ kind: "ok", card, profile, author: people[0]?.display_name, bundle });
    })().catch((e) => setState({ kind: "error", message: String(e) }));
  }, [id]);

  const pick = (v: "card" | "setup") => {
    setView(v);
    history.replaceState(null, "", v === "setup" ? "#setup" : location.pathname);
  };

  return (
    <div className={inShell ? "cv cv-in-shell" : "cv"}>
      {inShell && (
        <div className="cv-shell-head">
          <Link href="/dashboard/explore" className="ax-back">
            <ArrowLeft size={14} /> {t("nav.explore")}
          </Link>
        </div>
      )}
      {state.kind === "ok" && (
        <div className="cv-bar">
          <div className="segmented cv-tabs" role="tablist">
            <button role="tab" aria-selected={view === "card"} className={view === "card" ? "seg on" : "seg"} onClick={() => pick("card")}>
              {t("card.tab.card")}
            </button>
            <button role="tab" aria-selected={view === "setup"} className={view === "setup" ? "seg on" : "seg"} onClick={() => pick("setup")}>
              {t("card.tab.setup")}
            </button>
          </div>
        </div>
      )}

      <main className="cv-main">
        {state.kind === "loading" && <p className="cv-note">{t("card.loading")}</p>}
        {state.kind === "missing" && (
          <div className="cv-empty">
            <div className="cv-empty-title">{t("card.missing")}</div>
            <Link href={inShell ? "/dashboard/explore" : "/"}>{inShell ? t("nav.explore") : t("card.back")}</Link>
          </div>
        )}
        {state.kind === "error" && <p className="cv-note">{t("card.error")} {state.message}</p>}
        {state.kind === "ok" &&
          (view === "card" ? (
            <EnvCardView profile={state.profile} author={state.author} lang={locale} />
          ) : (
            <div className="install-surface">
              <InstallPanel profile={state.profile} author={state.author} cardId={state.card.id} bundle={state.bundle} api={API} lang={locale} />
            </div>
          ))}
        {state.kind === "ok" && (
          <p className="cv-foot">
            {t("card.foot.from")} · {state.card.visibility === "public" ? t("card.foot.public") : t("card.foot.unlisted")} ·{" "}
            {t("card.foot.updated", { date: new Date(state.card.updated_at).toLocaleDateString(locale === "ko" ? "ko-KR" : "en-US") })}
          </p>
        )}
      </main>
    </div>
  );
}
