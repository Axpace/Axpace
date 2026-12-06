import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowLeft, Box, Briefcase, FolderLock, FolderOpen, Play, Send, Square } from "lucide-react";
import { listMine, type CardRow } from "../lib/api";
import {
  getJob,
  listDeliveries,
  listInputs,
  listInvitations,
  listMyWork,
  listOpenJobs,
  makeOffer,
  markRunning,
  myOffers,
  submitDelivery,
  won,
  type DeliveryRow,
  type Job,
  type Offer,
} from "../lib/jobs";
import {
  buildJobPrompt,
  cancelRun,
  deliverJob,
  jobChanges,
  onJobLog,
  prepareWorkspace,
  runJob,
  runnerStatus,
  type Changes,
  type LogEvent,
  type RunnerStatus,
  type RunResult,
  type Workspace,
} from "../lib/runner";
import { inTauri } from "../lib/local";
import { findSecrets } from "../lib/redact";
import { Button, Empty, PageHeader, Segmented, Spinner } from "../components/ui";
import { DeliveryView, JobMeta, StatusBadge } from "./Requests";

/** 내 카드 태그·스킬과 의뢰 태그가 겹치는 정도. */
function matchScore(job: Job, cards: CardRow[]) {
  if (!job.tags.length || !cards.length) return 0;
  const mine = new Set(cards.flatMap((c) => [...c.tags, ...c.profile.skills.map((s) => s.name), ...c.profile.languages.map((l) => l.name.toLowerCase())]));
  return job.tags.filter((t) => mine.has(t)).length;
}

/* ---------------- 열린 의뢰: 지원 ---------------- */

