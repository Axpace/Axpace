import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import {
  BrowserRouter,
  NavLink,
  Routes,
  Route,
  Link,
  useLocation,
  useNavigate,
  Navigate,
} from "react-router-dom";
import {
  ArrowUpRight,
  ArrowRight,
  Compass,
  Layers3,
  FolderCheck,
  Workflow as WorkflowIcon,
  Cable,
  LogOut,
  Languages,
  Menu,
  X,
  LoaderCircle,
  AlertCircle,
  ChevronDown,
  CircleHelp,
  Monitor,
} from "lucide-react";
import { api, login, logout, refresh } from "./api";
import { SignUp } from "./signup";
import { PasswordAccess } from "./password-access";
import { parseAuthLink } from "./auth-link";
import { safeReturnTo } from "./navigation";
import { Landing } from "./landing";
import { translate, type Language } from "./i18n";
import { AppContext, Avatar, Workflow } from "./ui";
import {
  Gallery,
  WorkspaceDetail,
  CreatorProfile,
  MyWorkspace,
  EnvironmentEditor,
  ProductEditor,
} from "./workspaces";
import { AgentSettings, AgentEditor, Connections } from "./settings";
import { Orders, OrderDetail } from "./orders";
import type { User, Health } from "./types";

type NativeTools = { title: Record<Language, string>; content: ReactNode };

