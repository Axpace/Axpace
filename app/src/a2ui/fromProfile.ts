import type { Profile } from "../lib/profile";
import { sourceLabel } from "../lib/install";
import { SECTION_LABELS } from "../lib/profile";
import { ENV_CARD_CATALOG_ID } from "./catalog";

// 환경 프로필 JSON → A2UI v1.0 메시지.
// 카드 모양은 앱이 정하고, 프로필은 값으로만 들어간다.

/** "herdr 0.9.5" → "0.9.5" */
const stripName = (version: string, name: string) =>
  version.toLowerCase().startsWith(name.toLowerCase()) ? version.slice(name.length).trim() : version;

type Component = { id: string; component: string; [k: string]: unknown };

/** 카드 안 고정 문구. 앱은 한국어, 웹은 방문자 언어를 쓴다. */
export const CARD_LABELS = {
  ko: {
    untitled: "이름 없는 작업환경", primaryAgent: "주 에이전트", ade: "ADE", skills: "스킬", mcp: "MCP", plugins: "플러그인",
    noSource: "출처 없음", installable: "설치 가능", primaryAde: "주 환경", runs: "실행",
    sections: SECTION_LABELS,
  },
  en: {
    untitled: "Untitled environment", primaryAgent: "Primary agent", ade: "ADE", skills: "Skills", mcp: "MCP", plugins: "Plugins",
    noSource: "No source", installable: "Installable", primaryAde: "Main", runs: "Runs",
    sections: {
      ade: "ADE", agents: "AI agents", editors: "Editors", languages: "Languages & runtimes", skills: "Skills",
      mcpServers: "MCP servers", tools: "Tools", workflow: "How they work",
    } as typeof SECTION_LABELS,
  },
};
export type CardLang = keyof typeof CARD_LABELS;

