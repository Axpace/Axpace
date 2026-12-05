import { useT } from "../i18n";
import {
  siClaude,
  siDocker,
  siGithub,
  siOpenai,
  siRust,
  siSupabase,
  siTauri,
  siZedindustries,
} from "simple-icons";

const STACK = [
  { icon: siClaude, label: "Claude" },
  { icon: siOpenai, label: "Codex" },
  { icon: siTauri, label: "Tauri" },
  { icon: siRust, label: "Rust" },
  { icon: siSupabase, label: "Supabase" },
  { icon: siGithub, label: "GitHub" },
  { icon: siZedindustries, label: "Zed" },
  { icon: siDocker, label: "Docker" },
];

export function StackLogos() {
  const t = useT();
  return (
    <section className="ax-logos-section" aria-label="Compatible local tools and runtimes">
      <div className="ax-container">
        <p className="ax-logos-lead">{t("logos.lead")}</p>
        <div className="ax-logos-row">
          {STACK.map(({ icon, label }) => (
            <div key={label} className="ax-logo-item" title={label}>
              <svg viewBox="0 0 24 24" role="img" aria-label={label}>
                <path d={icon.path} />
              </svg>
              <span className="ax-logo-name">{label}</span>
            </div>
          ))}
        </div>
      </div>
    </section>
  );
}
