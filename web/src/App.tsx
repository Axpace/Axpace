import { useEffect, useState } from "react";
import { motion, useReducedMotion } from "motion/react";
import { ArrowRight, Lock, RotateCcw, ShieldCheck } from "lucide-react";
import type { Theme } from "./kit";
import { HeroScanDemo } from "./demos/HeroScanDemo";
import { RedactionPipelineDemo } from "./demos/RedactionPipelineDemo";
import { OutsourcingFlowDemo } from "./demos/OutsourcingFlowDemo";
import { StackLogos } from "./components/StackLogos";
import { CardExplorer } from "./components/CardExplorer";
import { VisibilityControl } from "./components/VisibilityControl";
import { WaitlistForm } from "./components/WaitlistForm";
import { Header } from "./components/Header";
import { AxpaceMark } from "./components/AxpaceMark";
import { useT } from "./i18n";
import { Link, navigate, useRoute } from "./router";
import { consumeEmailLink } from "./lib/session";
import { CardPage } from "./card/CardPage";
import { ExplorePage } from "./pages/ExplorePage";
import { JobsPage, JobDetailPage, NewJobPage } from "./pages/JobsPages";
import { AuthPage } from "./pages/AuthPage";
import type { MessageKey } from "./messages";

const STEPS = ["1", "2", "3", "4", "5"] as const;
const WORKER_ITEMS = ["w1", "w2", "w3", "w4"] as const;
const CLIENT_ITEMS = ["c1", "c2", "c3", "c4"] as const;

function getInitialTheme(): Theme {
  if (typeof window === "undefined") return "light";
  const q = new URLSearchParams(window.location.search).get("theme");
  if (q === "light" || q === "dark") return q;
  const saved = window.localStorage.getItem("axpace-theme");
  if (saved === "light" || saved === "dark") return saved;
  return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}

export default function App() {
  const [theme, setTheme] = useState<Theme>(getInitialTheme);
  const route = useRoute();
  const t = useT();

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    window.localStorage.setItem("axpace-theme", theme);
  }, [theme]);

  // 이메일 인증 링크 처리
  useEffect(() => {
    consumeEmailLink().then((r) => {
      if (r === "verified") navigate("/explore?verified=1");
      if (r === "failed") navigate("/login?verify=failed");
    });
  }, []);

  // 랜딩 앵커(/#security 등)로 들어오면 그 위치로.
  useEffect(() => {
    if (route.page === "home" && location.hash) {
      requestAnimationFrame(() => document.getElementById(location.hash.slice(1))?.scrollIntoView());
    }
  }, [route.page]);

  let body;
  switch (route.page) {
    case "home":
      body = <Landing theme={theme} />;
      break;
    case "explore":
      body = <ExplorePage />;
      break;
    case "jobs":
      body = <JobsPage tab={route.tab} />;
      break;
    case "job-new":
      body = <NewJobPage />;
      break;
    case "job":
      body = <JobDetailPage id={route.id} />;
      break;
    case "login":
    case "signup":
      body = <AuthPage mode={route.page} />;
      break;
    case "card":
      body = <CardPage id={route.id} />;
      break;
    default:
      body = (
        <section className="ax-page-section">
          <div className="ax-container ax-narrow">
            <h1 className="ax-page-title">{t("missing.title")}</h1>
            <Link href="/" className="ax-btn ax-btn-secondary">{t("missing.home")}</Link>
          </div>
        </section>
      );
  }

  return (
    <div className="ax-page">
      <Header route={route} theme={theme} onToggleTheme={() => setTheme((x) => (x === "light" ? "dark" : "light"))} />
      <main>{body}</main>
      <footer className="ax-footer">
        <div className="ax-container ax-footer-inner">
          <span className="ax-wordmark">
            <AxpaceMark size={18} theme={theme} />
            <span>Axpace</span>
          </span>
          <div className="ax-footer-links">
            <Link href="/explore">{t("nav.explore")}</Link>
            <Link href="/jobs">{t("nav.jobs")}</Link>
            <Link href="/#security">{t("nav.security")}</Link>
            <Link href="/#waitlist">{t("footer.beta")}</Link>
          </div>
          <span className="ax-footer-copy">© 2026 Axpace</span>
        </div>
      </footer>
    </div>
  );
}

