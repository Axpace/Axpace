import { Fragment, useMemo, useState } from "react";
import { Check, Copy, HelpCircle, Package, Puzzle } from "lucide-react";
import type { Profile } from "../lib/profile";
import { buildInstallPlan, defaultTargets, SKILL_AGENTS, type SkillAgentId } from "../lib/install";

/** 명령을 단어 단위로만 줄바꿈해 보여준다 (`--skill` 같은 토큰이 쪼개지지 않게). */
function Cmd({ text }: { text: string }) {
  return (
    <pre>
      {text.split("\n").map((line, li) => (
        <span key={li} className="cmd-line">
          {line.split(" ").map((tok, i) => (
            <Fragment key={i}>
              <span className="tok">{tok}</span>{" "}
            </Fragment>
          ))}
        </span>
      ))}
    </pre>
  );
}

function CopyButton({ text, label = "복사" }: { text: string; label?: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      className="copy-btn"
      onClick={async () => {
        await navigator.clipboard.writeText(text);
        setDone(true);
        setTimeout(() => setDone(false), 1400);
      }}
    >
      {done ? <Check size={13} strokeWidth={2.2} aria-hidden /> : <Copy size={13} strokeWidth={2} aria-hidden />}
      {done ? "복사됨" : label}
    </button>
  );
}

/** 받는 사람이 보는 설치 안내: 대상 에이전트를 고르면 실행할 명령이 바뀐다. */
export function InstallPanel({ profile, myAgents }: { profile: Profile; myAgents?: string[] }) {
  const [targets, setTargets] = useState<SkillAgentId[]>(() => defaultTargets(myAgents ?? profile.agents.map((a) => a.name)));
  const plan = useMemo(() => buildInstallPlan(profile, targets), [profile, targets]);
  const all = plan.skillCommands.map((c) => c.command).join("\n");

  const toggle = (id: SkillAgentId) =>
    setTargets((t) => (t.includes(id) ? (t.length > 1 ? t.filter((x) => x !== id) : t) : [...t, id]));

  return (
    <div className="install">
      <div className="install-head">
        <div>
          <div className="install-title">스킬 설치</div>
          <p className="install-lede">
            {profile.skills.length}개 중 <b>{plan.installable}개</b>를 아래 명령으로 설치할 수 있습니다. 명령은 실행 전에 직접 확인하세요.
          </p>
        </div>
      </div>

      <div className="install-targets" role="group" aria-label="설치할 에이전트">
        <span className="install-k">설치할 에이전트</span>
        {SKILL_AGENTS.map((a) => (
          <button key={a.id} className={targets.includes(a.id) ? "pick on" : "pick"} onClick={() => toggle(a.id)} aria-pressed={targets.includes(a.id)}>
            {targets.includes(a.id) && <Check size={12} strokeWidth={2.4} aria-hidden />}
            {a.name}
          </button>
        ))}
      </div>

      {plan.skillCommands.length > 0 && (
        <section className="install-block">
          <header>
            <Package size={15} strokeWidth={1.9} aria-hidden />
            <span>npx skills</span>
            <em>{plan.skillCommands.length}개 저장소</em>
            <CopyButton text={all} label="전체 복사" />
          </header>
          <ul className="cmd-list">
            {plan.skillCommands.map((c) => (
              <li key={c.repo} className="cmd">
                <div className="cmd-meta">
                  <span className="cmd-repo">{c.repo}</span>
                  <span className="cmd-count">{c.skills.length}개</span>
                  <CopyButton text={c.command} />
                </div>
                <Cmd text={c.command} />
              </li>
            ))}
          </ul>
        </section>
      )}

      {plan.pluginCommands.length > 0 && (
        <section className="install-block">
          <header>
            <Puzzle size={15} strokeWidth={1.9} aria-hidden />
            <span>Claude Code 플러그인</span>
            <em>Claude Code 안에서 입력</em>
          </header>
          <ul className="cmd-list">
            {plan.pluginCommands.map((c) => (
              <li key={c.id} className="cmd">
                <div className="cmd-meta">
                  <span className="cmd-repo">{c.id}</span>
                  <CopyButton text={c.commands.join("\n")} />
                </div>
                <Cmd text={c.commands.join("\n")} />
              </li>
            ))}
          </ul>
        </section>
      )}

      {plan.unresolved.length > 0 && (
        <section className="install-block muted-block">
          <header>
            <HelpCircle size={15} strokeWidth={1.9} aria-hidden />
            <span>출처가 확인되지 않은 스킬</span>
            <em>{plan.unresolved.length}개</em>
          </header>
          <p className="install-note">직접 만들었거나 다른 도구가 넣은 스킬입니다. 자동으로 설치하지 않습니다.</p>
          <div className="unresolved">
            {plan.unresolved.map((u) => (
              <span key={u.name} className="a2-chip" title={u.note}>
                {u.name}
              </span>
            ))}
          </div>
        </section>
      )}

      {profile.skills.length === 0 && <p className="install-note">이 카드에는 스킬이 없습니다.</p>}
    </div>
  );
}
