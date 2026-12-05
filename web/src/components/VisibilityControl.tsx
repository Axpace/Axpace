import { useState } from "react";
import { Globe, Link2, Lock } from "lucide-react";

type Vis = "private" | "unlisted" | "public";

const OPTIONS: { id: Vis; label: string; icon: typeof Lock; desc: string; rule: string }[] = [
  {
    id: "private",
    label: "Private",
    icon: Lock,
    desc: "Visible only to your signed-in account. Useful while auditing your scanned stack.",
    rule: "RLS: auth.uid() = owner_id",
  },
  {
    id: "unlisted",
    label: "Unlisted",
    icon: Link2,
    desc: "Hidden from discovery lists. Opens strictly when someone has the exact card ID.",
    rule: "RPC: get_env_card(card_id)",
  },
  {
    id: "public",
    label: "Public",
    icon: Globe,
    desc: "Listed in Explore and eligible for capability matching once Phase 2 launches.",
    rule: "Explore index + A2UI v1.0",
  },
];

export function VisibilityControl() {
  const [vis, setVis] = useState<Vis>("unlisted");
  const current = OPTIONS.find((o) => o.id === vis) ?? OPTIONS[1];

  return (
    <div className="ax-vis-demo">
      <div className="ax-vis-seg" role="radiogroup" aria-label="Card visibility scope">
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
            <span>{label}</span>
          </button>
        ))}
      </div>
      <div className="ax-vis-detail">
        <span>{current.desc}</span>
        <code className="ax-vis-code">{current.rule}</code>
      </div>
    </div>
  );
}
