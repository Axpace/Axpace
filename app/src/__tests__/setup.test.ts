import { describe, expect, it } from "vitest";
import { parseProfile } from "../lib/profile";
import { buildSetupPrompt, DEFAULT_INCLUDE, type BundleSummary } from "../lib/setupPrompt";
import { sanitizeBundle } from "../lib/api";

const profile = parseProfile({
  title: "Herdr 멀티 에이전트",
  summary: "Herdr에서 두 에이전트를 돌린다.",
  agents: [{ name: "Claude Code", primary: true }],
  ade: [{ name: "Herdr", version: "0.9.5", primary: true, agents: ["Claude Code"], features: ["세션 훅으로 상태 표시"] }],
  skills: [
    { name: "basin", source: { kind: "skills", repo: "cloudflare/skills", url: "", hash: "" } },
    { name: "mine", source: { kind: "unknown", note: "출처 기록 없음" } },
    { name: "tool-skill", source: { kind: "unknown", note: ".cua-driver 이(가) 설치" } },
  ],
  workflow: ["작업마다 git worktree"],
});

const bundle: BundleSummary = {
  size: 100,
  files: [
    { path: "skills/mine/SKILL.md", size: 10 },
    { path: "ade/herdr/config.toml", size: 10 },
    { path: "hooks/claude/state.sh", size: 10 },
  ],
  mcp: [
    { name: "supa", agent: "Codex", transport: "stdio", command: "npx", args: ["-y", "@supabase/mcp", "--access-token", "<비밀값>"], url: "", env_keys: ["SUPABASE_KEY"], header_keys: [] },
    { name: "node_repl", agent: "Codex", transport: "stdio", command: "/Applications/ChatGPT.app/x", args: [], url: "", env_keys: [], header_keys: [] },
  ],
  hooks: [{ agent: "Claude Code", definition: { SessionStart: [{ hooks: [{ command: "bash ~/.claude/hooks/state.sh" }] }] } }],
};

describe("setup prompt", () => {
  const api = { url: "https://x.supabase.co", key: "sb_publishable_abc" };
  const prompt = buildSetupPrompt({ profile, author: "민준", cardId: "11111111-1111-1111-1111-111111111111", bundle, api }, { targets: ["claude-code"], include: DEFAULT_INCLUDE });

  it("asks for a plan and approval before changing anything", () => {
    expect(prompt).toContain("승인 전에는 아무것도 설치하거나 고치지 마라");
    expect(prompt).toContain("백업");
    expect(prompt).toContain("비밀값은 나에게 물어서");
  });

  it("covers ADE, repo skills, file skills and MCP with secret names only", () => {
    expect(prompt).toContain("### Herdr 0.9.5 (주 환경)");
    expect(prompt).toContain("prefix=ade/herdr/");
    expect(prompt).toContain("npx skills add cloudflare/skills -g -y -a claude-code --skill basin");
    expect(prompt).toContain("- mine (1개 파일): `prefix=skills/mine/`");
    expect(prompt).toContain("출처를 모르는 스킬 (설치하지 않음)");
    expect(prompt).toContain("tool-skill");
    expect(prompt).toContain("필요한 값: 환경변수 SUPABASE_KEY");
    expect(prompt).toContain("node_repl (Codex): 데스크톱 앱에 포함된 서버");
    expect(prompt).toContain("get_bundle_files?card_id=11111111-1111-1111-1111-111111111111");
  });

  it("has an English version with the same rules and commands", () => {
    const en = buildSetupPrompt({ profile, author: "Minjun", cardId: "x", bundle, api }, { targets: ["claude-code"], include: DEFAULT_INCLUDE }, "en");
    expect(en).toContain("Do not install or change anything before I approve.");
    expect(en).toContain("Minjun's AI environment card");
    expect(en).toContain("npx skills add cloudflare/skills -g -y -a claude-code --skill basin");
    expect(en).toContain("needs: env SUPABASE_KEY");
    // 카드 내용(제목 등)을 뺀 고정 문구는 영어여야 한다.
    for (const ko of ["진행 규칙", "이 환경 요약", "공개 저장소에서 설치", "파일 내려받기", "작업 방식"]) expect(en).not.toContain(ko);
  });

  it("leaves hooks out unless asked", () => {
    expect(prompt).not.toContain("## 훅");
    const withHooks = buildSetupPrompt({ profile, bundle, cardId: "x", api }, { targets: ["codex"], include: { ...DEFAULT_INCLUDE, hooks: true } });
    expect(withHooks).toContain("## 훅 (선택)");
    expect(withHooks).toContain("-a codex");
  });
});

describe("sanitizeBundle", () => {
  it("drops bad paths and redacts secrets in files, MCP and hooks", () => {
    const out = sanitizeBundle({
      files: [
        { path: "skills/mine/SKILL.md", content: "key sk-ant-abcdefghijklmnopqrstu" },
        { path: "skills/../etc/passwd", content: "x" },
        { path: "skills/mine/한글.md", content: "x" },
      ],
      skipped: [],
      mcp: [{ name: "m", agent: "Codex", transport: "http", command: "", args: ["--x", "ghp_abcdefghijklmnopqrstuvwxyz0123"], url: "https://u:p@x.dev/mcp", env_keys: [], header_keys: [] }],
      hooks: [{ agent: "Claude Code", definition: { cmd: "curl -H 'token=abc123'" } }],
      size: 0,
    });
    expect(out.files.map((f) => f.path)).toEqual(["skills/mine/SKILL.md"]);
    expect(out.skipped).toHaveLength(2);
    const all = JSON.stringify(out);
    expect(all).not.toMatch(/sk-ant-|ghp_|u:p@|abc123/);
  });
});

import { findSecrets } from "../lib/redact";
describe("findSecrets", () => {
  it("flags keys but not emails or paths", () => {
    expect(findSecrets("From: worker@axpace.local\n+ path /Users/me/x")).toEqual([]);
    expect(findSecrets("+ const k = 'ghp_abcdefghijklmnopqrstuvwxyz0123'").map((x) => x.kind)).toEqual(["GitHub 토큰"]);
    expect(findSecrets("-----BEGIN OPENSSH PRIVATE KEY-----")).toHaveLength(1);
  });
});
