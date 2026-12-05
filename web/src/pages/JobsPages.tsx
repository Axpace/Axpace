import { useEffect, useMemo, useState } from "react";
import { ArrowLeft, Check, Download, ExternalLink, FileUp, FolderGit2, Plus, RotateCcw, Search, Send, X } from "lucide-react";
import { cardLink, listMine, type CardRow } from "../../../app/src/lib/api";
import {
  acceptDelivery,
  assignWorker,
  cancelJob,
  createJob,
  getJob,
  listDeliveries,
  listMyRequests,
  listMyWork,
  listInvitations,
  listWorkers,
  getWorker,
  type WorkerProfile,
  listOffers,
  listOpenJobs,
  makeOffer,
  myOffers,
  requestRevision,
  signedOutput,
  type DeliveryRow,
  type Job,
  type JobKind,
  type Offer,
} from "../../../app/src/lib/jobs";
import { useLocale, useT } from "../i18n";
import { Link, navigate } from "../router";
import { useSession } from "../lib/session";
import type { MessageKey } from "../messages";

/* ---------- 공통 ---------- */

function useMoney() {
  const { locale } = useLocale();
  const t = useT();
  return (n: number | null) => (n == null ? t("jobs.budget.tbd") : `${n.toLocaleString(locale === "ko" ? "ko-KR" : "en-US")}${locale === "ko" ? "원" : " KRW"}`);
}

function Status({ s }: { s: Job["status"] }) {
  const t = useT();
  return <span className={`ax-job-status st-${s}`}>{t(`jobs.status.${s}` as MessageKey)}</span>;
}

function Meta({ job }: { job: Job }) {
  const t = useT();
  const money = useMoney();
  return (
    <span className="ax-job-meta">
      <span>{job.kind === "repo" ? t("jobs.kind.repo") : t("jobs.kind.files")}</span>
      <span>{money(job.budget_krw)}</span>
      {job.deadline && <span>{t("jobs.due", { date: job.deadline })}</span>}
      {job.requester && <span>{t("jobs.by", { name: job.requester })}</span>}
    </span>
  );
}

/** 로그인해야 볼 수 있는 페이지. */
export function RequireLogin({ children, next }: { children: React.ReactNode; next: string }) {
  const t = useT();
  const { session, ready } = useSession();
  if (!ready) return null;
  if (!session)
    return (
      <div className="ax-empty">
        <p>{t("jobs.loginFirst")}</p>
        <div className="ax-row">
          <Link className="ax-btn ax-btn-primary" href={`/login?next=${encodeURIComponent(next)}`}>{t("nav.login")}</Link>
          <Link className="ax-btn ax-btn-secondary" href={`/signup?next=${encodeURIComponent(next)}`}>{t("nav.signup")}</Link>
        </div>
      </div>
    );
  return <>{children}</>;
}

function matchScore(job: Job, cards: CardRow[]) {
  if (!job.tags.length || !cards.length) return 0;
  const mine = new Set(cards.flatMap((c) => [...c.tags, ...c.profile.skills.map((s) => s.name.toLowerCase()), ...c.profile.languages.map((l) => l.name.toLowerCase())]));
  return job.tags.filter((tag) => mine.has(tag)).length;
}

/* ---------- 목록 ---------- */

/** 공개 외주 페이지: 로그인 없이 열린 의뢰와 작업자 프로필을 본다. 의뢰·지원은 로그인 후. */
export function PublicJobsPage({ tab, inShell = false }: { tab: "jobs" | "workers"; inShell?: boolean }) {
  const t = useT();
  const { session } = useSession();
  const post = session ? "/jobs/new" : `/login?next=${encodeURIComponent("/jobs/new")}`;
  const base = inShell ? "/dashboard/jobs" : "/jobs";
  return (
    <section className="ax-page-section">
      <div className="ax-container">
        <div className="ax-page-head">
          <div>
            <h1 className="ax-page-title">{t("jobs.page.title")}</h1>
            <p className="ax-lead">{t("jobs.page.lead")}</p>
          </div>
          <div className="ax-row">
            <Link href={session ? "/dashboard/profile" : `/login?next=${encodeURIComponent("/dashboard/profile")}`} className="ax-btn ax-btn-secondary">
              {t("workers.become")}
            </Link>
            <Link href={post} className="ax-btn ax-btn-primary">
              <Plus size={15} strokeWidth={2} /> {t("jobs.new")}
            </Link>
          </div>
        </div>
        <div className="ax-tabs" role="tablist">
          <Link href={base} role="tab" aria-selected={tab === "jobs"} className={tab === "jobs" ? "on" : ""}>{t("jobs.tab.open")}</Link>
          <Link href={`${base}?tab=workers`} role="tab" aria-selected={tab === "workers"} className={tab === "workers" ? "on" : ""}>{t("workers.tab")}</Link>
        </div>
        {tab === "jobs" ? <JobList tab="open" inShell={inShell} /> : <WorkerList inShell={inShell} />}
      </div>
    </section>
  );
}

