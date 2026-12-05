import { useEffect, useState } from "react";
// 앱과 같은 코드로 카드와 세팅 프롬프트를 그린다 (app/src 에서 가져옴).
import { EnvCardView } from "../../../app/src/a2ui/EnvCardView";
import { InstallPanel } from "../../../app/src/components/InstallPanel";
import { parseProfile, type Profile } from "../../../app/src/lib/profile";
import type { BundleSummary } from "../../../app/src/lib/setupPrompt";
import "./card-shared.css";
import "./card-page.css";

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

export function CardPage({ id }: { id: string }) {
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
      document.title = `${card.title} · Axpace`;
      setState({ kind: "ok", card, profile, author: people[0]?.display_name, bundle });
    })().catch((e) => setState({ kind: "error", message: String(e) }));
  }, [id]);

  const pick = (v: "card" | "setup") => {
    setView(v);
    history.replaceState(null, "", v === "setup" ? "#setup" : location.pathname);
  };

  return (
    <div className="cv">
      <header className="cv-nav">
        <a href="/" className="cv-wordmark">Axpace</a>
        {state.kind === "ok" && (
          <div className="segmented cv-tabs" role="tablist">
            <button role="tab" aria-selected={view === "card"} className={view === "card" ? "seg on" : "seg"} onClick={() => pick("card")}>
              Card
            </button>
            <button role="tab" aria-selected={view === "setup"} className={view === "setup" ? "seg on" : "seg"} onClick={() => pick("setup")}>
              Setup prompt
            </button>
          </div>
        )}
        <a href="/#waitlist" className="cv-cta">Get beta access</a>
      </header>

      <main className="cv-main">
        {state.kind === "loading" && <p className="cv-note">Loading card…</p>}
        {state.kind === "missing" && (
          <div className="cv-empty">
            <div className="cv-empty-title">This card is private or no longer exists.</div>
            <a href="/">Back to Axpace</a>
          </div>
        )}
        {state.kind === "error" && <p className="cv-note">Could not load the card. {state.message}</p>}
        {state.kind === "ok" &&
          (view === "card" ? (
            <EnvCardView profile={state.profile} author={state.author} />
          ) : (
            <div className="install-surface">
              <InstallPanel profile={state.profile} author={state.author} cardId={state.card.id} bundle={state.bundle} api={API} />
            </div>
          ))}
        {state.kind === "ok" && (
          <p className="cv-foot">
            Shared from the Axpace desktop app ·{" "}
            {state.card.visibility === "public" ? "public card" : "link-only card"} · updated {new Date(state.card.updated_at).toLocaleDateString()}
          </p>
        )}
      </main>
    </div>
  );
}