function Brand({ light = false }: { light?: boolean }) {
  return (
    <Link to="/app" className={`brand ${light ? "light" : ""}`}>
      <span className="brand-mark">
        <svg viewBox="0 0 32 32" fill="none">
          <path d="M5 26 14 6h4l9 20h-7l-4-10-4 10H5Z" fill="currentColor" />
          <path d="M11 22h12" stroke="currentColor" strokeWidth="3" />
        </svg>
      </span>
      <span>
        axpace<span className="brand-dot">.</span>
      </span>
    </Link>
  );
}
function SignIn({
  onLogin,
  language,
  setLanguage,
  health,
  checkHealth,
}: {
  onLogin: (user: User) => void;
  language: Language;
  setLanguage: (l: Language) => void;
  health: (Health & { mode?: string }) | null;
  checkHealth: () => void;
}) {
  const t = (key: string) => translate(language, key);
  const [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  const unready =
    health?.configured === false ||
    health?.ready === false ||
    (health?.supabase_configured === false && health?.mode !== "local");
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setBusy(true);
    setError("");
    try {
      onLogin(
        await login(String(form.get("email")), String(form.get("password"))),
      );
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="login-page">
      <aside className="login-art">
        <Brand light />
        <div className="login-art-copy">
          <div className="beta-label">
            <span />
            {health?.mode === "supabase" ? (language === "ko" ? "Axpace 계정" : "Axpace account") : t("privateBeta")}
          </div>
          <h1>{t("welcome")}</h1>
          <p>{t("welcomeSub")}</p>
        </div>
        <div className="login-workflow">
          <span className="illustration-label">{t("loginIllustration")}</span>
          <Workflow
            large
            environment={{
              id: "illustration",
              creator_id: "",
              title: "",
              summary: "",
              category: "",
              tools: ["OpenAI", "MCP", "Skills"],
              roles: [],
              steps: [
                t("welcomeDiagramInput"),
                t("welcomeDiagramAgent"),
                t("welcomeDiagramReview"),
                t("welcomeDiagramOutput"),
              ],
              use_cases: [],
              public_fields: [],
              cover_color: "#eef2ff",
            }}
          />
          <div className="login-diagram-note">
            <span className="note-line" />
            {t("workflowHint")}
          </div>
        </div>
        <div className="login-art-footer">
          <span>Axpace</span>
          <span>{t("testOnly")}</span>
        </div>
      </aside>
      <main className="login-main">
        <div className="login-top">
          <span>Axpace</span>
          <button
            className="language-button"
            onClick={() => setLanguage(language === "ko" ? "en" : "ko")}
          >
            <Languages size={17} />
            {language === "ko" ? "English" : "한국어"}
          </button>
        </div>
        <div className="login-form-wrap">
          <div className="login-symbol">
            <Layers3 size={28} />
          </div>
          <h2>{t("loginTitle")}</h2>
          <p>{health?.mode === "supabase" ? (language === "ko" ? "이메일 인증을 마친 Axpace 계정으로 로그인하세요." : "Sign in with your verified Axpace account.") : t("loginHint")}</p>
          {unready && (
            <div className="setup-box">
              <AlertCircle size={20} />
              <div>
                <strong>{t("setupTitle")}</strong>
                <p>{t("setupHint")}</p>
                <button className="text-button" onClick={checkHealth}>
                  {t("checkAgain")}
                </button>
              </div>
            </div>
          )}
          <form onSubmit={submit} className="login-form">
            <label className="field">
              <span className="field-label">{t("email")}</span>
              <input
                name="email"
                type="email"
                autoComplete="username"
                required
                placeholder="you@example.com"
                disabled={busy}
              />
            </label>
            <label className="field">
              <span className="field-label">{t("password")}</span>
              <input
                name="password"
                type="password"
                autoComplete="current-password"
                required
                placeholder="••••••••••"
                disabled={busy}
              />
            </label>
            {error && (
              <div className="inline-error" role="alert">
                {error}
              </div>
            )}
            <button
              className="button primary login-submit"
              disabled={busy || unready}
            >
              {busy ? <LoaderCircle size={18} className="spin" /> : null}
              {t("signIn")}
              <ArrowRight size={18} />
            </button>
          </form>
          {health?.mode === "supabase" && <p><Link to="/auth/signup">{language === "ko" ? "회원가입" : "Sign up"}</Link> · <Link to="/auth/password">{language === "ko" ? "비밀번호 설정 또는 재설정" : "Set or reset password"}</Link></p>}
          <p className="account-hint">
            <CircleHelp size={15} />
            {health?.mode === "supabase" ? (language === "ko" ? "Axpace와 Terrarium에서 같은 계정을 사용할 수 있습니다." : "Use the same account in Axpace and Terrarium.") : t("accountHint")}
          </p>
        </div>
        <footer className="login-footer">
          © {new Date().getFullYear()} Axpace<span>{t("paymentNote")}</span>
        </footer>
      </main>
    </div>
  );
}
export function Shell({
  user,
  onLogout,
  language,
  setLanguage,
  health,
  nativeTools,
}: {
  user: User;
  onLogout: () => void;
  language: Language;
  setLanguage: (l: Language) => void;
  health: (Health & { mode?: string }) | null;
  nativeTools?: NativeTools;
}) {
  const t = (key: string) => translate(language, key),
    [menu, setMenu] = useState(false),
    [toast, setToast] = useState("");
  const location = useLocation();
  const [toolsVisited, setToolsVisited] = useState(location.pathname === '/device');
  useEffect(() => {
    setMenu(false);
    window.scrollTo(0, 0);
    if (location.pathname === '/device') setToolsVisited(true);
  }, [location.pathname]);
  useEffect(() => {
    if (toast) {
      const timer = setTimeout(() => setToast(""), 4000);
      return () => clearTimeout(timer);
    }
  }, [toast]);
  const nav = [
    { to: "/app", label: "discover", icon: Compass },
    { to: "/my-workspaces", label: "workspace", icon: Layers3 },
    { to: "/orders", label: "orders", icon: FolderCheck },
    ...(health?.managed_execution ? [{ to: "/agents", label: "agents", icon: WorkflowIcon }] : []),
    { to: "/connections", label: "connections", icon: Cable },
    ...(nativeTools ? [{ to: '/device', label: nativeTools.title[language], icon: Monitor }] : []),
  ];
  return (
    <AppContext.Provider value={{ user, language, t, notify: setToast, managedExecution: health?.managed_execution === true, maxFileBytes: health?.max_file_bytes }}>
      <a href="#main-content" className="skip-link">
        {t("skip")}
      </a>
      {menu && (
        <button
          className="sidebar-scrim"
          aria-label={t("close")}
          onClick={() => setMenu(false)}
        />
      )}
      <aside className={`sidebar ${menu ? "open" : ""}`}>
        <Brand />
        <div className="workspace-switch">
          <span className="workspace-emblem">A</span>
          <div>
            <strong>Axpace</strong>
            <span>{health?.mode === "supabase" ? (language === "ko" ? "Axpace 계정" : "Axpace account") : t("privateBeta")}</span>
          </div>
          <ChevronDown size={15} />
        </div>
        <nav aria-label={t("mobileMenu")}>
          {nav.map(({ to, label, icon: Icon }, i) => (
            <NavLink
              to={to}
              key={to}
              end={to === "/app"}
              className={({ isActive }) =>
                `nav-item ${isActive ? "active" : ""} ${i === 3 ? "nav-separated" : ""}`
              }
            >
              <Icon size={19} />
              <span>{to === '/device' ? label : t(label)}</span>
              {i === 0 && <ArrowUpRight size={15} className="nav-trailing" />}
            </NavLink>
          ))}
        </nav>
        <div className="sidebar-bottom">
          <div className="prototype-note">
            <span className="tiny-spark">✳</span>
            <strong>{health?.mode === "supabase" ? (language === "ko" ? "Axpace 계정" : "Axpace account") : t("privateBeta")}</strong>
            <p>{t("paymentNote")}</p>
          </div>
          <button
            className="language-button"
            onClick={() => setLanguage(language === "ko" ? "en" : "ko")}
          >
            <Languages size={17} />
            <span>{language === "ko" ? "한국어" : "English"}</span>
            <span className="language-short">
              {language === "ko" ? "EN" : "KO"}
            </span>
          </button>
          <div className="user-box">
            <Avatar name={user.display_name || user.email} />
            <div>
              <Link to={`/creators/${user.id}`}>
                {user.display_name || user.email.split("@")[0]}
              </Link>
              <span>{user.email}</span>
            </div>
            <button
              className="icon-button"
              title={t("signOut")}
              onClick={onLogout}
              aria-label={t("signOut")}
            >
              <LogOut size={17} />
            </button>
          </div>
        </div>
      </aside>
      <div className="app-body">
        <header className="topbar">
          <button
            className="icon-button mobile-menu"
            aria-label={t("mobileMenu")}
            onClick={() => setMenu(!menu)}
          >
            {menu ? <X size={21} /> : <Menu size={21} />}
          </button>
          <div className="breadcrumb">
            <span>Axpace</span>
            <span>/</span>
            <strong>
              {location.pathname === '/device' && nativeTools ? nativeTools.title[language] : t(
                nav.find((n) =>
                  n.to === "/app"
                    ? location.pathname === "/app"
                    : location.pathname.startsWith(n.to),
                )?.label ||
                  (location.pathname.startsWith("/workspaces/")
                    ? "environments"
                    : location.pathname.startsWith("/products/")
                      ? "products"
                      : location.pathname.startsWith("/creators/")
                        ? "creators"
                        : "workspace"),
              )}
            </strong>
          </div>
          <div className="topbar-right">
            <span className="local-indicator">
              <span />
              {health?.mode === "local"
                ? language === "ko"
                  ? "로컬 테스트 모드"
                  : "Local test mode"
                : t("connectedStatus")}
            </span>
            <Avatar name={user.display_name || user.email} small />
          </div>
        </header>
        <main id="main-content" className="main-content">
          {nativeTools && toolsVisited && <div hidden={location.pathname !== '/device'}>{nativeTools.content}</div>}
          <Routes>
            {nativeTools && <Route path="/device" element={null} />}
            <Route path="/app" element={<Gallery />} />
            <Route path="/my-workspaces" element={<MyWorkspace />} />
            <Route path="/workspaces/new" element={<EnvironmentEditor />} />
            <Route path="/workspaces/:id" element={<WorkspaceDetail />} />
            <Route
              path="/workspaces/:id/edit"
              element={<EnvironmentEditor />}
            />
            <Route path="/products/new" element={<ProductEditor />} />
            <Route path="/products/:id/edit" element={<ProductEditor />} />
            <Route path="/creators/:id" element={<CreatorProfile />} />
            <Route path="/orders" element={<Orders />} />
            <Route path="/orders/:id" element={<OrderDetail />} />
            <Route path="/agents" element={health?.managed_execution ? <AgentSettings /> : <Navigate to="/connections" replace />} />
            <Route path="/agents/new" element={health?.managed_execution ? <AgentEditor /> : <Navigate to="/connections" replace />} />
            <Route path="/agents/:id/edit" element={health?.managed_execution ? <AgentEditor /> : <Navigate to="/connections" replace />} />
            <Route path="/connections" element={<Connections />} />
            <Route
              path="*"
              element={
                <div className="empty">
                  <h1>{t("notFound")}</h1>
                  <Link to="/app" className="button primary">
                    {t("discover")}
                  </Link>
                </div>
              }
            />
          </Routes>
        </main>
        <footer className="app-footer">
          <span>
            Axpace<span className="footer-dot">✳</span>
            {health?.mode === "supabase" ? (language === "ko" ? "Axpace 계정" : "Axpace account") : t("privateBeta")}
          </span>
          <span>{t("testOnly")}</span>
        </footer>
      </div>
      {toast && (
        <div className="toast" role="status">
          <span>✓</span>
          {toast}
          <button
            className="icon-button"
            aria-label={t("close")}
            onClick={() => setToast("")}
          >
            <X size={16} />
          </button>
        </div>
      )}
    </AppContext.Provider>
  );
}
export function AppContent({ nativeTools, onSignOut }: { nativeTools?: NativeTools; onSignOut?: () => Promise<void> } = {}) {
  const location = useLocation(), navigate = useNavigate();
  const [language, setLanguageState] = useState<Language>(() =>
      localStorage.getItem("axpace-language") === "en" ? "en" : "ko",
    ),
    [user, setUser] = useState<User | null>(null),
    [ready, setReady] = useState(false),
    [health, setHealth] = useState<(Health & { mode?: string }) | null>(null);
  const setLanguage = (value: Language) => {
    setLanguageState(value);
    localStorage.setItem("axpace-language", value);
  };
  const checkHealth = () =>
    api<Health>("/health")
      .then(setHealth)
      .catch(() => setHealth({ configured: false }));
  useEffect(() => {
    const receiveLink = () => {
      if (parseAuthLink(window.location.hash).present) window.location.reload();
    };
    window.addEventListener("hashchange", receiveLink);
    return () => window.removeEventListener("hashchange", receiveLink);
  }, []);
  useEffect(() => {
    document.documentElement.lang = language;
    document.title = translate(language, "documentTitle");
  }, [language]);
  useEffect(() => {
    let mounted = true;
    void checkHealth();
    void (async () => {
      try {
        if (await refresh()) {
          const me = await api<User>("/me");
          if (mounted) setUser(me);
        }
      } catch {
        if (mounted) setUser(null);
      } finally {
        if (mounted) setReady(true);
      }
    })();
    return () => {
      mounted = false;
    };
  }, []);
  if (['/auth/password', '/auth/confirm'].includes(location.pathname)) return <PasswordAccess key={location.pathname} language={language} />;
  if (!ready) return <div className="boot"><div className="boot-brand">axpace.</div><LoaderCircle className="spin" size={22} /></div>;
  if (location.pathname === '/') return user ? <Navigate to="/app" replace /> : <Landing checkSession={false} />;
  if (user) {
    if (['/auth/login', '/auth/signup'].includes(location.pathname)) return <Navigate to={safeReturnTo(location.state?.returnTo)} replace />;
    return <Shell user={user} language={language} setLanguage={setLanguage} health={health} nativeTools={nativeTools}
      onLogout={() => { void logout().catch(() => {}).finally(async () => { try { await onSignOut?.(); } finally { setUser(null); navigate('/', { replace: true }); } }); }} />;
  }
  if (location.pathname === '/auth/signup') return <SignUp language={language} />;
  if (location.pathname !== '/auth/login') return <Navigate to="/auth/login" replace state={{returnTo: location.pathname + location.search}} />;
  return <SignIn onLogin={(nextUser) => { setUser(nextUser); navigate(safeReturnTo(location.state?.returnTo), {replace:true}); }}
    language={language} setLanguage={setLanguage} health={health} checkHealth={checkHealth} />;
}

export default function App() {
  return <BrowserRouter><AppContent /></BrowserRouter>;
}