function OpenJob({ job, cards, offer, onDone, onBack }: { job: Job; cards: CardRow[]; offer?: Offer; onDone: () => void; onBack: () => void }) {
  const usable = cards.filter((c) => c.visibility !== "private");
  const [cardId, setCardId] = useState(usable[0]?.id ?? "");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const send = async () => {
    setBusy(true);
    setError("");
    try {
      await makeOffer(job.id, cardId || null, message.trim());
      onDone();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="job-detail">
      <button className="text-link back" onClick={onBack}><ArrowLeft size={14} aria-hidden /> 일감</button>
      <div className="job-head">
        <div className="job-title">{job.title}</div>
        <StatusBadge status={job.status} />
      </div>
      <JobMeta job={job} />
      {job.invited_worker_id && <p className="invite-note">나에게만 보낸 지명 의뢰입니다. 지원하면 의뢰자가 바로 배정할 수 있습니다.</p>}
      <p className="hint">의뢰자 {job.requester}{job.tags.length ? ` · ${job.tags.map((t) => `#${t}`).join(" ")}` : ""}</p>
      <pre className="job-body">{job.description}</pre>
      {job.acceptance && <div className="job-section"><div className="job-section-title">완료 조건</div><pre className="job-body">{job.acceptance}</pre></div>}
      <div className="job-section">
        <div className="job-section-title">지원하기</div>
        {offer ? (
          <p className="msg msg-ok">지원했습니다 ({offer.status === "pending" ? "검토 중" : offer.status}).</p>
        ) : (
          <>
            <label className="field">
              <span className="field-label">보여줄 작업환경 카드</span>
              <select value={cardId} onChange={(e) => setCardId(e.target.value)} className="select">
                <option value="">카드 없이 지원</option>
                {usable.map((c) => <option key={c.id} value={c.id}>{c.title}</option>)}
              </select>
              {!usable.length && <span className="hint">공개 또는 링크 카드가 있으면 의뢰자가 내 환경을 볼 수 있습니다.</span>}
            </label>
            <label className="field">
              <span className="field-label">한마디</span>
              <textarea rows={3} value={message} onChange={(e) => setMessage(e.target.value)} maxLength={2000} placeholder="어떻게 진행할지, 예상 기간 등" />
            </label>
            {error && <p className="msg msg-error">{error}</p>}
            <div className="row-end"><Button variant="primary" icon={Send} disabled={busy} onClick={send}>지원</Button></div>
          </>
        )}
      </div>
    </div>
  );
}

/* ---------------- 내 작업: 실행 ---------------- */

type Line = { kind: LogEvent["kind"]; text: string };

function RunPanel({ job, onChanged }: { job: Job; onChanged: () => void }) {
  const [status, setStatus] = useState<RunnerStatus | null>(null);
  const [agent, setAgent] = useState<"claude" | "codex">("claude");
  const [isolation, setIsolation] = useState<"folder" | "container">("folder");
  const [note, setNote] = useState("");
  const [ws, setWs] = useState<Workspace | null>(null);
  const [phase, setPhase] = useState<"idle" | "preparing" | "running" | "done" | "delivering">("idle");
  const [lines, setLines] = useState<Line[]>([]);
  const [result, setResult] = useState<RunResult | null>(null);
  const [changes, setChanges] = useState<Changes | null>(null);
  const [summary, setSummary] = useState("");
  const [push, setPush] = useState(false);
  const [leaks, setLeaks] = useState<{ file: string; kind: string; sample: string }[]>([]);
  const [leakOk, setLeakOk] = useState(false);
  const [error, setError] = useState("");
  const logRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    runnerStatus().then((s) => {
      setStatus(s);
      if (!s.claude && s.codex) setAgent("codex");
    }, (e) => setError(String(e)));
    const un = onJobLog(job.id, (e) => setLines((l) => [...l.slice(-400), { kind: e.kind, text: e.text }]));
    return () => {
      un.then((f) => f());
    };
  }, [job.id]);

  useEffect(() => {
    logRef.current?.scrollTo({ top: logRef.current.scrollHeight });
  }, [lines]);

  const prompt = useMemo(() => buildJobPrompt(job, note), [job, note]);
  const containerOk = status?.docker_running && (agent === "claude" ? status.anthropic_key : status.openai_key);

  const prepare = async () => {
    setPhase("preparing");
    setError("");
    try {
      const inputs = job.kind === "files" ? await listInputs(job.id) : [];
      setWs(await prepareWorkspace(job, inputs));
      setPhase("idle");
    } catch (e) {
      setError(String(e));
      setPhase("idle");
    }
  };

  const run = async () => {
    setPhase("running");
    setError("");
    setLines([]);
    setResult(null);
    try {
      if (job.status === "assigned") await markRunning(job.id);
      const r = await runJob(job.id, agent, isolation, prompt);
      setResult(r);
      setSummary(r.summary);
      setChanges(await jobChanges(job.id));
      setPhase("done");
      onChanged();
    } catch (e) {
      setError(String(e));
      setPhase("idle");
    }
  };

  const deliver = async () => {
    setPhase("delivering");
    setError("");
    try {
      // 먼저 patch·결과 파일만 만들고(푸시 없이) 검사한다.
      let d = await deliverJob(job.id, job.kind, `Axpace: ${job.title}`, false);
      // 올리기 전에 결과물에서 비밀값을 찾는다. 찾으면 작업자가 확인해야 전달된다.
      const found = d.files.flatMap(([name, b64]) => {
        const text = new TextDecoder("utf-8", { fatal: false }).decode(Uint8Array.from(atob(b64), (c) => c.charCodeAt(0)));
        return text.includes("\u0000") ? [] : findSecrets(text).map((x) => ({ file: name, ...x }));
      });
      found.push(...findSecrets(summary).map((x) => ({ file: "보고", ...x })));
      if (found.length && !leakOk) {
        setLeaks(found);
        setPhase("done");
        return;
      }
      if (push && job.kind === "repo") d = await deliverJob(job.id, job.kind, `Axpace: ${job.title}`, true);
      await submitDelivery({
        job,
        agent,
        isolation,
        summary,
        changedFiles: changes?.files ?? [],
        branchUrl: d.branch_url,
        files: d.files,
        logExcerpt: result?.log_excerpt ?? "",
      });
      setPhase("idle");
      onChanged();
    } catch (e) {
      setError(String(e));
      setPhase("done");
    }
  };

  if (!inTauri) return <p className="hint">실행은 데스크톱 앱에서만 할 수 있습니다.</p>;

  return (
    <div className="run">
      <div className="run-grid">
        <div className="field">
          <span className="field-label">에이전트</span>
          <Segmented
            value={agent}
            onChange={setAgent}
            options={[
              ...(status?.claude !== false ? [{ value: "claude" as const, label: "Claude Code" }] : []),
              ...(status?.codex !== false ? [{ value: "codex" as const, label: "Codex" }] : []),
            ]}
          />
        </div>
        <div className="field">
          <span className="field-label">격리 방식</span>
          <Segmented
            value={isolation}
            onChange={setIsolation}
            options={[
              { value: "folder", label: "작업 폴더", icon: FolderLock },
              { value: "container", label: "컨테이너", icon: Box },
            ]}
          />
        </div>
      </div>
      <p className="iso-note">
        {isolation === "folder"
          ? agent === "claude"
            ? "작업 공간에만 쓸 수 있고, ~/.ssh·~/.config 같은 민감한 곳은 읽을 수 없습니다. 네트워크는 패키지 저장소와 GitHub만 열립니다."
            : "작업 공간에만 쓸 수 있고 네트워크는 막힙니다. Codex는 홈 폴더 파일을 읽을 수 있으니, 민감한 작업이면 컨테이너를 고르세요."
          : status && !status.docker_running
            ? "Docker가 실행 중이 아닙니다. Docker Desktop을 켜세요."
            : !containerOk
              ? agent === "claude"
                ? "컨테이너에는 로그인 정보가 없어 ANTHROPIC_API_KEY 나 CLAUDE_CODE_OAUTH_TOKEN 환경변수가 필요합니다. 구독을 쓰려면 터미널에서 claude setup-token 으로 토큰을 만들어 셸 설정에 넣으세요."
                : "컨테이너에는 로그인 정보가 없어 OPENAI_API_KEY 환경변수가 필요합니다."
              : "작업 공간만 컨테이너에 연결되고, 이 컴퓨터의 다른 파일은 보이지 않습니다. 처음 한 번 실행 이미지를 만듭니다."}
      </p>

      <label className="field">
        <span className="field-label">작업자 메모 (에이전트에게 추가로 줄 지시)</span>
        <textarea rows={2} value={note} onChange={(e) => setNote(e.target.value)} placeholder="예: 테스트는 pnpm test로 돌릴 것" />
      </label>
      <details className="prompt-preview">
        <summary>에이전트에게 줄 지시 보기</summary>
        <pre>{prompt}</pre>
      </details>

      <div className="run-actions">
        <Button icon={FolderOpen} onClick={prepare} disabled={phase !== "idle" && phase !== "done"}>
          {phase === "preparing" ? "준비 중…" : ws ? "작업 공간 다시 확인" : "작업 공간 준비"}
        </Button>
        {phase === "running" ? (
          <Button variant="danger" icon={Square} onClick={() => cancelRun(job.id)}>중지</Button>
        ) : (
          <Button variant="primary" icon={Play} onClick={run} disabled={!ws || phase !== "idle" && phase !== "done" || (isolation === "container" && !containerOk)}>
            실행
          </Button>
        )}
        {ws && <span className="hint mono">{ws.path} · {ws.files}개 파일</span>}
      </div>

      {(lines.length > 0 || phase === "running") && (
        <div className="log" ref={logRef}>
          {lines.map((l, i) => (
            <div key={i} className={`log-line log-${l.kind}`}>{l.text}</div>
          ))}
          {phase === "running" && <div className="log-line log-info"><Spinner size={11} /> 진행 중…</div>}
        </div>
      )}

      {phase !== "running" && result && (
        <div className="job-section">
          <div className="job-section-title">결과 확인 후 전달</div>
          {changes && (
            <details className="delivery-files" open={changes.files.length < 15}>
              <summary>{job.kind === "repo" ? `바뀐 파일 ${changes.files.length}개` : `결과 파일 ${changes.outputs.length}개`}</summary>
              <ul>{(job.kind === "repo" ? changes.files : changes.outputs).map((f) => <li key={f}><code>{f}</code></li>)}</ul>
            </details>
          )}
          <label className="field">
            <span className="field-label">의뢰자에게 보낼 보고</span>
            <textarea rows={6} value={summary} onChange={(e) => setSummary(e.target.value)} maxLength={8000} />
          </label>
          {job.kind === "repo" && (
            <label className="share-row">
              <input type="checkbox" checked={push} onChange={(e) => setPush(e.target.checked)} />
              <span>저장소에 브랜치로도 올리기 (쓰기 권한 필요)</span>
            </label>
          )}
          <p className="hint">전달 전에 작업 공간({ws?.path})에서 결과를 직접 확인하세요. {job.kind === "repo" ? "변경 내용은 patch 파일로 전달됩니다." : "output/ 폴더의 파일이 전달됩니다."}</p>
          {leaks.length > 0 && (
            <div className="leak">
              <div className="leak-title">비밀값으로 보이는 내용이 {leaks.length}곳 있어 전달을 멈췄습니다</div>
              <ul>{leaks.slice(0, 12).map((l, i) => <li key={i}><code>{l.file}</code> · {l.kind} <code>{l.sample}</code></li>)}</ul>
              <p className="hint">작업 공간에서 지운 뒤 다시 전달하세요. 실제 비밀값이 아니라면 아래를 체크하세요.</p>
              <label className="share-row">
                <input type="checkbox" checked={leakOk} onChange={(e) => setLeakOk(e.target.checked)} />
                <span>확인했고 비밀값이 아닙니다</span>
              </label>
            </div>
          )}
          <div className="row-end">
            <Button variant="primary" icon={Send} onClick={deliver} disabled={phase === "delivering" || !summary.trim() || (leaks.length > 0 && !leakOk)}>
              {phase === "delivering" ? "전달 중…" : "결과 전달"}
            </Button>
          </div>
        </div>
      )}
      {error && <p className="msg msg-error">{error}</p>}
    </div>
  );
}

