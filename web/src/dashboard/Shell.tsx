import type { ReactNode } from "react";
import { Briefcase, Compass, FolderGit2, Home, IdCard, LogIn, LogOut, Store, UserRound } from "lucide-react";
import type { Theme } from "../kit";
import { AxpaceMark } from "../components/AxpaceMark";
import { useT } from "../i18n";
import { Link, type Route } from "../router";
import { displayName, logOut, useSession } from "../lib/session";
import type { MessageKey } from "../messages";

type Item = { href: string; label: MessageKey; icon: typeof Home; active: (r: Route) => boolean };

const ITEMS: Item[] = [
  { href: "/dashboard", label: "dash.home", icon: Home, active: (r) => r.page === "dashboard" },
  { href: "/dashboard/cards", label: "dash.cards", icon: IdCard, active: (r) => r.page === "my-cards" },
  { href: "/dashboard/profile", label: "dash.profile", icon: UserRound, active: (r) => r.page === "my-profile" },
  {
    href: "/dashboard/requests",
    label: "dash.requests",
    icon: FolderGit2,
    active: (r) => r.page === "my-requests" || r.page === "job-new" || (r.page === "my-job" && new URLSearchParams(location.search).get("from") !== "browse"),
  },
  { href: "/dashboard/work", label: "dash.work", icon: Briefcase, active: (r) => r.page === "my-work" },
];

/** 대시보드 안에서 작업환경·외주를 둘러보는 메뉴 */
const BROWSE: Item[] = [
  {
    href: "/dashboard/explore",
    label: "nav.explore",
    icon: Compass,
    active: (r) => r.page === "dash-explore" || r.page === "dash-card",
  },
  {
    href: "/dashboard/jobs",
    label: "nav.jobs",
    icon: Store,
    active: (r) => r.page === "dash-jobs" || r.page === "dash-worker" || (r.page === "my-job" && new URLSearchParams(location.search).get("from") === "browse"),
  },
];

/** 로그인 후 쓰는 화면들(대시보드·작업환경·외주)의 틀. Supabase 대시보드처럼 왼쪽 사이드바 + 위쪽 바. */
export function Shell({ route, theme, title, actions, children }: {
  route: Route;
  theme: Theme;
  title: string;
  actions?: ReactNode;
  children: ReactNode;
}) {
  const t = useT();
  const { session, ready } = useSession();
  const name = displayName(session);

  return (
    <div className="dx">
      <aside className="dx-side">
        <Link href="/" className="dx-brand" title="Axpace">
          <AxpaceMark size={22} theme={theme} />
          <span>Axpace</span>
        </Link>
        <div className="dx-navs">
          <nav className="dx-nav">
            {ITEMS.map((it) => (
              <Link key={it.href} href={it.href} className={it.active(route) ? "dx-item on" : "dx-item"}>
                <it.icon size={16} strokeWidth={1.9} aria-hidden />
                <span>{t(it.label)}</span>
              </Link>
            ))}
          </nav>
          <div className="dx-nav-label">{t("dash.browse")}</div>
          <nav className="dx-nav">
            {BROWSE.map((it) => (
              <Link key={it.href} href={it.href} className={it.active(route) ? "dx-item on" : "dx-item"}>
                <it.icon size={16} strokeWidth={1.9} aria-hidden />
                <span>{t(it.label)}</span>
              </Link>
            ))}
          </nav>
        </div>
        <div className="dx-side-foot">
          {ready &&
            (session ? (
              <div className="dx-user">
                <span className="ax-user-dot" aria-hidden>{[...(name || "?")][0].toUpperCase()}</span>
                <span className="dx-user-text">
                  <strong>{name}</strong>
                  <small>{session.user.email}</small>
                </span>
                <button type="button" className="dx-icon" onClick={() => logOut()} aria-label={t("nav.logout")} title={t("nav.logout")}>
                  <LogOut size={15} strokeWidth={1.9} />
                </button>
              </div>
            ) : (
              <Link href="/login" className="dx-item dx-login">
                <LogIn size={16} strokeWidth={1.9} aria-hidden />
                <span>{t("nav.login")}</span>
              </Link>
            ))}
        </div>
      </aside>
      <div className="dx-main">
        <header className="dx-top">
          <div className="dx-crumb">
            <Link href="/dashboard">{t("dash.title")}</Link>
            <span aria-hidden>/</span>
            <strong>{title}</strong>
          </div>
          <div className="dx-actions">{actions}</div>
        </header>
        <div className="dx-content">{children}</div>
      </div>
    </div>
  );
}
