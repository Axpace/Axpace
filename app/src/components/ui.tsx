import type { ButtonHTMLAttributes, ReactNode } from "react";
import type { LucideIcon } from "lucide-react";

// 앱 전체가 쓰는 작은 부품. 모양은 App.css 의 토큰을 따른다.

type Variant = "primary" | "secondary" | "ghost" | "danger";

export function Button({
  variant = "secondary",
  icon: Icon,
  children,
  className = "",
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; icon?: LucideIcon }) {
  return (
    <button className={`btn btn-${variant} ${className}`} {...rest}>
      {Icon && <Icon size={15} strokeWidth={2} aria-hidden />}
      {children && <span>{children}</span>}
    </button>
  );
}

export function IconButton({
  icon: Icon,
  label,
  tone,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { icon: LucideIcon; label: string; tone?: "danger" }) {
  return (
    <button className={`icon-btn${tone ? ` icon-btn-${tone}` : ""}`} aria-label={label} title={label} {...rest}>
      <Icon size={16} strokeWidth={1.9} aria-hidden />
    </button>
  );
}

export function Segmented<T extends string>({
  value,
  options,
  onChange,
}: {
  value: T;
  options: { value: T; label: string; icon?: LucideIcon }[];
  onChange: (v: T) => void;
}) {
  return (
    <div className="segmented" role="radiogroup">
      {options.map((o) => (
        <button
          key={o.value}
          role="radio"
          aria-checked={o.value === value}
          className={o.value === value ? "seg on" : "seg"}
          onClick={() => onChange(o.value)}
        >
          {o.icon && <o.icon size={14} strokeWidth={2} aria-hidden />}
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Badge({ tone = "neutral", children }: { tone?: "neutral" | "accent" | "success"; children: ReactNode }) {
  return <span className={`badge badge-${tone}`}>{children}</span>;
}

const AVATAR_COLORS = ["#e8590c", "#2b8a3e", "#1971c2", "#9c36b5", "#c2255c", "#0c8599", "#5f3dc4", "#a61e4d"];

export function Avatar({ name, size = 24 }: { name: string; size?: number }) {
  const n = name.trim() || "?";
  let h = 0;
  for (const ch of n) h = (h * 31 + ch.codePointAt(0)!) >>> 0;
  return (
    <span
      className="avatar"
      style={{ width: size, height: size, fontSize: Math.round(size * 0.44), background: AVATAR_COLORS[h % AVATAR_COLORS.length] }}
      aria-hidden
    >
      {[...n][0].toUpperCase()}
    </span>
  );
}

export function Spinner({ size = 14 }: { size?: number }) {
  return <span className="spinner" style={{ width: size, height: size }} aria-hidden />;
}

export function Empty({ icon: Icon, title, children }: { icon: LucideIcon; title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <span className="empty-icon">
        <Icon size={18} strokeWidth={1.9} aria-hidden />
      </span>
      <div className="empty-title">{title}</div>
      {children && <div className="empty-body">{children}</div>}
    </div>
  );
}

export function PageHeader({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <header className="page-header" data-tauri-drag-region>
      <div className="page-title" data-tauri-drag-region>{title}</div>
      <div className="page-actions">{children}</div>
    </header>
  );
}