function MyJob({ jobId, onBack }: { jobId: string; onBack: () => void }) {
  const [job, setJob] = useState<Job | null>(null);
  const [deliveries, setDeliveries] = useState<DeliveryRow[]>([]);
  const load = async () => {
    const j = await getJob(jobId);
    setJob(j);
    if (j) setDeliveries(await listDeliveries(j.id));
  };
  useEffect(() => {
    load();
  }, [jobId]);
  if (!job) return <div className="loading-line"><Spinner /> 불러오는 중</div>;
  return (
    <div className="job-detail">
      <button className="text-link back" onClick={onBack}><ArrowLeft size={14} aria-hidden /> 내 작업</button>
      <div className="job-head">
        <div className="job-title">{job.title}</div>
        <StatusBadge status={job.status} />
      </div>
      <JobMeta job={job} />
      <p className="hint">의뢰자 {job.requester}{job.kind === "repo" ? ` · ${job.repo_url}` : ""}</p>
      <pre className="job-body">{job.description}</pre>
      {job.acceptance && <div className="job-section"><div className="job-section-title">완료 조건</div><pre className="job-body">{job.acceptance}</pre></div>}
      {job.revision_note && ["assigned", "running"].includes(job.status) && (
        <div className="job-section revision"><div className="job-section-title">수정 요청 ({job.revisions}회째)</div><pre className="job-body">{job.revision_note}</pre></div>
      )}
      {["assigned", "running"].includes(job.status) && (
        <div className="job-section"><div className="job-section-title">실행</div><RunPanel job={job} onChanged={load} /></div>
      )}
      {deliveries.length > 0 && (
        <div className="job-section">
          <div className="job-section-title">전달 기록</div>
          {deliveries.map((d) => <DeliveryView key={d.id} d={d} />)}
        </div>
      )}
    </div>
  );
}

