import { useEffect, useState } from "react";
import { ArrowLeft, Check, Download, ExternalLink, FileUp, FolderGit2, Plus, RotateCcw, X } from "lucide-react";
import type { CardRow } from "../lib/api";
import {
  acceptDelivery,
  assignWorker,
  cancelJob,
  createJob,
  getJob,
  listDeliveries,
  listMyRequests,
  listOffers,
  requestRevision,
  signedOutput,
  STATUS_LABEL,
  won,
  type DeliveryRow,
  type Job,
  type JobKind,
  type Offer,
} from "../lib/jobs";
import { Avatar, Button, Empty, PageHeader, Segmented, Spinner } from "../components/ui";

export function StatusBadge({ status }: { status: Job["status"] }) {
  return <span className={`job-status st-${status}`}>{STATUS_LABEL[status]}</span>;
}

function ago(iso: string) {
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 3600) return `${Math.max(1, Math.floor(s / 60))}분 전`;
  if (s < 86400) return `${Math.floor(s / 3600)}시간 전`;
  return new Date(iso).toLocaleDateString();
}

export function JobMeta({ job }: { job: Job }) {
  return (
    <div className="job-meta">
      <span>{job.kind === "repo" ? "저장소 작업" : "파일 작업"}</span>
      <span>{won(job.budget_krw)}</span>
      {job.deadline && <span>{job.deadline}까지</span>}
      <span>{ago(job.created_at)}</span>
    </div>
  );
}

/* ---------------- 새 의뢰 ---------------- */

function NewJobForm({ onDone, onCancel }: { onDone: (j: Job) => void; onCancel: () => void }) {
  const [kind, setKind] = useState<JobKind>("repo");
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [acceptance, setAcceptance] = useState("");
  const [repo, setRepo] = useState("");
  const [branch, setBranch] = useState("");
  const [budget, setBudget] = useState("");
  const [deadline, setDeadline] = useState("");
  const [tags, setTags] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const job = await createJob(
        {
          title: title.trim(),
          description: description.trim(),
          acceptance: acceptance.trim(),
          kind,
          repo_url: kind === "repo" ? repo.trim() : "",
          base_branch: kind === "repo" ? branch.trim() : "",
          budget_krw: budget ? Math.max(0, Math.round(Number(budget.replace(/[^\d]/g, "")))) : null,
          deadline: deadline || null,
          tags: tags.split(",").map((t) => t.trim().toLowerCase()).filter(Boolean).slice(0, 10),
        },
        kind === "files" ? files : [],
      );
      onDone(job);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const total = files.reduce((n, f) => n + f.size, 0);

  return (
    <form className="job-form" onSubmit={submit}>
      <Segmented
        value={kind}
        onChange={setKind}
        options={[
          { value: "repo", label: "코드 저장소", icon: FolderGit2 },
          { value: "files", label: "파일 작업", icon: FileUp },
        ]}
      />
      <label className="field">
        <span className="field-label">제목</span>
        <input value={title} onChange={(e) => setTitle(e.target.value)} maxLength={120} required placeholder="예: 로그인 페이지 다크 모드 지원" />
      </label>
      <label className="field">
        <span className="field-label">할 일</span>
        <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={6} maxLength={8000} required minLength={10} placeholder="무엇을 왜 해야 하는지, 참고할 내용을 적어 주세요." />
      </label>
      <label className="field">
        <span className="field-label">완료 조건</span>
        <textarea value={acceptance} onChange={(e) => setAcceptance(e.target.value)} rows={3} maxLength={4000} placeholder="예: 기존 테스트 통과, 다크 모드 토글이 설정에 저장됨" />
      </label>
      {kind === "repo" ? (
        <div className="form-row">
          <label className="field grow">
            <span className="field-label">저장소 주소</span>
            <input value={repo} onChange={(e) => setRepo(e.target.value)} required placeholder="https://github.com/owner/repo" pattern="https://(github\.com|gitlab\.com|bitbucket\.org)/[A-Za-z0-9._\-]+/[A-Za-z0-9._\-]+(\.git)?/?" />
          </label>
          <label className="field">
            <span className="field-label">브랜치</span>
            <input value={branch} onChange={(e) => setBranch(e.target.value)} placeholder="기본 브랜치" />
          </label>
        </div>
      ) : (
        <label className="field">
          <span className="field-label">입력 파일 (최대 50MB)</span>
          <input type="file" multiple onChange={(e) => setFiles([...(e.target.files ?? [])])} />
          {files.length > 0 && <span className="hint">{files.length}개 · {(total / 1024 / 1024).toFixed(1)}MB</span>}
        </label>
      )}
      {kind === "repo" && <p className="hint">비공개 저장소라면 배정한 작업자를 저장소에 초대해야 작업할 수 있습니다.</p>}
      <div className="form-row">
        <label className="field">
          <span className="field-label">금액 (원, 표시용)</span>
          <input value={budget} onChange={(e) => setBudget(e.target.value)} inputMode="numeric" placeholder="비우면 협의" />
        </label>
        <label className="field">
          <span className="field-label">마감일</span>
          <input type="date" value={deadline} onChange={(e) => setDeadline(e.target.value)} />
        </label>
        <label className="field grow">
          <span className="field-label">필요한 역량 태그</span>
          <input value={tags} onChange={(e) => setTags(e.target.value)} placeholder="react, supabase" />
        </label>
      </div>
      <p className="hint">결제는 아직 없습니다. 금액은 표시만 되고 정산은 당사자끼리 합니다.</p>
      {error && <p className="msg msg-error">{error}</p>}
      <div className="row-end">
        <Button type="button" variant="ghost" onClick={onCancel}>취소</Button>
        <Button variant="primary" disabled={busy || (kind === "files" && (!files.length || total > 50 * 1024 * 1024))}>
          {busy ? "올리는 중…" : "의뢰 올리기"}
        </Button>
      </div>
    </form>
  );
}

