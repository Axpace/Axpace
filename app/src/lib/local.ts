import { invoke } from "@tauri-apps/api/core";

export type AgentInfo = { id: "claude" | "codex"; name: string; version: string };

export const inTauri = "__TAURI_INTERNALS__" in window;

/** 개발 중 브라우저 미리보기: ?demo 로 가짜 에이전트와 /__scan_preview.json 을 쓴다. */
export const demoMode = import.meta.env.DEV && !inTauri && new URLSearchParams(location.search).has("demo");

export async function detectAgents(): Promise<AgentInfo[]> {
  if (demoMode)
    return [
      { id: "claude", name: "Claude Code", version: "2.1.332 (Claude Code)" },
      { id: "codex", name: "Codex", version: "codex-cli 0.172.0" },
    ];
  if (!inTauri) return [];
  return invoke<AgentInfo[]>("detect_agents");
}

export type InstalledSkill = {
  name: string;
  agents: string[];
  description: string;
  source: { kind: "skills"; repo: string; url: string; hash: string } | { kind: "plugin"; plugin: string; marketplace: string; repo: string } | { kind: "unknown"; note: string };
};
export type SkillInventory = {
  skills: InstalledSkill[];
  plugins: { plugin: string; marketplace: string; repo: string; agent: "Claude Code" | "Codex"; note: string }[];
};

/** 설치된 스킬과 출처 (lock 파일·스킬 폴더·플러그인 기록). Tauri 밖에서는 null. */
export async function skillInventory(): Promise<SkillInventory | null> {
  if (!inTauri) return null;
  return invoke<SkillInventory>("skill_inventory");
}

export async function runScan(agent: AgentInfo["id"]): Promise<unknown> {
  return invoke("run_scan", { agent });
}

const DRAFT_KEY = "axpace-draft";

export async function loadDemoDraft(): Promise<unknown | null> {
  if (!demoMode || new URLSearchParams(location.search).get("demo") !== "card") return null;
  const r = await fetch("/__scan_preview.json");
  return r.ok ? { profile: await r.json(), visibility: "private" } : null;
}

export function loadDraft(): unknown | null {
  try {
    const s = localStorage.getItem(DRAFT_KEY);
    return s ? JSON.parse(s) : null;
  } catch {
    return null;
  }
}

export function saveDraft(v: unknown | null) {
  if (v === null) localStorage.removeItem(DRAFT_KEY);
  else localStorage.setItem(DRAFT_KEY, JSON.stringify(v));
}

/** ?demo 에서만: 탐색 화면을 보기 위한 예시 카드. */
export async function demoCards() {
  if (!demoMode) return [];
  const { parseProfile } = await import("./profile");
  const r = await fetch("/__scan_preview.json");
  if (!r.ok) return [];
  const profile = parseProfile(await r.json());
  const base = { owner_id: "demo", visibility: "public" as const, created_at: "", updated_at: new Date().toISOString() };
  return [
    { ...base, id: "demo-1", title: profile.title, summary: profile.summary, tags: profile.tags, profile, author: "민준" },
    {
      ...base, id: "demo-2", author: "Sora",
      title: "Claude Code 하나로 끝내는 웹 프론트엔드",
      summary: "Zed와 Claude Code만 쓴다. 디자인 스킬과 Playwright MCP로 화면을 직접 확인하며 고친다.",
      tags: ["claude-code", "react", "playwright"],
      profile: parseProfile({ ...profile, agents: [{ name: "Claude Code", version: "2.1", primary: true, notes: "" }], skills: profile.skills.slice(0, 7), mcpServers: profile.mcpServers.slice(0, 2) }),
    },
    {
      ...base, id: "demo-3", author: "jh",
      title: "Codex 병렬 워크트리 백엔드 환경",
      summary: "작업마다 git worktree를 만들고 Codex 세션을 여러 개 띄운다. 테스트는 훅으로 강제한다.",
      tags: ["codex", "go", "worktree"],
      profile: parseProfile({ ...profile, skills: profile.skills.slice(0, 3), mcpServers: [] }),
    },
  ];
}

export type Resolution = { name: string; repo: string | null; url: string; reason: string };

/** 출처 없는 스킬의 원본 저장소를 찾고, SKILL.md 가 같을 때만 돌려준다. */
export async function resolveSkillSources(names: string[]): Promise<Resolution[]> {
  return invoke<Resolution[]>("resolve_skill_sources", { names });
}

export type LocalBundle = {
  files: { path: string; content: string }[];
  skipped: { path: string; reason: string }[];
  mcp: import("./setupPrompt").McpServer[];
  hooks: import("./setupPrompt").HookSet[];
  size: number;
};

/** 공유 번들 수집: 고른 스킬 폴더, ADE 설정, 훅, MCP(비밀값 제외). */
export async function collectBundle(skills: string[]): Promise<LocalBundle | null> {
  if (!inTauri) return null;
  return invoke<LocalBundle>("collect_bundle", { skills });
}
