import { useEffect, useState } from "react";
import { ArrowRight, Check, Compass, Copy, ExternalLink, FolderGit2, Globe, IdCard, Link2, Lock, Plus, Trash2 } from "lucide-react";
import { cardLink, deleteCard, listMine, setVisibility, type CardRow, type Visibility } from "../../../app/src/lib/api";
import { deleteWorkerProfile, getMyWorkerProfile, listMyRequests, listMyWork, listOpenJobs, saveWorkerProfile, type Job } from "../../../app/src/lib/jobs";
import { JobList, RequireLogin } from "../pages/JobsPages";
import { useLocale, useT } from "../i18n";
import { Link } from "../router";
import { displayName, useSession } from "../lib/session";
import type { MessageKey } from "../messages";

function LoginPrompt({ next }: { next: string }) {
  const t = useT();
  return (
    <div className="ax-empty">
      <p>{t("dash.loginFirst")}</p>
      <div className="ax-row">
        <Link className="ax-btn ax-btn-primary" href={`/login?next=${encodeURIComponent(next)}`}>{t("nav.login")}</Link>
        <Link className="ax-btn ax-btn-secondary" href={`/signup?next=${encodeURIComponent(next)}`}>{t("nav.signup")}</Link>
      </div>
    </div>
  );
}

/* ---------------- 홈 ---------------- */

