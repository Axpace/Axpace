import { useLocale } from "../i18n";
import { Check, Compass, Globe, LayoutGrid, ScanLine, ShieldCheck } from "lucide-react";
import { Bar, Button, Collapse, Roll, Spinner, Stage, Window, type Act, type Theme } from "../kit";
import { AxpaceMark } from "../components/AxpaceMark";
import "./hero-scan.css";

type Phase = "idle" | "scanning" | "redacted" | "ready" | "published";

type S = {
  phase: Phase;
  cardOpen: boolean;
  published: boolean;
};

const INITIAL: S = {
  phase: "idle",
  cardOpen: false,
  published: false,
};

const POSTER: S = {
  phase: "published",
  cardOpen: true,
  published: true,
};

const REST = { wide: { x: 460, y: 210 }, compact: { x: 250, y: 220 } };

const STATUS_LABEL: Record<Phase, string> = {
  idle: "Ready to scan",
  scanning: "Reading your setup",
  redacted: "3 secrets removed",
  ready: "A2UI card ready",
  published: "Live on Axpace",
};

async function script(a: Act<S>) {
  await a.wait(650);

  // Beat 1: Move to Scan button and trigger read-only scan
  await a.move({ at: "scan-btn", x: 0.84, y: 0.62 });
  await a.wait(220);
  await a.click();
  await a.set({ phase: "scanning" });
  await a.wait(950);

  // Beat 2: Local redaction finishes and A2UI Environment Card unfolds
  await a.set({ phase: "redacted" });
  await a.wait(700);
  await a.set({ phase: "ready", cardOpen: true });
  await a.wait(850);

  // Beat 3: Move to Publish button and lift the live A2UI satellite card
  await a.move({ at: "pub-btn", x: 0.84, y: 0.62 });
  await a.wait(240);
  await a.click();
  await a.set({ phase: "published", published: true });
  await a.move("rest");
  await a.wait(2600);

  // Clean reverse reset for seamless loop
  await a.set({ published: false });
  await a.wait(260);
  await a.set({ cardOpen: false, phase: "idle" });
  await a.wait(500);
}

const TX_EN = { idle: "Ready to scan", scanning: "Reading your setup", redacted: "3 secrets removed", ready: "Card ready", published: "Live on Axpace",
  setup: "My Setup", explore: "Explore", cards: "My Cards", scanning2: "Scanning", scan: "Scan", scanRo: "Read my setup", published2: "Published", publish: "Publish",
  title: "Full-Stack Rust & React", agent: "Agent", skills: "Skills", readOnly: "read only", badge: "Card" };
const TX_KO: typeof TX_EN = { idle: "스캔 준비됨", scanning: "로컬 설정 읽는 중", redacted: "비밀값 3개 제거", ready: "카드 완성", published: "Axpace에 공개됨",
  setup: "내 환경", explore: "탐색", cards: "내 카드", scanning2: "읽는 중", scan: "읽기", scanRo: "내 환경 읽기", published2: "올림", publish: "올리기",
  title: "Rust·React 풀스택 환경", agent: "에이전트", skills: "스킬", readOnly: "읽기만", badge: "카드" };

