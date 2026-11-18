import { useState, type FormEvent } from "react";
import { Link, useParams } from "react-router-dom";
import {
  ArrowLeft,
  ArrowUpRight,
  ArrowRight,
  Clock3,
  FileText,
  Download,
  RefreshCw,
  Check,
  ChevronRight,
  ListChecks,
  MessageSquare,
  LoaderCircle,
  AlertCircle,
} from "lucide-react";
import { send, download, rows } from "./api";
import {
  useApp,
  useResource,
  PageHeader,
  Loading,
  ErrorBox,
  Empty,
  Status,
  Modal,
  Field,
  FileUpload,
  dateText,
} from "./ui";
import { actionsFor, latestRun, money, type Action } from "./workflow";
import type { Order, Attachment } from "./types";
export function Orders() {
  const { t, user, language } = useApp(),
    { data, error, loading, reload } = useResource<Order[]>("/orders", 10000),
    [tab, setTab] = useState("purchased"),
    [filter, setFilter] = useState("all");
  if (loading) return <Loading />;
  if (error) return <ErrorBox error={error} retry={reload} />;
  const all = rows(data || [], "orders"),
    mine = all.filter((o) =>
      tab === "purchased" ? o.buyer_id === user.id : o.creator_id === user.id,
    ),
    filtered = mine.filter((o) => filter === "all" || o.status === filter);
  return (
    <>
      <PageHeader
        title={t("orderTitle")}
        subtitle={t("orderSub")}
        action={
          <button className="button secondary" onClick={reload}>
            <RefreshCw size={16} />
            {t("refresh")}
          </button>
        }
      />
      <div className="orders-summary">
        <div>
          <span className="orders-summary-icon">
            <Clock3 size={21} />
          </span>
          <div>
            <span>{t("running")}</span>
            <strong>
              {
                mine.filter((o) =>
                  ["running", "queued", "pending", "needs_input"].includes(
                    o.status,
                  ),
                ).length
              }
            </strong>
          </div>
        </div>
        <div>
          <span className="orders-summary-icon review">
            <ListChecks size={21} />
          </span>
          <div>
            <span>{t("review")}</span>
            <strong>{mine.filter((o) => o.status === "review").length}</strong>
          </div>
        </div>
        <div>
          <span className="orders-summary-icon done">
            <Check size={21} />
          </span>
          <div>
            <span>{t("completed")}</span>
            <strong>
              {mine.filter((o) => o.status === "completed").length}
            </strong>
          </div>
        </div>
      </div>
      <div className="order-tabs-row">
        <div className="underline-tabs">
          <button
            className={tab === "purchased" ? "selected" : ""}
            onClick={() => setTab("purchased")}
          >
            {t("purchased")}
            <span>{all.filter((o) => o.buyer_id === user.id).length}</span>
          </button>
          <button
            className={tab === "received" ? "selected" : ""}
            onClick={() => setTab("received")}
          >
            {t("received")}
            <span>{all.filter((o) => o.creator_id === user.id).length}</span>
          </button>
        </div>
        <select
          className="status-filter"
          aria-label={t("status")}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        >
          <option value="all">{t("all")}</option>
          {[
            "pending",
            "queued",
            "running",
            "needs_input",
            "review",
            "delivered",
            "completed",
            "failed",
            "cancel_requested",
            "cancelled",
            "unknown",
          ].map((status) => (
            <option key={status} value={status}>
              {t(status)}
            </option>
          ))}
        </select>
      </div>
      {filtered.length ? (
        <div className="order-table">
          <div className="order-table-head">
            <span>{t("order")}</span>
            <span>{t("date")}</span>
            <span>{t("priceLabel")}</span>
            <span>{t("status")}</span>
            <span />
          </div>
          {filtered.map((order) => (
            <Link
              to={`/orders/${order.id}`}
              className="order-row"
              key={order.id}
            >
              <div className="order-cell-title">
                <span className="order-icon">
                  <FileText size={20} />
                </span>
                <div>
                  <strong>{order.product_snapshot.title}</strong>
                  <span>
                    #{order.id.slice(0, 8)}
                    <span className="mini-test">{t("testBadge")}</span>
                  </span>
                </div>
              </div>
              <span className="order-date">
                {dateText(order.created_at, language)}
              </span>
              <span className="order-price">
                {money(Number(order.product_snapshot.price_usd), language)}
              </span>
              <Status status={order.status} />
              <ChevronRight size={17} />
            </Link>
          ))}
        </div>
      ) : (
        <Empty title={t("noOrders")} hint={t("noOrdersHint")}>
          <Link to="/app" className="button secondary">
            {t("discover")}
            <ArrowUpRight size={16} />
          </Link>
        </Empty>
      )}
    </>
  );
}
const actionLabels: Record<Action, string> = {
  start: "start",
  submit: "submit",
  approve: "approve",
  revise: "revise",
  complete: "complete",
  cancel: "cancelOrder",
  retry: "retryRun",
  input: "input",
  tool_result: "tool_result",
  approval: "confirm",
  reconcile: "refresh",
  cancelled: "cancelled",
};
function actionLabel(
  action: Action,
  t: (key: string) => string,
  language: string,
) {
  return action === "approval"
    ? language === "ko"
      ? "브라우저 승인 응답"
      : "Respond to browser approval"
    : action === "reconcile"
      ? language === "ko"
        ? "실행 상태 확인"
        : "Reconcile execution"
      : action === "cancelled"
        ? language === "ko"
          ? "작업 중단 확인"
          : "Confirm work stopped"
        : t(actionLabels[action]);
}
export function OrderDetail() {
  const { id } = useParams(),
    { t, user, language, notify } = useApp(),
    {
      data: order,
      error,
      loading,
      reload,
    } = useResource<Order>(`/orders/${id}`, 5000);
  const [action, setAction] = useState<Action | null>(null),
    [downloadError, setDownloadError] = useState("");
  if (loading) return <Loading />;
  if (error && !order) return <ErrorBox error={error} retry={reload} />;
  if (!order) return null;
  const product = order.product_snapshot,
    owner = order.creator_id === user.id,
    actions = actionsFor(order, user.id);
  const currentStep = ["completed", "delivered"].includes(order.status)
    ? 3
    : order.status === "review"
      ? 2
      : [
            "running",
            "needs_input",
            "failed",
            "unknown",
            "cancel_requested",
          ].includes(order.status)
        ? 1
        : 0;
  const steps = [
    "pending",
    "running",
    product.review_required ? "review" : "automatic",
    "delivered",
  ];
  return (
    <>
      <Link className="back-link" to="/orders">
        <ArrowLeft size={16} />
        {t("orders")}
      </Link>
      <div className="order-detail-heading">
        <div>
          <div className="order-eyebrow">
            {t("order")} #{order.id.slice(0, 8)}
            <span className="mini-test">{t("testBadge")}</span>
          </div>
          <h1>{product.title}</h1>
          <p>{dateText(order.created_at, language, true)}</p>
        </div>
        <Status status={order.status} />
      </div>
      <div className="test-notice">{t("testOnly")}</div>
      {error && <ErrorBox error={error} retry={reload} />}
      <div className="order-progress">
        {steps.map((step, i) => (
          <div key={step} className={i <= currentStep ? "reached" : ""}>
            <span className="progress-dot">
              {i < currentStep ? <Check size={15} /> : i + 1}
            </span>
            <span>{t(step)}</span>
            {i < steps.length - 1 && <span className="progress-line" />}
          </div>
        ))}
      </div>
      <div className="order-detail-layout">
        <div className="order-main">
          <section className="content-panel">
            <h2>
              <MessageSquare size={18} />
              {t("customerBrief")}
            </h2>
            <p className="preserve-text">{order.brief}</p>
            {!!order.files?.length && (
              <div className="order-attachments">
                <h3>{t("files")}</h3>
                {order.files
                  .filter((file) => order.input_file_ids?.includes(file.id))
                  .map((file) => (
                    <button
                      key={file.id}
                      className="download-file"
                      onClick={() => {
                        setDownloadError("");
                        void download(
                          file.id,
                          file.name || file.filename || "download",
                        ).catch((e) => setDownloadError(e.message));
                      }}
                    >
                      <FileText size={18} />
                      <span>
                        {file.name || file.filename || file.id}
                        {file.size && (
                          <small>{(file.size / 1024).toFixed(1)} KB</small>
                        )}
                      </span>
                      <Download size={16} />
                    </button>
                  ))}
                {downloadError && (
                  <div className="inline-error" role="alert">
                    {downloadError}
                  </div>
                )}
              </div>
            )}
          </section>
          <section className="content-panel">
            <div className="section-heading">
              <h2>
                <ListChecks size={19} />
                {t("deliveries")}
              </h2>
              <span className="count-badge">
                {order.deliveries?.length || 0}
              </span>
            </div>
            {order.deliveries?.length ? (
              <div className="deliveries">
                {order.deliveries.map((d, i) => (
                  <article className="delivery-item" key={d.id}>
                    <div>
                      <strong>
                        {t("delivery")} {i + 1}
                      </strong>
                      <span>{dateText(d.created_at, language, true)}</span>
                    </div>
                    <p className="preserve-text">{d.text}</p>
                    {d.published && (
                      <span className="delivery-approved">
                        <Check size={14} />
                        {t("approve")}
                      </span>
                    )}
                    {(d.file_ids || []).map((fileId) => {
                      const file = order.files?.find((f) => f.id === fileId);
                      return (
                        file && (
                          <button
                            className="download-file"
                            key={fileId}
                            onClick={() => {
                              void download(fileId, file.name || fileId).catch(
                                (e) => setDownloadError(e.message),
                              );
                            }}
                          >
                            <FileText size={16} />
                            {file.name}
                            <Download size={16} />
                          </button>
                        )
                      );
                    })}
                  </article>
                ))}
              </div>
            ) : (
              <p className="muted empty-inline">{t("noDeliveries")}</p>
            )}
          </section>
          {owner && !!order.runs?.length && (
            <section className="content-panel">
              <h2>{t("runDetails")}</h2>
              {order.runs.map((run, i) => (
                <details
                  className="run-detail"
                  key={run.id}
                  open={i === order.runs!.length - 1}
                >
                  <summary>
                    <span>#{run.id.slice(0, 8)}</span>
                    <Status status={run.status} />
                  </summary>
                  <dl>
                    <div>
                      <dt>{t("start")}</dt>
                      <dd>{dateText(run.started_at, language, true)}</dd>
                    </div>
                    {run.session_id && (
                      <div>
                        <dt>Session</dt>
                        <dd className="break-word">{run.session_id}</dd>
                      </div>
                    )}
                  </dl>
                  {run.error && <div className="inline-error">{run.error}</div>}
                  {run.turn_id && (
                    <p className="field-hint break-word">Turn: {run.turn_id}</p>
                  )}
                  {run.actions?.map((item, index) => (
                    <div key={index} className="private-note">
                      <div>
                        <strong>
                          {item.type === "function_call"
                            ? item.name
                            : item.type === "environment_connection"
                              ? t("self_hosted")
                              : language === "ko"
                                ? "브라우저 승인 필요"
                                : "Browser approval needed"}
                        </strong>
                        {item.type === "function_call" && (
                          <pre className="run-json">
                            {JSON.stringify(item.arguments, null, 2)}
                          </pre>
                        )}
                        {item.type === "environment_connection" && (
                          <p className="break-word">{item.environment_id}</p>
                        )}
                      </div>
                    </div>
                  ))}
                  {run.environment?.type === "self_hosted" && (
                    <div className="field-hint">
                      <p>
                        {language === "ko"
                          ? "제작자 환경에서 제한된 executor 키로 연결하세요."
                          : "Connect from your prepared environment using its restricted executor key."}
                      </p>
                      <pre className="run-json">
                        {run.environment.remote_url
                          ? `codex exec-server --remote ${run.environment.remote_url}`
                          : run.environment.id}
                      </pre>
                    </div>
                  )}
                </details>
              ))}
            </section>
          )}
          <section className="content-panel">
            <h2>{t("activity")}</h2>
            {order.events?.length ? (
              <ol className="activity-list">
                {order.events.map((event) => (
                  <li key={event.id}>
                    <span className="activity-point" />
                    <div>
                      <p>
                        {event.text ||
                          t(
                            (
                              {
                                ordered: "pending",
                                started: "running",
                                review_requested: "review",
                              } as Record<string, string>
                            )[event.kind] ||
                              event.kind ||
                              "updated",
                          )}
                      </p>
                      <time>{dateText(event.created_at, language, true)}</time>
                    </div>
                  </li>
                ))}
              </ol>
            ) : (
              <p className="muted">{t("noEvents")}</p>
            )}
          </section>
        </div>
        <aside className="order-aside">
          <section className="form-panel">
            <h2>{t("orderSummary")}</h2>
            <dl className="summary-list">
              <div>
                <dt>{t("priceLabel")}</dt>
                <dd className="summary-price">
                  {money(Number(product.price_usd), language)}
                </dd>
              </div>
              <div>
                <dt>{t("executionMode")}</dt>
                <dd>{t(product.execution_mode)}</dd>
              </div>
              <div>
                <dt>{t("delivery")}</dt>
                <dd>
                  {product.delivery_days} {t("days")}
                </dd>
              </div>
              <div>
                <dt>{t("revisionsUsed")}</dt>
                <dd>
                  {order.revision_count} / {product.revision_limit}
                </dd>
              </div>
              <div>
                <dt>{t("humanReview")}</dt>
                <dd>
                  {t(product.review_required ? "humanReview" : "automatic")}
                </dd>
              </div>
            </dl>
            <div className="order-action-buttons">
              {actions.map((a) => (
                <button
                  key={a}
                  className={`button ${a === "cancel" ? "ghost danger-text" : a === "complete" || a === "approve" || a === "submit" || a === "start" ? "primary" : "secondary"} full-width`}
                  onClick={() => setAction(a)}
                >
                  {actionLabel(a, t, language)}
                  {a !== "cancel" && <ArrowRight size={15} />}
                </button>
              ))}
            </div>
            {order.status === "cancel_requested" && (
              <p className="field-hint">{t("cancelNotice")}</p>
            )}
            {order.error && <div className="inline-error">{order.error}</div>}
          </section>
          <div className="tracking-note">
            <span className="live-dot" />
            {t("orderTracking")}
          </div>
        </aside>
      </div>
      {action && (
        <ActionModal
          order={order}
          action={action}
          onClose={() => setAction(null)}
          onDone={() => {
            setAction(null);
            notify(t("actionDone"));
            void reload();
          }}
        />
      )}
    </>
  );
}
function ActionModal({
  order,
  action,
  onClose,
  onDone,
}: {
  order: Order;
  action: Action;
  onClose: () => void;
  onDone: () => void;
}) {
  const { t, language } = useApp(),
    ko = language === "ko";
  const [text, setText] = useState(""),
    [files, setFiles] = useState<Attachment[]>([]);
  const [busy, setBusy] = useState(false),
    [uploading, setUploading] = useState(false),
    [error, setError] = useState("");
  const run = latestRun(order.runs);
  const requests = (run?.actions || []).filter((item) =>
    action === "tool_result"
      ? item.type === "function_call"
      : item.type === "computer_use_approval_request",
  );
  const requestId = (item: (typeof requests)[number]) =>
    item.type === "function_call"
      ? item.call_id
      : item.type === "computer_use_approval_request"
        ? item.request_id
        : "";
  const [selectedId, setSelectedId] = useState(() =>
    requests[0] ? requestId(requests[0]) : "",
  );
  const selected = requests.find((item) => requestId(item) === selectedId);
  const [decision, setDecision] = useState("approve"),
    [authAction, setAuthAction] = useState("submit");
  const [method, setMethod] = useState(""),
    [values, setValues] = useState<Record<string, string>>({});
  const [submissionId] = useState(() => crypto.randomUUID());
  const needsText = ["submit", "revise", "input"].includes(action);
  const request =
    selected?.type === "computer_use_approval_request"
      ? selected.request
      : undefined;
  const selectedMethod =
    request?.type === "browser_authentication"
      ? method || request.options[0]?.id
      : undefined;
  const activeFields =
    request?.type === "browser_authentication"
      ? request.fields.filter(
          (field) =>
            !request.options.length ||
            request.options
              .find((option) => option.id === selectedMethod)
              ?.field_ids.includes(field.id),
        )
      : [];
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      let body: Record<string, unknown> = {
        action,
        submission_id: submissionId,
      };
      if (needsText) body = { ...body, text };
      if (action === "submit") body.file_ids = files.map((file) => file.id);
      if (action === "tool_result") {
        if (selected?.type !== "function_call")
          throw new Error(
            ko
              ? "처리할 도구 호출을 선택하세요."
              : "Select a pending function call.",
          );
        body = {
          ...body,
          call_id: selected.call_id,
          turn_id: selected.turn_id,
          text,
        };
      }
      if (action === "approval") {
        if (selected?.type !== "computer_use_approval_request" || !request)
          throw new Error(
            ko
              ? "처리할 승인 요청을 선택하세요."
              : "Select a pending approval request.",
          );
        let response: Record<string, unknown>;
        if (request.type === "browser_origin_access")
          response = { type: request.type, decision };
        else if (authAction === "cancel")
          response = { type: request.type, action: "cancel" };
        else
          response = {
            type: request.type,
            action: "submit",
            fields: activeFields.map((field) => ({
              field_id: field.id,
              value: values[field.id] || "",
            })),
            ...(selectedMethod ? { selected_option: selectedMethod } : {}),
          };
        body.event = {
          type: "agent.session.input.computer_use_approval_request_result",
          request_id: selected.request_id,
          response,
        };
      }
      await send(`/orders/${order.id}/actions`, body);
      setValues({});
      onDone();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal
      title={actionLabel(action, t, language)}
      onClose={onClose}
      wide={needsText || action === "tool_result" || action === "approval"}
    >
      <form onSubmit={submit}>
        {needsText ? (
          <Field label={t("actionText")}>
            <textarea
              required={action !== "submit" || !files.length}
              rows={6}
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder={t("actionPlaceholder")}
            />
          </Field>
        ) : action === "cancel" ? (
          <p>{t("cancelNotice")}</p>
        ) : action === "cancelled" ? (
          <p>
            {ko
              ? "실제 작업을 중단한 뒤 확인하세요. 고객에게 취소 완료로 표시됩니다."
              : "Confirm only after work has actually stopped. The customer will see the order as cancelled."}
          </p>
        ) : !["tool_result", "approval"].includes(action) ? (
          <div className="action-confirm">
            <Check size={23} />
            <h3>{order.product_snapshot.title}</h3>
            <Status status={order.status} />
            <ArrowRight size={17} />
            <strong>{actionLabel(action, t, language)}</strong>
          </div>
        ) : null}
        {action === "submit" && (
          <Field label={t("attachments")}>
            <FileUpload
              files={files}
              onChange={setFiles}
              orderId={order.id}
              onBusy={setUploading}
            />
          </Field>
        )}
        {["tool_result", "approval"].includes(action) && (
          <Field label={ko ? "대기 중인 요청" : "Pending request"}>
            <select
              required
              value={selectedId}
              onChange={(e) => {
                setSelectedId(e.target.value);
                setValues({});
                setMethod("");
              }}
            >
              <option value="">{ko ? "요청 선택" : "Select a request"}</option>
              {requests.map((item) => (
                <option value={requestId(item)} key={requestId(item)}>
                  {item.type === "function_call"
                    ? `${item.name} · ${item.call_id}`
                    : item.type === "computer_use_approval_request"
                      ? `${item.request.type} · ${item.request_id}`
                      : ""}
                </option>
              ))}
            </select>
          </Field>
        )}
        {action === "tool_result" && selected?.type === "function_call" && (
          <>
            <pre className="run-json">
              {JSON.stringify(selected.arguments, null, 2)}
            </pre>
            <Field
              label={
                ko
                  ? "도구 실행 결과 (텍스트 또는 JSON)"
                  : "Tool result (text or JSON)"
              }
            >
              <textarea
                className="code-input"
                required
                rows={6}
                value={text}
                onChange={(e) => setText(e.target.value)}
              />
            </Field>
            <p className="field-hint">{selected.turn_id}</p>
          </>
        )}
        {action === "approval" && request && (
          <>
            <p className="preserve-text">{request.reason}</p>
            {request.type === "browser_origin_access" ? (
              <>
                <p className="break-word">
                  <strong>{request.origin}</strong>
                </p>
                <Field label={ko ? "접근 권한" : "Access decision"}>
                  <select
                    value={decision}
                    onChange={(e) => setDecision(e.target.value)}
                  >
                    <option value="approve">{ko ? "허용" : "Allow"}</option>
                    <option value="deny">{ko ? "거부" : "Deny"}</option>
                    <option value="cancel">{t("cancel")}</option>
                  </select>
                </Field>
              </>
            ) : (
              <>
                <p className="break-word">{request.credential_origin}</p>
                <Field
                  label={ko ? "로그인 요청 처리" : "Authentication request"}
                >
                  <select
                    value={authAction}
                    onChange={(e) => setAuthAction(e.target.value)}
                  >
                    <option value="submit">
                      {ko ? "입력값 전달" : "Submit credentials"}
                    </option>
                    <option value="cancel">{t("cancel")}</option>
                  </select>
                </Field>
                {authAction === "submit" && (
                  <>
                    {request.options.length > 0 && (
                      <Field label={ko ? "로그인 방식" : "Sign-in method"}>
                        <select
                          value={selectedMethod}
                          onChange={(e) => setMethod(e.target.value)}
                        >
                          {request.options.map((option) => (
                            <option key={option.id} value={option.id}>
                              {option.label}
                            </option>
                          ))}
                        </select>
                      </Field>
                    )}
                    {activeFields.map((field) => (
                      <Field key={field.id} label={field.label}>
                        <input
                          required={field.required}
                          type={
                            ["password", "email"].includes(field.type)
                              ? field.type
                              : "text"
                          }
                          value={values[field.id] || ""}
                          autoComplete="off"
                          onChange={(e) =>
                            setValues({ ...values, [field.id]: e.target.value })
                          }
                        />
                      </Field>
                    ))}
                  </>
                )}
              </>
            )}
          </>
        )}
        {error && <ErrorBox error={error} />}
        <div className="modal-actions">
          <button type="button" className="button ghost" onClick={onClose}>
            {t("cancel")}
          </button>
          <button
            className={`button ${action === "cancel" ? "danger" : "primary"}`}
            disabled={
              busy ||
              uploading ||
              (["tool_result", "approval"].includes(action) && !selected)
            }
          >
            {busy && <LoaderCircle className="spin" size={16} />} {t("confirm")}
          </button>
        </div>
      </form>
    </Modal>
  );
}
