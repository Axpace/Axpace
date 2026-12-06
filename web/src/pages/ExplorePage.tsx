import { useEffect, useState } from "react";
import { Search } from "lucide-react";
import { listPublic, type CardRow } from "../../../app/src/lib/api";
import { useT } from "../i18n";
import { Link } from "../router";

export function ExplorePage({ inShell = false }: { inShell?: boolean }) {
  const t = useT();
  const [q, setQ] = useState("");
  const [cards, setCards] = useState<CardRow[] | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    const timer = setTimeout(() => {
      listPublic(q).then(
        (c) => {
          setCards(c);
          setError("");
        },
        (e) => setError(e instanceof Error ? e.message : String(e)),
      );
    }, 250);
    return () => clearTimeout(timer);
  }, [q]);

  return (
    <section className="ax-page-section">
      <div className="ax-container">
        <div className="ax-page-head">
          <div>
            <h1 className="ax-page-title">{t("explore.title")}</h1>
            <p className="ax-lead">{t("explore.lead")}</p>
          </div>
          <label className="ax-search">
            <Search size={15} strokeWidth={1.9} aria-hidden />
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t("explore.search")} />
          </label>
        </div>

        {error && <p className="ax-error">{error}</p>}
        {cards === null && !error && <p className="ax-muted">{t("explore.loading")}</p>}
        {cards?.length === 0 && (
          <div className="ax-empty">
            <p>{q ? t("explore.noResult") : t("explore.empty")}</p>
            {!q && <p className="ax-muted">{t("explore.make")}</p>}
          </div>
        )}

        <div className="ax-card-grid">
          {cards?.map((c) => {
            const p = c.profile;
            const agent = p.agents.find((a) => a.primary) ?? p.agents[0];
            const ade = p.ade.find((a) => a.primary) ?? p.ade[0];
            const author = c.author || t("explore.anon");
            return (
              <Link key={c.id} href={inShell ? `/dashboard/cards/${c.id}` : `/c/${c.id}`} className="ax-env-tile">
                <span className="ax-env-author">
                  <span className="ax-user-dot" aria-hidden>{[...author][0].toUpperCase()}</span>
                  {author}
                </span>
                <span className="ax-env-title">{c.title}</span>
                {c.summary && <span className="ax-env-summary">{c.summary}</span>}
                <span className="ax-env-stats">
                  {agent && <span><em>{t("explore.agent")}</em>{agent.name}</span>}
                  {ade && <span><em>{t("explore.ade")}</em>{ade.name}</span>}
                  <span><em>{t("explore.skills")}</em>{p.skills.length}</span>
                  <span><em>{t("explore.mcp")}</em>{p.mcpServers.length}</span>
                </span>
                {c.tags.length > 0 && (
                  <span className="ax-env-tags">
                    {c.tags.slice(0, 4).map((tag) => (
                      <span key={tag}>#{tag}</span>
                    ))}
                  </span>
                )}
              </Link>
            );
          })}
        </div>
      </div>
    </section>
  );
}
