import { useState } from "react";
import { motion, useReducedMotion } from "motion/react";
import {
  Briefcase, Check, ClipboardCopy, Compass, EyeOff, FileCheck2, FolderGit2, Globe, Home, IdCard, Link2, Lock, Mail, RotateCcw, ScanLine, ShieldCheck,
} from "lucide-react";
import type { Theme } from "../kit";
import { HeroScanDemo } from "../demos/HeroScanDemo";
import { OutsourcingFlowDemo } from "../demos/OutsourcingFlowDemo";
import { StackLogos } from "../components/StackLogos";
import { VisibilityControl } from "../components/VisibilityControl";
import { WaitlistForm } from "../components/WaitlistForm";
import { useLocale, useT } from "../i18n";
import { Link } from "../router";
import { useSession } from "../lib/session";
import type { MessageKey } from "../messages";

/* ---------------- 작은 그림들 (제품 카드 안) ---------------- */

function PromptMini() {
  const t = useT();
  return (
    <div className="lp-prompt" aria-hidden>
      <div className="lp-prompt-bar">
        <span>{t("lp.f.prompt.file")}</span>
        <span className="lp-copy"><ClipboardCopy size={12} /> {t("lp.f.prompt.copy")}</span>
      </div>
      <div className="lp-prompt-body">
        <span className="lp-ln"><b>#</b> {t("lp.f.prompt.l1")}</span>
        <span className="lp-ln lp-dim">{t("lp.f.prompt.l2")}</span>
        <span className="lp-ln lp-dim">{t("lp.f.prompt.l3")}</span>
        <span className="lp-ln lp-accent">✓ {t("lp.f.prompt.l4")}</span>
      </div>
    </div>
  );
}

function PrivacyMini() {
  const t = useT();
  const rows: [MessageKey, "ok" | "no" | "cut"][] = [
    ["lp.f.privacy.r1", "ok"],
    ["lp.f.privacy.r2", "no"],
    ["lp.f.privacy.r3", "cut"],
  ];
  return (
    <ul className="lp-rows" aria-hidden>
      {rows.map(([k, kind]) => (
        <li key={k}>
          <span>{t(k)}</span>
          <em className={`lp-tag lp-tag-${kind}`}>{t(`lp.f.privacy.${kind}` as MessageKey)}</em>
        </li>
      ))}
    </ul>
  );
}

function JobMini() {
  const t = useT();
  return (
    <div className="lp-job" aria-hidden>
      <div className="lp-job-top">
        <span className="lp-pill">{t("jobs.status.open")}</span>
        <span className="lp-dim">₩400,000</span>
      </div>
      <strong>{t("lp.f.post.job")}</strong>
      <div className="lp-job-chips"><span>#react</span><span>#supabase</span></div>
      <div className="lp-offers"><span className="lp-dot">M</span><span className="lp-dot lp-dot-2">S</span><span className="lp-dim">{t("lp.f.post.offers")}</span></div>
    </div>
  );
}

function IsolationMini() {
  const t = useT();
  return (
    <div className="lp-iso" aria-hidden>
      <div className="lp-iso-box">
        <FolderGit2 size={15} />
        <span>{t("lp.f.iso.box")}</span>
      </div>
      <div className="lp-iso-out">
        <span><EyeOff size={12} /> {t("lp.f.iso.files")}</span>
        <span><Lock size={12} /> {t("lp.f.iso.keys")}</span>
      </div>
    </div>
  );
}

function ReviewMini() {
  const t = useT();
  return (
    <div className="lp-review" aria-hidden>
      <div className="lp-review-file"><FileCheck2 size={14} /> README.md <em>+1</em></div>
      <div className="lp-review-btns">
        <span className="lp-btn-ghost"><RotateCcw size={12} /> {t("jobs.revise")}</span>
        <span className="lp-btn-solid"><Check size={12} /> {t("jobs.approve")}</span>
      </div>
    </div>
  );
}

/* ---------------- 대시보드 미리보기 ---------------- */

type DashTab = "cards" | "explore" | "jobs";

