import { LayoutDashboard, LogOut } from "lucide-react";
import type { Theme } from "../kit";
import { useT } from "../i18n";
import { Link, type Route } from "../router";
import { displayName, logOut, useSession } from "../lib/session";
import { AxpaceMark } from "./AxpaceMark";

export function Header({ route, theme }: { route: Route; theme: Theme }) {
  const t = useT();
  const { session, ready } = useSession();
  const tab = route.page === "explore" || route.page === "card" ? "explore" : route.page === "jobs" || route.page === "job" || route.page === "worker" ? "jobs" : null;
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
        </nav>

        <div className="ax-nav-actions">
          {ready && session ? (
            <>
              <Link href="/dashboard" className="ax-btn ax-btn-secondary ax-btn-sm ax-dash-btn">
                <LayoutDashboard size={14} strokeWidth={2} />
                {t("nav.dashboard")}
              </Link>
              <span className="ax-user" title={`${name} · ${session.user.email}`}>
                <span className="ax-user-dot" aria-hidden>{[...(name || "?")][0].toUpperCase()}</span>
              </span>
              <button type="button" className="ax-icon-btn" onClick={() => logOut()} aria-label={t("nav.logout")} title={t("nav.logout")}>
                <LogOut size={15} strokeWidth={1.9} />
              </button>
            </>
          ) : (
            ready && (
              <>
                <Link href="/login" className="ax-btn ax-btn-ghost ax-btn-sm ax-hide-sm">{t("nav.login")}</Link>
                <Link href="/signup" className="ax-btn ax-btn-primary ax-btn-sm">{t("nav.start")}</Link>
              </>
            )
          )}
        </div>
      </div>
    </header>
  );
}
