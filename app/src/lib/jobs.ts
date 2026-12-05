import { getCard, getSession, supabase, type CardRow } from "./api";

// 외주 의뢰 API. 상태 전이 규칙은 DB 트리거(jobs_guard)가 지킨다.

export type JobKind = "repo" | "files";
export type JobStatus = "open" | "assigned" | "running" | "delivered" | "accepted" | "cancelled";

export type Job = {
  id: string;
  requester_id: string;
  title: string;
  description: string;
  acceptance: string;
  kind: JobKind;
  repo_url: string;
  base_branch: string;
  budget_krw: number | null;
  deadline: string | null;
  tags: string[];
  status: JobStatus;
  worker_id: string | null;
  revision_note: string;
  revisions: number;
  created_at: string;
  updated_at: string;
  requester?: string;
  worker?: string;
};

export type Offer = {
  id: string;
  job_id: string;
  worker_id: string;
  card_id: string | null;
  message: string;
  status: "pending" | "accepted" | "declined" | "withdrawn";
  created_at: string;
  worker?: string;
  card?: CardRow | null;
};

export type DeliveryRow = {
  id: string;
  job_id: string;
  worker_id: string;
  agent: string;
  isolation: "folder" | "container";
  summary: string;
  changed_files: string[];
  branch_url: string;
  files: string[];
  log_excerpt: string;
  created_at: string;
};

export const STATUS_LABEL: Record<JobStatus, string> = {
  open: "모집 중",
  assigned: "작업 대기",
  running: "작업 중",
  delivered: "검수 대기",
  accepted: "완료",
  cancelled: "취소됨",
};

async function me(): Promise<string> {
  const s = await getSession();
  if (!s) throw new Error("로그인이 필요합니다.");
  return s.user.id;
}

async function names(ids: (string | null | undefined)[]): Promise<Map<string, string>> {
  const u = [...new Set(ids.filter(Boolean) as string[])];
  if (!u.length) return new Map();
  const { data } = await supabase.from("profiles").select("id, display_name").in("id", u);
  return new Map((data ?? []).map((r) => [r.id as string, r.display_name as string]));
}

async function withNames(rows: Job[]): Promise<Job[]> {
  const n = await names(rows.flatMap((j) => [j.requester_id, j.worker_id]));
  return rows.map((j) => ({ ...j, requester: n.get(j.requester_id), worker: j.worker_id ? n.get(j.worker_id) : undefined }));
}

export type NewJob = {
  title: string;
  description: string;
  acceptance: string;
  kind: JobKind;
  repo_url: string;
  base_branch: string;
  budget_krw: number | null;
  deadline: string | null;
  tags: string[];
};

export async function createJob(input: NewJob, files: File[]): Promise<Job> {
  const requester_id = await me();
  const { data, error } = await supabase.from("jobs").insert({ ...input, requester_id }).select("*").single();
  if (error) throw error;
  const job = data as Job;
  for (const f of files) {
    const path = `${job.id}/${safeName(f.name)}`;
    const { error: e } = await supabase.storage.from("job-inputs").upload(path, f, { upsert: true });
    if (e) throw new Error(`${f.name} 올리기 실패: ${e.message}`);
  }
  return job;
}

export function safeName(name: string) {
  return name.replace(/[\\/]/g, "_").replace(/[^\p{L}\p{N}._ -]/gu, "_").slice(0, 120) || "file";
}

export async function listMyRequests(): Promise<Job[]> {
  const uid = await me();
  const { data, error } = await supabase.from("jobs").select("*").eq("requester_id", uid).order("updated_at", { ascending: false });
  if (error) throw error;
  return withNames(data as Job[]);
}

export async function listOpenJobs(): Promise<Job[]> {
  const uid = await me();
  const { data, error } = await supabase.from("jobs").select("*").eq("status", "open").neq("requester_id", uid).order("created_at", { ascending: false }).limit(100);
  if (error) throw error;
  return withNames(data as Job[]);
}

export async function listMyWork(): Promise<Job[]> {
  const uid = await me();
  const { data, error } = await supabase.from("jobs").select("*").eq("worker_id", uid).order("updated_at", { ascending: false });
  if (error) throw error;
  return withNames(data as Job[]);
}

export async function getJob(id: string): Promise<Job | null> {
  const { data, error } = await supabase.from("jobs").select("*").eq("id", id).maybeSingle();
  if (error) throw error;
  return data ? (await withNames([data as Job]))[0] : null;
}

