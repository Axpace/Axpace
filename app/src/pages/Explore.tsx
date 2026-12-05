import { useEffect, useState } from "react";
import { Compass, Link2, Search } from "lucide-react";
import { getCard, listPublic, type CardRow } from "../lib/api";
import { demoCards } from "../lib/local";
import { CardTile } from "../components/CardTile";
import { Button, Empty, PageHeader, Spinner } from "../components/ui";

export function Explore({ onOpen }: { onOpen: (c: CardRow) => void }) {
  const [q, setQ] = useState("");
  const [cards, setCards] = useState<CardRow[] | null>(null);
  const [error, setError] = useState("");
  const [idInput, setIdInput] = useState("");
  const [idOpen, setIdOpen] = useState(false);

  useEffect(() => {
    const t = setTimeout(() => {
      listPublic(q).then(
        async (c) => {
          setCards(c.length ? c : await demoCards());
          setError("");
        },
        (e) => setError(e.message ?? String(e)),
      );
    }, 250);
    return () => clearTimeout(t);
  }, [q]);

  const openById = async () => {
    const id = idInput.trim().replace(/[#?].*$/, "").replace(/\/$/, "").replace(/^.*\//, "");
    if (!/^[0-9a-f-]{36}$/i.test(id)) return setError("카드 ID 형식이 아닙니다.");
    setError("");
    try {
      const c = await getCard(id);
      if (c) onOpen(c);
      else setError("카드를 찾지 못했습니다. 비공개이거나 삭제된 카드입니다.");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="page">
      <PageHeader title="탐색">
        {idOpen ? (
          <label className="search by-id">
            <Link2 size={15} strokeWidth={1.9} aria-hidden />
            <input
              autoFocus
              placeholder="공유받은 카드 링크나 ID 붙여넣고 Enter"
              value={idInput}
              onChange={(e) => setIdInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") openById();
                if (e.key === "Escape") setIdOpen(false);
              }}
              onBlur={() => !idInput && setIdOpen(false)}
            />
          </label>
        ) : (
          <Button icon={Link2} onClick={() => setIdOpen(true)}>링크로 열기</Button>
        )}
        <label className="search">
          <Search size={15} strokeWidth={1.9} aria-hidden />
          <input placeholder="제목·소개 검색, #태그" value={q} onChange={(e) => setQ(e.target.value)} />
        </label>
      </PageHeader>
      <div className="page-body">
        {error && <p className="msg msg-error">{error}</p>}
        {cards === null && !error && (
          <div className="loading-line"><Spinner /> 불러오는 중</div>
        )}
        {cards?.length === 0 && (
          <Empty icon={Compass} title={q ? "검색 결과가 없습니다" : "아직 공개된 카드가 없습니다"}>
            {q ? "다른 단어나 태그로 찾아보세요." : "내 환경에서 카드를 만들고 공개로 올리면 여기에 나옵니다."}
          </Empty>
        )}
        {!!cards?.length && (
          <div className="grid">
            {cards.map((c) => (
              <CardTile key={c.id} card={c} onClick={() => onOpen(c)} onTag={(t) => setQ(`#${t}`)} />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
