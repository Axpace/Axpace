import { useEffect, useState } from "react";
import { motion, useReducedMotion } from "motion/react";
import { ArrowRight, Lock, RotateCcw, ShieldCheck } from "lucide-react";
import type { Theme } from "./kit";
import { HeroScanDemo } from "./demos/HeroScanDemo";
import { RedactionPipelineDemo } from "./demos/RedactionPipelineDemo";
import { OutsourcingFlowDemo } from "./demos/OutsourcingFlowDemo";
import { StackLogos } from "./components/StackLogos";
import { CardExplorer } from "./components/CardExplorer";
import { VisibilityControl } from "./components/VisibilityControl";
import { WaitlistForm } from "./components/WaitlistForm";
import { Header } from "./components/Header";
import { Landing } from "./landing/Landing";
import { AxpaceMark } from "./components/AxpaceMark";
import { useT } from "./i18n";
import { Link, navigate, useRoute } from "./router";
import { consumeEmailLink } from "./lib/session";
import { CardPage } from "./card/CardPage";
import { ExplorePage } from "./pages/ExplorePage";
import { PublicJobsPage, JobDetailPage, NewJobPage } from "./pages/JobsPages";
import { WorkerPage } from "./pages/WorkerPage";
import { AuthPage } from "./pages/AuthPage";
import { Shell } from "./dashboard/Shell";
import { DashboardHome, MyCardsPage, MyRequestsPage, MyWorkPage, WorkerProfilePage } from "./dashboard/DashboardPages";
import type { MessageKey } from "./messages";

const STEPS = ["1", "2", "3", "4", "5"] as const;
const WORKER_ITEMS = ["w1", "w2", "w3", "w4"] as const;
const CLIENT_ITEMS = ["c1", "c2", "c3", "c4"] as const;

/** 기기의 라이트/다크 설정. ?theme= 는 확인용으로만 쓴다. */
function systemTheme(): Theme {
  const q = new URLSearchParams(window.location.search).get("theme");
  if (q === "light" || q === "dark") return q;
  return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}

export default function App() {
  const [theme, setTheme] = useState<Theme>(systemTheme);
  const route = useRoute();
  const t = useT();

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
  }, [theme]);

  // 기기 설정이 바뀌면 바로 따라간다.
  useEffect(() => {
    localStorage.removeItem("axpace-theme"); // 예전 버전이 저장한 선택을 지운다
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const on = () => setTheme(systemTheme());
    mq.addEventListener("change", on);
    return () => mq.removeEventListener("change", on);
  }, []);

  // 이메일 인증 링크 처리
  useEffect(() => {
    consumeEmailLink().then((r) => {
      if (r === "verified") navigate("/dashboard");
      if (r === "failed") navigate("/login?verify=failed");
    });
  }, []);

  // 랜딩 앵커(/#security 등)로 들어오면 그 위치로.
  useEffect(() => {
    if (route.page === "home" && location.hash) {
      requestAnimationFrame(() => document.getElementById(location.hash.slice(1))?.scrollIntoView());
    }
  }, [route.page]);

  const inShell = (title: string, children: React.ReactNode) => (
    <Shell route={route} theme={theme} title={title}>
      {children}
    </Shell>
  );

  // 로그인 후 쓰는 화면은 대시보드 틀 안에서 보여준다.
  switch (route.page) {
    case "dashboard":
      return inShell(t("dash.home"), <DashboardHome />);
    case "dash-explore":
      return inShell(t("nav.explore"), <ExplorePage inShell />);
    case "dash-card":
      return inShell(t("nav.explore"), <CardPage id={route.id} inShell />);
    case "dash-jobs":
      return inShell(t("nav.jobs"), <PublicJobsPage tab={route.tab} inShell />);
    case "dash-worker":
      return inShell(t("nav.jobs"), <WorkerPage id={route.id} inShell />);
    case "my-cards":
      return inShell(t("dash.cards"), <MyCardsPage />);
    case "my-profile":
      return inShell(t("dash.profile"), <WorkerProfilePage />);
    case "my-requests":
      return inShell(t("dash.requests"), <MyRequestsPage />);
    case "my-work":
      return inShell(t("dash.work"), <MyWorkPage />);
    case "my-job": {
      const fromBrowse = new URLSearchParams(location.search).get("from") === "browse";
      return inShell(fromBrowse ? t("nav.jobs") : t("dash.requests"), <JobDetailPage id={route.id} inShell />);
    }
    case "job-new":
      return inShell(t("jobs.new"), <NewJobPage />);
  }

  let body;
  switch (route.page) {
    case "home":
      body = <Landing theme={theme} />;
      break;
    case "explore":
      body = <ExplorePage />;
      break;
    case "jobs":
      body = <PublicJobsPage tab={route.tab} />;
      break;
    case "job":
      body = <JobDetailPage id={route.id} />;
      break;
    case "worker":
      body = <WorkerPage id={route.id} />;
      break;
    case "card":
      body = <CardPage id={route.id} />;
      break;
    case "login":
    case "signup":
      body = <AuthPage mode={route.page} />;
      break;
    default:
      body = (
        <section className="ax-page-section">
          <div className="ax-container ax-narrow">
            <h1 className="ax-page-title">{t("missing.title")}</h1>
            <Link href="/" className="ax-btn ax-btn-secondary">{t("missing.home")}</Link>
          </div>
        </section>
      );
  }

  return (
    <div className="ax-page">
      <Header route={route} theme={theme} />
      <main>{body}</main>
      <footer className="ax-footer">
        <div className="ax-container ax-footer-inner">
          <span className="ax-wordmark">
            <AxpaceMark size={18} theme={theme} />
            <span>Axpace</span>
          </span>
          <div className="ax-footer-links">
            <Link href="/explore">{t("nav.explore")}</Link>
            <Link href="/jobs">{t("nav.jobs")}</Link>
            <Link href="/#security">{t("nav.security")}</Link>
            <Link href="/#waitlist">{t("footer.beta")}</Link>
          </div>
          <span className="ax-footer-copy">© 2026 Axpace</span>
        </div>
      </footer>
    </div>
  );
}
