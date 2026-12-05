import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { en, ko, type MessageKey } from "./messages";

// 언어: 기기(브라우저) 언어를 따른다. 선택 버튼이나 저장은 없다. ?lang= 는 확인용으로만 쓴다.
export type Locale = "en" | "ko";

function detect(): Locale {
  const q = new URLSearchParams(location.search).get("lang");
  if (q === "ko" || q === "en") return q;
  const primary = (navigator.languages?.[0] ?? navigator.language ?? "en").toLowerCase();
  return primary.startsWith("ko") ? "ko" : "en";
}

const Ctx = createContext<{ locale: Locale }>({ locale: "en" });

export function LocaleProvider({ children }: { children: ReactNode }) {
  const [locale, setLocale] = useState<Locale>(detect);
  useEffect(() => {
    localStorage.removeItem("axpace-locale"); // 예전 버전이 저장한 선택을 지운다
    const on = () => setLocale(detect());
    window.addEventListener("languagechange", on);
    return () => window.removeEventListener("languagechange", on);
  }, []);
  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);
  return <Ctx.Provider value={{ locale }}>{children}</Ctx.Provider>;
}

export const useLocale = () => useContext(Ctx);

/** t("key", { n: 3 }) — {n} 자리를 채운다. */
export function useT() {
  const { locale } = useLocale();
  const dict = locale === "ko" ? ko : en;
  return (key: MessageKey, vars?: Record<string, string | number>) => {
    let s: string = dict[key] ?? en[key] ?? key;
    if (vars) for (const [k, v] of Object.entries(vars)) s = s.replaceAll(`{${k}}`, String(v));
    return s;
  };
}
