import { describe, expect, it } from "vitest";
import { buildInstallPlan, defaultTargets, mergeInventory } from "../lib/install";
import { parseProfile } from "../lib/profile";
import { redactProfile } from "../lib/redact";

const base = parseProfile({ agents: [{ name: "Claude Code", primary: true }, { name: "Codex" }], skills: [{ name: "ai-only", agent: "Codex", description: "AI가 찾음" }] });

const inv = {
  skills: [
    { name: "basin", agents: ["공용", "Claude Code"], description: "Build analytics.", source: { kind: "skills" as const, repo: "cloudflare/skills", url: "https://github.com/cloudflare/skills.git", hash: "c17a787898e9606bdb07ab6e69c650c2387e0fb4" } },
    { name: "agents-sdk", agents: ["공용"], description: "", source: { kind: "skills" as const, repo: "cloudflare/skills", url: "", hash: "" } },
    { name: "mine", agents: ["Codex"], description: "", source: { kind: "unknown" as const, note: "출처 기록 없음" } },
  ],
  plugins: [
    { plugin: "cf", marketplace: "cf-market", repo: "cloudflare/plugins", agent: "Claude Code" as const, note: "" },
    { plugin: "pony", marketplace: "pony", repo: "acme/pony@main", agent: "Codex" as const, note: "" },
    { plugin: "x", marketplace: "mine", repo: "", agent: "Codex" as const, note: "로컬 마켓플레이스라 공유할 수 없음" },
  ],
};

describe("install plan", () => {
  const merged = redactProfile(parseProfile(mergeInventory(base, inv)));

  it("merges inventory and keeps AI-only skills without a source", () => {
    expect(merged.skills.map((s) => s.name)).toEqual(["basin", "agents-sdk", "mine", "ai-only"]);
    expect(merged.skills[3].source).toMatchObject({ kind: "unknown" });
    expect(merged.plugins).toHaveLength(3);
  });

  it("keeps the folder hash through redaction", () => {
    expect(merged.skills[0].source).toMatchObject({ hash: "c17a787898e9606bdb07ab6e69c650c2387e0fb4" });
  });

  it("groups skills per repo into one npx skills command", () => {
    const plan = buildInstallPlan(merged, defaultTargets(["Claude Code", "Codex"]));
    expect(plan.installable).toBe(2);
    expect(plan.skillCommands).toHaveLength(1);
    expect(plan.skillCommands[0].command).toBe(
      "npx skills add cloudflare/skills -g -y -a claude-code -a codex --skill basin --skill agents-sdk",
    );
    expect(plan.unresolved.map((u) => u.name)).toEqual(["mine", "ai-only"]);
    expect(plan.pluginCommands[0].commands).toEqual(["/plugin marketplace add cloudflare/plugins", "/plugin install cf@cf-market"]);
    expect(plan.pluginCommands[1].commands).toEqual(["codex plugin marketplace add acme/pony@main", "codex plugin add pony@pony"]);
    expect(plan.pluginCommands[2].commands).toEqual([]);
  });

  it("rejects a repo that is not owner/name and quotes odd skill names", () => {
    const p = parseProfile({ skills: [{ name: "x; rm -rf ~", source: { kind: "skills", repo: "a/b", url: "", hash: "" } }, { name: "y", source: { kind: "skills", repo: "$(evil)", url: "", hash: "" } }] });
    expect(p.skills[1].source).toBeUndefined();
    const cmd = buildInstallPlan(p, ["claude-code"]).skillCommands[0].command;
    expect(cmd).toContain("--skill 'x; rm -rf ~'");
  });
});
