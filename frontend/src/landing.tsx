import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { ArrowUpRight, ArrowRight, Check, Layers3, FileText, SlidersHorizontal, Globe2, FolderCheck, Search, Languages, Plus } from 'lucide-react';
import { Workflow } from './ui';
import { landingDestination } from './navigation';
import './landing.css';

type Audience = 'creator' | 'client';
const copy = {
  ko: {
    creator: {
      label: '제작자', title: ['당신의 AI 작업환경을,', '다른 사람의 결과물로.'],
      intro: '잘 만든 작업 방식은 더 많은 곳에 쓰일 수 있으니까. 당신의 도구와 노하우를 소개하고, 필요한 사람의 의뢰를 받아보세요.',
      action: '작업환경 공유 시작하기', heading: '당신의 방식으로 만들고, 공유하세요.',
      stages: ['작업환경 구성', '공개 내용 선택', '의뢰 처리'],
      detail: ['사용하는 도구와 작업 단계를 하나의 작업환경으로 정리하세요.', '무엇을 제공하는지 보여주고, 공개할 정보는 직접 선택하세요.', '요청을 확인하고 결과물을 검토한 뒤 의뢰자에게 전달하세요.'],
    },
    client: {
      label: '의뢰자', title: ['필요한 결과물에 맞는', 'AI 작업환경을 만나세요.'],
      intro: '도구를 처음부터 조합할 필요 없이. 제작자의 작업 방식을 살펴보고, 원하는 결과물에 맞춰 요청을 전달하세요.',
      action: '의뢰 시작하기', heading: '필요한 일을, 잘 준비된 작업환경에.',
      stages: ['작업환경 확인', '요청 입력', '결과 확인'],
      detail: ['도구와 작업 과정, 제공 결과물을 살펴보고 원하는 작업환경을 고르세요.', '목표와 필요한 자료를 전달해 기대하는 결과를 구체적으로 알려주세요.', '전달받은 결과물을 확인하고, 지원되는 수정 범위에서 요청을 남기세요.'],
    },
    login: '로그인', signup: '회원가입', demo: '작업환경 시연', how: '이용 방법', view: '작업환경 시연 보기',
    sample: '예시 작업환경 · 실제 AI 실행 없이 살펴보세요', project: '리서치 브리프 제작',
    projectSub: '흩어진 자료를 읽고, 판단에 필요한 내용을 한눈에.', workspace: '작업환경', tools: '사용 도구',
    process: ['자료 수집', '핵심 분석', '브리프 작성', '제작자 검토'],
    closing: '잘 만든 작업 방식이\n새로운 연결의 시작이 됩니다.',
    payment: '현재 실제 결제와 정산은 지원하지 않습니다.', example: '시연용 예시이며 실제 주문이나 결과물이 아닙니다.',
    selected: '선택됨', footer: 'AI 작업환경을 공유하고, 함께 일하는 공간.',
  },
  en: {
    creator: {
      label: 'Creator', title: ['Your AI workspace.', 'Someone’s next great result.'],
      intro: 'A thoughtful way of working deserves a wider audience. Share your tools and expertise, and take on requests from people who need them.',
      action: 'Start sharing your workspace', heading: 'Build it your way. Share what it can do.',
      stages: ['Build a workspace', 'Choose what to share', 'Handle a request'],
      detail: ['Bring your tools and working steps together in one workspace.', 'Show what you deliver and choose which information to make public.', 'Review the request, check the work, and deliver it to your client.'],
    },
    client: {
      label: 'Client', title: ['Find the AI workspace', 'for the result you need.'],
      intro: 'Skip assembling every tool yourself. Explore a creator’s process and send a request shaped around the result you’re looking for.',
      action: 'Start a request', heading: 'Bring your task to a prepared workspace.',
      stages: ['Explore a workspace', 'Describe your request', 'Review the result'],
      detail: ['Compare the tools, process, and deliverables to find the right fit.', 'Share your goal and source material so your expectations are clear.', 'Review the delivery and request changes within the supported revision scope.'],
    },
    login: 'Log in', signup: 'Sign up', demo: 'Workspace demo', how: 'How it works', view: 'Explore the demo',
    sample: 'Example workspace · Explore without running AI', project: 'Research brief studio',
    projectSub: 'From scattered sources to a clear basis for your next decision.', workspace: 'Workspace', tools: 'Tools',
    process: ['Gather sources', 'Analyze findings', 'Write the brief', 'Creator review'],
    closing: 'Good ways of working\nbring people together.',
    payment: 'Payments and payouts are not currently supported.', example: 'Illustrative demo. No actual order or AI result is generated.',
    selected: 'selected', footer: 'A place to share AI workspaces and work together.',
  },
};