/* ---------------- 의뢰 상세 (의뢰자) ---------------- */

export function DeliveryView({ d }: { d: DeliveryRow }) {
  const [err, setErr] = useState("");
  const open = async (path: string) => {
    try {
      window.open(await signedOutput(path), "_blank");
    } catch (e) {
      setErr(String(e));
    }
  };
  return (
    <div className="delivery">
      <div className="delivery-head">
        <span>{new Date(d.created_at).toLocaleString()}</span>
        <span className="muted-dot">{d.agent} · {d.isolation === "folder" ? "작업 폴더 + 샌드박스" : "컨테이너"}</span>
      </div>
      <pre className="delivery-summary">{d.summary || "(보고 없음)"}</pre>
      {d.changed_files.length > 0 && (
        <details className="delivery-files">
          <summary>바뀐 파일 {d.changed_files.length}개</summary>
          <ul>{d.changed_files.map((f) => <li key={f}><code>{f}</code></li>)}</ul>
        </details>
      )}
      <div className="delivery-actions">
        {d.files.map((p) => (
          <Button key={p} icon={Download} onClick={() => open(p)}>{p.split("/").slice(2).join("/")}</Button>
        ))}
        {d.branch_url && (
          <Button icon={ExternalLink} onClick={() => window.open(d.branch_url, "_blank")}>브랜치 보기</Button>
        )}
      </div>
      {d.files.some((p) => p.endsWith("changes.patch")) && (
        <p className="hint">적용: 저장소에서 <code>git am &lt; changes.patch</code></p>
      )}
      {err && <p className="msg msg-error">{err}</p>}
    </div>
  );
}

