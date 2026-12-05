import { useState } from "react";
import { Check, Copy, IdCard, Package } from "lucide-react";
import { useT } from "../i18n";

type SampleProfile = {
  id: string;
  label: string;
  title: string;
  env: string;
  agent: string;
  ade: string;
  skillsCount: number;
  mcpCount: number;
  chips: { name: string; detail?: string; accent?: boolean }[];
  commands: string[];
};

const PROFILES: SampleProfile[] = [
  {
    id: "fullstack",
    label: "Full-Stack",
    title: "TypeScript & Rust Systems",
    env: "macOS 15 arm64 · zsh · Ghostty",
    agent: "Claude Code",
    ade: "Herdr",
    skillsCount: 14,
    mcpCount: 6,
    chips: [
      { name: "claude-code", detail: "2.1.332", accent: true },
      { name: "supabase-mcp" },
      { name: "github-mcp" },
      { name: "vitest-runner" },
      { name: "herdr" },
    ],
    commands: [
      "npx skills add cloudflare/skills --skill agents-sdk",
      "npx skills add anthropics/skills --skill frontend-design",
    ],
  },
  {
    id: "tauri",
    label: "Desktop",
    title: "Tauri & Native macOS",
    env: "macOS 15 arm64 · fish · Warp",
    agent: "Codex CLI",
    ade: "Orca",
    skillsCount: 9,
    mcpCount: 4,
    chips: [
      { name: "codex-cli", detail: "0.172.0", accent: true },
      { name: "rust-analyzer" },
      { name: "tauri-v2" },
      { name: "postgres-mcp" },
      { name: "cargo-nextest" },
    ],
    commands: [
      "npx skills add anthropics/skills --skill skill-creator",
      "npx skills add vercel-labs/skills --skill find-skills",
    ],
  },
  {
    id: "infra",
    label: "Cloud Ops",
    title: "Workers & Terraform Stack",
    env: "Linux x64 · bash · Kitty",
    agent: "Claude Code",
    ade: "tmux",
    skillsCount: 11,
    mcpCount: 5,
    chips: [
      { name: "claude-code", detail: "2.1.332", accent: true },
      { name: "aws-cdk" },
      { name: "wrangler-mcp" },
      { name: "terraform-lint" },
      { name: "sentry-mcp" },
    ],
    commands: [
      "npx skills add cloudflare/skills --skill workers-best-practices",
      "npx skills add cloudflare/skills --skill wrangler",
    ],
  },
];

export function CardExplorer() {
  const t = useT();
  const [selectedId, setSelectedId] = useState<string>(PROFILES[0].id);
  const [view, setView] = useState<"card" | "install">("card");
  const [copiedCmd, setCopiedCmd] = useState<string | null>(null);

  const profile = PROFILES.find((p) => p.id === selectedId) ?? PROFILES[0];

  const handleCopy = (cmd: string) => {
    navigator.clipboard?.writeText(cmd).catch(() => {});
    setCopiedCmd(cmd);
    window.setTimeout(() => {
      setCopiedCmd((cur) => (cur === cmd ? null : cur));
    }, 1800);
  };

  return (
    <div>
      <div className="ax-explorer-bar">
        <div className="ax-pill-group" role="tablist" aria-label={t("ex.envs")}>
          {PROFILES.map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={selectedId === item.id}
              data-active={selectedId === item.id}
              className="ax-pill-btn"
              onClick={() => setSelectedId(item.id)}
            >
              {item.label}
            </button>
          ))}
        </div>

        <div className="ax-pill-group" role="tablist" aria-label={t("ex.mode")}>
          <button
            type="button"
            role="tab"
            aria-selected={view === "card"}
            data-active={view === "card"}
            className="ax-pill-btn"
            onClick={() => setView("card")}
          >
            <IdCard size={13} strokeWidth={1.9} />
            {t("ex.card")}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={view === "install"}
            data-active={view === "install"}
            className="ax-pill-btn"
            onClick={() => setView("install")}
          >
            <Package size={13} strokeWidth={1.9} />
            {t("ex.setup")}
          </button>
        </div>
      </div>

      <div className="ax-card-preview-wrap">
        <div className="ax-a2-head">
          <span className="ax-a2-name">{profile.title}</span>
          <span className="ax-a2-meta">{profile.env}</span>
        </div>

        {view === "card" ? (
          <>
            <div className="ax-a2-stats">
              <div>
                <span className="ax-a2-stat-val">{profile.agent}</span>
                <span className="ax-a2-stat-key">{t("ex.primary")}</span>
              </div>
              <div>
                <span className="ax-a2-stat-val">{profile.ade}</span>
                <span className="ax-a2-stat-key">ADE</span>
              </div>
              <div>
                <span className="ax-a2-stat-val">{profile.skillsCount}</span>
                <span className="ax-a2-stat-key">{t("ex.skills")}</span>
              </div>
              <div>
                <span className="ax-a2-stat-val">{profile.mcpCount}</span>
                <span className="ax-a2-stat-key">{t("ex.mcp")}</span>
              </div>
            </div>

            <div className="ax-a2-chips">
              {profile.chips.map((c) => (
                <span key={c.name} className={c.accent ? "ax-a2-chip ax-a2-chip--accent" : "ax-a2-chip"}>
                  {c.name}
                  {c.detail ? <small>{c.detail}</small> : null}
                </span>
              ))}
            </div>
          </>
        ) : (
          <div className="ax-install-code">
            {profile.commands.map((cmd) => {
              const isCopied = copiedCmd === cmd;
              return (
                <div key={cmd} className="ax-cmd-line">
                  <span className="ax-cmd-text">{cmd}</span>
                  <button type="button" className="ax-copy-btn" onClick={() => handleCopy(cmd)}>
                    {isCopied ? <Check size={12} strokeWidth={2.2} /> : <Copy size={12} strokeWidth={1.9} />}
                    {isCopied ? t("ex.copied") : t("ex.copy")}
                  </button>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