export function DashboardHome() {
  const t = useT();
  const { session, ready } = useSession();
  const [cards, setCards] = useState<CardRow[] | null>(null);
  const [requests, setRequests] = useState<Job[] | null>(null);
  const [work, setWork] = useState<Job[] | null>(null);
  const [open, setOpen] = useState<Job[] | null>(null);

  useEffect(() => {
    if (!session) return;
    listMine().then(setCards, () => setCards([]));
    listMyRequests().then(setRequests, () => setRequests([]));
    listMyWork().then(setWork, () => setWork([]));
    listOpenJobs().then(setOpen, () => setOpen([]));
  }, [session?.user.id]);

  if (!ready) return null;
  if (!session) return <LoginPrompt next="/dashboard" />;

  const active = (xs: Job[] | null) => (xs ?? []).filter((j) => !["accepted", "cancelled"].includes(j.status)).length;
  const stats: { label: MessageKey; value: number | null; href: string; icon: typeof IdCard }[] = [
    { label: "dash.stat.cards", value: cards?.length ?? null, href: "/dashboard/cards", icon: IdCard },
    { label: "dash.stat.requests", value: requests ? active(requests) : null, href: "/dashboard/requests", icon: FolderGit2 },
    { label: "dash.stat.work", value: work ? active(work) : null, href: "/dashboard/work", icon: Check },
    { label: "dash.stat.open", value: open?.length ?? null, href: "/dashboard/jobs", icon: Compass },
  ];

  return (
    <div className="dx-page">
      <h1 className="dx-h1">{t("dash.hello", { name: displayName(session) })}</h1>
      <p className="ax-muted">{t("dash.lede")}</p>

      <div className="dx-stats">
        {stats.map((s) => (
          <Link key={s.label} href={s.href} className="dx-stat">
            <s.icon size={16} strokeWidth={1.9} aria-hidden />
            <span className="dx-stat-v">{s.value ?? "–"}</span>
            <span className="dx-stat-k">{t(s.label)}</span>
          </Link>
        ))}
      </div>

      <div className="dx-grid2">
        <section className="dx-panel">
          <header>
            <h2>{t("dash.cards")}</h2>
            <Link href="/dashboard/cards">{t("dash.viewAll")} <ArrowRight size={13} /></Link>
          </header>
          {cards?.length ? (
            <ul className="dx-mini">
              {cards.slice(0, 4).map((c) => (
                <li key={c.id}>
                  <Link href={`/dashboard/cards/${c.id}`}>{c.title}</Link>
                  <VisPill v={c.visibility} />
                </li>
              ))}
            </ul>
          ) : (
            <p className="ax-muted dx-pad">{t("dash.noCards")}</p>
          )}
        </section>
        <section className="dx-panel">
          <header>
            <h2>{t("dash.requests")}</h2>
            <Link href="/jobs/new"><Plus size={13} /> {t("jobs.new")}</Link>
          </header>
          {requests?.length ? (
            <ul className="dx-mini">
              {requests.slice(0, 4).map((j) => (
                <li key={j.id}>
                  <Link href={`/dashboard/jobs/${j.id}`}>{j.title}</Link>
                  <span className={`ax-job-status st-${j.status}`}>{t(`jobs.status.${j.status}` as MessageKey)}</span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="ax-muted dx-pad">{t("jobs.empty.mine")}</p>
          )}
        </section>
      </div>
    </div>
  );
}

/* ---------------- 내 카드 ---------------- */

const VIS: Record<Visibility, { key: MessageKey; icon: typeof Globe }> = {
  private: { key: "vis.private", icon: Lock },
  unlisted: { key: "vis.unlisted", icon: Link2 },
  public: { key: "vis.public", icon: Globe },
};
const ORDER: Visibility[] = ["private", "unlisted", "public"];

function VisPill({ v, onClick }: { v: Visibility; onClick?: () => void }) {
  const t = useT();
  const { icon: Icon, key } = VIS[v];
  const Tag = onClick ? "button" : "span";
  return (
    <Tag className={`dx-vis dx-vis-${v}`} onClick={onClick} title={onClick ? t("dash.cards.cycle") : undefined} type={onClick ? "button" : undefined}>
      <Icon size={12} strokeWidth={2} aria-hidden />
      {t(key)}
    </Tag>
  );
}

export function MyCardsPage() {
  const t = useT();
  const { locale } = useLocale();
  const { session, ready } = useSession();
  const [cards, setCards] = useState<CardRow[] | null>(null);
  const [copied, setCopied] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<string | null>(null);
  const [error, setError] = useState("");

  const load = () => listMine().then(setCards, (e) => setError(String(e)));
  useEffect(() => {
    if (session) load();
  }, [session?.user.id]);

  if (!ready) return null;
  if (!session) return <LoginPrompt next="/dashboard/cards" />;

  const act = async (fn: () => Promise<unknown>) => {
    setError("");
    try {
      await fn();
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="dx-page">
      <h1 className="dx-h1">{t("dash.cards")}</h1>
      <p className="ax-muted">{t("dash.cards.lede")}</p>
      {error && <p className="ax-error">{error}</p>}
      {cards === null && <p className="ax-muted">{t("explore.loading")}</p>}
      {cards?.length === 0 && (
        <div className="ax-empty">
          <p>{t("dash.noCards")}</p>
          <Link href="/#waitlist" className="ax-btn ax-btn-secondary">{t("nav.beta")}</Link>
        </div>
      )}
      {!!cards?.length && (
        <div className="dx-table">
          <div className="dx-tr dx-th">
            <span>{t("dash.col.title")}</span>
            <span>{t("dash.col.vis")}</span>
            <span>{t("dash.col.updated")}</span>
            <span />
          </div>
          {cards.map((c) => (
            <div key={c.id} className="dx-tr">
              <span className="dx-td-title">
                <Link href={`/dashboard/cards/${c.id}`}>{c.title}</Link>
                <small>{c.profile.agents.find((a) => a.primary)?.name ?? ""}{c.profile.skills.length ? ` · ${t("explore.skills")} ${c.profile.skills.length}` : ""}</small>
              </span>
              <span>
                <VisPill v={c.visibility} onClick={() => act(() => setVisibility(c.id, ORDER[(ORDER.indexOf(c.visibility) + 1) % 3]))} />
              </span>
              <span className="ax-muted">{new Date(c.updated_at).toLocaleDateString(locale === "ko" ? "ko-KR" : "en-US")}</span>
              <span className="dx-td-actions">
                <button
                  className="dx-icon"
                  title={t("dash.cards.copy")}
                  aria-label={t("dash.cards.copy")}
                  onClick={async () => {
                    await navigator.clipboard.writeText(cardLink(c.id));
                    setCopied(c.id);
                    setTimeout(() => setCopied(null), 1500);
                  }}
                >
                  {copied === c.id ? <Check size={15} /> : <Copy size={15} />}
                </button>
                <a className="dx-icon" href={`/c/${c.id}`} target="_blank" rel="noreferrer" title={t("dash.cards.open")} aria-label={t("dash.cards.open")}>
                  <ExternalLink size={15} />
                </a>
                {confirm === c.id ? (
                  <button className="ax-btn ax-btn-sm dx-danger" onClick={() => act(() => deleteCard(c.id))} onBlur={() => setConfirm(null)} autoFocus>
                    {t("dash.cards.delete")}
                  </button>
                ) : (
                  <button className="dx-icon dx-icon-danger" title={t("dash.cards.delete")} aria-label={t("dash.cards.delete")} onClick={() => setConfirm(c.id)}>
                    <Trash2 size={15} />
                  </button>
                )}
              </span>
            </div>
          ))}
        </div>
      )}
      <p className="ax-helper dx-note">{t("dash.cards.appNote")}</p>
    </div>
  );
}

/* ---------------- 작업자 프로필 편집 ---------------- */

export function WorkerProfilePage() {
  const t = useT();
  const { session, ready } = useSession();
  const [cards, setCards] = useState<CardRow[]>([]);
  const [f, setF] = useState({ headline: "", bio: "", tags: "", card_id: "", rate: "", available: true });
  const [exists, setExists] = useState(false);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    if (!session) return;
    listMine().then((c) => setCards(c.filter((x) => x.visibility !== "private")), () => {});
    getMyWorkerProfile().then((p) => {
      if (!p) return;
      setExists(true);
      setF({ headline: p.headline, bio: p.bio, tags: p.tags.join(", "), card_id: p.card_id ?? "", rate: p.rate, available: p.available });
    }, () => {});
  }, [session?.user.id]);

  if (!ready) return null;
  if (!session) return <LoginPrompt next="/dashboard/profile" />;

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    setMsg("");
    try {
      await saveWorkerProfile({
        headline: f.headline.trim(),
        bio: f.bio.trim(),
        tags: f.tags.split(",").map((x) => x.trim().toLowerCase()).filter(Boolean).slice(0, 12),
        card_id: f.card_id || null,
        rate: f.rate.trim(),
        available: f.available,
      });
      setExists(true);
      setMsg(t("workers.saved"));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const set = (k: "headline" | "bio" | "tags" | "card_id" | "rate") => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>) =>
    setF({ ...f, [k]: e.target.value });

  return (
    <div className="dx-page">
      <h1 className="dx-h1">{t("dash.profile")}</h1>
      <p className="ax-muted">{t("workers.edit.lede")}</p>
      <form className="ax-form ax-job-form dx-form" onSubmit={save}>
        <div className="ax-field">
          <label className="ax-label">{t("workers.f.headline")}</label>
          <input className="ax-input" value={f.headline} onChange={set("headline")} maxLength={100} minLength={2} required placeholder={t("workers.f.headline.ph")} />
        </div>
        <div className="ax-field">
          <label className="ax-label">{t("workers.f.bio")}</label>
          <textarea className="ax-input ax-textarea" rows={5} value={f.bio} onChange={set("bio")} maxLength={2000} placeholder={t("workers.f.bio.ph")} />
        </div>
        <div className="ax-form-row">
          <div className="ax-field ax-grow">
            <label className="ax-label">{t("workers.f.tags")}</label>
            <input className="ax-input" value={f.tags} onChange={set("tags")} placeholder="react, supabase, docs" />
          </div>
          <div className="ax-field ax-grow">
            <label className="ax-label">{t("workers.f.rate")}</label>
            <input className="ax-input" value={f.rate} onChange={set("rate")} maxLength={60} placeholder={t("workers.f.rate.ph")} />
          </div>
        </div>
        <div className="ax-field">
          <label className="ax-label">{t("workers.card")}</label>
          <select className="ax-select" value={f.card_id} onChange={set("card_id")}>
            <option value="">{t("jobs.offer.noCard")}</option>
            {cards.map((c) => <option key={c.id} value={c.id}>{c.title}</option>)}
          </select>
          <span className="ax-helper">{t("workers.f.cardHint")}</span>
        </div>
        <label className="dx-check">
          <input type="checkbox" checked={f.available} onChange={(e) => setF({ ...f, available: e.target.checked })} />
          <span>{t("workers.f.available")}</span>
        </label>
        {msg && <p className="ax-success-inline">{msg} {session && <Link href={`/dashboard/workers/${session.user.id}`}>{t("workers.viewPublic")}</Link>}</p>}
        {error && <p className="ax-error">{error}</p>}
        <div className="ax-row ax-row-end">
          {exists && (
            <button type="button" className="ax-btn ax-btn-ghost" onClick={async () => { await deleteWorkerProfile(); setExists(false); setF({ headline: "", bio: "", tags: "", card_id: "", rate: "", available: true }); setMsg(t("workers.deleted")); }}>
              {t("workers.delete")}
            </button>
          )}
          <button className="ax-btn ax-btn-primary" disabled={busy}>{exists ? t("workers.update") : t("workers.publish")}</button>
        </div>
      </form>
    </div>
  );
}

/* ---------------- 내 의뢰 / 맡은 작업 ---------------- */

export function MyRequestsPage() {
  const t = useT();
  return (
    <div className="dx-page">
      <div className="dx-page-head">
        <div>
          <h1 className="dx-h1">{t("dash.requests")}</h1>
          <p className="ax-muted">{t("dash.requests.lede")}</p>
        </div>
        <Link href="/jobs/new" className="ax-btn ax-btn-primary"><Plus size={14} /> {t("jobs.new")}</Link>
      </div>
      <RequireLogin next="/dashboard/requests">
        <JobList tab="mine" />
      </RequireLogin>
    </div>
  );
}

export function MyWorkPage() {
  const t = useT();
  return (
    <div className="dx-page">
      <div className="dx-page-head">
        <div>
          <h1 className="dx-h1">{t("dash.work")}</h1>
          <p className="ax-muted">{t("dash.work.lede")}</p>
        </div>
        <Link href="/dashboard/jobs" className="ax-btn ax-btn-secondary">{t("dash.findJobs")}</Link>
      </div>
      <RequireLogin next="/dashboard/work">
        <h2 className="dx-h2">{t("dash.invited")}</h2>
        <JobList tab="invited" />
        <h2 className="dx-h2">{t("jobs.tab.work")}</h2>
        <JobList tab="work" />
      </RequireLogin>
    </div>
  );
}
