import { useState } from "react";
import { Globe, Link2, Lock } from "lucide-react";
import { useT } from "../i18n";

type Vis = "private" | "unlisted" | "public";

const OPTIONS: { id: Vis; label: "vis.private" | "vis.unlisted" | "vis.public"; icon: typeof Lock; desc: "vis.private.desc" | "vis.unlisted.desc" | "vis.public.desc"; rule: string }[] = [
  {
    id: "private",
    label: "vis.private",
    icon: Lock,
    desc: "vis.private.desc",
    rule: "RLS: auth.uid() = owner_id",
  },
  {
    id: "unlisted",
    label: "vis.unlisted",
    icon: Link2,
    desc: "vis.unlisted.desc",
    rule: "RPC: get_env_card(card_id)",
  },
  {
    id: "public",
    label: "vis.public",
    icon: Globe,
    desc: "vis.public.desc",
    rule: "Explore index + A2UI v1.0",
  },
];

export function VisibilityControl() {
  const t = useT();
  const [vis, setVis] = useState<Vis>("unlisted");
  const current = OPTIONS.find((o) => o.id === vis) ?? OPTIONS[1];

  return (
    <div className="ax-vis-demo">
      <div className="ax-vis-seg" role="radiogroup" aria-label={t("vis.aria")}>
        {OPTIONS.map(({ id, label, icon: Icon }) => (
          <button
            key={id}
            type="button"
            role="radio"
            aria-checked={vis === id}
            data-active={vis === id}
            className="ax-vis-opt"
            onClick={() => setVis(id)}
          >
            <Icon size={16} strokeWidth={1.9} />
            <span>{t(label)}</span>
          </button>
        ))}
      </div>
      <div className="ax-vis-detail">
        <span>{t(current.desc)}</span>
        <code className="ax-vis-code">{current.rule}</code>
      </div>
    </div>
  );
}
