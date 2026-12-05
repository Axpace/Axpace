import { useEffect, useState } from "react";
import { Check, Link2 as Copy, Globe, LayoutGrid, Link2, Lock, Pencil, Trash2 } from "lucide-react";
import { cardLink, deleteCard, listMine, setVisibility, type CardRow, type Visibility } from "../lib/api";
import { Button, Empty, IconButton, PageHeader, Spinner } from "../components/ui";

const VIS: Record<Visibility, { label: string; icon: typeof Globe }> = {
  private: { label: "나만", icon: Lock },
  unlisted: { label: "링크", icon: Link2 },
  public: { label: "공개", icon: Globe },
};
const ORDER: Visibility[] = ["private", "unlisted", "public"];

function ago(iso: string) {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return "방금";
  if (s < 3600) return `${Math.floor(s / 60)}분 전`;
  if (s < 86400) return `${Math.floor(s / 3600)}시간 전`;
  return new Date(iso).toLocaleDateString();
}

export function Mine({
  signedIn,
  refreshKey,
  onOpen,
  onEdit,
  onLogin,
}: {
  signedIn: boolean;
  refreshKey: number;
  onOpen: (c: CardRow) => void;
  onEdit: (c: CardRow) => void;
  onLogin: () => void;
}) {
  const [cards, setCards] = useState<CardRow[] | null>(null);
  const [error, setError] = useState("");
  const [confirmId, setConfirmId] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);

  const load = () => listMine().then(setCards, (e) => setError(e.message ?? String(e)));
  useEffect(() => {
    if (signedIn) load();
  }, [refreshKey, signedIn]);

  const cycle = async (c: CardRow) => {
    const next = ORDER[(ORDER.indexOf(c.visibility) + 1) % ORDER.length];
    try {
      await setVisibility(c.id, next);
      setCards((cs) => cs?.map((x) => (x.id === c.id ? { ...x, visibility: next } : x)) ?? null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const remove = async (c: CardRow) => {
    if (confirmId !== c.id) return setConfirmId(c.id);
    try {
      await deleteCard(c.id);
      setConfirmId(null);
      load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const copy = async (id: string) => {
    await navigator.clipboard.writeText(cardLink(id));
    setCopied(id);
    setTimeout(() => setCopied(null), 1500);
  };

  return (
    <div className="page">
      <PageHeader title="내 카드" />
      <div className="page-body">
        {!signedIn ? (
          <Empty icon={LayoutGrid} title="로그인하면 내 카드를 볼 수 있습니다">
            <Button variant="primary" onClick={onLogin}>로그인</Button>
          </Empty>
        ) : (
          <>
            {error && <p className="msg msg-error">{error}</p>}
            {cards === null && <div className="loading-line"><Spinner /> 불러오는 중</div>}
            {cards?.length === 0 && (
              <Empty icon={LayoutGrid} title="아직 올린 카드가 없습니다">내 환경에서 작업환경을 읽고 카드를 올려 보세요.</Empty>
            )}
            {!!cards?.length && (
              <ul className="list">
                {cards.map((c) => {
                  const v = VIS[c.visibility];
                  return (
                    <li key={c.id} className="list-row">
                      <button className="list-main" onClick={() => onOpen(c)}>
                        <span className="list-title">{c.title}</span>
                        <span className="list-sub">
                          {[c.profile.agents.find((a) => a.primary)?.name, (c.profile.ade.find((a) => a.primary) ?? c.profile.ade[0])?.name].filter(Boolean).join(" · ") || "에이전트 없음"} · 스킬 {c.profile.skills.length} · {ago(c.updated_at)}
                        </span>
                      </button>
                      <button className={`vis vis-${c.visibility}`} onClick={() => cycle(c)} title="눌러서 공개 범위 바꾸기">
                        <v.icon size={13} strokeWidth={2} aria-hidden />
                        {v.label}
                      </button>
                      <div className="list-actions">
                        <IconButton icon={copied === c.id ? Check : Copy} label={copied === c.id ? "복사됨" : c.visibility === "private" ? "링크 복사 (나만 보기라 남은 열 수 없음)" : "공유 링크 복사"} onClick={() => copy(c.id)} />
                        <IconButton icon={Pencil} label="수정" onClick={() => onEdit(c)} />
                        {confirmId === c.id ? (
                          <Button variant="danger" onClick={() => remove(c)} onBlur={() => setConfirmId(null)} autoFocus>
                            삭제
                          </Button>
                        ) : (
                          <IconButton icon={Trash2} label="삭제" tone="danger" onClick={() => remove(c)} />
                        )}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </>
        )}
      </div>
    </div>
  );
}
