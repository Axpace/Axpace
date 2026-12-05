import { useLocale } from "../i18n";
import { Lock, ShieldCheck } from "lucide-react";
import { Check, Connector, Roll, Stage, type Act, type Theme } from "../kit";
import "./redaction-pipeline.css";

type S = {
  step: number;
};

const START: S = { step: 1 };
const POSTER: S = { step: 4 };

const SCAN_ITEMS = [
  { path: "~/.claude/settings.json", kind: "read", result: "Parsed" },
  { path: "~/.ssh/id_ed25519", kind: "blocked", result: "Blocked" },
  { path: ".env · API_KEY", kind: "redacted", result: "Stripped" },
];

const CATALOG_NODES = [
  { tag: "EnvCard", note: "Plain text root" },
  { tag: "SkillGroup", note: "Installable sources" },
  { tag: "Chip", note: "No HTML or links" },
];

async function script(a: Act<S>) {
  await a.wait(280);
  a.put({ step: 1 });
  await a.wait(850);
  a.put({ step: 2 });
  await a.wait(850);
  a.put({ step: 3 });
  await a.wait(700);
  a.put({ step: 4 });
}

const TX_EN = { results: ["Parsed", "Blocked", "Stripped"], notes: ["Plain text root", "Installable sources", "No HTML or links"], title: "Local read-only scan", scanning: "Scanning" };
const TX_KO: typeof TX_EN = { results: ["읽음", "차단", "제거"], notes: ["일반 텍스트만", "설치 가능한 출처", "HTML·링크 없음"], title: "로컬 읽기 전용 스캔", scanning: "읽는 중" };

export function RedactionPipelineDemo({ theme }: { theme: Theme }) {
  const tx = useLocale().locale === "ko" ? TX_KO : TX_EN;
  return (
    <Stage<S>
      width={720}
      height={240}
      compact={{ below: 560, width: 358, height: 380 }}
      theme={theme}
      initial={START}
      poster={POSTER}
      play="once"
      script={script}
      className="rp"
    >
      {(s, _rect, layout) => {
        const compact = layout === "compact";

        return (
          <>
            <div className="rp-card rp-card--src" data-target="src-card" data-in={s.step >= 1 || undefined}>
              <div className="rp-head">
                <span className="rp-title">{tx.title}</span>
                <span className="rp-mono-tag">Read / Glob / Grep</span>
              </div>
              <div className="rp-list">
                {SCAN_ITEMS.map((item, i) => {
                  const done = s.step >= 2;
                  return (
                    <div
                      key={item.path}
                      className="rp-row"
                      data-kind={done ? item.kind : "pending"}
                      style={{ transitionDelay: `${i * 70}ms` }}
                    >
                      <span className="rp-path">{item.path}</span>
                      <span className="rp-badge" data-kind={done ? item.kind : "pending"}>
                        <Roll variant="fade" delay={i * 60}>
                          {done ? tx.results[SCAN_ITEMS.indexOf(item)] : tx.scanning}
                        </Roll>
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>

            <div className="rp-card rp-card--dst" data-target="dst-card" data-in={s.step >= 3 || undefined}>
              <div className="rp-head">
                <span className="rp-title">
                  <ShieldCheck size={13} strokeWidth={2.1} />
                  A2UI v1.0 Catalog
                </span>
                <span className="rp-mono-tag">
                  <Lock size={10} strokeWidth={2.2} />
                  Fixed schema
                </span>
              </div>
              <div className="rp-list">
                {CATALOG_NODES.map((node, i) => (
                  <div key={node.tag} className="rp-row rp-row--node" data-in={s.step >= 4 || undefined} style={{ transitionDelay: `${i * 75}ms` }}>
                    <span className="rp-node-left">
                      <Check on={s.step >= 4} pending={s.step === 3} size={12} />
                      <span className="rp-node-tag">{node.tag}</span>
                    </span>
                    <span className="rp-node-note">{tx.notes[CATALOG_NODES.indexOf(node)]}</span>
                  </div>
                ))}
              </div>
            </div>

            <Connector
              show={s.step >= 3}
              from={compact ? { x: 179, y: 184 } : { x: 336, y: 112 }}
              to={compact ? { x: 179, y: 200 } : { x: 384, y: 112 }}
              route="straight"
            />
          </>
        );
      }}
    </Stage>
  );
}