function Landing({ theme }: { theme: Theme }) {
  const t = useT();
  const [replayKey, setReplayKey] = useState(0);
  const reduceMotion = useReducedMotion();

  const reveal = reduceMotion
    ? {}
    : {
        initial: { opacity: 0, y: 18 },
        whileInView: { opacity: 1, y: 0 },
        viewport: { once: true, amount: 0.2 as const },
        transition: { duration: 0.45, ease: [0.25, 0.8, 0.25, 1] as const },
      };

  return (
    <>
      <section className="ax-hero">
        <div className="ax-container ax-hero-grid">
          <motion.div
            className="ax-hero-copy"
            initial={reduceMotion ? false : { opacity: 0, y: 14 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.48, ease: [0.25, 0.8, 0.25, 1] }}
          >
            <h1 className="ax-hero-title">{t("hero.title")}</h1>
            <p className="ax-hero-sub">{t("hero.sub")}</p>
            <div className="ax-hero-ctas">
              <a href="#waitlist" className="ax-btn ax-btn-primary">
                {t("hero.cta")}
                <ArrowRight size={15} strokeWidth={2} />
              </a>
              <Link href="/explore" className="ax-btn ax-btn-secondary">
                {t("hero.cta2")}
              </Link>
            </div>
          </motion.div>

          <motion.div
            className="ax-hero-stage-col"
            initial={reduceMotion ? false : { opacity: 0, y: 16 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.54, delay: 0.08, ease: [0.25, 0.8, 0.25, 1] }}
          >
            <div className="ax-stage-shell">
              <HeroScanDemo theme={theme} />
            </div>
          </motion.div>
        </div>
      </section>

      <StackLogos />

      <section id="cards" className="ax-section">
        <div className="ax-container">
          <motion.div className="ax-section-head" {...reveal}>
            <h2 className="ax-h2">{t("cards.title")}</h2>
            <p className="ax-lead">{t("cards.lead")}</p>
          </motion.div>

          <div className="ax-bento">
            <motion.article className="ax-tile ax-tile--span2" {...reveal}>
              <div className="ax-tile-head">
                <h3 className="ax-tile-title">{t("cards.t1.title")}</h3>
                <p className="ax-tile-desc">{t("cards.t1.desc")}</p>
              </div>
              <CardExplorer />
            </motion.article>

            <motion.article className="ax-tile ax-tile--tinted" {...reveal}>
              <div className="ax-stat-tile">
                <div>
                  <div className="ax-stat-lead">{t("cards.t2.lead")}</div>
                  <div className="ax-stat-big">0</div>
                </div>
                <div>
                  <h3 className="ax-tile-title">{t("cards.t2.title")}</h3>
                  <p className="ax-tile-desc">{t("cards.t2.desc")}</p>
                </div>
              </div>
            </motion.article>

            <motion.article className="ax-tile" {...reveal}>
              <div className="ax-tile-head">
                <h3 className="ax-tile-title">{t("cards.t3.title")}</h3>
                <p className="ax-tile-desc">{t("cards.t3.desc")}</p>
              </div>
              <VisibilityControl />
            </motion.article>

            <motion.article className="ax-tile ax-tile--span2 ax-tile--well" {...reveal}>
              <div className="ax-tile-head">
                <h3 className="ax-tile-title">{t("cards.t4.title")}</h3>
                <p className="ax-tile-desc">{t("cards.t4.desc")}</p>
              </div>
              <div className="ax-tile-body ax-tile-body--flush">
                <RedactionPipelineDemo theme={theme} />
              </div>
            </motion.article>
          </div>
        </div>
      </section>

      <section id="outsourcing" className="ax-phase2-section">
        <div className="ax-container">
          <motion.div className="ax-section-head" {...reveal}>
            <span className="ax-eyebrow">{t("jobs.eyebrow")}</span>
            <h2 className="ax-h2">{t("jobs.title")}</h2>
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
            {STEPS.map((n) => (
              <div key={n} className="ax-step-item">
                <span className="ax-step-num">0{n}</span>
                <h3 className="ax-step-title">{t(`step${n}.title` as MessageKey)}</h3>
                <p className="ax-step-desc">{t(`step${n}.desc` as MessageKey)}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      <section id="security" className="ax-security-section">
        <div className="ax-container">
          <motion.div className="ax-section-head" {...reveal}>
            <h2 className="ax-h2">{t("sec.title")}</h2>
            <p className="ax-lead">{t("sec.lead")}</p>
          </motion.div>

          <div className="ax-arch-grid">
            {(
              [
                ["worker", ShieldCheck, WORKER_ITEMS, ""],
                ["client", Lock, CLIENT_ITEMS, " ax-arch-col--right"],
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

      <section id="waitlist" className="ax-cta-section">
        <div className="ax-container">
          <motion.div className="ax-cta-band" {...reveal}>
            <div className="ax-cta-copy">
              <h2 className="ax-h2">{t("cta.title")}</h2>
              <p className="ax-lead">{t("cta.lead")}</p>
            </div>
            <WaitlistForm />
          </motion.div>
        </div>
      </section>
    </>
  );
}
