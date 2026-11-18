import { useState, type InputHTMLAttributes } from "react";
import {
  FileUp,
  FolderOpen,
  Braces,
  Bot,
  ArrowRight,
  Pencil,
  LockKeyhole,
} from "lucide-react";
import { send } from "./api";
import { Field, ErrorBox, useApp, useResource } from "./ui";
import type { Agent } from "./types";

type Document = { name: string; text: string };
export type ImportPreview = {
  configuration: Record<string, unknown>;
  inventory: {
    required_connections: string[];
    provider: string;
    model: string;
    tools: string[];
    mcp: string[];
    skills: string[];
    plugins: string[];
    agents: string[];
    environment: unknown;
    reasoning: unknown;
    output: unknown;
    has_instructions: boolean;
  };
  title: string;
  summary: string;
  tools: string[];
  roles: string[];
  warnings: string[];
};

export function ConfigurationImport({
  onApply,
  onManual,
  onCancel,
}: {
  onApply: (value: ImportPreview) => void;
  onManual: () => void;
  onCancel?: () => void;
}) {
  const { language } = useApp();
  const tr = (ko: string, en: string) => (language === "ko" ? ko : en);
  const [mode, setMode] = useState("files"),
    [text, setText] = useState(""),
    [provider, setProvider] = useState("auto"),
    [selected, setSelected] = useState(""),
    [result, setResult] = useState<ImportPreview | null>(null),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [skipped, setSkipped] = useState(0);
  const { data: agents, error: agentError } = useResource<Agent[]>("/agents");
  async function inspect(documents: Document[], source = provider) {
    setBusy(true);
    setError("");
    setResult(null);
    try {
      setResult(
        await send<ImportPreview>("/configuration-imports/preview", {
          provider: source,
          documents,
        }),
      );
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  async function readFiles(files: FileList | null, folder: boolean) {
    if (!files) return;
    setError("");
    setResult(null);
    const all = Array.from(files);
    const chosen = all.filter((f) =>
      folder
        ? /^(SKILL\.md|agent\.json|config\.json|agent\.md)$/i.test(f.name)
        : /\.(json|md)$/i.test(f.name),
    );
    setSkipped(all.length - chosen.length);
    if (
      !chosen.length ||
      chosen.length > 100 ||
      chosen.reduce((n, f) => n + f.size, 0) > 2 * 1024 * 1024
    ) {
      setError(
        tr(
          "JSON·에이전트 Markdown·SKILL.md를 선택하세요. 최대 100개, 합계 2 MiB입니다.",
          "Choose JSON, agent Markdown or SKILL.md files. Maximum 100 files and 2 MiB total.",
        ),
      );
      return;
    }
    setBusy(true);
    try {
      await inspect(
        await Promise.all(
          chosen.map(async (f) => ({
            name: f.webkitRelativePath || f.name,
            text: await f.text(),
          })),
        ),
      );
    } catch {
      setError(tr("파일을 읽을 수 없습니다.", "Unable to read files."));
    } finally {
      setBusy(false);
    }
  }
  const notices: Record<string, string> = {
    redacted: tr(
      "인증 관련 필드와 인식된 토큰 값을 제거했습니다. 지침 안에 남은 민감한 내용도 확인하세요.",
      "Authentication fields and recognized tokens were removed. Review instructions for any remaining sensitive content.",
    ),
    skill_metadata_only: tr(
      "스킬 이름·설명·지침을 가져왔습니다. 스크립트와 참고 파일은 실행 환경에서 별도로 설치해야 합니다.",
      "Skill names, descriptions and instructions were imported. Install scripts and supporting files separately in the runtime.",
    ),
    unsupported_file: tr(
      "지원하지 않는 파일은 건너뛰었습니다.",
      "Unsupported files were skipped.",
    ),
  };
  return (
    <section className="configuration-import form-panel">
      <div className="import-heading">
        <div>
          <h2>{tr("기존 구성을 가져오세요", "Bring your existing setup")}</h2>
          <p className="muted">
            {tr(
              "모델, 도구, 스킬을 읽어 작업환경을 채웁니다.",
              "Read models, tools and skills to fill your workspace.",
            )}
          </p>
        </div>
        <span className="import-step">01 / 02</span>
      </div>
      <div className="import-methods">
        {[
          ["files", FileUp, tr("파일·폴더", "Files & folders")],
          ["json", Braces, tr("JSON 붙여넣기", "Paste JSON")],
          ["agent", Bot, tr("내 에이전트", "My agents")],
        ].map(([key, Icon, label]) => {
          const Component = Icon as typeof FileUp;
          return (
            <button
              type="button"
              key={String(key)}
              aria-pressed={mode === key}
              className={mode === key ? "selected" : ""}
              onClick={() => {
                setMode(String(key));
                setResult(null);
                setError("");
                setSkipped(0);
              }}
              disabled={busy}
            >
              <Component size={19} />
              {String(label)}
            </button>
          );
        })}
      </div>
      <Field label={tr("구성 제공자", "Configuration provider")}>
        <select
          value={provider}
          disabled={busy}
          onChange={(e) => {
            setProvider(e.target.value);
            setResult(null);
          }}
        >
          <option value="auto">
            {tr("자동 감지", "Detect automatically")}
          </option>
          <option value="openai">OpenAI</option>
          <option value="claude">Claude</option>
          <option value="skills">Agent Skills</option>
        </select>
      </Field>
      {mode === "files" && (
        <div className="import-drop">
          <FolderOpen size={32} />
          <h3>
            {tr(
              "사용 중인 설정으로 시작",
              "Start with the configuration you use",
            )}
          </h3>
          <p>
            {tr(
              "OpenAI·Claude JSON, Claude 에이전트 Markdown, SKILL.md",
              "OpenAI / Claude JSON, Claude agent Markdown, SKILL.md",
            )}
          </p>
          <div className="import-file-actions">
            <label className="button primary">
              {tr("파일 선택", "Choose files")}
              <input
                aria-label={tr("구성 파일 선택", "Choose configuration files")}
                type="file"
                accept=".json,.md"
                multiple
                disabled={busy}
                onChange={(e) => {
                  void readFiles(e.target.files, false);
                  e.target.value = "";
                }}
              />
            </label>
            <label className="button secondary">
              {tr("폴더 선택", "Choose folder")}
              <input
                aria-label={tr("구성 폴더 선택", "Choose configuration folder")}
                type="file"
                multiple
                {...({
                  webkitdirectory: "",
                } as InputHTMLAttributes<HTMLInputElement>)}
                disabled={busy}
                onChange={(e) => {
                  void readFiles(e.target.files, true);
                  e.target.value = "";
                }}
              />
            </label>
          </div>
          <p className="field-hint">
            {tr(
              "폴더에서는 agent.json, config.json, agent.md, SKILL.md만 읽습니다. 다른 이름의 설정은 파일 선택을 이용하세요.",
              "Folders are scanned for agent.json, config.json, agent.md and SKILL.md only. Select other named configs individually.",
            )}
            <br />
            {tr(
              "합계 2 MiB · 최대 100개 · 코드 실행 없음",
              "2 MiB total · Up to 100 files · No code execution",
            )}
          </p>
        </div>
      )}
      {mode === "json" && (
        <>
          <Field label={tr("구성 JSON", "Configuration JSON")}>
            <textarea
              rows={10}
              className="code-input"
              value={text}
              onChange={(e) => {
                setText(e.target.value);
                setResult(null);
              }}
              placeholder={'{ "agent": { "model": "…", "tools": [] } }'}
            />
          </Field>
          <button
            type="button"
            className="button primary"
            disabled={busy || !text.trim()}
            onClick={() => void inspect([{ name: "agent.json", text }])}
          >
            {tr("구성 읽기", "Read configuration")}
          </button>
        </>
      )}
      {mode === "agent" && (
        <>
          <Field label={tr("등록한 에이전트", "Registered agent")}>
            <select
              value={selected}
              disabled={busy}
              onChange={(e) => {
                setSelected(e.target.value);
                setResult(null);
              }}
            >
              <option value="">{tr("에이전트 선택", "Select an agent")}</option>
              {agents?.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.name}
                </option>
              ))}
            </select>
          </Field>
          {agentError && <ErrorBox error={agentError} />}
          <button
            type="button"
            className="button primary"
            disabled={busy || !selected}
            onClick={() => {
              const a = agents?.find((a) => a.id === selected);
              if (a)
                void inspect(
                  [
                    {
                      name: "agent.json",
                      text: JSON.stringify({
                        ...a.config,
                        agent: {
                          ...((a.config.agent || {}) as object),
                          name: a.name,
                          model: a.model,
                          instructions: a.instructions,
                        },
                      }),
                    },
                  ],
                  "openai",
                );
            }}
          >
            {tr("에이전트 구성 읽기", "Read agent configuration")}
          </button>
        </>
      )}
      <p className="import-privacy">
        <LockKeyhole size={15} />
        {tr(
          "키·토큰·쿠키는 넣지 마세요. 구성은 비공개로 보관하고 공개할 요약은 다음 단계에서 선택합니다.",
          "Do not include keys, tokens or cookies. Configuration stays private; select the public summary in the next step.",
        )}
      </p>
      {busy && (
        <p role="status">
          {tr("구성을 읽고 있습니다…", "Reading configuration…")}
        </p>
      )}
      {error && <ErrorBox error={error} />}
      {skipped > 0 && (
        <p className="field-hint">
          {tr(
            `${skipped}개 파일을 읽지 않았습니다.`,
            `${skipped} files were not read.`,
          )}
        </p>
      )}
      {result && (
        <div className="import-review">
          <h3>{tr("가져온 구성 확인", "Review imported configuration")}</h3>
          <div className="import-inventory">
            {[
              [
                tr("제공자 · 모델", "Provider · model"),
                [result.inventory.provider, result.inventory.model]
                  .filter(Boolean)
                  .join(" · "),
              ],
              [tr("도구", "Tools"), result.inventory.tools.join(", ")],
              ["MCP", result.inventory.mcp.join(", ")],
              [
                tr("스킬 · 플러그인", "Skills · plugins"),
                [...result.inventory.skills, ...result.inventory.plugins].join(
                  ", ",
                ),
              ],
              [
                tr("위임할 에이전트", "Delegate agents"),
                result.inventory.agents.join(", "),
              ],
              [
                tr("연결 필요", "Connection required"),
                (result.inventory.required_connections || []).join(", "),
              ],
              [
                tr("지침", "Instructions"),
                result.inventory.has_instructions
                  ? tr("포함 · 비공개", "Included · private")
                  : tr("없음", "None"),
              ],
            ].map(([label, value]) => (
              <div key={label}>
                <span>{label}</span>
                <strong>{value || tr("설정 없음", "Not configured")}</strong>
              </div>
            ))}
          </div>
          <details>
            <summary>
              {tr(
                "실행 환경 · 추론 · 출력 설정",
                "Environment · reasoning · output",
              )}
            </summary>
            <pre>
              {JSON.stringify(
                {
                  environment: result.inventory.environment,
                  reasoning: result.inventory.reasoning,
                  output: result.inventory.output,
                },
                null,
                2,
              )}
            </pre>
          </details>
          <details>
            <summary>
              {tr("비공개 구성 원문 확인", "Review private configuration")}
            </summary>
            <pre>{JSON.stringify(result.configuration, null, 2)}</pre>
          </details>
          {result.warnings.map((w) => (
            <p className="import-notice" key={w}>
              {notices[w] || w}
            </p>
          ))}
          <p className="import-notice">
            {tr(
              "구성 가져오기는 실행 연결을 만들지 않습니다. 인증, 파일 의존성과 제공자별 실행 지원은 별도 확인이 필요합니다.",
              "Importing does not create an execution connection. Authentication, file dependencies and provider support still need verification.",
            )}
          </p>
          <button
            type="button"
            className="button primary"
            onClick={() => onApply(result)}
          >
            {tr("이 구성으로 공유 설정", "Continue to sharing")}
            <ArrowRight size={17} />
          </button>
        </div>
      )}
      <div className="import-footer">
        <button
          type="button"
          className="button ghost"
          disabled={busy}
          onClick={onManual}
        >
          <Pencil size={15} />
          {tr("직접 작성하기", "Write manually")}
        </button>
        {onCancel && (
          <button type="button" className="button ghost" onClick={onCancel}>
            {tr("돌아가기", "Go back")}
          </button>
        )}
      </div>
    </section>
  );
}
