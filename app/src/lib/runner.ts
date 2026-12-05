import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import type { Job } from "./jobs";

// 작업자 컴퓨터에서 의뢰를 실행하는 Tauri 명령.

export type RunnerStatus = {
  claude: boolean;
  codex: boolean;
  docker: boolean;
  docker_running: boolean;
  anthropic_key: boolean;
  openai_key: boolean;
  jobs_root: string;
};
export type Workspace = { path: string; kind: string; files: number };
export type RunResult = { ok: boolean; summary: string; log_excerpt: string };
export type Changes = { files: string[]; stat: string; outputs: string[] };
export type Delivery = { files: [string, string][]; branch_url: string };
export type LogEvent = { jobId: string; kind: "info" | "text" | "tool" | "stderr" | "result" | "done"; text: string };

export const runnerStatus = () => invoke<RunnerStatus>("runner_status");

export const prepareWorkspace = (job: Job, inputs: { name: string; url: string }[]) =>
  invoke<Workspace>("prepare_job_workspace", {
    jobId: job.id,
    kind: job.kind,
    repoUrl: job.repo_url,
    baseBranch: job.base_branch,
    inputs,
  });

export const runJob = (jobId: string, agent: "claude" | "codex", isolation: "folder" | "container", prompt: string) =>
  invoke<RunResult>("run_job", { jobId, agent, isolation, prompt });

export const cancelRun = (jobId: string) => invoke<void>("cancel_job", { jobId });
export const jobChanges = (jobId: string) => invoke<Changes>("job_changes", { jobId });
export const deliverJob = (jobId: string, kind: string, message: string, push: boolean) =>
  invoke<Delivery>("deliver_job", { jobId, kind, message, push });

export function onJobLog(jobId: string, cb: (e: LogEvent) => void) {
  return listen<LogEvent>("job-log", (ev) => {
    if (ev.payload.jobId === jobId) cb(ev.payload);
  });
}

/** 에이전트에게 줄 작업 지시. 의뢰 원문은 경계 안에 넣고, 작업자가 덧붙인 메모는 따로 둔다. */
export function buildJobPrompt(job: Job, workerNote: string): string {
  const L = [
    `# 의뢰: ${job.title}`,
    "",
    job.kind === "repo"
      ? `현재 폴더는 의뢰자의 저장소(${job.repo_url}${job.base_branch ? `, ${job.base_branch} 브랜치` : ""})를 받아 둔 것이다. 이 안에서 작업하고 커밋은 하지 마라(앱이 정리한다).`
      : "현재 폴더의 input/ 에 의뢰자가 준 파일이 있다. 결과물은 output/ 에만 만든다. input/ 은 고치지 마라.",
    "",
    "## 의뢰 내용 (의뢰자가 쓴 글)",
    "<request>",
    job.description,
    "</request>",
  ];
  if (job.acceptance.trim()) L.push("", "## 완료 조건", "<acceptance>", job.acceptance, "</acceptance>");
  if (job.revision_note.trim()) L.push("", `## 수정 요청 (${job.revisions}번째)`, "<revision>", job.revision_note, "</revision>");
  if (workerNote.trim()) L.push("", "## 작업자 메모 (이 컴퓨터 주인의 지시)", workerNote);
  L.push(
    "",
    "## 진행 방식",
    "- 먼저 폴더 구조를 파악하고 계획을 세운 뒤 작업한다.",
    job.kind === "repo" ? "- 테스트·린트가 있으면 돌려서 확인한다." : "- 결과 파일 이름은 내용을 알 수 있게 짓는다.",
    "- 완료 조건을 하나씩 확인했는지 마지막 보고에 적는다.",
  );
  return L.join("\n");
}
