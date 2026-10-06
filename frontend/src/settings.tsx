import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import {
  Plus,
  Bot,
  KeyRound,
  ArrowLeft,
  LockKeyhole,
  ArrowUpRight,
  Cable,
  Copy,
  Check,
  Link2Off,
  Terminal,
  ChevronRight,
  LoaderCircle,
  ShieldCheck,
} from "lucide-react";
import { api, send, rows, downloadSkill } from "./api";
import {
  useApp,
  useResource,
  PageHeader,
  Loading,
  ErrorBox,
  Empty,
  Field,
  Modal,
  dateText,
} from "./ui";
import type { Agent, Connection } from "./types";
export function AgentSettings() {
  const { t } = useApp(),
    { data, error, loading, reload } = useResource<Agent[]>("/agents");
  return (
    <>
      <PageHeader
        title={t("agentTitle")}
        subtitle={t("agentSub")}
        action={
          <Link to="/agents/new" className="button primary">
            <Plus size={18} />
            {t("newAgent")}
          </Link>
        }
      />
      <div className="settings-layout">
        <div>
          <h2 className="standalone-heading">{t("agents")}</h2>
          {loading ? (
            <Loading />
          ) : error ? (
            <ErrorBox error={error} retry={reload} />
          ) : rows(data || [], "agents").length ? (
            <div className="agent-list">
              {rows(data || [], "agents").map((agent) => (
                <Link
                  key={agent.id}
                  to={`/agents/${agent.id}/edit`}
                  className="agent-card"
                >
                  <span className="agent-avatar">
                    <Bot size={25} />
                  </span>
                  <div>
                    <h3>{agent.name}</h3>
                    <p>{agent.model}</p>
                    <span className="private-label">
                      <LockKeyhole size={12} />
                      {t("private")}
                    </span>
                  </div>
                  <ArrowUpRight size={18} />
                </Link>
              ))}
            </div>
          ) : (
            <Empty title={t("noAgents")} hint={t("noAgentsHint")}>
              <Link to="/agents/new" className="button secondary">
                <Plus size={16} />
                {t("newAgent")}
              </Link>
            </Empty>
          )}
          <div className="limit-note">
            <ShieldCheck size={21} />
            <div>
              <strong>{t("limits")}</strong>
              <p>{t("limitsText")}</p>
            </div>
          </div>
        </div>
        <aside>
          <KeySettings />
        </aside>
      </div>
    </>
  );
}
function KeySettings() {
  const { t, notify } = useApp(),
    { data, error, reload } = useResource<{
      configured?: boolean;
      has_key?: boolean;
      last_four?: string;
    }>("/credentials/openai");
  const [key, setKey] = useState(""),
    [busy, setBusy] = useState(false),
    [failure, setFailure] = useState("");
  const configured = data?.configured || data?.has_key;
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setFailure("");
    try {
      await send("/credentials/openai", { api_key: key }, "PUT");
      setKey("");
      notify(t("keySaved"));
      void reload();
    } catch (e) {
      setFailure((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="form-panel key-panel">
      <div className="key-icon">
        <KeyRound size={24} />
      </div>
      <h2>{t("keyTitle")}</h2>
      <p>{t("keySub")}</p>
      <span className={`key-status ${configured ? "connected" : ""}`}>
        <span />
        {t(configured ? "keyConnected" : "keyMissing")}
      </span>
      <form onSubmit={submit}>
        <Field label={t(configured ? "replaceKey" : "connectKey")}>
          <input
            required
            type="password"
            autoComplete="off"
            placeholder={t("keyPlaceholder")}
            value={key}
            onChange={(e) => setKey(e.target.value)}
            spellCheck={false}
          />
        </Field>
        {(failure || error) && (
          <div className="inline-error" role="alert">
            {failure || error}
          </div>
        )}
        <button className="button secondary full-width" disabled={busy || !key}>
          {busy ? (
            <LoaderCircle size={16} className="spin" />
          ) : (
            <KeyRound size={16} />
          )}{" "}
          {t(configured ? "replaceKey" : "connectKey")}
        </button>
      </form>
    </section>
  );
}
export function AgentEditor() {
  const { id } = useParams(),
    { t, notify, language } = useApp(),
    navigate = useNavigate();
  const [value, setValue] = useState({
      name: "",
      model: "gpt-6-astra",
      instructions: "",
    }),
    [environment, setEnvironment] = useState("openai_hosted"),
    [workspace, setWorkspace] = useState("/workspace"),
    [config, setConfig] = useState(
      JSON.stringify(
        { agent: { tools: [] }, environment: { type: "openai_hosted" } },
        null,
        2,
      ),
    ),
    [busy, setBusy] = useState(false),
    [loading, setLoading] = useState(!!id),
    [error, setError] = useState("");
  useEffect(() => {
    if (id)
      void api<Agent[]>("/agents")
        .then((data) => {
          const agent = rows(data, "agents").find((a) => a.id === id);
          if (!agent) throw new Error(t("notFound"));
          setValue({
            name: agent.name,
            model: agent.model,
            instructions: agent.instructions,
          });
          setConfig(JSON.stringify(agent.config || {}, null, 2));
          const env = agent.config?.environment as
            | { type?: string; workspace_directory?: string }
            | undefined;
          setEnvironment(env?.type || "openai_hosted");
          setWorkspace(env?.workspace_directory || "/workspace");
        })
        .catch((e) => setError(e.message))
        .finally(() => setLoading(false));
  }, [id]);
  function chooseEnvironment(type: string) {
    setEnvironment(type);
    try {
      const parsed = JSON.parse(config);
      parsed.environment =
        parsed.environment?.type === type
          ? parsed.environment
          : {
              type,
              ...(type === "self_hosted"
                ? { workspace_directory: workspace }
                : {}),
            };
      setConfig(JSON.stringify(parsed, null, 2));
    } catch {
      /* Preserve invalid draft until the user fixes it. */
    }
  }
  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    let parsed: Record<string, unknown>;
    try {
      parsed = JSON.parse(config);
      if (!parsed || Array.isArray(parsed) || typeof parsed !== "object")
        throw new Error();
      for (const key of ["agent", "environment"])
        if (
          parsed[key] !== undefined &&
          (typeof parsed[key] !== "object" ||
            Array.isArray(parsed[key]) ||
            parsed[key] === null)
        )
          throw new Error();
    } catch {
      setError(t("invalidJson"));
      return;
    }
    const agent = (parsed.agent || {}) as Record<string, unknown>,
      env = (parsed.environment || {}) as Record<string, unknown>;
    setBusy(true);
    try {
      await send(
        id ? `/agents/${id}` : "/agents",
        {
          ...value,
          config: {
            ...parsed,
            agent: {
              ...agent,
              model: value.model,
              instructions: value.instructions,
            },
            environment: {
              ...env,
              type: environment,
              ...(environment === "self_hosted"
                ? { workspace_directory: workspace }
                : {}),
            },
          },
        },
        id ? "PUT" : "POST",
      );
      notify(t("saved"));
      navigate("/agents");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  if (loading) return <Loading />;
  return (
    <>
      <Link to="/agents" className="back-link">
        <ArrowLeft size={16} />
        {t("agents")}
      </Link>
      <PageHeader
        title={t(id ? "agentTitle" : "newAgent")}
        subtitle={t("instructionsHint")}
      />
      <form onSubmit={submit} className="editor-layout">
        <div className="form-stack">
          <section className="form-panel">
            <h2>{t("overview")}</h2>
            <Field label={t("title")}>
              <input
                required
                maxLength={120}
                value={value.name}
                onChange={(e) => setValue({ ...value, name: e.target.value })}
              />
            </Field>
            <Field label={t("model")}>
              <input
                required
                value={value.model}
                onChange={(e) => setValue({ ...value, model: e.target.value })}
                placeholder="gpt-6-astra"
              />
            </Field>
            <Field label={t("instructions")} hint={t("instructionsHint")}>
              <textarea
                rows={7}
                maxLength={100000}
                value={value.instructions}
                onChange={(e) =>
                  setValue({ ...value, instructions: e.target.value })
                }
              />
            </Field>
          </section>
          <section className="form-panel">
            <h2>
              <Terminal size={19} />
              {t("advanced")}
            </h2>
            <p className="muted small-copy">{t("advancedHint")}</p>
            <textarea
              className="code-input"
              aria-label={t("advanced")}
              spellCheck={false}
              rows={16}
              value={config}
              onChange={(e) => {
                setConfig(e.target.value);
                try {
                  const parsed = JSON.parse(e.target.value);
                  if (
                    ["openai_hosted", "none", "self_hosted"].includes(
                      parsed.environment?.type,
                    )
                  )
                    setEnvironment(parsed.environment.type);
                  if (parsed.environment?.workspace_directory)
                    setWorkspace(parsed.environment.workspace_directory);
                } catch {
                  /* Keep the JSON draft editable. */
                }
              }}
            />
            <p className="field-hint">{t("agentHelp")}</p>
          </section>
        </div>
        <aside className="editor-aside">
          <section className="form-panel">
            <h2>{t("environment")}</h2>
            <Field label={t("environment")} hint={t("hostedSettings")}>
              <select
                value={environment}
                onChange={(e) => chooseEnvironment(e.target.value)}
              >
                <option value="openai_hosted">{t("hosted")}</option>
                <option value="none">{t("none")}</option>
                <option value="self_hosted">{t("self_hosted")}</option>
              </select>
            </Field>
            {environment === "self_hosted" && (
              <Field
                label={
                  language === "ko" ? "작업 디렉터리" : "Workspace directory"
                }
                hint={
                  language === "ko"
                    ? "제작자가 준비한 실행 환경의 절대 경로입니다."
                    : "Absolute path in the execution environment you prepared."
                }
              >
                <input
                  required
                  value={workspace}
                  pattern="/.*"
                  placeholder="/workspace"
                  onChange={(e) => setWorkspace(e.target.value)}
                />
              </Field>
            )}
            <div className="private-note">
              <LockKeyhole size={17} />
              {t("instructionsHint")}
            </div>
          </section>
          {error && <ErrorBox error={error} />}
          <button className="button primary full-width" disabled={busy}>
            {t(busy ? "saving" : "save")}
          </button>
          <Link to="/agents" className="button ghost full-width">
            {t("cancel")}
          </Link>
        </aside>
      </form>
    </>
  );
}
export function Connections() {
  const { t, language, notify } = useApp(),
    { data, error, loading, reload } = useResource<Connection[]>(
      "/connections",
      15000,
    );
  const [create, setCreate] = useState(false),
    [name, setName] = useState(""),
    [token, setToken] = useState(""),
    [revoking, setRevoking] = useState<Connection | null>(null),
    [busy, setBusy] = useState(false),
    [failure, setFailure] = useState(""),
    [copied, setCopied] = useState(false),
    [downloading, setDownloading] = useState(false);
  async function getSkill() {
    setDownloading(true);
    setFailure("");
    try {
      await downloadSkill();
    } catch (e) {
      setFailure((e as Error).message);
    } finally {
      setDownloading(false);
    }
  }
  const connections = rows(data || [], "connections").filter((c) => !c.revoked);
  async function make(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setFailure("");
    try {
      const result = await send<{ token: string; connection?: Connection }>(
        "/connections",
        { name },
      );
      setToken(result.token);
      setCreate(false);
      setName("");
      void reload();
    } catch (e) {
      setFailure((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  async function revoke() {
    if (!revoking) return;
    setBusy(true);
    setFailure("");
    try {
      await api(`/connections/${revoking.id}`, { method: "DELETE" });
      setRevoking(null);
      notify(t("actionDone"));
      void reload();
    } catch (e) {
      setFailure((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <PageHeader
        title={t("connectionTitle")}
        subtitle={t("connectionSub")}
        action={
          <button
            className="button primary"
            onClick={() => {
              setCreate(true);
              setFailure("");
            }}
          >
            <Plus size={18} />
            {t("newConnection")}
          </button>
        }
      />
      <div className="connection-layout">
        <div>
          {loading ? (
            <Loading />
          ) : error ? (
            <ErrorBox error={error} retry={reload} />
          ) : connections.length ? (
            <div className="connection-list">
              {connections.map((c) => {
                const active =
                  c.last_seen_at &&
                  Date.now() - new Date(c.last_seen_at).getTime() < 120000;
                return (
                  <article className="connection-card" key={c.id}>
                    <div className="connection-card-top">
                      <span className="connection-avatar">
                        <Cable size={22} />
                      </span>
                      <div>
                        <h3>{c.name}</h3>
                        <span
                          className={`connection-status ${active ? "online" : ""}`}
                        >
                          <span />
                          {t(
                            active
                              ? "connected"
                              : c.last_seen_at
                                ? "attention"
                                : "neverConnected",
                          )}
                        </span>
                      </div>
                      <button
                        className="icon-button danger-text"
                        aria-label={t("revoke")}
                        title={t("revoke")}
                        onClick={() => {
                          setRevoking(c);
                          setFailure("");
                        }}
                      >
                        <Link2Off size={18} />
                      </button>
                    </div>
                    <div className="connection-card-bottom">
                      <span>{t("lastSeen")}</span>
                      <strong>
                        {dateText(c.last_seen_at, language, true)}
                      </strong>
                    </div>
                  </article>
                );
              })}
            </div>
          ) : (
            <Empty title={t("noConnections")}>
              <button
                className="button secondary"
                onClick={() => setCreate(true)}
              >
                <Plus size={17} />
                {t("newConnection")}
              </button>
            </Empty>
          )}
        </div>
        <aside className="connection-guide">
          <h2>{t("connectionInstructions")}</h2>
          <ol>
            {["connectionStep1", "connectionStep2", "connectionStep3"].map(
              (key, i) => (
                <li key={key}>
                  <span>{i + 1}</span>
                  <p>{t(key)}</p>
                </li>
              ),
            )}
          </ol>
          <div className="skill-path">
            <Terminal size={17} />
            <code>npx skills add Axpace/axpace-connect</code>
          </div>
          <button
            className="button secondary full-width"
            onClick={() => void getSkill()}
            disabled={downloading}
          >
            {downloading ? (
              <LoaderCircle className="spin" size={16} />
            ) : (
              <Terminal size={16} />
            )}{" "}
            {t("downloadSkill")}
          </button>
          {failure && !create && !token && !revoking && (
            <div role="alert" className="inline-error">
              {failure}
            </div>
          )}
          <p>{t("connectionScope")}</p>
          <div className="connection-local-note">{t("connectionLocal")}</div>
        </aside>
      </div>
      {create && (
        <Modal title={t("newConnection")} onClose={() => setCreate(false)}>
          <form onSubmit={make}>
            <Field label={t("connectionName")}>
              <input
                required
                maxLength={120}
                autoFocus
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <p className="muted small-copy">{t("connectionScope")}</p>
            {failure && <ErrorBox error={failure} />}
            <div className="modal-actions">
              <button
                type="button"
                className="button ghost"
                onClick={() => setCreate(false)}
              >
                {t("cancel")}
              </button>
              <button className="button primary" disabled={busy}>
                {t("newConnection")}
              </button>
            </div>
          </form>
        </Modal>
      )}
      {token && (
        <Modal
          title={t("connected")}
          onClose={() => {
            setToken("");
            setCopied(false);
          }}
        >
          <div className="token-warning">
            <KeyRound size={19} />
            <p>{t("tokenOnce")}</p>
          </div>
          <div className="token-box">
            <code>{token}</code>
            <button
              className="icon-button"
              onClick={() => {
                void navigator.clipboard
                  .writeText(token)
                  .then(() => setCopied(true))
                  .catch(() => setFailure(t("error")));
              }}
              aria-label={t("copy")}
            >
              {copied ? <Check size={18} /> : <Copy size={18} />}
            </button>
          </div>
          <pre className="setup-code">
            AXPACE_URL=http://127.0.0.1:8000{"\n"}AXPACE_TOKEN=&lt;
            {language === "ko" ? "위 토큰" : "your token"}&gt;
          </pre>
          {failure && <div className="inline-error">{failure}</div>}
          <div className="modal-actions">
            <button
              className="button primary"
              onClick={() => {
                setToken("");
                setCopied(false);
              }}
            >
              {t("tokenSaved")}
              <ChevronRight size={16} />
            </button>
          </div>
        </Modal>
      )}
      {revoking && (
        <Modal title={t("revoke")} onClose={() => setRevoking(null)}>
          <h3>{revoking.name}</h3>
          <p>{t("revokeConfirm")}</p>
          {failure && <ErrorBox error={failure} />}
          <div className="modal-actions">
            <button className="button ghost" onClick={() => setRevoking(null)}>
              {t("cancel")}
            </button>
            <button className="button danger" disabled={busy} onClick={revoke}>
              {t("revoke")}
            </button>
          </div>
        </Modal>
      )}
    </>
  );
}