export function profileToA2ui(p: Profile, surfaceId: string, opts: { author?: string; lang?: CardLang } = {}) {
  const L = CARD_LABELS[opts.lang ?? "ko"];
  const SECTION_LABELS = L.sections;
  const comps: Component[] = [];
  const add = (c: Component) => {
    comps.push(c);
    return c.id;
  };

  const chips = (prefix: string, items: { label: string; detail?: string; emphasis?: boolean; hint?: string }[]) =>
    add({
      id: `${prefix}_row`,
      component: "Stack",
      direction: "row",
      gap: "sm",
      children: items.map((it, i) =>
        add({
          id: `${prefix}_${i}`,
          component: "Chip",
          label: it.label,
          ...(it.detail ? { detail: it.detail } : {}),
          ...(it.emphasis ? { emphasis: true } : {}),
          ...(it.hint ? { hint: it.hint } : {}),
        }),
      ),
    });

  const section = (key: string, title: string, count: number, child: string) =>
    add({ id: `sec_${key}`, component: "Section", title, count, child });

  const body: string[] = [];

  const env = [p.os.name && `${p.os.name} ${p.os.version}`.trim(), p.os.arch, p.shell, p.terminal].filter(Boolean);
  const header = add({
    id: "header",
    component: "Stack",
    gap: "sm",
    children: [
      add({ id: "title", component: "Heading", level: "1", text: p.title || L.untitled }),
      ...(p.summary ? [add({ id: "summary", component: "Body", text: p.summary })] : []),
      ...(env.length || opts.author
        ? [add({ id: "meta", component: "Body", tone: "muted", text: [opts.author, ...env].filter(Boolean).join(" · ") })]
        : []),
    ],
  });
  body.push(header);

  const primary = p.agents.find((a) => a.primary) ?? p.agents[0];
  const primaryAde = p.ade.find((a) => a.primary) ?? p.ade[0];
  const stats: [string, string][] = [
    ...(primary ? [[L.primaryAgent, primary.name] as [string, string]] : []),
    ...(primaryAde ? [[L.ade, primaryAde.name] as [string, string]] : []),
    [L.skills, String(p.skills.length)],
    [L.mcp, String(p.mcpServers.length)],
  ];
  body.push(
    add({
      id: "stats",
      component: "Stack",
      direction: "row",
      gap: "lg",
      children: stats.map(([label, value], i) => add({ id: `stat_${i}`, component: "Stat", label, value })),
    }),
  );

  if (p.ade.length) {
    const ades = add({
      id: "ade_list",
      component: "Stack",
      gap: "sm",
      children: p.ade.map((a, i) =>
        add({
          id: `ade_${i}`,
          component: "AdeItem",
          name: a.name,
          primaryLabel: L.primaryAde,
          runsLabel: L.runs,
          ...(a.version ? { version: stripName(a.version, a.name) } : {}),
          ...(a.primary ? { primary: true } : {}),
          ...(a.agents.length ? { agents: a.agents } : {}),
          ...(a.features.length ? { features: a.features } : {}),
          ...(a.notes ? { note: a.notes } : {}),
        }),
      ),
    });
    body.push(section("ade", SECTION_LABELS.ade, p.ade.length, ades));
  }

  const sections: [keyof typeof SECTION_LABELS, { label: string; detail?: string; emphasis?: boolean; hint?: string }[]][] = [
    ["agents", p.agents.map((a) => ({ label: a.name, detail: a.version, emphasis: a.primary, hint: a.notes }))],
    ["editors", p.editors.map((e) => ({ label: e.name, emphasis: e.primary }))],
    ["languages", p.languages.map((l) => ({ label: l.name, detail: l.version }))],
    ["mcpServers", p.mcpServers.map((m) => ({ label: m.name, detail: m.agent, hint: m.purpose }))],
    ["tools", p.tools.map((t) => ({ label: t.name, hint: t.category }))],
  ];
  for (const [key, items] of sections) {
    if (!items.length) continue;
    body.push(section(key, SECTION_LABELS[key], items.length, chips(key, items)));
  }
  if (p.skills.length) {
    // 출처별로 묶는다. 설치 가능한 저장소가 먼저, 출처 없는 것은 마지막에 한 묶음.
    const groups = new Map<string, { installable: boolean; names: string[] }>();
    for (const s of p.skills) {
      const installable = s.source?.kind === "skills" || s.source?.kind === "plugin";
      const key = installable ? sourceLabel(s.source) : L.noSource;
      const g = groups.get(key) ?? { installable, names: [] };
      g.names.push(s.name);
      groups.set(key, g);
    }
    const ordered = [...groups.entries()].sort((a, b) => Number(b[1].installable) - Number(a[1].installable) || b[1].names.length - a[1].names.length);
    const list = add({
      id: "skill_groups",
      component: "Stack",
      gap: "md",
      children: ordered.map(([title, g], i) => add({ id: `sg_${i}`, component: "SkillGroup", title, installable: g.installable, skills: g.names, badge: L.installable })),
    });
    body.push(
      add({
        id: "sec_skills",
        component: "Section",
        title: SECTION_LABELS.skills,
        count: p.skills.length,
        child: list,
      }),
    );
  }

  if (p.plugins.length) {
    body.push(section("plugins", L.plugins, p.plugins.length, chips("plugins", p.plugins.map((x) => ({ label: x.plugin, detail: x.agent, hint: x.repo || x.note })))));
  }

  if (p.workflow.length) {
    body.push(
      section("workflow", SECTION_LABELS.workflow, p.workflow.length, add({ id: "workflow_list", component: "Bullets", items: p.workflow })),
    );
  }
  if (p.tags.length) {
    body.push(chips("tags", p.tags.map((t) => ({ label: `#${t}` }))));
  }

  const root = add({ id: "root", component: "EnvCard", child: add({ id: "body", component: "Stack", gap: "lg", children: body }) });
  void root;

  return [
    { version: "1.0" as const, createSurface: { surfaceId, catalogId: ENV_CARD_CATALOG_ID } },
    { version: "1.0" as const, updateComponents: { surfaceId, components: comps } },
  ];
}