export function HeroScanDemo({ theme }: { theme: Theme }) {
  const tx = useLocale().locale === "ko" ? TX_KO : TX_EN;
  return (
    <Stage<S>
      width={720}
      height={390}
      compact={{ below: 600, width: 358, height: 400 }}
      theme={theme}
      initial={INITIAL}
      poster={POSTER}
      script={script}
      cursor={{ at: REST }}
      className="hs"
    >
      {(s, _rect, layout) => {
        const compact = layout === "compact";
        const isScanning = s.phase === "scanning";
        const canPublish = s.phase === "ready" || s.phase === "published";

        const sidebar = compact ? undefined : (
          <div className="hs-side">
            <div className="hs-brand">
              <AxpaceMark size={15} variant="line" theme={theme} />
              <span>Axpace</span>
            </div>
            <div className="hs-nav">
              <div className="hs-nav-row" data-on="">
                <ScanLine size={13} strokeWidth={1.9} />
                <span>{tx.setup}</span>
              </div>
              <div className="hs-nav-row">
                <Compass size={13} strokeWidth={1.9} />
                <span>{tx.explore}</span>
              </div>
              <div className="hs-nav-row">
                <LayoutGrid size={13} strokeWidth={1.9} />
                <span>{tx.cards}</span>
              </div>
            </div>
            <div className="hs-side-fill">
              <Bar w={84} h={6} tone={2} />
              <Bar w={62} h={5} tone={1} />
            </div>
          </div>
        );

        return (
          <>
            <Window
              className="hs-win"
              title={tx.setup}
              sidebar={sidebar}
              sidebarWidth={154}
              toolbar={
                <div className="hs-toolbar">
                  <Button
                    data-target="scan-btn"
                    variant={canPublish ? "secondary" : "primary"}
                    size="small"
                    icon={isScanning ? <Spinner size={11} /> : <ScanLine size={11} strokeWidth={2} />}
                  >
                    {isScanning ? tx.scanning2 : compact ? tx.scan : tx.scanRo}
                  </Button>
                  <Button
                    data-target="pub-btn"
                    variant={s.published ? "secondary" : "primary"}
                    size="small"
                    className={canPublish ? "hs-pub" : "hs-pub hs-pub--muted"}
                    icon={s.published ? <Check size={11} strokeWidth={2.4} /> : undefined}
                  >
                    {s.published ? tx.published2 : tx.publish}
                  </Button>
                </div>
              }
            >
              <div className="hs-body">
                <div className="hs-status-row">
                  <span className="hs-status-pill" data-tone={s.phase}>
                    <ShieldCheck size={12} strokeWidth={2} />
                    <Roll variant="fade">{tx[s.phase]}</Roll>
                  </span>
                  <span className="hs-sandbox-note">{tx.readOnly}</span>
                </div>

                <div className="hs-detected">
                  <div className="hs-cli-chip" data-active={s.phase !== "idle" || undefined}>
                    <span className="hs-cli-name">Claude Code</span>
                    <span className="hs-cli-ver">2.1.332</span>
                  </div>
                  <div className="hs-cli-chip">
                    <span className="hs-cli-name">Codex CLI</span>
                    <span className="hs-cli-ver">0.172.0</span>
                  </div>
                  <div className="hs-cli-chip">
                    <span className="hs-cli-name">Herdr</span>
                    <span className="hs-cli-ver">ADE</span>
                  </div>
                </div>

                <Collapse open={s.cardOpen}>
                  <div className="hs-card">
                    <div className="hs-card-head">
                      <div>
                        <div className="hs-card-title">{tx.title}</div>
                        <div className="hs-card-sub">macOS 15 arm64 · zsh · Ghostty</div>
                      </div>
                      <span className="hs-a2-badge">{tx.badge}</span>
                    </div>

                    <div className="hs-stats">
                      <div>
                        <div className="hs-stat-v">Claude Code</div>
                        <div className="hs-stat-k">{tx.agent}</div>
                      </div>
                      <div>
                        <div className="hs-stat-v">Herdr</div>
                        <div className="hs-stat-k">ADE</div>
                      </div>
                      <div>
                        <div className="hs-stat-v">14</div>
                        <div className="hs-stat-k">{tx.skills}</div>
                      </div>
                      <div>
                        <div className="hs-stat-v">6</div>
                        <div className="hs-stat-k">MCP</div>
                      </div>
                    </div>

                    <div className="hs-chips">
                      <span className="hs-chip hs-chip--accent">supabase-mcp</span>
                      <span className="hs-chip">github-mcp</span>
                      <span className="hs-chip">playwright</span>
                      <span className="hs-chip">axpace-env-scan</span>
                    </div>
                  </div>
                </Collapse>

                <div className="hs-filler-list" data-crop>
                  <div className="hs-filler-row">
                    <Bar w={92} h={7} tone={3} />
                    <Bar w={48} h={6} tone={2} />
                  </div>
                  <div className="hs-filler-row">
                    <Bar w={118} h={7} tone={2} />
                    <Bar w={36} h={6} tone={1} />
                  </div>
                  <div className="hs-filler-row">
                    <Bar w={76} h={7} tone={2} />
                    <Bar w={52} h={6} tone={1} />
                  </div>
                </div>
              </div>
            </Window>

            {/* Straddling Satellite: published public A2UI share receipt */}
            <div className="hs-sat" data-show={s.published || undefined}>
              <div className="hs-sat-top">
                <span className="hs-sat-vis">
                  <Globe size={11} strokeWidth={2.1} />
                  Public card
                </span>
                <span className="hs-sat-id">axpace.app/c/k9f2x</span>
              </div>
              <div className="hs-sat-title">{tx.title}</div>
              <div className="hs-sat-row">
                <span>14 installable skills</span>
                <span className="hs-sat-ok">0 secrets</span>
              </div>
            </div>
          </>
        );
      }}
    </Stage>
  );
}
