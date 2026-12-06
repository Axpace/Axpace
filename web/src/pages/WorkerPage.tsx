import { useEffect, useState } from "react";
import { ArrowLeft, Send } from "lucide-react";
import { EnvCardView } from "../../../app/src/a2ui/EnvCardView";
import { getWorker, type WorkerProfile } from "../../../app/src/lib/jobs";
import { useLocale, useT } from "../i18n";
import { Link } from "../router";
import { useSession } from "../lib/session";
import "../card/card-shared.css";
import "../card/card-page.css";

/** 작업자 프로필. 의뢰하기는 로그인 후. */
export function WorkerPage({ id, inShell = false }: { id: string; inShell?: boolean }) {
  const t = useT();
  const { locale } = useLocale();
  const { session } = useSession();
  const [w, setW] = useState<WorkerProfile | null | undefined>(undefined);

  useEffect(() => {
    getWorker(id).then(setW, () => setW(null));
  }, [id]);

  const invite = `/jobs/new?worker=${id}`;
  const own = session?.user.id === id;

  return (
    <section className="ax-page-section">
      <div className="ax-container ax-narrow">
        <Link href={inShell ? "/dashboard/jobs?tab=workers" : "/jobs?tab=workers"} className="ax-back"><ArrowLeft size={14} /> {t("workers.back")}</Link>
        {w === undefined && <p className="ax-muted">{t("explore.loading")}</p>}
        {w === null && <div className="ax-empty"><p>{t("workers.missing")}</p></div>}
        {w && (
          <article className="ax-worker">
            <header className="ax-worker-head">
              <span className="ax-user-dot ax-user-dot--lg" aria-hidden>{[...(w.name || "?")][0].toUpperCase()}</span>
              <div className="ax-worker-id">
                <span className="ax-muted">{w.name}</span>
                <h1 className="ax-page-title">{w.headline}</h1>
                <span className="ax-worker-meta">
                  {w.rate && <span>{w.rate}</span>}
                  <span className={w.available ? "ax-avail on" : "ax-avail"}>{w.available ? t("workers.available") : t("workers.unavailable")}</span>
                </span>
              </div>
              {!own && w.available && (
                <Link href={session ? invite : `/login?next=${encodeURIComponent(invite)}`} className="ax-btn ax-btn-primary">
                  <Send size={14} /> {t("workers.invite")}
                </Link>
              )}
              {own && <Link href="/dashboard/profile" className="ax-btn ax-btn-secondary">{t("workers.edit")}</Link>}
            </header>
            {w.tags.length > 0 && <p className="ax-env-tags">{w.tags.map((x) => <span key={x}>#{x}</span>)}</p>}
            {w.bio && <p className="ax-job-body">{w.bio}</p>}
            {w.card && (
              <div className="ax-job-section">
                <h2 className="ax-job-section-title">{t("workers.card")}</h2>
                <div className="cv">
                  <EnvCardView profile={w.card.profile} author={w.name} lang={locale} />
                </div>
              </div>
            )}
          </article>
        )}
      </div>
    </section>
  );
}