export function Landing({ checkSession = true }: { checkSession?: boolean }) {
  const [language, setLanguage] = useState<'ko' | 'en'>(() => localStorage.getItem('axpace-language') === 'en' ? 'en' : 'ko');
  const [audience, setAudience] = useState<Audience>('creator');
  const [step, setStep] = useState(0);
  const t = copy[language], a = t[audience], en = language === 'en';
  useEffect(() => {
    document.documentElement.lang = language;
    document.title = en ? 'Axpace — Share your AI workspace' : 'Axpace — 당신의 AI 작업환경을 공유하세요';
    localStorage.setItem('axpace-language', language);
  }, [language, en]);
  useEffect(() => {
    if (checkSession) void landingDestination(window.location).then(path => { if (path) window.location.replace(path); });
  }, [checkSession]);
  const environment = { id:'landing-demo', creator_id:'', title:t.project, summary:t.projectSub, category:'Research', tools:['OpenAI', 'MCP', 'Skills'], roles:[], steps:t.process, use_cases:[], public_fields:[], cover_color:'#eef2ff' };
  return <div className="landing">
    <a className="skip-link" href="#landing-main">{en ? 'Skip to content' : '본문으로 이동'}</a>
    <header className="landing-nav landing-width">
      <Link to="/" className="landing-brand" aria-label="Axpace"><svg viewBox="0 0 32 32" aria-hidden="true"><path d="M5 26 14 6h4l9 20h-7l-4-10-4 10H5Z" fill="currentColor"/><path d="M11 22h12" stroke="currentColor" strokeWidth="3"/></svg>axpace<span>.</span></Link>
      <nav className="landing-nav-links" aria-label={en ? 'Explore' : '소개'}><a href="#demo">{t.demo}</a><a href="#how">{t.how}</a></nav>
      <div className="landing-account"><button className="landing-language" onClick={() => setLanguage(en ? 'ko' : 'en')} aria-label={en ? '한국어로 보기' : 'View in English'}><Languages size={17}/><span>{en ? 'KO' : 'EN'}</span></button><Link to="/auth/login">{t.login}</Link><Link to="/auth/signup" className="button primary">{t.signup}<ArrowUpRight size={16}/></Link></div>
    </header>
    <main id="landing-main">
      <section className="landing-hero landing-width">
        <div className="audience-switch" role="group" aria-label={en ? 'Choose your perspective' : '이용 목적 선택'}>
          {(['creator','client'] as const).map(role => <button key={role} aria-pressed={audience === role} onClick={() => {setAudience(role);setStep(0);}}>{role === 'creator' ? <Layers3 size={18}/> : <Search size={18}/>} {t[role].label}</button>)}
        </div>
        <div className="landing-hero-row"><h1>{a.title.map(line => <span key={line}>{line}</span>)}</h1><div className="landing-hero-description"><p>{a.intro}</p><a href="#demo" className="landing-inline-link">{t.view}<ArrowRight size={18}/></a></div></div>
        <Link className="button primary landing-cta" to="/auth/signup">{a.action}<ArrowUpRight size={20}/></Link>
      </section>
      <section id="demo" className="landing-demo-wrap landing-width" aria-label={t.demo}>
        <div className="landing-demo-caption"><span><span className="demo-dot"/>{t.sample}</span><span>Axpace</span></div>
        <div className="landing-demo">
          <aside className="demo-sidebar"><div className="demo-sidebar-title"><Layers3 size={21}/>{t.workspace}</div><p>{t.project}</p><div className="demo-steps" role="group" aria-label={en ? 'Demo steps' : '시연 단계'}>{a.stages.map((label,i) => <button key={label} aria-pressed={step === i} aria-controls="demo-panel" onClick={() => setStep(i)}><span>{String(i+1).padStart(2,'0')}</span>{label}{step===i && <ArrowUpRight size={16}/>}</button>)}</div><div className="demo-sidebar-note">{audience==='creator' ? (en ? 'Your tools. Your process.' : '당신의 도구, 당신의 방식.') : (en ? 'A clear request. A clear result.' : '명확한 요청, 필요한 결과.')}<span>{en ? 'An example, ready to explore.' : '직접 눌러 살펴보세요.'}</span></div></aside>
          <div className="demo-panel" id="demo-panel"><div className="demo-panel-top"><span>{a.label} / {a.stages[step]}</span><span className="demo-example">{en ? 'Demo' : '시연'}</span></div>
            <h2>{t.project}</h2><p className="demo-subtitle">{t.projectSub}</p>
            {step === 0 && <><div className="demo-section-heading"><SlidersHorizontal size={17}/>{en ? 'A process you can understand' : '한눈에 보이는 작업 과정'}</div><Workflow environment={environment} large/><div className="demo-meta"><div><span>{t.tools}</span><strong>OpenAI · MCP · Skills</strong></div><div><span>{en ? 'Deliverables' : '제공 결과물'}</span><strong>{en ? 'Research brief + source list' : '리서치 브리프 + 출처 목록'}</strong></div></div><div className="demo-note"><Check size={18}/>{audience === 'creator' ? (en ? 'Keep your working steps in one shareable workspace.' : '내 작업 단계를 하나의 작업환경으로 소개하세요.') : (en ? 'See how the work gets done before sending your request.' : '의뢰하기 전에 어떤 과정으로 작업하는지 살펴보세요.')}</div></>}
            {step === 1 && (audience === 'creator' ? <div className="demo-public"><div className="demo-section-heading"><Globe2 size={17}/>{en ? 'Visible on your workspace' : '작업환경에 공개할 내용'}</div>{[en ? 'Tools and working steps' : '사용 도구와 작업 단계',en ? 'Example use cases' : '활용할 수 있는 작업 예시',en ? 'Deliverables and required inputs' : '제공 결과물과 필요한 입력 자료'].map(label => <div className="demo-public-row" key={label}><span>{label}</span><span><Check size={16}/>{en ? 'Public' : '공개'}</span></div>)}<p className="demo-note">{en ? 'Your API keys and private agent configuration stay private.' : 'API 키와 비공개 에이전트 설정은 공개하지 않습니다.'}</p></div> : <div className="demo-request"><div className="demo-section-heading"><FileText size={17}/>{en ? 'Request preview' : '요청 내용 예시'}</div><label>{en ? 'What do you need?' : '어떤 결과가 필요한가요?'}<textarea readOnly value={en ? 'Compare three approaches to an AI research assistant. Summarize the differences and the questions we should investigate next.' : 'AI 리서치 도우미의 세 가지 접근 방식을 비교해주세요. 주요 차이점과 다음에 검토할 질문을 브리프로 정리하고 싶습니다.'}/></label><div className="demo-attachment"><FileText size={19}/><span>{en ? 'Project-background.pdf' : '프로젝트-배경자료.pdf'}</span><span>PDF</span></div></div>)}
            {step === 2 && <div className="demo-delivery"><div className="demo-section-heading"><FolderCheck size={18}/>{audience==='creator' ? (en ? 'Review before delivery' : '전달 전 결과 검토') : (en ? 'Your delivery, in one place' : '한곳에서 확인하는 결과물')}</div><div className="demo-paper"><span>{en ? 'Research brief' : '리서치 브리프'}</span><h3>{en ? 'Three ways to approach AI research' : 'AI 리서치를 위한 세 가지 접근'}</h3><p>{en ? 'Compare source coverage, the depth of analysis, and how results are reviewed. Choose a starting point based on the decisions your team needs to make.' : '자료의 범위, 분석의 깊이, 결과 검토 방식을 비교했습니다. 팀이 내려야 할 결정에 맞춰 시작점을 선택할 수 있습니다.'}</p><div className="demo-paper-lines"><i/><i/><i/></div><div><FileText size={16}/>{en ? 'Brief.pdf + Sources.md' : '브리프.pdf + 출처목록.md'}</div></div></div>}
          </div>
        </div><p className="landing-demo-disclaimer">{t.example}</p>
      </section>
      <section id="how" className="landing-how landing-width"><h2>{a.heading}</h2><div className="landing-how-grid">{a.stages.map((label,i) => <article key={label}><span className="landing-step-number">{i+1}</span><h3>{label}</h3><p>{a.detail[i]}</p></article>)}</div></section>
      <section className="landing-closing"><div className="landing-width"><Plus size={38} strokeWidth={1}/><h2>{t.closing}</h2><Link className="button landing-closing-button" to="/auth/signup">{a.action}<ArrowUpRight size={19}/></Link><p>{t.payment}</p></div></section>
    </main>
    <footer className="landing-footer landing-width"><div><strong>axpace.</strong><p>{t.footer}</p></div><span>© {new Date().getFullYear()} Axpace</span><Link to="/auth/login">{t.login}<ArrowUpRight size={16}/></Link></footer>
  </div>;
}
