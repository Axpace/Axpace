import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { en, ko, type MessageKey } from "./messages";

// 언어: 저장된 선택 → ?lang= → 브라우저 언어(ko 면 한국어) 순서로 정한다.
export type Locale = "en" | "ko";

function detect(): Locale {
  const q = new URLSearchParams(location.search).get("lang");
  if (q === "ko" || q === "en") {
    localStorage.setItem("axpace-locale", q); // 링크로 고른 언어도 기억한다
    return q;
  }
  const saved = localStorage.getItem("axpace-locale");
  if (saved === "ko" || saved === "en") return saved;
  // 브라우저의 첫 번째(주) 언어만 본다.
  const primary = (navigator.languages?.[0] ?? navigator.language ?? "en").toLowerCase();
  return primary.startsWith("ko") ? "ko" : "en";
}

const Ctx = createContext<{ locale: Locale; setLocale: (l: Locale) => void }>({ locale: "en", setLocale: () => {} });

export function LocaleProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(detect);
  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);
  const setLocale = (l: Locale) => {
    localStorage.setItem("axpace-locale", l);
    setLocaleState(l);
  };
  return <Ctx.Provider value={{ locale, setLocale }}>{children}</Ctx.Provider>;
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
