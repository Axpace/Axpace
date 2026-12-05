import type { Profile, SkillSource } from "./profile";
import type { SkillInventory } from "./local";

// 프로필의 스킬 출처로 받는 사람이 실행할 설치 명령을 만든다.

/** `npx skills` 의 에이전트 ID. */
export const SKILL_AGENTS = [
  { id: "claude-code", name: "Claude Code" },
  { id: "codex", name: "Codex" },
  { id: "cursor", name: "Cursor" },
  { id: "gemini-cli", name: "Gemini CLI" },
  { id: "opencode", name: "OpenCode" },
  { id: "amp", name: "Amp" },
] as const;
export type SkillAgentId = (typeof SKILL_AGENTS)[number]["id"];

/** 프로필의 에이전트 이름으로 기본 선택할 ID. */
export function defaultTargets(names: string[]): SkillAgentId[] {
  const norm = names.map((n) => n.toLowerCase());
  const picked = SKILL_AGENTS.filter((a) => norm.some((n) => n.includes(a.name.toLowerCase()) || n.includes(a.id)));
  return picked.length ? picked.map((a) => a.id) : ["claude-code"];
}

export type SkillCommand = { repo: string; skills: string[]; command: string };
export type PluginCommand = { id: string; repo: string; agent: "Claude Code" | "Codex"; commands: string[]; note: string };
export type InstallPlan = {
  skillCommands: SkillCommand[];
  pluginCommands: PluginCommand[];
  unresolved: { name: string; note: string }[];
  installable: number;
};

const SAFE = /^[\w.@/-]+$/;
const q = (s: string) => (SAFE.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`);

export function buildInstallPlan(p: Profile, targets: SkillAgentId[]): InstallPlan {
  const byRepo = new Map<string, string[]>();
  const unresolved: InstallPlan["unresolved"] = [];
  for (const s of p.skills) {
    const src = s.source;
    if (src?.kind === "skills") {
      byRepo.set(src.repo, [...(byRepo.get(src.repo) ?? []), s.name]);
    } else if (src?.kind !== "plugin") {
      unresolved.push({ name: s.name, note: src?.kind === "unknown" ? src.note : "출처 확인 전" });
    }
  }
  const agentFlags = (targets.length ? targets : ["claude-code"]).map((a) => `-a ${a}`).join(" ");
  const skillCommands = [...byRepo.entries()]
    .sort((a, b) => b[1].length - a[1].length)
    .map(([repo, skills]) => ({
      repo,
      skills,
      command: `npx skills add ${q(repo)} -g -y ${agentFlags} ${skills.map((s) => `--skill ${q(s)}`).join(" ")}`,
    }));
  const pluginCommands = p.plugins.map((pl) => {
    const id = `${pl.plugin}@${pl.marketplace}`;
    // 원본이 없는(로컬) 마켓플레이스는 명령을 만들지 않는다.
    const commands = !pl.repo
      ? []
      : pl.agent === "Codex"
        ? [`codex plugin marketplace add ${q(pl.repo)}`, `codex plugin add ${q(id)}`]
        : [`/plugin marketplace add ${q(pl.repo)}`, `/plugin install ${q(id)}`];
    return { id, repo: pl.repo, agent: pl.agent, commands, note: pl.note };
  });
  return {
    skillCommands,
    pluginCommands,
    unresolved,
    installable: skillCommands.reduce((n, c) => n + c.skills.length, 0),
  };
}

/** 스캔 결과에 실제 설치 목록과 출처를 합친다. 폴더에 있는 스킬이 기준이고, AI만 본 스킬은 출처 없이 남긴다. */
export function mergeInventory(p: Profile, inv: SkillInventory | null): Profile {
  if (!inv) return p;
  const fromAi = new Map(p.skills.map((s) => [s.name.toLowerCase(), s]));
  const skills = inv.skills.map((s) => {
    const ai = fromAi.get(s.name.toLowerCase());
    fromAi.delete(s.name.toLowerCase());
    return {
      name: s.name,
      agent: s.agents.join(", "),
      description: ai?.description || s.description,
      source: s.source as SkillSource,
    };
  });
  const rest = [...fromAi.values()].map((s) => ({ ...s, source: s.source ?? ({ kind: "unknown", note: "에이전트가 찾은 스킬" } as SkillSource) }));
  return { ...p, skills: [...skills, ...rest], plugins: inv.plugins };
}

export function sourceLabel(src: SkillSource | undefined): string {
  if (!src) return "출처 확인 전";
  if (src.kind === "skills") return src.repo;
  if (src.kind === "plugin") return `${src.plugin}@${src.marketplace}`;
  return src.note || "출처 없음";
}