function DashboardPreview({ tab }: { tab: DashTab }) {
  const t = useT();
  const side: [string, MessageKey, typeof Home][] = [
    ["home", "dash.home", Home],
    ["cards", "dash.cards", IdCard],
    ["explore", "nav.explore", Compass],
    ["jobs", "dash.requests", FolderGit2],
    ["work", "dash.work", Briefcase],
  ];
  return (
    <div className="lp-frame" aria-hidden>
      <div className="lp-frame-bar"><i /><i /><i /><span>axpace.app/dashboard</span></div>
      <div className="lp-frame-body">
        <div className="lp-fside">
          <div className="lp-fbrand">Axpace</div>
          {side.map(([id, key, Icon]) => (
            <div key={key} className={id === tab ? "lp-fitem on" : "lp-fitem"}><Icon size={13} /> {t(key)}</div>
          ))}
        </div>
        <div className="lp-fmain">
          <div className="lp-ftop">{t("dash.title")} / <b>{tab === "cards" ? t("dash.cards") : tab === "explore" ? t("nav.explore") : t("dash.requests")}</b></div>
          {tab === "cards" && (
            <div className="lp-ftable">
              <div className="lp-ftr lp-fth"><span>{t("dash.col.title")}</span><span>{t("dash.col.vis")}</span><span>{t("dash.col.updated")}</span></div>
              {(
                [
                  ["lp.d.card1", "public", "12/5"],
                  ["lp.d.card2", "unlisted", "12/3"],
                  ["lp.d.card3", "private", "11/28"],
                ] as [MessageKey, "public" | "unlisted" | "private", string][]
              ).map(([k, v, d]) => (
                <div key={k} className="lp-ftr">
                  <span><b>{t(k)}</b><small>Claude Code · {t("explore.skills")} 14</small></span>
                  <span><em className={`lp-vis lp-vis-${v}`}>{v === "public" ? <Globe size={11} /> : v === "unlisted" ? <Link2 size={11} /> : <Lock size={11} />} {t(`vis.${v}` as MessageKey)}</em></span>
                  <span className="lp-dim">{d}</span>
                </div>
              ))}
            </div>
          )}
          {tab === "explore" && (
            <div className="lp-fgrid">
              {(["lp.d.card1", "lp.d.card2", "lp.d.card4", "lp.d.card5"] as MessageKey[]).map((k, i) => (
                <div key={k} className="lp-ftile">
                  <span className="lp-fauthor"><span className="lp-dot">{"MSJK"[i]}</span> {["Minjun", "Sora", "Jiho", "Kai"][i]}</span>
                  <b>{t(k)}</b>
                  <span className="lp-fstats"><span>Claude Code</span><span>{["Herdr", "Orca", "tmux", "Herdr"][i]}</span><span>{[14, 22, 7, 31][i]}</span></span>
                </div>
              ))}
            </div>
          )}
          {tab === "jobs" && (
            <div className="lp-fjob">
              <div className="lp-fjob-head"><b>{t("lp.f.post.job")}</b><em className="lp-pill">{t("jobs.status.delivered")}</em></div>
              <span className="lp-dim">{t("jobs.kind.repo")} · ₩400,000 · {t("jobs.worker", { name: "Sora" })}</span>
              <div className="lp-fdelivery">
                <span className="lp-dim">claude · folder</span>
                <b>## {t("lp.d.report")}</b>
                <span>- {t("lp.d.report1")}</span>
                <span>- {t("lp.d.report2")}</span>
              </div>
              <div className="lp-review-btns lp-fjob-btns">
                <span className="lp-btn-ghost"><RotateCcw size={12} /> {t("jobs.revise")}</span>
                <span className="lp-btn-solid"><Check size={12} /> {t("jobs.approve")}</span>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

/* ---------------- 에이전트별 세팅 ---------------- */

const AGENTS = [
  { id: "claude-code", name: "Claude Code", where: "lp.ag.claude" },
  { id: "codex", name: "Codex", where: "lp.ag.codex" },
  { id: "cursor", name: "Cursor", where: "lp.ag.cursor" },
  { id: "gemini-cli", name: "Gemini CLI", where: "lp.ag.gemini" },
] as const;

function AgentSetup() {
  const t = useT();
  const [agent, setAgent] = useState<(typeof AGENTS)[number]>(AGENTS[0]);
  return (
    <div className="lp-agent">
      <div className="lp-agent-copy">
        <h2 className="lp-h2">
          <span className="lp-muted-h">{t("lp.ag.with")}</span>
          <br />
          {agent.name}
        </h2>
        <p className="ax-lead">{t("lp.ag.lead")}</p>
      </div>
      <div className="lp-code">
        <div className="lp-code-tabs" role="tablist">
          {AGENTS.map((a) => (
            <button key={a.id} role="tab" aria-selected={a.id === agent.id} className={a.id === agent.id ? "on" : ""} onClick={() => setAgent(a)}>
              {a.name}
            </button>
          ))}
        </div>
        <pre className="lp-code-body">
          <span className="lp-c-dim"># {t(agent.where as MessageKey)}</span>
          {"\n\n"}
          <span className="lp-c-key">{t("lp.ag.p1")}</span>
          {"\n"}
          {t("lp.ag.p2")}
          {"\n\n"}
          <span className="lp-c-dim">## {t("lp.ag.p3")}</span>
          {"\n"}
          {`npx skills add cloudflare/skills -g -y -a ${agent.id} \\\n  --skill agents-sdk --skill wrangler`}
          {"\n\n"}
          <span className="lp-c-ok">✓ {t("lp.ag.p4")}</span>
        </pre>
      </div>
    </div>
  );
}

/* ---------------- 랜딩 ---------------- */

export function Landing({ theme }: { theme: Theme }) {
  const t = useT();
  const { locale } = useLocale();
  const { session } = useSession();
  const [dashTab, setDashTab] = useState<DashTab>("cards");
  const [replayKey, setReplayKey] = useState(0);
  const reduceMotion = useReducedMotion();
  const reveal = reduceMotion
    ? {}
    : {
        initial: { opacity: 0, y: 16 },
        whileInView: { opacity: 1, y: 0 },
        viewport: { once: true, amount: 0.15 as const },
        transition: { duration: 0.45, ease: [0.25, 0.8, 0.25, 1] as const },
      };

  const features: { key: string; icon: typeof IdCard; body: React.ReactNode; className?: string }[] = [
    { key: "card", icon: IdCard, body: <div className="lp-stage"><HeroScanDemo theme={theme} /></div>, className: "lp-f-big" },
    { key: "prompt", icon: ClipboardCopy, body: <PromptMini /> },
    { key: "privacy", icon: ShieldCheck, body: <PrivacyMini /> },
    { key: "vis", icon: Globe, body: <VisibilityControl /> },
    { key: "post", icon: FolderGit2, body: <JobMini /> },
    { key: "iso", icon: Lock, body: <IsolationMini /> },
    { key: "review", icon: FileCheck2, body: <ReviewMini /> },
  ];

  return (
    <div className="lp" lang={locale}>
      {/* 히어로 */}
      <section className="lp-hero">
        <div className="ax-container lp-hero-grid">
          <motion.div initial={reduceMotion ? false : { opacity: 0, y: 12 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.45 }}>
            <h1 className="lp-h1">
              {t("lp.hero.1")}
              <br />
              <span className="lp-accent">{t("lp.hero.2")}</span>
            </h1>
            <div className="lp-hero-ctas">
              {session ? (
                <Link href="/dashboard" className="ax-btn ax-btn-primary">{t("nav.dashboard")}</Link>
              ) : (
                <Link href="/signup" className="ax-btn ax-btn-primary">{t("nav.start")}</Link>
              )}
              <a href="#waitlist" className="ax-btn ax-btn-secondary">{t("nav.beta")}</a>
            </div>
          </motion.div>
          <motion.p className="lp-hero-sub" initial={reduceMotion ? false : { opacity: 0 }} animate={{ opacity: 1 }} transition={{ duration: 0.5, delay: 0.1 }}>
            {t("lp.hero.sub")}
          </motion.p>
        </div>

        {/* 제품 카드 격자 */}
        <div className="ax-container lp-features">
          {features.map((f) => (
            <motion.article key={f.key} className={`lp-f ${f.className ?? ""}`} {...reveal}>
              <header className="lp-f-head">
                <f.icon size={15} strokeWidth={1.9} aria-hidden />
                <h3>{t(`lp.f.${f.key}.title` as MessageKey)}</h3>
              </header>
              <p className="lp-f-desc">
                <b>{t(`lp.f.${f.key}.lead` as MessageKey)}</b> {t(`lp.f.${f.key}.desc` as MessageKey)}
              </p>
              <div className="lp-f-art">{f.body}</div>
            </motion.article>
          ))}
        </div>
        <div className="ax-container">
          <p className="lp-tagline"><b>{t("lp.tag.1")}</b> {t("lp.tag.2")}</p>
        </div>
      </section>

      <StackLogos />

      {/* 대시보드 */}
      <section id="dashboard" className="lp-section">
        <div className="ax-container">
          <motion.h2 className="lp-h2" {...reveal}>
            {t("lp.dash.1")}
            <br />
            <span className="lp-muted-h">{t("lp.dash.2")}</span>
          </motion.h2>
          <div className="lp-tabs" role="tablist">
            {(["cards", "explore", "jobs"] as DashTab[]).map((id) => (
              <button key={id} role="tab" aria-selected={dashTab === id} className={dashTab === id ? "on" : ""} onClick={() => setDashTab(id)}>
                {id === "cards" ? t("dash.cards") : id === "explore" ? t("nav.explore") : t("nav.jobs")}
              </button>
            ))}
          </div>
          <motion.div {...reveal}>
            <DashboardPreview tab={dashTab} />
          </motion.div>
        </div>
      </section>

      {/* 에이전트 */}
      <section className="lp-section lp-section--tight">
        <div className="ax-container">
          <AgentSetup />
        </div>
      </section>

      {/* 외주 흐름 */}
      <section id="outsourcing" className="lp-section">
        <div className="ax-container">
          <motion.div className="ax-section-head" {...reveal}>
            <span className="ax-eyebrow">{t("jobs.eyebrow")}</span>
            <h2 className="lp-h2">{t("jobs.title")}</h2>
            <p className="ax-lead">{t("jobs.lead")}</p>
          </motion.div>
          <motion.div {...reveal}>
            <div className="ax-stage-shell">
              <OutsourcingFlowDemo theme={theme} replayKey={replayKey} />
            </div>
            <div className="ax-stage-toolbar">
              <span className="ax-stage-caption">{t("jobs.caption")}</span>
              <button type="button" className="ax-btn ax-btn-ghost" onClick={() => setReplayKey((k) => k + 1)}>
                <RotateCcw size={13} strokeWidth={2} />
                {t("jobs.replay")}
              </button>
            </div>
          </motion.div>
          <div className="ax-steps-strip">
            {["1", "2", "3", "4", "5"].map((n) => (
              <div key={n} className="ax-step-item">
                <span className="ax-step-num">0{n}</span>
                <h3 className="ax-step-title">{t(`step${n}.title` as MessageKey)}</h3>
                <p className="ax-step-desc">{t(`step${n}.desc` as MessageKey)}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* 안심 */}
      <section id="security" className="ax-security-section">
        <div className="ax-container">
          <motion.div className="ax-section-head" {...reveal}>
            <h2 className="lp-h2">{t("sec.title")}</h2>
            <p className="ax-lead">{t("sec.lead")}</p>
          </motion.div>
          <div className="ax-arch-grid">
            {(
              [
                ["worker", ShieldCheck, ["w1", "w2", "w3", "w4"], ""],
                ["client", Lock, ["c1", "c2", "c3", "c4"], " ax-arch-col--right"],
              ] as const
            ).map(([side, Icon, items, extra]) => (
              <motion.div key={side} className={`ax-arch-col${extra}`} {...reveal}>
                <div className="ax-arch-head">
                  <Icon size={20} strokeWidth={2} />
                  <h3 className="ax-arch-title">{t(`sec.${side}` as MessageKey)}</h3>
                </div>
                <ul className="ax-arch-list">
                  {items.map((k) => (
                    <li key={k} className="ax-arch-item">
                      <span className="ax-arch-item-title">{t(`sec.${k}.t` as MessageKey)}</span>
                      <p className="ax-arch-item-desc">{t(`sec.${k}.d` as MessageKey)}</p>
                    </li>
                  ))}
                </ul>
              </motion.div>
            ))}
          </div>
        </div>
      </section>

      {/* 마무리 */}
      <section id="waitlist" className="lp-cta">
        <div className="ax-container lp-cta-grid">
          <div>
            <h2 className="lp-h2">
              {t("lp.hero.1")}
              <br />
              <span className="lp-accent">{t("lp.hero.2")}</span>
            </h2>
            <p className="ax-lead">{t("cta.lead")}</p>
            <div className="lp-hero-ctas">
              <Link href={session ? "/dashboard" : "/signup"} className="ax-btn ax-btn-primary">
                {session ? t("nav.dashboard") : t("nav.start")}
              </Link>
              <Link href="/explore" className="ax-btn ax-btn-secondary"><ScanLine size={14} /> {t("hero.cta2")}</Link>
            </div>
          </div>
          <div className="lp-cta-form">
            <div className="lp-cta-form-head"><Mail size={15} /> {t("cta.title")}</div>
            <WaitlistForm />
          </div>
        </div>
      </section>
    </div>
  );
}