function WorkerList({ inShell = false }: { inShell?: boolean }) {
  const t = useT();
  const [q, setQ] = useState("");
  const [workers, setWorkers] = useState<WorkerProfile[] | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => listWorkers(q).then(setWorkers, (e) => setError(String(e))), 250);
    return () => clearTimeout(timer);
  }, [q]);
  return (
    <>
      <label className="ax-search ax-search--inline">
        <Search size={15} strokeWidth={1.9} aria-hidden />
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t("workers.search")} />
      </label>
      {error && <p className="ax-error">{error}</p>}
      {workers === null && !error && <p className="ax-muted">{t("explore.loading")}</p>}
      {workers?.length === 0 && <div className="ax-empty"><p>{q ? t("explore.noResult") : t("workers.empty")}</p></div>}
      <div className="ax-card-grid">
        {workers?.map((w) => (
          <Link key={w.user_id} href={inShell ? `/dashboard/workers/${w.user_id}` : `/workers/${w.user_id}`} className="ax-env-tile ax-worker-tile">
            <span className="ax-env-author">
              <span className="ax-user-dot" aria-hidden>{[...(w.name || "?")][0].toUpperCase()}</span>
              {w.name}
            </span>
            <span className="ax-env-title">{w.headline}</span>
            {w.bio && <span className="ax-env-summary">{w.bio}</span>}
            <span className="ax-worker-meta">
              {w.rate && <span>{w.rate}</span>}
              {w.card_id && <span>{t("workers.hasCard")}</span>}
            </span>
            {w.tags.length > 0 && <span className="ax-env-tags">{w.tags.slice(0, 5).map((x) => <span key={x}>#{x}</span>)}</span>}
          </Link>
        ))}
      </div>
    </>
  );
}

export function JobList({ tab, inShell = false }: { tab: "open" | "mine" | "work" | "invited"; inShell?: boolean }) {
  const t = useT();
  const { session } = useSession();
  const [jobs, setJobs] = useState<Job[] | null>(null);
  const [cards, setCards] = useState<CardRow[]>([]);
  const [offers, setOffers] = useState<Map<string, Offer>>(new Map());
  const [error, setError] = useState("");

  useEffect(() => {
    setJobs(null);
    (tab === "open" ? listOpenJobs() : tab === "mine" ? listMyRequests() : tab === "work" ? listMyWork() : listInvitations()).then(setJobs, (e) => setError(String(e)));
    if (tab === "open" && session) {
      listMine().then(setCards, () => {});
      myOffers().then(setOffers, () => {});
    }
  }, [tab, session?.user.id]);

  const sorted = useMemo(() => (tab === "open" ? [...(jobs ?? [])].sort((a, b) => matchScore(b, cards) - matchScore(a, cards)) : jobs ?? []), [jobs, cards, tab]);

  if (error) return <p className="ax-error">{error}</p>;
  if (jobs === null) return <p className="ax-muted">{t("explore.loading")}</p>;
  if (!jobs.length)
    return (
      <div className="ax-empty">
        <p>{tab === "open" ? t("jobs.empty.open") : tab === "mine" ? t("jobs.empty.mine") : tab === "work" ? t("jobs.empty.work") : t("jobs.empty.invited")}</p>
      </div>
    );

  return (
    <ul className="ax-job-list">
      {sorted.map((j) => {
        const score = tab === "open" ? matchScore(j, cards) : 0;
        const o = offers.get(j.id);
        return (
          <li key={j.id}>
            <Link
              href={tab === "open" ? (inShell ? `/dashboard/jobs/${j.id}?from=browse` : `/jobs/${j.id}`) : `/dashboard/jobs/${j.id}`}
              className="ax-job-row"
            >
              <span className="ax-job-main">
                <span className="ax-job-title">{j.title}</span>
                <Meta job={j} />
              </span>
              {score > 0 && <span className="ax-pill ax-pill--accent">{t("jobs.match", { n: score })}</span>}
              {o && <span className="ax-pill">{t("jobs.offer.title")} ✓</span>}
              <Status s={j.status} />
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

/* ---------- 새 의뢰 ---------- */

export function NewJobPage() {
  const t = useT();
  return (
    <section className="ax-page-section">
      <div className="ax-container ax-narrow">
        <Link href="/dashboard/requests" className="ax-back"><ArrowLeft size={14} /> {t("dash.requests")}</Link>
        <h1 className="ax-page-title">{t("jobs.new")}</h1>
        <RequireLogin next={`/jobs/new${location.search}`}>
          <NewJobForm />
        </RequireLogin>
      </div>
    </section>
  );
}

function NewJobForm() {
  const t = useT();
  // ?worker=<id> 로 들어오면 그 작업자에게만 보내는 지명 의뢰가 된다.
  const workerId = new URLSearchParams(location.search).get("worker");
  const [worker, setWorker] = useState<WorkerProfile | null>(null);
  useEffect(() => {
    if (workerId && /^[0-9a-f-]{36}$/i.test(workerId)) getWorker(workerId).then(setWorker, () => setWorker(null));
  }, [workerId]);
  const [kind, setKind] = useState<JobKind>("repo");
  const [f, setF] = useState({ title: "", description: "", acceptance: "", repo: "", branch: "", budget: "", deadline: "", tags: "" });
  const [files, setFiles] = useState<File[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setF({ ...f, [k]: e.target.value });
  const total = files.reduce((n, x) => n + x.size, 0);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const job = await createJob(
        {
          title: f.title.trim(),
          description: f.description.trim(),
          acceptance: f.acceptance.trim(),
          kind,
          repo_url: kind === "repo" ? f.repo.trim() : "",
          base_branch: kind === "repo" ? f.branch.trim() : "",
          budget_krw: f.budget ? Math.max(0, Math.round(Number(f.budget.replace(/[^\d]/g, "")))) : null,
          deadline: f.deadline || null,
          tags: f.tags.split(",").map((x) => x.trim().toLowerCase()).filter(Boolean).slice(0, 10),
          invited_worker_id: worker?.user_id ?? null,
        },
        kind === "files" ? files : [],
      );
      navigate(`/dashboard/jobs/${job.id}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="ax-form ax-job-form" onSubmit={submit}>
      {worker && (
        <div className="ax-invite-banner">
          <span className="ax-user-dot" aria-hidden>{[...(worker.name || "?")][0].toUpperCase()}</span>
          <span>{t("jobs.invite.to", { name: worker.name ?? "" })}</span>
        </div>
      )}
      <div className="ax-seg" role="radiogroup">
        {(["repo", "files"] as const).map((k) => (
          <button key={k} type="button" role="radio" aria-checked={kind === k} className={kind === k ? "on" : ""} onClick={() => setKind(k)}>
            {k === "repo" ? <FolderGit2 size={15} /> : <FileUp size={15} />}
            {k === "repo" ? t("jobs.kind.repo") : t("jobs.kind.files")}
          </button>
        ))}
      </div>
      <div className="ax-field">
        <label className="ax-label">{t("jobs.form.title")}</label>
        <input className="ax-input" value={f.title} onChange={set("title")} maxLength={120} minLength={2} required placeholder={t("jobs.form.title.ph")} />
      </div>
      <div className="ax-field">
        <label className="ax-label">{t("jobs.form.desc")}</label>
        <textarea className="ax-input ax-textarea" value={f.description} onChange={set("description")} rows={6} maxLength={8000} minLength={10} required placeholder={t("jobs.form.desc.ph")} />
      </div>
      <div className="ax-field">
        <label className="ax-label">{t("jobs.form.acc")}</label>
        <textarea className="ax-input ax-textarea" value={f.acceptance} onChange={set("acceptance")} rows={3} maxLength={4000} placeholder={t("jobs.form.acc.ph")} />
      </div>
      {kind === "repo" ? (
        <>
          <div className="ax-form-row">
            <div className="ax-field ax-grow">
              <label className="ax-label">{t("jobs.form.repo")}</label>
              <input
                className="ax-input"
                value={f.repo}
                onChange={set("repo")}
                required
                placeholder="https://github.com/owner/repo"
                pattern="https://(github\.com|gitlab\.com|bitbucket\.org)/[A-Za-z0-9._\-]+/[A-Za-z0-9._\-]+(\.git)?/?"
              />
            </div>
            <div className="ax-field">
              <label className="ax-label">{t("jobs.form.branch")}</label>
              <input className="ax-input" value={f.branch} onChange={set("branch")} placeholder={t("jobs.form.branch.ph")} />
            </div>
          </div>
          <span className="ax-helper">{t("jobs.form.repoHint")}</span>
        </>
      ) : (
        <div className="ax-field">
          <label className="ax-label">{t("jobs.form.files")}</label>
          <input className="ax-input ax-file" type="file" multiple onChange={(e) => setFiles([...(e.target.files ?? [])])} />
          {files.length > 0 && <span className="ax-helper">{files.length} · {(total / 1024 / 1024).toFixed(1)} MB</span>}
        </div>
      )}
      <div className="ax-form-row">
        <div className="ax-field">
          <label className="ax-label">{t("jobs.form.budget")}</label>
          <input className="ax-input" value={f.budget} onChange={set("budget")} inputMode="numeric" placeholder={t("jobs.form.budget.ph")} />
        </div>
        <div className="ax-field">
          <label className="ax-label">{t("jobs.form.deadline")}</label>
          <input className="ax-input" type="date" value={f.deadline} onChange={set("deadline")} />
        </div>
        <div className="ax-field ax-grow">
          <label className="ax-label">{t("jobs.form.tags")}</label>
          <input className="ax-input" value={f.tags} onChange={set("tags")} placeholder={t("jobs.form.tags.ph")} />
        </div>
      </div>
      <p className="ax-helper">{t("jobs.form.payNote")}</p>
      {error && <p className="ax-error">{error}</p>}
      <div className="ax-row ax-row-end">
        <Link href="/dashboard/requests" className="ax-btn ax-btn-ghost">{t("jobs.form.cancel")}</Link>
        <button className="ax-btn ax-btn-primary" disabled={busy || (kind === "files" && (!files.length || total > 50 * 1024 * 1024))}>
          {busy ? t("jobs.form.submitting") : t("jobs.form.submit")}
        </button>
      </div>
    </form>
  );
}

/* ---------- 상세 ---------- */

export function JobDetailPage({ id, inShell = false }: { id: string; inShell?: boolean }) {
  const t = useT();
  const fromBrowse = inShell && new URLSearchParams(location.search).get("from") === "browse";
  return (
    <section className="ax-page-section">
      <div className="ax-container ax-narrow">
        <Link href={fromBrowse ? "/dashboard/jobs" : inShell ? "/dashboard/requests" : "/jobs"} className="ax-back">
          <ArrowLeft size={14} /> {fromBrowse ? t("jobs.back") : inShell ? t("dash.requests") : t("jobs.back")}
        </Link>
        <JobDetail id={id} inShell={inShell} />
      </div>
    </section>
  );
}

function JobDetail({ id, inShell = false }: { id: string; inShell?: boolean }) {
  const t = useT();
  const { session } = useSession();
  const [job, setJob] = useState<Job | null | undefined>(undefined);
  const [offers, setOffers] = useState<Offer[]>([]);
  const [deliveries, setDeliveries] = useState<DeliveryRow[]>([]);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const load = async () => {
    const j = await getJob(id);
    setJob(j);
    if (j && session && j.requester_id === session.user.id) {
      setOffers(await listOffers(j.id));
      setDeliveries(await listDeliveries(j.id));
    }
  };
  useEffect(() => {
    load().catch((e) => setError(String(e)));
  }, [id, session?.user.id]);

  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (job === undefined) return <p className="ax-muted">{t("explore.loading")}</p>;
  if (job === null) return <div className="ax-empty"><p>{t("card.missing")}</p></div>;
  const mine = session?.user.id === job.requester_id;
  const pending = offers.filter((o) => o.status === "pending");

  return (
    <article className="ax-job-detail">
      <div className="ax-job-head">
        <h1 className="ax-page-title">{job.title}</h1>
        <Status s={job.status} />
      </div>
      <Meta job={job} />
      {job.invited_worker_id && <p className="ax-invite-banner">{t("jobs.invite.badge", { name: job.invited ?? "" })}</p>}
      {job.kind === "repo" && (
        <p className="ax-job-repo"><FolderGit2 size={14} /> <code>{job.repo_url}</code>{job.base_branch && <> · {job.base_branch}</>}</p>
      )}
      {job.tags.length > 0 && <p className="ax-env-tags">{job.tags.map((x) => <span key={x}>#{x}</span>)}</p>}
      <pre className="ax-job-body">{job.description}</pre>
      {job.acceptance && (
        <div className="ax-job-section">
          <h2 className="ax-job-section-title">{t("jobs.acceptance")}</h2>
          <pre className="ax-job-body">{job.acceptance}</pre>
        </div>
      )}

      {mine ? (
        <>
          {job.status === "open" && (
            <div className="ax-job-section">
              <h2 className="ax-job-section-title">{t("jobs.offers")} <span className="ax-muted">{pending.length}</span></h2>
              {!pending.length && <p className="ax-muted">{t("jobs.offers.none")}</p>}
              <ul className="ax-offer-list">
                {pending.map((o) => (
                  <li key={o.id} className="ax-offer">
                    <span className="ax-user-dot" aria-hidden>{[...(o.worker ?? "?")][0].toUpperCase()}</span>
                    <div className="ax-offer-main">
                      <strong>{o.worker}</strong>
                      {o.message && <p>{o.message}</p>}
                      {o.card && (
                        inShell ? (
                          <Link href={`/dashboard/cards/${o.card.id}`} className="ax-offer-card">
                            {t("jobs.viewCard", { title: o.card.title })}
                          </Link>
                        ) : (
                          <a href={cardLink(o.card.id)} target="_blank" rel="noreferrer" className="ax-offer-card">
                            {t("jobs.viewCard", { title: o.card.title })}
                          </a>
                        )
                      )}
                    </div>
                    <button className="ax-btn ax-btn-primary ax-btn-sm" disabled={busy} onClick={() => act(() => assignWorker(job.id, o.worker_id))}>
                      <Check size={14} /> {t("jobs.assign")}
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {job.worker && job.status !== "open" && (
            <p className="ax-muted">{t("jobs.worker", { name: job.worker })}{job.revisions > 0 && ` · ${t("jobs.revisions", { n: job.revisions })}`}</p>
          )}
          {deliveries.length > 0 && (
            <div className="ax-job-section">
              <h2 className="ax-job-section-title">{t("jobs.deliveries")}</h2>
              {deliveries.map((d) => <Delivery key={d.id} d={d} />)}
            </div>
          )}
          {job.status === "delivered" && (
            <div className="ax-job-section">
              <h2 className="ax-job-section-title">{t("jobs.review")}</h2>
              <textarea className="ax-input ax-textarea" rows={3} value={note} onChange={(e) => setNote(e.target.value)} placeholder={t("jobs.revise.ph")} maxLength={4000} />
              <div className="ax-row ax-row-end">
                <button className="ax-btn ax-btn-secondary" disabled={busy || !note.trim() || job.revisions >= 5} onClick={() => act(() => requestRevision(job.id, note.trim()))}>
                  <RotateCcw size={14} /> {t("jobs.revise")}
                </button>
                <button className="ax-btn ax-btn-primary" disabled={busy} onClick={() => act(() => acceptDelivery(job.id))}>
                  <Check size={14} /> {t("jobs.approve")}
                </button>
              </div>
            </div>
          )}
          {["open", "assigned", "running"].includes(job.status) && (
            <div className="ax-row ax-row-end">
              <button className="ax-btn ax-btn-ghost" disabled={busy} onClick={() => act(() => cancelJob(job.id))}>
                <X size={14} /> {t("jobs.cancel")}
              </button>
            </div>
          )}
        </>
      ) : job.status === "open" ? (
        session ? (
          <OfferForm job={job} />
        ) : (
          <div className="ax-job-section">
            <h2 className="ax-job-section-title">{t("jobs.offer.title")}</h2>
            <p className="ax-muted">{t("jobs.offer.loginFirst")}</p>
            <div className="ax-row">
              <Link className="ax-btn ax-btn-primary" href={`/login?next=${encodeURIComponent(inShell ? `/dashboard/jobs/${job.id}?from=browse` : `/jobs/${job.id}`)}`}>{t("nav.login")}</Link>
              <Link className="ax-btn ax-btn-secondary" href={`/signup?next=${encodeURIComponent(inShell ? `/dashboard/jobs/${job.id}?from=browse` : `/jobs/${job.id}`)}`}>{t("nav.signup")}</Link>
            </div>
          </div>
        )
      ) : null}
      {!mine && session && job.worker_id === session.user.id && job.status !== "open" && <p className="ax-muted">{t("jobs.offer.desktop")}</p>}
      {error && <p className="ax-error">{error}</p>}
    </article>
  );
}

function Delivery({ d }: { d: DeliveryRow }) {
  const t = useT();
  const open = async (path: string) => window.open(await signedOutput(path), "_blank");
  return (
    <div className="ax-delivery">
      <span className="ax-muted">{new Date(d.created_at).toLocaleString()} · {d.agent} · {d.isolation}</span>
      <pre className="ax-job-body">{d.summary}</pre>
      {d.changed_files.length > 0 && (
        <details>
          <summary>{t("jobs.changed", { n: d.changed_files.length })}</summary>
          <ul>{d.changed_files.map((f) => <li key={f}><code>{f}</code></li>)}</ul>
        </details>
      )}
      <div className="ax-row">
        {d.files.map((p) => (
          <button key={p} className="ax-btn ax-btn-secondary ax-btn-sm" onClick={() => open(p)}>
            <Download size={14} /> {p.split("/").slice(2).join("/")}
          </button>
        ))}
        {d.branch_url && (
          <a className="ax-btn ax-btn-secondary ax-btn-sm" href={d.branch_url} target="_blank" rel="noreferrer">
            <ExternalLink size={14} /> {t("jobs.branch")}
          </a>
        )}
      </div>
      {d.files.some((p) => p.endsWith("changes.patch")) && <span className="ax-helper">{t("jobs.apply")}</span>}
    </div>
  );
}

function OfferForm({ job }: { job: Job }) {
  const t = useT();
  const [cards, setCards] = useState<CardRow[]>([]);
  const [cardId, setCardId] = useState("");
  const [msg, setMsg] = useState("");
  const [sent, setSent] = useState<boolean | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    listMine().then((c) => {
      const usable = c.filter((x) => x.visibility !== "private");
      setCards(usable);
      setCardId(usable[0]?.id ?? "");
    }, () => {});
    myOffers().then((m) => setSent(m.has(job.id)), () => setSent(false));
  }, [job.id]);

  const send = async () => {
    setBusy(true);
    setError("");
    try {
      await makeOffer(job.id, cardId || null, msg.trim());
      setSent(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="ax-job-section">
      <h2 className="ax-job-section-title">{t("jobs.offer.title")}</h2>
      {sent ? (
        <p className="ax-success-inline">{t("jobs.offer.sent")}</p>
      ) : (
        <>
          <div className="ax-field">
            <label className="ax-label">{t("jobs.offer.card")}</label>
            <select className="ax-select" value={cardId} onChange={(e) => setCardId(e.target.value)}>
              <option value="">{t("jobs.offer.noCard")}</option>
              {cards.map((c) => <option key={c.id} value={c.id}>{c.title}</option>)}
            </select>
            <span className="ax-helper">{t("jobs.offer.cardHint")}</span>
          </div>
          <div className="ax-field">
            <label className="ax-label">{t("jobs.offer.msg")}</label>
            <textarea className="ax-input ax-textarea" rows={3} value={msg} onChange={(e) => setMsg(e.target.value)} maxLength={2000} placeholder={t("jobs.offer.msg.ph")} />
          </div>
          <p className="ax-helper">{t("jobs.offer.desktop")}</p>
          {error && <p className="ax-error">{error}</p>}
          <div className="ax-row ax-row-end">
            <button className="ax-btn ax-btn-primary" disabled={busy || sent === null} onClick={send}>
              <Send size={14} /> {t("jobs.offer.send")}
            </button>
          </div>
        </>
      )}
    </div>
  );
}