/* ---------------- 목록 ---------------- */

export function Work({ signedIn, onLogin }: { signedIn: boolean; onLogin: () => void }) {
  const [tab, setTab] = useState<"open" | "mine">("open");
  const [open, setOpen] = useState<Job[] | null>(null);
  const [invited, setInvited] = useState<Job[]>([]);
  const [mine, setMine] = useState<Job[] | null>(null);
  const [offers, setOffers] = useState<Map<string, Offer>>(new Map());
  const [cards, setCards] = useState<CardRow[]>([]);
  const [sel, setSel] = useState<string | null>(null);
  const [error, setError] = useState("");

  const load = () => {
    listOpenJobs().then(setOpen, (e) => setError(String(e)));
    listInvitations().then(setInvited, () => setInvited([]));
    listMyWork().then(setMine, (e) => setError(String(e)));
    myOffers().then(setOffers, () => {});
    listMine().then(setCards, () => {});
  };
  useEffect(() => {
    if (signedIn) load();
  }, [signedIn, sel]);

  const sorted = useMemo(() => [...(open ?? [])].sort((a, b) => matchScore(b, cards) - matchScore(a, cards)), [open, cards]);
  const selected = sel ? [...invited, ...(open ?? [])].find((j) => j.id === sel) : undefined;

  return (
    <div className="page">
      <PageHeader title="일감">
        {signedIn && !sel && (
          <div style={{ width: 220 }}>
            <Segmented value={tab} onChange={setTab} options={[{ value: "open", label: `열린 의뢰${invited.length ? ` ${invited.length}` : ""}` }, { value: "mine", label: `내 작업${mine?.length ? ` ${mine.length}` : ""}` }]} />
          </div>
        )}
      </PageHeader>
      <div className="page-body">
        {!signedIn ? (
          <Empty icon={Briefcase} title="로그인하면 일감을 찾을 수 있습니다"><Button variant="primary" onClick={onLogin}>로그인</Button></Empty>
        ) : sel && selected ? (
          <OpenJob job={selected} cards={cards} offer={offers.get(selected.id)} onBack={() => setSel(null)} onDone={load} />
        ) : sel ? (
          <MyJob jobId={sel} onBack={() => setSel(null)} />
        ) : (
          <>
            {error && <p className="msg msg-error">{error}</p>}
            {tab === "open" && (
              <>
                {invited.length > 0 && (
                  <>
                    <div className="list-heading">나에게 온 의뢰</div>
                    <ul className="list list-invited">
                      {invited.map((j) => {
                        const o = offers.get(j.id);
                        return (
                          <li key={j.id} className="list-row">
                            <button className="list-main" onClick={() => setSel(j.id)}>
                              <span className="list-title">{j.title}</span>
                              <span className="list-sub">
                                {j.kind === "repo" ? "저장소" : "파일"} · {won(j.budget_krw)} · {j.requester}
                              </span>
                            </button>
                            <span className="badge badge-accent">{o ? "지원함" : "지명"}</span>
                          </li>
                        );
                      })}
                    </ul>
                    <div className="list-heading">모두에게 열린 의뢰</div>
                  </>
                )}
                {open === null && <div className="loading-line"><Spinner /> 불러오는 중</div>}
                {open?.length === 0 && !invited.length && <Empty icon={Briefcase} title="열린 의뢰가 없습니다">새 의뢰가 올라오면 여기에 나옵니다.</Empty>}
                <ul className="list">
                  {sorted.map((j) => {
                    const score = matchScore(j, cards);
                    const o = offers.get(j.id);
                    return (
                      <li key={j.id} className="list-row">
                        <button className="list-main" onClick={() => setSel(j.id)}>
                          <span className="list-title">{j.title}</span>
                          <span className="list-sub">
                            {j.kind === "repo" ? "저장소" : "파일"} · {won(j.budget_krw)} · {j.requester}
                            {j.tags.length > 0 && ` · ${j.tags.map((t) => `#${t}`).join(" ")}`}
                          </span>
                        </button>
                        {score > 0 && <span className="badge badge-accent">내 환경과 {score}개 일치</span>}
                        {o && <span className="badge badge-neutral">{o.status === "pending" ? "지원함" : o.status === "declined" ? "다른 작업자 배정" : o.status}</span>}
                      </li>
                    );
                  })}
                </ul>
              </>
            )}
            {tab === "mine" && (
              <>
                {mine?.length === 0 && <Empty icon={Briefcase} title="배정된 작업이 없습니다">열린 의뢰에 지원해 보세요.</Empty>}
                <ul className="list">
                  {mine?.map((j) => (
                    <li key={j.id} className="list-row">
                      <button className="list-main" onClick={() => setSel(j.id)}>
                        <span className="list-title">{j.title}</span>
                        <span className="list-sub">{j.requester} · {won(j.budget_krw)}{j.revisions ? ` · 수정 ${j.revisions}회` : ""}</span>
                      </button>
                      <StatusBadge status={j.status} />
                    </li>
                  ))}
                </ul>
              </>
            )}
          </>
        )}
      </div>
    </div>
  );
}
