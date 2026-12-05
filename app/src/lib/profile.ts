import { z } from "zod";

// skill/axpace-env-scan/references/profile.schema.json 의 TS 쪽 짝.
// 에이전트 출력이 조금 어긋나도 받아들일 수 있게 기본값을 둔다.

const str = (max = 200) => z.string().catch("").transform((s) => s.trim().slice(0, max));
const list = <T extends z.ZodTypeAny>(item: T, max: number) =>
  z
    .array(z.unknown())
    .catch([])
    .transform((xs) =>
      xs.flatMap((x) => {
        const r = item.safeParse(x);
        return r.success ? [r.data as z.output<T>] : [];
      }).slice(0, max),
    );

/** 스킬을 다시 설치할 수 있는 출처. 앱이 lock 파일에서 붙인다 (AI 출력에는 없음). */
export const SkillSourceSchema = z.discriminatedUnion("kind", [
  z.object({ kind: z.literal("skills"), repo: z.string().regex(/^[\w.-]+\/[\w.-]+$/), url: z.string().catch(""), hash: z.string().regex(/^[0-9a-f]{0,64}$/).catch("") }),
  z.object({ kind: z.literal("plugin"), plugin: z.string(), marketplace: z.string(), repo: z.string().catch("") }),
  z.object({ kind: z.literal("unknown"), note: z.string().catch("") }),
]);
export type SkillSource = z.infer<typeof SkillSourceSchema>;

export const ProfileSchema = z.object({
  schemaVersion: z.literal(1).catch(1),
  title: str(80),
  summary: str(280),
  os: z
    .object({ name: str(40), version: str(40), arch: str(20) })
    .catch({ name: "", version: "", arch: "" }),
  shell: str(60),
  terminal: str(60),
  agents: list(
    z.object({ name: str(60), version: str(60), primary: z.boolean().catch(false), notes: str(160) }),
    12,
  ),
  ade: list(
    z.object({
      name: str(60),
      version: str(60),
      primary: z.boolean().catch(false),
      agents: list(str(60), 8),
      features: list(str(80), 6),
      notes: str(160),
    }),
    8,
  ),
  editors: list(z.object({ name: str(60), primary: z.boolean().catch(false) }), 8),
  languages: list(z.object({ name: str(40), version: str(40) }), 16),
  skills: list(
    z.object({
      name: str(80),
      agent: str(60),
      description: str(160),
      source: SkillSourceSchema.optional().catch(undefined),
    }),
    120,
  ),
  plugins: list(
    z.object({
      plugin: str(80),
      marketplace: str(80),
      repo: str(160),
      agent: z.enum(["Claude Code", "Codex"]).catch("Claude Code"),
      note: str(120),
    }),
    40,
  ),
  mcpServers: list(z.object({ name: str(80), agent: str(60), purpose: str(120) }), 40),
  tools: list(
    z.object({
      name: str(60),
      category: z
        .enum(["vcs", "package", "runtime", "container", "cloud", "database", "build", "test", "other"])
        .catch("other"),
    }),
    40,
  ),
  workflow: list(str(160), 10),
  tags: list(
    z.string().transform((s) => s.trim().toLowerCase().replace(/\s+/g, "-").slice(0, 24)),
    12,
  ),
});

export type Profile = z.output<typeof ProfileSchema>;

/** 스캔 결과를 정규화한다. 이름이 빈 항목과 중복은 버린다. */
export function parseProfile(raw: unknown): Profile {
  const p = ProfileSchema.parse(raw ?? {});
  const uniq = <T,>(xs: T[], key: (x: T) => string) => {
    const seen = new Set<string>();
    return xs.filter((x) => {
      const k = key(x).toLowerCase();
      if (!k || seen.has(k)) return false;
      seen.add(k);
      return true;
    });
  };
  return {
    ...p,
    agents: uniq(p.agents, (a) => a.name),
    ade: uniq(p.ade, (a) => a.name),
    editors: uniq(p.editors, (e) => e.name),
    languages: uniq(p.languages, (l) => l.name),
    skills: uniq(p.skills, (s) => s.name),
    plugins: uniq(p.plugins, (x) => `${x.agent}/${x.plugin}@${x.marketplace}`),
    mcpServers: uniq(p.mcpServers, (m) => `${m.agent}/${m.name}`),
    tools: uniq(p.tools, (t) => t.name),
    workflow: uniq(p.workflow, (w) => w),
    tags: uniq(p.tags, (t) => t),
  };
}

export type ListKey = "agents" | "ade" | "editors" | "languages" | "skills" | "mcpServers" | "tools" | "workflow";

export const SECTION_LABELS: Record<ListKey, string> = {
  ade: "ADE",
  agents: "AI 에이전트",
  editors: "에디터",
  languages: "언어·런타임",
  skills: "스킬",
  mcpServers: "MCP 서버",
  tools: "도구",
  workflow: "작업 방식",
};
