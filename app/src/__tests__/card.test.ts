import { describe, expect, it } from "vitest";
import { MessageProcessor } from "@a2ui/web_core";
import { envCardCatalog } from "../a2ui/catalog";
import { profileToA2ui } from "../a2ui/fromProfile";
import { parseProfile } from "../lib/profile";
import { redactProfile } from "../lib/redact";

const sample = {
  schemaVersion: 1,
  title: "Claude Code 중심 환경",
  summary: "터미널에서 에이전트 두 개를 돌린다.",
  os: { name: "macOS", version: "26.1", arch: "arm64" },
  shell: "zsh",
  terminal: "Ghostty",
  agents: [{ name: "Claude Code", version: "2.1", primary: true, notes: "" }, { name: "Claude Code", version: "dup", primary: false, notes: "" }],
  ade: [{ name: "Herdr", version: "herdr 0.9.5", primary: true, agents: ["Claude Code", "Codex"], features: ["세션 훅으로 상태 표시"], notes: "" }, { name: "tmux" }],
  editors: [{ name: "Zed", primary: true }],
  languages: [{ name: "TypeScript", version: "6" }],
  skills: [{ name: "deploy", agent: "Claude Code", description: "token=abc123secret 를 씀" }],
  mcpServers: [{ name: "supabase", agent: "Claude Code", purpose: "key sk-ant-abcdefghijklmnopqrstu" }],
  tools: [{ name: "gh", category: "weird" }],
  workflow: ["/Users/alice/work 에서 worktree", "메일 alice@example.com"],
  tags: ["Claude Code", "tauri"],
  extra: "ignored",
};

describe("profile", () => {
  it("normalizes, dedupes and tolerates bad fields", () => {
    const p = parseProfile(sample);
    expect(p.agents).toHaveLength(1);
    expect(p.tools[0].category).toBe("other");
    expect(p.tags).toEqual(["claude-code", "tauri"]);
    expect("extra" in p).toBe(false);
    expect(parseProfile(null).agents).toEqual([]);
    expect(p.ade[1]).toMatchObject({ name: "tmux", agents: [], features: [], primary: false });
  });

  it("redacts secrets, emails and home paths", () => {
    const s = JSON.stringify(redactProfile(parseProfile(sample)));
    expect(s).not.toContain("abc123secret");
    expect(s).not.toContain("sk-ant-");
    expect(s).not.toContain("alice");
    expect(s).toContain("~/work");
  });
});

describe("a2ui card", () => {
  it("builds a valid surface the processor accepts", () => {
    const processor = new MessageProcessor([envCardCatalog]);
    processor.processMessages(profileToA2ui(parseProfile(sample), "s1") as never);
    const surface = processor.model.surfacesMap.get("s1");
    expect(surface).toBeDefined();
    const ids = [...surface!.componentsModel.keys];
    expect(ids).toContain("root");
    expect(ids).toContain("sg_0");
    expect(ids).toContain("workflow_list");
    expect(ids).toContain("ade_0");
    expect(surface!.componentsModel.get("ade_0")!.properties).toMatchObject({ version: "0.9.5", agents: ["Claude Code", "Codex"] });
  });

  it("component ids are unique", () => {
    const msgs = profileToA2ui(parseProfile(sample), "s2");
    const comps = (msgs[1] as any).updateComponents.components as { id: string }[];
    expect(new Set(comps.map((c) => c.id)).size).toBe(comps.length);
  });
});
