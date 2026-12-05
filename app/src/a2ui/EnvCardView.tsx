import { useMemo } from "react";
import { MessageProcessor } from "@a2ui/web_core";
import { A2uiSurface } from "@a2ui/react";
import { envCardCatalog } from "./catalog";
import { profileToA2ui, type CardLang } from "./fromProfile";
import type { Profile } from "../lib/profile";

let seq = 0;

/** 프로필 하나를 A2UI 카드로 그린다. 프로필이 바뀌면 새 surface 로 다시 만든다. */
export function EnvCardView({ profile, author, lang }: { profile: Profile; author?: string; lang?: CardLang }) {
  const surface = useMemo(() => {
    const id = `card-${++seq}`;
    const processor = new MessageProcessor([envCardCatalog]);
    processor.processMessages(profileToA2ui(profile, id, { author, lang }) as never);
    return processor.model.surfacesMap.get(id);
  }, [profile, author, lang]);

  if (!surface) return <div className="empty">카드를 그리지 못했습니다.</div>;
  return <A2uiSurface surface={surface} />;
}
