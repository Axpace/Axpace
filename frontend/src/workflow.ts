import type { Run } from "./types";
export type Action =
  | "start"
  | "submit"
  | "approve"
  | "revise"
  | "complete"
  | "cancel"
  | "cancelled"
  | "retry"
  | "input"
  | "tool_result"
  | "approval"
  | "reconcile";
export function latestRun(runs: Run[] = []) {
  return [...runs].sort((a, b) =>
    (b.started_at || b.created_at || "").localeCompare(
      a.started_at || a.created_at || "",
    ),
  )[0];
}
export function actionsFor(
  order: {
    status: string;
    buyer_id: string;
    creator_id: string;
    revision_count: number;
    product_snapshot: { execution_mode: string; revision_limit: number };
    runs?: Run[];
  },
  userId: string,
): Action[] {
  const actions: Action[] = [],
    owner = order.creator_id === userId,
    buyer = order.buyer_id === userId;
  if (!owner && !buyer) return actions;
  const mode = order.product_snapshot.execution_mode,
    run = latestRun(order.runs);
  if (owner && mode === "manual" && order.status === "pending")
    actions.push("start");
  if (
    owner &&
    order.product_snapshot.execution_mode === "manual" &&
    ["running", "needs_input"].includes(order.status)
  )
    actions.push("submit");
  if (owner && mode === "manual" && order.status === "cancel_requested")
    actions.push("cancelled");
  if (owner && order.status === "review") actions.push("approve");
  if (owner && mode !== "manual" && order.status === "failed")
    actions.push("retry");
  if (
    owner &&
    mode === "openai" &&
    ["running", "needs_input"].includes(order.status) &&
    run?.session_id
  ) {
    actions.push("input");
    if (run.actions?.some((a) => a.type === "function_call"))
      actions.push("tool_result");
    if (run.actions?.some((a) => a.type === "computer_use_approval_request"))
      actions.push("approval");
  }
  if (owner && mode === "openai" && order.status === "unknown")
    actions.push("reconcile");
  if (buyer && order.status === "delivered") {
    actions.push("complete");
    if (order.revision_count < order.product_snapshot.revision_limit)
      actions.push("revise");
  }
  if (
    ![
      "completed",
      "cancelled",
      "cancel_requested",
      "delivered",
      "review",
    ].includes(order.status)
  )
    actions.push("cancel");
  return actions;
}
export function money(value: number, language = "ko") {
  return new Intl.NumberFormat(language === "ko" ? "ko-KR" : "en-US", {
    style: "currency",
    currency: "USD",
    maximumFractionDigits: 2,
  }).format(value);
}
export function safeColor(value?: string) {
  return /^#[0-9a-f]{6}$/i.test(value || "") ? value! : "#edf1fc";
}
