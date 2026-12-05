import type { CardRow } from "../lib/api";
import { Avatar } from "./ui";

export function CardTile({ card, onClick, onTag }: { card: CardRow; onClick: () => void; onTag?: (t: string) => void }) {
  const p = card.profile;
  const primary = p.agents.find((a) => a.primary) ?? p.agents[0];
  const ade = p.ade.find((a) => a.primary) ?? p.ade[0];
  const author = card.author || "익명";
  return (
    <article className="tile" onClick={onClick} tabIndex={0} onKeyDown={(e) => e.key === "Enter" && onClick()}>
      <div className="tile-author">
        <Avatar name={author} size={20} />
        <span>{author}</span>
      </div>
      <div className="tile-title">{card.title}</div>
      {card.summary && <p className="tile-summary">{card.summary}</p>}
      <dl className="tile-stats">
        {primary && (
          <div>
            <dt>에이전트</dt>
            <dd>{primary.name}</dd>
          </div>
        )}
        {ade && (
          <div>
            <dt>ADE</dt>
            <dd>{ade.name}</dd>
          </div>
        )}
        <div>
          <dt>스킬</dt>
          <dd>{p.skills.length}</dd>
        </div>
        <div>
          <dt>MCP</dt>
          <dd>{p.mcpServers.length}</dd>
        </div>
      </dl>
      {card.tags.length > 0 && (
        <div className="tile-tags">
          {card.tags.slice(0, 4).map((t) => (
            <button
              key={t}
              className="tag"
              onClick={(e) => {
                e.stopPropagation();
                onTag?.(t);
              }}
            >
              #{t}
            </button>
          ))}
        </div>
      )}
    </article>
  );
}
