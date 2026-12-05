import { Languages, LogOut, Moon, Sun } from "lucide-react";
import type { Theme } from "../kit";
import { useLocale, useT } from "../i18n";
import { Link, type Route } from "../router";
import { displayName, logOut, useSession } from "../lib/session";
import { AxpaceMark } from "./AxpaceMark";

export function Header({ route, theme, onToggleTheme }: { route: Route; theme: Theme; onToggleTheme: () => void }) {
  const t = useT();
  const { locale, setLocale } = useLocale();
  const { session, ready } = useSession();
  const tab = route.page === "explore" || route.page === "card" ? "explore" : route.page.startsWith("job") ? "jobs" : null;
  const name = displayName(session);

  return (
    <header className="ax-nav-wrap">
      <div className="ax-container ax-nav">
        <Link href="/" className="ax-wordmark">
          <AxpaceMark size={22} theme={theme} />
          <span>Axpace</span>
        </Link>

        <nav className="ax-nav-links ax-nav-tabs" aria-label="Primary navigation">
          <Link href="/explore" className="ax-nav-link" aria-current={tab === "explore" ? "page" : undefined}>
            {t("nav.explore")}
          </Link>
          <Link href="/jobs" className="ax-nav-link" aria-current={tab === "jobs" ? "page" : undefined}>
            {t("nav.jobs")}
          </Link>
          <Link href="/#security" className="ax-nav-link ax-nav-link--minor">
            {t("nav.security")}
          </Link>
        </nav>

        <div className="ax-nav-actions">
          <button
            type="button"
            className="ax-icon-btn ax-lang-btn"
            onClick={() => setLocale(locale === "ko" ? "en" : "ko")}
            aria-label={t("nav.lang")}
            title={t("nav.lang")}
          >
            <Languages size={15} strokeWidth={1.9} />
            <span>{locale === "ko" ? "EN" : "한"}</span>
          </button>
          <button
            type="button"
            className="ax-icon-btn"
            onClick={onToggleTheme}
            aria-label={theme === "light" ? t("nav.theme.dark") : t("nav.theme.light")}
          >
            {theme === "light" ? <Moon size={16} strokeWidth={1.9} /> : <Sun size={16} strokeWidth={1.9} />}
          </button>
          {ready && session ? (
            <>
              <span className="ax-user" title={session.user.email}>
                <span className="ax-user-dot" aria-hidden>{[...(name || "?")][0].toUpperCase()}</span>
                <span className="ax-user-name">{name}</span>
              </span>
              <button type="button" className="ax-icon-btn" onClick={() => logOut()} aria-label={t("nav.logout")} title={t("nav.logout")}>
                <LogOut size={15} strokeWidth={1.9} />
              </button>
            </>
          ) : (
            ready && (
              <>
                <Link href="/login" className="ax-btn ax-btn-ghost ax-btn-sm ax-hide-sm">{t("nav.login")}</Link>
                <Link href="/signup" className="ax-btn ax-btn-primary ax-btn-sm">{t("nav.signup")}</Link>
              </>
            )
          )}
        </div>
      </div>
    </header>
  );
}
