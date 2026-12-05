import { useEffect, useState } from "react";
import { motion, useReducedMotion } from "motion/react";
import { ArrowRight, Lock, Moon, RotateCcw, ShieldCheck, Sun } from "lucide-react";
import type { Theme } from "./kit";
import { HeroScanDemo } from "./demos/HeroScanDemo";
import { RedactionPipelineDemo } from "./demos/RedactionPipelineDemo";
import { OutsourcingFlowDemo } from "./demos/OutsourcingFlowDemo";
import { StackLogos } from "./components/StackLogos";
import { CardExplorer } from "./components/CardExplorer";
import { VisibilityControl } from "./components/VisibilityControl";
import { WaitlistForm } from "./components/WaitlistForm";

const PHASE2_STEPS = [
  {
    num: "01",
    title: "Post brief",
    desc: "Clients define inputs, acceptance checks, budget, and deadline.",
  },
  {
    num: "02",
    title: "Match by card",
    desc: "Briefs that fit your card's tags and skills rise to the top. Offer with your card attached.",
  },
  {
    num: "03",
    title: "Isolated run",
    desc: "Claude Code or Codex works in a fresh job folder, sandboxed or inside a Docker container. You pick.",
  },
  {
    num: "04",
    title: "Delivery",
    desc: "A git patch or output files, the agent's report and its command log, scanned for secrets first.",
  },
  {
    num: "05",
    title: "Review",
    desc: "Clients check against the acceptance criteria, then approve or ask for changes. Payments come later.",
  },
];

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
  const [replayKey, setReplayKey] = useState(0);
  const reduceMotion = useReducedMotion();

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    window.localStorage.setItem("axpace-theme", theme);
  }, [theme]);

  const toggleTheme = () => setTheme((t) => (t === "light" ? "dark" : "light"));

  const reveal = reduceMotion
    ? {}
    : {
        initial: { opacity: 0, y: 18 },
        whileInView: { opacity: 1, y: 0 },
        viewport: { once: true, amount: 0.2 as const },
        transition: { duration: 0.45, ease: [0.25, 0.8, 0.25, 1] as const },
      };

  return (
    <div className="ax-page">
      {/* Single-line Navigation */}
      <header className="ax-nav-wrap">
        <div className="ax-container ax-nav">
          <a href="#" className="ax-wordmark">
            Axpace
          </a>

          <nav className="ax-nav-links" aria-label="Primary navigation">
            <a href="#cards" className="ax-nav-link">
              Environment Cards
            </a>
            <a href="#outsourcing" className="ax-nav-link">
              AI Outsourcing
            </a>
            <a href="#security" className="ax-nav-link">
              Security
            </a>
          </nav>

          <div className="ax-nav-actions">
            <button
              type="button"
              className="ax-icon-btn"
              onClick={toggleTheme}
              aria-label={theme === "light" ? "Switch to dark mode" : "Switch to light mode"}
            >
              {theme === "light" ? <Moon size={16} strokeWidth={1.9} /> : <Sun size={16} strokeWidth={1.9} />}
            </button>
            <a href="#waitlist" className="ax-btn ax-btn-primary ax-btn-sm">
              Get beta access
            </a>
          </div>
        </div>
      </header>

      <main>
        {/* Section 1: Asymmetric Split Hero */}
        <section className="ax-hero">
          <div className="ax-container ax-hero-grid">
            <motion.div
              className="ax-hero-copy"
              initial={reduceMotion ? false : { opacity: 0, y: 14 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.48, ease: [0.25, 0.8, 0.25, 1] }}
            >
              <h1 className="ax-hero-title">Your AI setup, turned into work.</h1>
              <p className="ax-hero-sub">
                Your local agent reads your agents, ADEs, skills, and MCP servers into a card. Anyone can set it up with one prompt, and your stack can take on work.
              </p>
              <div className="ax-hero-ctas">
                <a href="#waitlist" className="ax-btn ax-btn-primary">
                  Get beta access
                  <ArrowRight size={15} strokeWidth={2} />
                </a>
                <a href="#cards" className="ax-btn ax-btn-secondary">
                  See how cards work
                </a>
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

        {/* Section 2: Compatible Local Stack Logo Wall (Under Hero, Logos Only) */}
        <StackLogos />

        {/* Section 3: Phase 1: Verifiable Environment Cards (4-cell Asymmetric Bento) */}
        <section id="cards" className="ax-section">
          <div className="ax-container">
            <motion.div className="ax-section-head" {...reveal}>
              <h2 className="ax-h2">Cards from your real setup.</h2>
              <p className="ax-lead">
                Axpace checks installed tools itself and lets your own agent read configs in read-only mode. Secrets are stripped on your machine, and the app draws the card from a fixed A2UI catalog.
              </p>
            </motion.div>

            <div className="ax-bento">
              {/* Tile 1 (Span 2): Live interactive A2UI Card + Install Explorer */}
              <motion.article className="ax-tile ax-tile--span2" {...reveal}>
                <div className="ax-tile-head">
                  <h3 className="ax-tile-title">Inspect the stack, set it up with one prompt</h3>
                  <p className="ax-tile-desc">
                    Cards list agents, ADEs like Herdr, MCP servers, and skills with confirmed sources. Copy the setup prompt and your own agent installs what you approve.
                  </p>
                </div>
                <CardExplorer />
              </motion.article>

              {/* Tile 2 (Span 1): Calm Stat Tile */}
              <motion.article className="ax-tile ax-tile--tinted" {...reveal}>
                <div className="ax-stat-tile">
                  <div>
                    <div className="ax-stat-lead">Local-first redaction</div>
                    <div className="ax-stat-big">0</div>
                  </div>
                  <div>
                    <h3 className="ax-tile-title">Secrets leave your disk</h3>
                    <p className="ax-tile-desc">
                      SSH keys and .env files are never read, and tokens, emails, and home paths are scrubbed before anything is uploaded.
                    </p>
                  </div>
                </div>
              </motion.article>

              {/* Tile 3 (Span 1): Interactive Visibility Control Crop */}
              <motion.article className="ax-tile" {...reveal}>
                <div className="ax-tile-head">
                  <h3 className="ax-tile-title">Granular sharing scope</h3>
                  <p className="ax-tile-desc">
                    Publish to Explore, share by card ID only, or keep it private. Bundled files follow the same setting.
                  </p>
                </div>
                <VisibilityControl />
              </motion.article>

              {/* Tile 4 (Span 2): Stageshow Read-Only & Fixed A2UI Catalog Choreography */}
              <motion.article className="ax-tile ax-tile--span2 ax-tile--well" {...reveal}>
                <div className="ax-tile-head">
                  <h3 className="ax-tile-title">Fixed A2UI v1.0 catalog</h3>
                  <p className="ax-tile-desc">
                    Your agent returns JSON that must match a fixed schema. The app draws the card itself, so no arbitrary UI or links can slip in.
                  </p>
                </div>
                <div className="ax-tile-body ax-tile-body--flush">
                  <RedactionPipelineDemo theme={theme} />
                </div>
              </motion.article>
            </div>
          </div>
        </section>

        {/* Section 4: Phase 2: AI Outsourcing Flow (Full-Width Stageshow Choreography) */}
        <section id="outsourcing" className="ax-phase2-section">
          <div className="ax-container">
            <motion.div className="ax-section-head" {...reveal}>
              <span className="ax-eyebrow">AI outsourcing · Early access</span>
              <h2 className="ax-h2">Put your AI environment to work.</h2>
              <p className="ax-lead">
                Post a repo or file task, or pick up one that fits your card. Work runs on the worker's machine in an isolated job folder and comes back as a patch or files for review. Budgets are shown now; payments come later.
              </p>
            </motion.div>

            <motion.div {...reveal}>
              <div className="ax-stage-shell">
                <OutsourcingFlowDemo theme={theme} replayKey={replayKey} />
              </div>
              <div className="ax-stage-toolbar">
                <span className="ax-stage-caption">
                  Illustration of a repo task from brief to approval
                </span>
                <button
                  type="button"
                  className="ax-btn ax-btn-ghost"
                  onClick={() => setReplayKey((k) => k + 1)}
                >
                  <RotateCcw size={13} strokeWidth={2} />
                  Replay flow
                </button>
              </div>
            </motion.div>

            <div className="ax-steps-strip">
              {PHASE2_STEPS.map((step) => (
                <div key={step.num} className="ax-step-item">
                  <span className="ax-step-num">{step.num}</span>
                  <h3 className="ax-step-title">{step.title}</h3>
                  <p className="ax-step-desc">{step.desc}</p>
                </div>
              ))}
            </div>
          </div>
        </section>

        {/* Section 5: Dual-Sided Security Architecture (Clean 2-Column Hairline Split) */}
        <section id="security" className="ax-security-section">
          <div className="ax-container">
            <motion.div className="ax-section-head" {...reveal}>
              <h2 className="ax-h2">Built for untrusted input from day one.</h2>
              <p className="ax-lead">
                Outsourcing with local AI only works when worker machines stay untouched and client code stays accountable.
              </p>
            </motion.div>

            <div className="ax-arch-grid">
              <motion.div className="ax-arch-col" {...reveal}>
                <div className="ax-arch-head">
                  <ShieldCheck size={20} strokeWidth={2} />
                  <h3 className="ax-arch-title">Protecting the worker&apos;s machine</h3>
                </div>
                <ul className="ax-arch-list">
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Fresh isolated workspace per job</span>
                    <p className="ax-arch-item-desc">
                      Each job gets its own folder under <code className="ax-inline-code">~/Axpace/jobs</code>. Claude Code runs in its OS sandbox with no writes outside the folder and no reads of SSH keys, cloud credentials, or app data. Codex runs with{" "}
                      <code className="ax-inline-code">--sandbox workspace-write</code>. Or choose a Docker container that sees only the job folder.
                    </p>
                  </li>
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Restricted network</span>
                    <p className="ax-arch-item-desc">
                      In the Claude Code sandbox, commands can reach only package registries and GitHub. Codex's workspace sandbox has no network at all.
                    </p>
                  </li>
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Your MCP servers, skills, and hooks stay off</span>
                    <p className="ax-arch-item-desc">
                      Jobs run without your personal MCP servers, skills, plugins, or hooks, and settings files inside the client's repo are ignored.
                    </p>
                  </li>
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Secret scan before delivery</span>
                    <p className="ax-arch-item-desc">
                      Only the job folder's patch or output files can be delivered. If anything looks like a key or token, delivery stops until you check it.
                    </p>
                  </li>
                </ul>
              </motion.div>

              <motion.div className="ax-arch-col ax-arch-col--right" {...reveal}>
                <div className="ax-arch-head">
                  <Lock size={20} strokeWidth={2} />
                  <h3 className="ax-arch-title">Protecting the client&apos;s codebase</h3>
                </div>
                <ul className="ax-arch-list">
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Inputs only for the assigned worker</span>
                    <p className="ax-arch-item-desc">
                      Anyone signed in can read an open brief, but attached files are readable only by you and the worker you assign.
                    </p>
                  </li>
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">No write access required</span>
                    <p className="ax-arch-item-desc">
                      Work comes back as a patch you apply with <code className="ax-inline-code">git am</code>. Pushing a branch is optional and uses the worker's own access.
                    </p>
                  </li>
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Report and log with every delivery</span>
                    <p className="ax-arch-item-desc">
                      Each delivery includes the changed files, the agent's report, and the commands it ran, so you can see how the work was done.
                    </p>
                  </li>
                  <li className="ax-arch-item">
                    <span className="ax-arch-item-title">Approve or ask for changes</span>
                    <p className="ax-arch-item-desc">
                      Review the delivery against your acceptance criteria, then approve it or send it back with notes, up to five rounds.
                    </p>
                  </li>
                </ul>
              </motion.div>
            </div>
          </div>
        </section>

        {/* Section 6: Closing Waitlist & Download Band */}
        <section id="waitlist" className="ax-cta-section">
          <div className="ax-container">
            <motion.div className="ax-cta-band" {...reveal}>
              <div className="ax-cta-copy">
                <h2 className="ax-h2">Join the beta.</h2>
                <p className="ax-lead">
                  The macOS app is in private beta. Leave your email and we will send you a build to make your card and try AI outsourcing.
                </p>
              </div>

              <WaitlistForm />
            </motion.div>
          </div>
        </section>
      </main>

      {/* Minimal Footer */}
      <footer className="ax-footer">
        <div className="ax-container ax-footer-inner">
          <span className="ax-wordmark">Axpace</span>
          <div className="ax-footer-links">
            <a href="#cards">Environment Cards</a>
            <a href="#outsourcing">AI Outsourcing</a>
            <a href="#security">Security</a>
            <a href="#waitlist">Beta</a>
          </div>
          <span className="ax-footer-copy">© 2026 Axpace</span>
        </div>
      </footer>

    </div>
  );
}
