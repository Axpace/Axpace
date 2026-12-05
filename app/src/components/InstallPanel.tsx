import { useMemo, useState } from "react";
import { Check, ClipboardCopy, FileText } from "lucide-react";
import type { Profile } from "../lib/profile";
import { buildInstallPlan, defaultTargets, SKILL_AGENTS, type SkillAgentId } from "../lib/install";
import { buildSetupPrompt, DEFAULT_INCLUDE, isBundledMcp, type BundleSummary, type PromptLang, type SetupOptions } from "../lib/setupPrompt";
import { Button } from "./ui";

type IncludeKey = keyof SetupOptions["include"];

const UI = {
  ko: {
    title: "세팅 프롬프트",
    lede: "복사해서 내 컴퓨터의 Claude Code나 Codex에 붙여넣으세요. 에이전트가 지금 환경을 확인하고 계획을 보여준 뒤, 승인한 것만 설치합니다.",
    targets: "세팅할 에이전트", parts: "프롬프트에 넣을 항목",
    ade: "ADE", skills: "스킬", mcp: "MCP", hooks: "훅", workflow: "작업 방식",
    none: "없음", repo: "저장소", files: "파일", count: (n: number) => `${n}개`, hooksDetail: (n: number) => `${n}개 에이전트 · 코드 실행`,
    lines: (n: number, kb: string) => `${n}줄 · ${kb}KB`, later: "카드를 올리면 파일 다운로드 명령이 채워집니다",
    copy: "프롬프트 복사", copied: "복사됨",
  },
  en: {
    title: "Setup prompt",
    lede: "Copy it into Claude Code or Codex on your computer. Your agent checks your current setup, shows a plan, and installs only what you approve.",
    targets: "Agents to set up", parts: "What to include",
    ade: "ADE", skills: "Skills", mcp: "MCP", hooks: "Hooks", workflow: "How they work",
    none: "None", repo: "repos", files: "files", count: (n: number) => `${n}`, hooksDetail: (n: number) => `${n} agents · runs code`,
    lines: (n: number, kb: string) => `${n} lines · ${kb} KB`, later: "Download commands appear once the card is published",
    copy: "Copy prompt", copied: "Copied",
  },
};

/**
 * 받는 사람이 보는 "세팅 프롬프트".
 * 자기 로컬 에이전트에 붙여넣으면, 에이전트가 계획을 보여주고 승인받은 뒤 환경을 맞춘다.
 */
export function InstallPanel({
  profile,
  author,
  cardId,
  bundle,
  api,
  myAgents,
  preview,
  lang = "ko",
}: {
  lang?: PromptLang;
  profile: Profile;
  author?: string;
  cardId?: string;
  bundle?: BundleSummary | null;
  api?: { url: string; key: string };
  myAgents?: string[];
  /** 보내는 사람이 올리기 전에 미리 보는 중 */
  preview?: boolean;
}) {
  const [targets, setTargets] = useState<SkillAgentId[]>(() => defaultTargets(myAgents ?? profile.agents.map((a) => a.name)));
  const [include, setInclude] = useState(DEFAULT_INCLUDE);
  const [copied, setCopied] = useState(false);
  const u = UI[lang];

  const prompt = useMemo(
    () => buildSetupPrompt({ profile, author, cardId, bundle, api }, { targets, include }, lang),
    [profile, author, cardId, bundle, api, targets, include, lang],
  );

  const plan = useMemo(() => buildInstallPlan(profile, targets), [profile, targets]);
  const fileSkills = new Set((bundle?.files ?? []).filter((f) => f.path.startsWith("skills/")).map((f) => f.path.split("/")[1])).size;
  const mcp = (bundle?.mcp ?? []).filter((m) => !isBundledMcp(m)).length || profile.mcpServers.length;
  const hooks = bundle?.hooks.length ?? 0;

  const parts: { key: IncludeKey; label: string; detail: string; disabled?: boolean }[] = [
    { key: "ade", label: u.ade, detail: profile.ade.map((a) => a.name).join(", ") || u.none, disabled: !profile.ade.length },
    {
      key: "skills",
      label: u.skills,
      detail: `${u.repo} ${plan.installable}${fileSkills ? ` · ${u.files} ${fileSkills}` : ""}`,
      disabled: !profile.skills.length,
    },
    { key: "mcp", label: u.mcp, detail: u.count(mcp), disabled: !mcp },
    { key: "hooks", label: u.hooks, detail: hooks ? u.hooksDetail(hooks) : u.none, disabled: !hooks },
    { key: "workflow", label: u.workflow, detail: u.count(profile.workflow.length), disabled: !profile.workflow.length },
  ];

  const toggleTarget = (id: SkillAgentId) =>
    setTargets((t) => (t.includes(id) ? (t.length > 1 ? t.filter((x) => x !== id) : t) : [...t, id]));

  const copy = async () => {
    await navigator.clipboard.writeText(prompt);
    setCopied(true);
    setTimeout(() => setCopied(false), 1800);
  };

  return (
    <div className="install">
      <div>
        <div className="install-title">{u.title}</div>
        <p className="install-lede">
          {u.lede}
        </p>
      </div>

      <div className="install-targets" role="group" aria-label={u.targets}>
        <span className="install-k">{u.targets}</span>
        {SKILL_AGENTS.map((a) => (
          <button key={a.id} className={targets.includes(a.id) ? "pick on" : "pick"} onClick={() => toggleTarget(a.id)} aria-pressed={targets.includes(a.id)}>
            {targets.includes(a.id) && <Check size={12} strokeWidth={2.4} aria-hidden />}
            {a.name}
          </button>
        ))}
      </div>

      <div className="parts" role="group" aria-label={u.parts}>
        {parts.map((pt) => (
          <label key={pt.key} className={pt.disabled ? "part disabled" : "part"}>
            <input
              type="checkbox"
              checked={include[pt.key] && !pt.disabled}
              disabled={pt.disabled}
              onChange={(e) => setInclude({ ...include, [pt.key]: e.target.checked })}
            />
            <span className="part-label">{pt.label}</span>
            <span className="part-detail">{pt.detail}</span>
          </label>
        ))}
      </div>

      <div className="prompt-box">
        <div className="prompt-bar">
          <FileText size={14} strokeWidth={1.9} aria-hidden />
          <span>
            {u.lines(prompt.split("\n").length, (new Blob([prompt]).size / 1024).toFixed(1))}
          </span>
          {preview && !cardId && !!bundle?.files.length && <span className="prompt-warn">{u.later}</span>}
          <Button variant="primary" icon={copied ? Check : ClipboardCopy} onClick={copy} className="prompt-copy">
            {copied ? u.copied : u.copy}
          </Button>
        </div>
        <pre className="prompt-text">{prompt}</pre>
      </div>
    </div>
  );
}