export async function listOffers(jobId: string): Promise<Offer[]> {
  const { data, error } = await supabase.from("job_offers").select("*").eq("job_id", jobId).order("created_at");
  if (error) throw error;
  const rows = data as Offer[];
  const n = await names(rows.map((o) => o.worker_id));
  return Promise.all(
    rows.map(async (o) => ({ ...o, worker: n.get(o.worker_id), card: o.card_id ? await getCard(o.card_id).catch(() => null) : null })),
  );
}

export async function myOffers(): Promise<Map<string, Offer>> {
  const uid = await me();
  const { data } = await supabase.from("job_offers").select("*").eq("worker_id", uid);
  return new Map(((data ?? []) as Offer[]).map((o) => [o.job_id, o]));
}

export async function makeOffer(jobId: string, cardId: string | null, message: string) {
  const worker_id = await me();
  const { error } = await supabase.from("job_offers").insert({ job_id: jobId, worker_id, card_id: cardId, message });
  if (error) throw error;
}

export async function withdrawOffer(offerId: string) {
  const { error } = await supabase.from("job_offers").update({ status: "withdrawn" }).eq("id", offerId);
  if (error) throw error;
}

async function update(jobId: string, patch: Partial<Job>) {
  const { error } = await supabase.from("jobs").update(patch).eq("id", jobId);
  if (error) throw error;
}

export const assignWorker = (jobId: string, workerId: string) => update(jobId, { status: "assigned", worker_id: workerId });
export const cancelJob = (jobId: string) => update(jobId, { status: "cancelled" });
export const acceptDelivery = (jobId: string) => update(jobId, { status: "accepted" });
export const requestRevision = (jobId: string, note: string) => update(jobId, { status: "assigned", revision_note: note });
export const markRunning = (jobId: string) => update(jobId, { status: "running" });

export async function deleteJob(jobId: string) {
  const { error } = await supabase.from("jobs").delete().eq("id", jobId);
  if (error) throw error;
}

export async function listInputs(jobId: string): Promise<{ name: string; url: string }[]> {
  const { data, error } = await supabase.storage.from("job-inputs").list(jobId, { limit: 200 });
  if (error) throw error;
  const files = (data ?? []).filter((f) => f.id);
  if (!files.length) return [];
  const { data: signed, error: e2 } = await supabase.storage.from("job-inputs").createSignedUrls(files.map((f) => `${jobId}/${f.name}`), 3600);
  if (e2) throw e2;
  return (signed ?? []).map((s, i) => ({ name: files[i].name, url: s.signedUrl ?? "" })).filter((s) => s.url);
}

function fromB64(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

/** 결과 파일을 올리고 전달 기록을 남긴 뒤 상태를 '검수 대기'로 바꾼다. */
export async function submitDelivery(input: {
  job: Job;
  agent: string;
  isolation: "folder" | "container";
  summary: string;
  changedFiles: string[];
  branchUrl: string;
  files: [string, string][];
  logExcerpt: string;
}) {
  const worker_id = await me();
  const stamp = new Date().toISOString().replace(/[:.]/g, "-");
  const paths: string[] = [];
  for (const [name, b64] of input.files) {
    const path = `${input.job.id}/${stamp}/${name.split("/").map(safeName).join("/")}`;
    const { error } = await supabase.storage.from("job-outputs").upload(path, fromB64(b64), { upsert: true, contentType: "application/octet-stream" });
    if (error) throw new Error(`${name} 올리기 실패: ${error.message}`);
    paths.push(path);
  }
  const { error } = await supabase.from("job_deliveries").insert({
    job_id: input.job.id,
    worker_id,
    agent: input.agent,
    isolation: input.isolation,
    summary: input.summary.slice(0, 8000),
    changed_files: input.changedFiles.slice(0, 2000),
    branch_url: input.branchUrl,
    files: paths,
    log_excerpt: input.logExcerpt.slice(0, 20000),
  });
  if (error) throw error;
  await update(input.job.id, { status: "delivered" });
}

export async function listDeliveries(jobId: string): Promise<DeliveryRow[]> {
  const { data, error } = await supabase.from("job_deliveries").select("*").eq("job_id", jobId).order("created_at", { ascending: false });
  if (error) throw error;
  return data as DeliveryRow[];
}

export async function signedOutput(path: string): Promise<string> {
  const { data, error } = await supabase.storage.from("job-outputs").createSignedUrl(path, 600, { download: path.split("/").pop() });
  if (error) throw error;
  return data.signedUrl;
}

export function won(n: number | null) {
  return n == null ? "협의" : `${n.toLocaleString("ko-KR")}원`;
}
