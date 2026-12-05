import { Shield, Terminal } from "lucide-react";
import { Bar, Check, Connector, Count, Roll, Stage, Window, type Act, type Theme } from "../kit";
import "./outsourcing-flow.css";

type S = {
  step: number;
};

const START: S = { step: 1 };
const POSTER: S = { step: 7 };

const RUN_STEPS = [
  { label: "Clone repo into ~/Axpace/jobs/408", detail: "1.2s" },
  { label: "Run Claude Code in the sandboxed folder", detail: "11 files" },
  { label: "Run acceptance tests (vitest run)", detail: "42/42" },
  { label: "Scan patch for secrets before upload", detail: "0 found" },
];

async function script(a: Act<S>) {
  await a.wait(260);
  a.put({ step: 1 }); // Brief arrives centered
  await a.wait(900);
  a.put({ step: 2 }); // Brief slides left, sandbox window arrives on right
  await a.wait(850);
  a.put({ step: 3 }); // Connector draws from brief to sandbox
  await a.wait(750);
  a.put({ step: 4 }); // Step 1 & 2 complete
  await a.wait(850);
  a.put({ step: 5 }); // Step 3 & 4 complete
  await a.wait(800);
  a.put({ step: 6 }); // Patch delivered
  await a.wait(750);
  a.put({ step: 7 }); // Client approves the delivery
}

const usd = (n: number) => `$${Math.round(n).toLocaleString("en-US")}`;

export function OutsourcingFlowDemo({ theme, replayKey }: { theme: Theme; replayKey: number }) {
  return (
    <Stage<S>
      key={replayKey}
      width={960}
      height={410}
      compact={{ below: 720, width: 358, height: 590 }}
      theme={theme}
      initial={START}
      poster={POSTER}
      play="once"
      script={script}
      className="of"
    >
      {(s, _rect, layout) => {
        const compact = layout === "compact";

        const statusText =
          s.step >= 7 ? "Approved" : s.step >= 6 ? "Delivered" : s.step >= 4 ? "Running" : "Assigned";
        const statusTone = s.step >= 7 ? "ok" : s.step >= 4 ? "run" : "idle";

        return (
          <>
            {/* Left panel: Client Brief */}
            <section
              className="of-brief"
              data-target="brief"
              data-in={s.step >= 1 || undefined}
              data-aside={s.step >= 2 || undefined}
            >
              <div className="of-brief-top">
                <span className="of-brief-kind">Client Brief</span>
                <span className="of-brief-budget">$320 budget</span>
              </div>
              <div className="of-brief-title">Migrate Express routes to Zod v4</div>
              <div className="of-brief-meta">Repo task · acceptance: all tests pass</div>

              <div className="of-brief-reqs">
                <span className="of-req-chip of-req-chip--match">Claude Code</span>
                <span className="of-req-chip">TypeScript</span>
                <span className="of-req-chip">Vitest</span>
              </div>

              <div className="of-brief-footer">
                <span className="of-brief-k">Card match</span>
                <span className="of-brief-match">
                  <Roll variant="fade">{s.step >= 2 ? "98% capability fit" : "Matching cards"}</Roll>
                </span>
              </div>

              <div className="of-brief-fill">
                <Bar w={132} h={5} tone={2} />
                <Bar w={96} h={5} tone={1} />
              </div>
            </section>

            {/* Right window: Isolated Worker Sandbox */}
            <Window
              className="of-sandbox"
              data-target="sandbox"
              data-in={s.step >= 2 || undefined}
              title="Job #408 · Isolated Workspace"
              toolbar={
                <span className="of-status-pill" data-tone={statusTone}>
                  <Roll variant="fade">{statusText}</Roll>
                </span>
              }
            >
              <div className="of-win-body">
                <div className="of-guard-bar">
                  <span className="of-guard-chip">
                    <Shield size={11} strokeWidth={2.1} />
                    workspace-write
                  </span>
                  <span className="of-guard-chip">net: github.com only</span>
                  <span className="of-guard-chip">personal MCP: off</span>
                </div>

                <div className="of-log">
                  {RUN_STEPS.map((item, i) => {
                    const threshold = i < 2 ? 4 : 5;
                    const done = s.step >= threshold;
                    const active = s.step === threshold - 1;
                    return (
                      <div
                        key={item.label}
                        className="of-log-row"
                        data-done={done || undefined}
                        style={{ transitionDelay: `${(i % 2) * 90}ms` }}
                      >
                        <span className="of-log-left">
                          <Check on={done} pending={active} size={13} />
                          <span className="of-log-label">{item.label}</span>
                        </span>
                        <span className="of-log-detail">{done ? item.detail : "Pending"}</span>
                      </div>
                    );
                  })}
                </div>

                <div className="of-settle">
                  <div className="of-settle-left">
                    <span className="of-settle-k">
                      <Terminal size={12} strokeWidth={2} />
                      Report, log &amp; patch
                    </span>
                    <span className="of-settle-sub">
                      <Roll variant="fade">
                        {s.step >= 7
                          ? "Approved by client"
                          : s.step >= 6
                            ? "Waiting for client approval"
                            : "Running in the worker's sandbox"}
                      </Roll>
                    </span>
                  </div>
                  <div className="of-settle-amount" data-paid={undefined}>
                    <Count value={320} duration={950} format={usd} />
                  </div>
                </div>
              </div>
            </Window>

            <Connector
              show={s.step >= 3}
              from={compact ? { x: 179, y: 232 } : { x: 342, y: 176 }}
              to={compact ? { x: 179, y: 252 } : { x: 390, y: 176 }}
              route="straight"
            />
          </>
        );
      }}
    </Stage>
  );
}