function RequestDetail({ jobId, onBack, onOpenCard }: { jobId: string; onBack: () => void; onOpenCard: (c: CardRow) => void }) {
  const [job, setJob] = useState<Job | null>(null);
  const [offers, setOffers] = useState<Offer[]>([]);
  const [deliveries, setDeliveries] = useState<DeliveryRow[]>([]);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const load = async () => {
    const j = await getJob(jobId);
    setJob(j);
    if (j) {
      setOffers(await listOffers(j.id));
      setDeliveries(await listDeliveries(j.id));
    }
  };
  useEffect(() => {
    load().catch((e) => setError(String(e)));
  }, [jobId]);

  const act = async (fn: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await fn();
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  if (!job) return <div className="loading-line"><Spinner /> 불러오는 중</div>;
  const pending = offers.filter((o) => o.status === "pending");

  return (
    <div className="job-detail">
      <button className="text-link back" onClick={onBack}><ArrowLeft size={14} aria-hidden /> 내 의뢰</button>
      <div className="job-head">
        <div className="job-title">{job.title}</div>
        <StatusBadge status={job.status} />
      </div>
      <JobMeta job={job} />
      {job.invited_worker_id && <p className="invite-note">{job.invited}님에게만 보낸 지명 의뢰입니다.</p>}
      {job.kind === "repo" && <p className="job-repo"><FolderGit2 size={14} aria-hidden /> <code>{job.repo_url}</code>{job.base_branch && <> · {job.base_branch}</>}</p>}
      <pre className="job-body">{job.description}</pre>
      {job.acceptance && (
        <div className="job-section"><div className="job-section-title">완료 조건</div><pre className="job-body">{job.acceptance}</pre></div>
      )}

      {job.status === "open" && (
        <div className="job-section">
          <div className="job-section-title">지원한 작업자 <span className="count">{pending.length}</span></div>
          {!pending.length && <p className="hint">아직 지원이 없습니다.</p>}
          <ul className="offer-list">
            {pending.map((o) => (
              <li key={o.id} className="offer">
                <Avatar name={o.worker ?? "?"} size={28} />
                <div className="offer-main">
                  <div className="offer-name">{o.worker}</div>
                  {o.message && <p className="offer-msg">{o.message}</p>}
                  {o.card && (
                    <button className="offer-card" onClick={() => onOpenCard(o.card!)}>
                      작업환경 카드: {o.card.title}
                    </button>
                  )}
                </div>
                <Button variant="primary" icon={Check} disabled={busy} onClick={() => act(() => assignWorker(job.id, o.worker_id))}>배정</Button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {job.worker && job.status !== "open" && (
        <p className="job-worker"><Avatar name={job.worker} size={20} /> 작업자 {job.worker}{job.revisions > 0 && ` · 수정 요청 ${job.revisions}회`}</p>
      )}

      {deliveries.length > 0 && (
        <div className="job-section">
          <div className="job-section-title">전달된 결과</div>
          {deliveries.map((d) => <DeliveryView key={d.id} d={d} />)}
        </div>
      )}

      {job.status === "delivered" && (
        <div className="job-section review">
          <div className="job-section-title">검수</div>
          <textarea rows={3} value={note} onChange={(e) => setNote(e.target.value)} placeholder="수정 요청 내용 (수정 요청 시 필수)" maxLength={4000} />
          <div className="row-end">
            <Button icon={RotateCcw} disabled={busy || !note.trim() || job.revisions >= 5} onClick={() => act(() => requestRevision(job.id, note.trim()))}>수정 요청</Button>
            <Button variant="primary" icon={Check} disabled={busy} onClick={() => act(() => acceptDelivery(job.id))}>승인하고 완료</Button>
          </div>
        </div>
      )}

      {["open", "assigned", "running"].includes(job.status) && (
        <div className="row-end">
          <Button variant="ghost" icon={X} disabled={busy} onClick={() => act(() => cancelJob(job.id))}>의뢰 취소</Button>
        </div>
      )}
      {error && <p className="msg msg-error">{error}</p>}
    </div>
  );
}

/* ---------------- 목록 ---------------- */

export function Requests({ signedIn, onLogin, onOpenCard }: { signedIn: boolean; onLogin: () => void; onOpenCard: (c: CardRow) => void }) {
  const [jobs, setJobs] = useState<Job[] | null>(null);
  const [mode, setMode] = useState<"list" | "new" | string>("list");
  const [error, setError] = useState("");

  const load = () => listMyRequests().then(setJobs, (e) => setError(String(e)));
  useEffect(() => {
    if (signedIn) load();
  }, [signedIn, mode]);

  return (
    <div className="page">
      <PageHeader title="의뢰">
        {signedIn && mode === "list" && <Button variant="primary" icon={Plus} onClick={() => setMode("new")}>새 의뢰</Button>}
      </PageHeader>
      <div className="page-body">
        {!signedIn ? (
          <Empty icon={FolderGit2} title="로그인하면 작업을 의뢰할 수 있습니다">
            <Button variant="primary" onClick={onLogin}>로그인</Button>
          </Empty>
        ) : mode === "new" ? (
          <NewJobForm onCancel={() => setMode("list")} onDone={(j) => setMode(j.id)} />
        ) : mode !== "list" ? (
          <RequestDetail jobId={mode} onBack={() => setMode("list")} onOpenCard={onOpenCard} />
        ) : (
          <>
            {error && <p className="msg msg-error">{error}</p>}
            {jobs === null && <div className="loading-line"><Spinner /> 불러오는 중</div>}
            {jobs?.length === 0 && (
              <Empty icon={FolderGit2} title="아직 올린 의뢰가 없습니다">
                다른 사람의 컴퓨터와 AI에게 코드나 파일 작업을 맡겨 보세요.
                <Button variant="primary" icon={Plus} onClick={() => setMode("new")}>새 의뢰</Button>
              </Empty>
            )}
            <ul className="list">
              {jobs?.map((j) => (
                <li key={j.id} className="list-row">
                  <button className="list-main" onClick={() => setMode(j.id)}>
                    <span className="list-title">{j.title}</span>
                    <span className="list-sub">{j.kind === "repo" ? "저장소" : "파일"} · {won(j.budget_krw)}{j.worker ? ` · ${j.worker}` : j.invited ? ` · ${j.invited}님에게 지명` : ""}</span>
                  </button>
                  <StatusBadge status={j.status} />
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
    </div>
  );
}
