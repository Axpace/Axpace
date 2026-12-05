import { useEffect, useState } from "react";
import type { Session } from "@supabase/supabase-js";
import { Briefcase, Compass, FolderGit2, IdCard, LayoutGrid, Package, ScanLine, X } from "lucide-react";
import "./App.css";
import { cardLink, configured, getBundle, publicApi, supabase, type CardRow } from "./lib/api";
import type { BundleSummary } from "./lib/setupPrompt";
import { EnvCardView } from "./a2ui/EnvCardView";
import { Studio, type Draft } from "./pages/Studio";
import { Explore } from "./pages/Explore";
import { Mine } from "./pages/Mine";
import { Account } from "./pages/Account";
import { Requests } from "./pages/Requests";
import { Work } from "./pages/Work";
import { Avatar, IconButton, Segmented } from "./components/ui";
import { AxpaceMark } from "./components/AxpaceMark";
import { InstallPanel } from "./components/InstallPanel";
import { detectAgents } from "./lib/local";

type Tab = "studio" | "explore" | "mine" | "requests" | "work" | "account";
const NAV = [
  { id: "studio" as const, label: "내 환경", icon: ScanLine },
  { id: "explore" as const, label: "탐색", icon: Compass },
  { id: "mine" as const, label: "내 카드", icon: LayoutGrid },
];
const NAV_JOBS = [
  { id: "requests" as const, label: "의뢰", icon: FolderGit2 },
  { id: "work" as const, label: "일감", icon: Briefcase },
];

export default function App() {
  const [tab, setTabState] = useState<Tab>(() => {
    const h = location.hash.slice(1);
    return (["studio", "explore", "mine", "requests", "work", "account"] as Tab[]).includes(h as Tab) ? (h as Tab) : "studio";
  });
  const setTab = (t: Tab) => {
    setTabState(t);
    history.replaceState(null, "", `${location.pathname}${location.search}#${t}`);
  };
  const [session, setSession] = useState<Session | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [open, setOpen] = useState<CardRow | null>(null);
  const [refresh, setRefresh] = useState(0);
  const [sheetView, setSheetView] = useState<"card" | "install">("card");
  const [myAgents, setMyAgents] = useState<string[] | undefined>();

  useEffect(() => {
    detectAgents().then((a) => a.length && setMyAgents(a.map((x) => x.name)), () => {});
  }, []);
  const [openBundle, setOpenBundle] = useState<BundleSummary | null>(null);
  useEffect(() => {
    setSheetView("card");
    setOpenBundle(null);
    if (open) getBundle(open.id).then(setOpenBundle, () => setOpenBundle(null));
  }, [open?.id]);

  useEffect(() => {
    supabase.auth.getSession().then(({ data }) => setSession(data.session));
    const { data } = supabase.auth.onAuthStateChange((_e, s) => setSession(s));
    return () => data.subscription.unsubscribe();
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setOpen(null);
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const name = (session?.user.user_metadata?.display_name as string | undefined) || session?.user.email?.split("@")[0] || "";

  return (
    <div className="shell">
      <aside className="sidebar" data-tauri-drag-region>
        <div className="traffic-space" data-tauri-drag-region />
        <div className="wordmark" data-tauri-drag-region>
          <AxpaceMark size={18} />
          <span>Axpace</span>
        </div>
        <nav className="nav">
          {NAV.map(({ id, label, icon: Icon }) => (
            <button key={id} className={tab === id ? "nav-row on" : "nav-row"} onClick={() => setTab(id)}>
              <Icon size={16} strokeWidth={1.9} aria-hidden />
              <span>{label}</span>
            </button>
          ))}
        </nav>
        <div className="nav-label">외주</div>
        <nav className="nav">
          {NAV_JOBS.map(({ id, label, icon: Icon }) => (
            <button key={id} className={tab === id ? "nav-row on" : "nav-row"} onClick={() => setTab(id)}>
              <Icon size={16} strokeWidth={1.9} aria-hidden />
              <span>{label}</span>
            </button>
          ))}
        </nav>
        <button className={tab === "account" ? "account-row on" : "account-row"} onClick={() => setTab("account")}>
          {session ? <Avatar name={name} size={22} /> : <span className="avatar avatar-empty" aria-hidden />}
          <span className="account-text">
            <span className="account-name">{session ? name : "로그인"}</span>
            {session && <span className="account-sub">{session.user.email}</span>}
          </span>
        </button>
      </aside>

      <main className="content">
        {!configured && <div className="banner">Supabase 설정이 없습니다. app/.env.local 을 확인하세요.</div>}
        {tab === "studio" && (
          <Studio
            draft={draft}
            setDraft={setDraft}
            signedIn={!!session}
            author={session ? name : undefined}
            onNeedLogin={() => setTab("account")}
            onPublished={() => setRefresh((n) => n + 1)}
          />
        )}
        {tab === "explore" && <Explore onOpen={setOpen} />}
        {tab === "mine" && (
          <Mine
            signedIn={!!session}
            refreshKey={refresh}
            onOpen={setOpen}
            onLogin={() => setTab("account")}
            onEdit={(c) => {
              setDraft({ id: c.id, profile: c.profile, visibility: c.visibility });
              setTab("studio");
            }}
          />
        )}
        {tab === "requests" && <Requests signedIn={!!session} onLogin={() => setTab("account")} onOpenCard={setOpen} />}
        {tab === "work" && <Work signedIn={!!session} onLogin={() => setTab("account")} />}
        {tab === "account" && <Account session={session} />}
      </main>

      {open && (
        <div className="sheet-backdrop" onClick={() => setOpen(null)}>
          <div className="sheet" onClick={(e) => e.stopPropagation()} role="dialog" aria-label={open.title}>
            <div className="sheet-bar">
              <Segmented
                value={sheetView}
                options={[
                  { value: "card", label: "카드", icon: IdCard },
                  { value: "install", label: "세팅 프롬프트", icon: Package },
                ]}
                onChange={setSheetView}
              />
              <a className="sheet-id" href={cardLink(open.id)} target="_blank" rel="noreferrer">웹에서 열기 <code>{cardLink(open.id).replace("https://", "")}</code></a>
              <IconButton icon={X} label="닫기" onClick={() => setOpen(null)} />
            </div>
            <div className="sheet-body">
              {sheetView === "card" ? (
                <EnvCardView profile={open.profile} author={open.author} />
              ) : (
                <div className="install-surface"><InstallPanel profile={open.profile} author={open.author} cardId={open.id} bundle={openBundle} api={publicApi} myAgents={myAgents} /></div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
