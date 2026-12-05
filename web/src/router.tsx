import { useEffect, useState, type AnchorHTMLAttributes, type MouseEvent } from "react";

// 작은 경로 라우터. 서버(worker/index.js)는 아래 경로들을 모두 index.html 로 보낸다.

export type Route =
  | { page: "home" }
  | { page: "dashboard" }
  | { page: "dash-explore" }
  | { page: "dash-card"; id: string }
  | { page: "dash-jobs"; tab: "jobs" | "workers" }
  | { page: "dash-worker"; id: string }
  | { page: "my-cards" }
  | { page: "my-profile" }
  | { page: "my-requests" }
  | { page: "my-work" }
  | { page: "my-job"; id: string }
  | { page: "worker"; id: string }
  | { page: "explore" }
  | { page: "jobs"; tab: "jobs" | "workers" }
  | { page: "job-new" }
  | { page: "job"; id: string }
  | { page: "login" }
  | { page: "signup" }
  | { page: "card"; id: string }
  | { page: "missing" };

const UUID = "([0-9a-f-]{36})";

export function parse(path: string, search = ""): Route {
  const p = path.replace(/\/+$/, "") || "/";
  if (p === "/") return { page: "home" };
  if (p === "/explore") return { page: "explore" };
  if (p === "/dashboard") return { page: "dashboard" };
  if (p === "/dashboard/explore") return { page: "dash-explore" };
  if (p === "/dashboard/cards") return { page: "my-cards" };
  let d = p.match(new RegExp(`^/dashboard/cards/${UUID}$`, "i"));
  if (d) return { page: "dash-card", id: d[1] };
  if (p === "/dashboard/profile") return { page: "my-profile" };
  if (p === "/dashboard/requests") return { page: "my-requests" };
  if (p === "/dashboard/work") return { page: "my-work" };
  if (p === "/dashboard/jobs") {
    const tab = new URLSearchParams(search).get("tab");
    return { page: "dash-jobs", tab: tab === "workers" ? "workers" : "jobs" };
  }
  d = p.match(new RegExp(`^/dashboard/jobs/${UUID}$`, "i"));
  if (d) return { page: "my-job", id: d[1] };
  d = p.match(new RegExp(`^/dashboard/workers/${UUID}$`, "i"));
  if (d) return { page: "dash-worker", id: d[1] };
  d = p.match(new RegExp(`^/workers/${UUID}$`, "i"));
  if (d) return { page: "worker", id: d[1] };
  if (p === "/jobs") {
    // 예전 주소(?tab=mine/work)는 대시보드로 보낸다
    const tab = new URLSearchParams(search).get("tab");
    if (tab === "mine") return { page: "my-requests" };
    if (tab === "work") return { page: "my-work" };
    return { page: "jobs", tab: tab === "workers" ? "workers" : "jobs" };
  }
  if (p === "/jobs/new") return { page: "job-new" };
  let m = p.match(new RegExp(`^/jobs/${UUID}$`, "i"));
  if (m) return { page: "job", id: m[1] };
  if (p === "/login") return { page: "login" };
  if (p === "/signup") return { page: "signup" };
  m = p.match(new RegExp(`^/c/${UUID}$`, "i"));
  if (m) return { page: "card", id: m[1] };
  return { page: "missing" };
}

export function navigate(to: string) {
  history.pushState(null, "", to);
  window.dispatchEvent(new PopStateEvent("popstate"));
  window.scrollTo(0, 0);
}

export function useRoute(): Route {
  const [route, setRoute] = useState(() => parse(location.pathname, location.search));
  useEffect(() => {
    const on = () => setRoute(parse(location.pathname, location.search));
    window.addEventListener("popstate", on);
    return () => window.removeEventListener("popstate", on);
  }, []);
  return route;
}

/** 같은 사이트 안 링크: 새로고침 없이 이동. #앵커는 그대로 둔다. */
export function Link({ href = "/", onClick, ...rest }: AnchorHTMLAttributes<HTMLAnchorElement> & { href: string }) {
  const go = (e: MouseEvent<HTMLAnchorElement>) => {
    onClick?.(e);
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
    const [path, hash] = href.split("#");
    if (!path || path === location.pathname) {
      if (hash) return; // 같은 페이지 앵커
    }
    e.preventDefault();
    navigate(href.startsWith("/#") ? "/" : href);
    if (hash) requestAnimationFrame(() => document.getElementById(hash)?.scrollIntoView({ behavior: "smooth" }));
  };
  return <a href={href} onClick={go} {...rest} />;
}
