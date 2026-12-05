import { useEffect, useMemo, useState } from "react";
import { ChevronRight, ClipboardPaste, Paperclip, SearchCheck, Eye, Globe, IdCard, Link2, Lock, Package, RotateCcw, ShieldCheck, TerminalSquare, Upload, X } from "lucide-react";
import { EnvCardView } from "../a2ui/EnvCardView";
import { cardLink, publicApi, publishBundle, publishCard, sanitizeBundle, type Visibility } from "../lib/api";
import { demoMode, detectAgents, inTauri, loadDemoDraft, loadDraft, runScan, saveDraft, skillInventory, resolveSkillSources, collectBundle, type AgentInfo, type LocalBundle } from "../lib/local";
import { mergeInventory, sourceLabel } from "../lib/install";
import { InstallPanel } from "../components/InstallPanel";
import { parseProfile, SECTION_LABELS, type ListKey, type Profile } from "../lib/profile";
import { countRedactions, redactProfile } from "../lib/redact";
import { Button, PageHeader, Segmented, Spinner } from "../components/ui";

export type Share = { files: string[]; ade: boolean; mcp: boolean; hooks: boolean };
export type Draft = { id?: string; profile: Profile; visibility: Visibility; share?: Share };

const isUnresolved = (s: Profile["skills"][number]) => s.source?.kind !== "skills" && s.source?.kind !== "plugin";
/** 기본으로 파일을 넣을 스킬: 출처가 없고, 다른 도구가 넣은 것이 아닌 것. */
const defaultFiles = (p: Profile) =>
  p.skills.filter((s) => isUnresolved(s) && !(s.source?.kind === "unknown" && s.source.note.includes("설치"))).map((s) => s.name);

const VIS_OPTIONS = [
  { value: "private" as const, label: "나만", icon: Lock },
  { value: "unlisted" as const, label: "링크", icon: Link2 },
  { value: "public" as const, label: "공개", icon: Globe },
];

const groupLabel = (src: Profile["skills"][number]["source"]) =>
  src?.kind === "skills" || src?.kind === "plugin" ? sourceLabel(src) : "출처 없음";

function SkillGroups({
  skills,
  onRemove,
  onRemoveGroup,
  onResolve,
  resolving,
  files,
  onToggleFile,
}: {
  files: string[];
  onToggleFile?: (name: string) => void;
  skills: Profile["skills"];
  onRemove: (index: number) => void;
  onRemoveGroup: (label: string) => void;
  onResolve?: () => void;
  resolving: boolean;
}) {
  const groups = new Map<string, { idx: number; name: string }[]>();
  skills.forEach((s, idx) => {
    const k = groupLabel(s.source);
    groups.set(k, [...(groups.get(k) ?? []), { idx, name: s.name }]);
  });
  const ordered = [...groups.entries()].sort((a, b) => Number(a[0] === "출처 없음") - Number(b[0] === "출처 없음") || b[1].length - a[1].length);
  return (
    <div className="group">
      <div className="group-head">
        <span>{SECTION_LABELS.skills}</span>
        <span className="count">{skills.length}</span>
      </div>
      {ordered.map(([label, items]) => (
        <details key={label} className="src-group">
          <summary>
            <ChevronRight className="chev" size={13} strokeWidth={2.2} aria-hidden />
            {label !== "출처 없음" && <span className="src-ok" title="설치 명령으로 공유됩니다" />}
            <span className={label === "출처 없음" ? "src-name none" : "src-name"}>{label}</span>
            <span className="src-count">{items.length}</span>
            {label === "출처 없음" && onResolve && (
              <button
                className="src-find"
                disabled={resolving}
                title="보내는 쪽 에이전트가 원본 저장소를 찾고, SKILL.md 내용이 같을 때만 출처로 기록합니다"
                onClick={(e) => {
                  e.preventDefault();
                  onResolve();
                }}
              >
                {resolving ? <Spinner size={11} /> : <SearchCheck size={13} strokeWidth={2} aria-hidden />}
                {resolving ? "찾는 중" : "출처 찾기"}
              </button>
            )}
            <button
              className="item-x"
              aria-label={`${label} 묶음 빼기`}
              title="이 묶음을 카드에서 빼기"
              onClick={(e) => {
                e.preventDefault();
                onRemoveGroup(label);
              }}
            >
              <X size={13} strokeWidth={2.2} aria-hidden />
            </button>
          </summary>
          <ul className="item-list">
            {items.map(({ idx, name }) => (
              <li key={`${name}-${idx}`} className="item">
                <span className="item-name">{name}</span>
                {label === "출처 없음" && onToggleFile && (
                  <button
                    className={files.includes(name) ? "file-tog on" : "file-tog"}
                    aria-pressed={files.includes(name)}
                    title={files.includes(name) ? "스킬 파일을 번들에 넣습니다" : "파일을 넣지 않습니다 (이름만 공유)"}
                    onClick={() => onToggleFile(name)}
                  >
                    <Paperclip size={12} strokeWidth={2.1} aria-hidden />
                    {files.includes(name) ? "파일 포함" : "이름만"}
                  </button>
                )}
                <button className="item-x" aria-label={`${name} 빼기`} title="카드에서 빼기" onClick={() => onRemove(idx)}>
                  <X size={13} strokeWidth={2.2} aria-hidden />
                </button>
              </li>
            ))}
          </ul>
        </details>
      ))}
    </div>
  );
}

function itemLabel(key: ListKey, item: unknown): { name: string; sub?: string } {
  if (typeof item === "string") return { name: item };
  const o = item as Record<string, unknown>;
  if (key === "skills") return { name: o.name as string, sub: sourceLabel(o.source as never) };
  if (key === "ade") {
    const agents = (o.agents as string[]) ?? [];
    return { name: o.name as string, sub: agents.length ? agents.join(", ") : (o.version as string) };
  }
  return { name: o.name as string, sub: (key === "mcpServers" ? o.agent : o.version) as string };
}

export function Studio({
  draft,
  setDraft,
  signedIn,
  author,
  onNeedLogin,
  onPublished,
}: {
  draft: Draft | null;
  setDraft: (d: Draft | null) => void;
  signedIn: boolean;
  author?: string;
  onNeedLogin: () => void;
  onPublished: () => void;
}) {
  const [agents, setAgents] = useState<AgentInfo[] | null>(null);
  const [scanning, setScanning] = useState<AgentInfo["id"] | null>(null);
  const [elapsed, setElapsed] = useState(0);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [pasteOpen, setPasteOpen] = useState(false);
  const [paste, setPaste] = useState("");
  const [saving, setSaving] = useState(false);
  const [view, setView] = useState<"card" | "install">(() =>
    demoMode && new URLSearchParams(location.search).get("view") === "install" ? "install" : "card",
  );

  useEffect(() => {
    detectAgents().then(setAgents, (e) => setError(String(e)));
    if (demoMode) {
      loadDemoDraft().then((d) => d && setDraft(d as Draft));
    } else if (!draft) {
      const saved = loadDraft();
      if (saved) setDraft(saved as Draft);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => saveDraft(draft), [draft]);

  useEffect(() => {
    if (!scanning) return;
    const started = Date.now();
    const t = setInterval(() => setElapsed(Math.round((Date.now() - started) / 1000)), 1000);
    return () => clearInterval(t);
  }, [scanning]);

  const accept = async (raw: unknown) => {
    const inv = await skillInventory().catch(() => null);
    const parsed = mergeInventory(parseProfile(raw), inv);
    const clean = redactProfile(parsed);
    const n = countRedactions(parsed, clean);
    setNotice(n ? `비밀값·개인정보로 보이는 ${n}곳을 지웠습니다.` : "");
    setDraft({
      id: draft?.id,
      profile: clean,
      visibility: draft?.visibility ?? "private",
      share: { files: defaultFiles(clean), ade: true, mcp: true, hooks: true },
    });
  };

  const scan = async (id: AgentInfo["id"]) => {
    setError("");
    setNotice("");
    setElapsed(0);
    setScanning(id);
    try {
      await accept(await runScan(id));
    } catch (e) {
      setError(String(e));
    } finally {
      setScanning(null);
    }
  };

  const importPaste = async () => {
    let raw: unknown;
    try {
      raw = JSON.parse(paste);
    } catch {
      return setError("JSON 형식이 아닙니다. 스킬이 출력한 JSON 객체를 그대로 붙여넣어 주세요.");
    }
    try {
      await accept(raw);
      setPaste("");
      setPasteOpen(false);
      setError("");
    } catch (e) {
      setError(String(e));
    }
  };

  const update = (patch: Partial<Profile>) => draft && setDraft({ ...draft, profile: { ...draft.profile, ...patch } });

  const removeItem = (key: ListKey, index: number) => {
    if (!draft) return;
    const next = [...(draft.profile[key] as unknown[])];
    next.splice(index, 1);
    update({ [key]: next } as Partial<Profile>);
  };

  const [resolving, setResolving] = useState(false);
  const resolveSources = async () => {
    if (!draft) return;
    const names = draft.profile.skills.filter((s) => s.source?.kind !== "skills" && s.source?.kind !== "plugin").map((s) => s.name);
    if (!names.length) return;
    setResolving(true);
    setError("");
    try {
      const results = await resolveSkillSources(names);
      const hit = new Map(results.filter((r) => r.repo).map((r) => [r.name, r]));
      setDraft({
        ...draft,
        profile: {
          ...draft.profile,
          skills: draft.profile.skills.map((s) => {
            const r = hit.get(s.name);
            return r?.repo ? { ...s, source: { kind: "skills" as const, repo: r.repo, url: r.url, hash: "" } } : s;
          }),
        },
      });
      setNotice(`출처 없는 스킬 ${names.length}개 중 ${hit.size}개의 원본을 확인했습니다. 나머지는 파일로 포함하거나 뺄 수 있습니다.`);
    } catch (e) {
      setError(String(e));
    } finally {
      setResolving(false);
    }
  };

  const removeSkillGroup = (label: string) => {
    if (!draft) return;
    update({ skills: draft.profile.skills.filter((s) => groupLabel(s.source) !== label) });
  };

  const share: Share = draft?.share ?? { files: draft ? defaultFiles(draft.profile) : [], ade: true, mcp: true, hooks: true };
  const setShare = (patch: Partial<Share>) => draft && setDraft({ ...draft, share: { ...share, ...patch } });
  const toggleFile = (name: string) =>
    setShare({ files: share.files.includes(name) ? share.files.filter((n) => n !== name) : [...share.files, name] });

  const [localBundle, setLocalBundle] = useState<LocalBundle | null>(null);
  const fileKey = share.files.filter((n) => draft?.profile.skills.some((s) => s.name === n)).sort().join("|");
  useEffect(() => {
    if (!draft || !inTauri) return;
    let live = true;
    const t = setTimeout(() => {
      collectBundle(fileKey ? fileKey.split("|") : []).then((b) => live && setLocalBundle(b), () => {});
    }, 300);
    return () => {
      live = false;
      clearTimeout(t);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fileKey, !!draft]);

  /** 공유 설정을 반영해 실제로 올릴 번들. */
  const bundle = useMemo(() => {
    if (!localBundle) return null;
    const files = localBundle.files.filter(
      (f) => (f.path.startsWith("skills/") && fileKey.split("|").includes(f.path.split("/")[1])) || (share.ade && f.path.startsWith("ade/")) || (share.hooks && f.path.startsWith("hooks/")),
    );
    return sanitizeBundle({ ...localBundle, files, mcp: share.mcp ? localBundle.mcp : [], hooks: share.hooks ? localBundle.hooks : [] });
  }, [localBundle, fileKey, share.ade, share.hooks, share.mcp]);
  const bundleSummary = bundle && {
    mcp: bundle.mcp,
    hooks: bundle.hooks,
    size: bundle.size,
    files: bundle.files.map((f) => ({ path: f.path, size: f.content.length })),
  };

  const publish = async () => {
    if (!draft) return;
    if (!signedIn) return onNeedLogin();
    setSaving(true);
    setError("");
    try {
      const card = await publishCard(draft);
      if (bundle) await publishBundle(card.id, bundle);
      setDraft({ ...draft, id: card.id });
      setNotice(draft.id ? "카드를 업데이트했습니다." : draft.visibility === "private" ? "카드를 올렸습니다. 공유하려면 공개 범위를 링크나 공개로 바꾸세요." : `카드를 올렸습니다. 공유 링크: ${cardLink(card.id)}`);
      onPublished();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  /* ---------- 스캔 전: 에이전트 고르기 ---------- */
  if (!draft) {
    return (
      <div className="page">
        <PageHeader title="내 환경" />
        <div className="page-body center">
          <div className="start">
            <div className="start-head">
              <div className="start-title">이 컴퓨터의 작업환경 읽기</div>
              <p className="start-lede">
                설치된 에이전트가 설정 파일을 읽기만 해서 쓰는 에이전트, 스킬, MCP, 도구를 정리합니다.
              </p>
            </div>

            <div className="agent-list">
              {!inTauri && !demoMode && (
                <div className="agent-row disabled">
                  <TerminalSquare size={18} strokeWidth={1.8} aria-hidden />
                  <span className="agent-name">브라우저에서는 스캔할 수 없습니다</span>
                </div>
              )}
              {inTauri && agents === null && (
                <div className="agent-row disabled">
                  <Spinner />
                  <span className="agent-name">설치된 에이전트 찾는 중</span>
                </div>
              )}
              {inTauri && agents?.length === 0 && (
                <div className="agent-row disabled">
                  <TerminalSquare size={18} strokeWidth={1.8} aria-hidden />
                  <span className="agent-name">claude 또는 codex CLI를 찾지 못했습니다</span>
                </div>
              )}
              {agents?.map((a) => {
                const busy = scanning === a.id;
                return (
                  <button key={a.id} className="agent-row" disabled={scanning !== null} onClick={() => scan(a.id)}>
                    <span className="agent-icon"><TerminalSquare size={18} strokeWidth={1.8} aria-hidden /></span>
                    <span className="agent-text">
                      <span className="agent-name">{a.name}</span>
                      <span className="agent-ver">{a.version.replace(/\s*\(.*\)$/, "")}</span>
                    </span>
                    {busy ? (
                      <span className="agent-status"><Spinner /> 읽는 중 · {elapsed}초</span>
                    ) : (
                      <span className="agent-cta">읽기</span>
                    )}
                  </button>
                );
              })}
            </div>

            <ul className="assurances">
              <li><ShieldCheck size={15} strokeWidth={1.9} aria-hidden /> 파일을 바꾸지 않고, 키·토큰·SSH·.env 는 읽지 않습니다.</li>
              <li><Eye size={15} strokeWidth={1.9} aria-hidden /> 올리기 전에 모든 항목을 보고 뺄 수 있습니다.</li>
            </ul>

            {pasteOpen ? (
              <div className="paste">
                <textarea
                  value={paste}
                  onChange={(e) => setPaste(e.target.value)}
                  rows={6}
                  placeholder='axpace-env-scan 스킬이 출력한 JSON  {"schemaVersion": 1, …}'
                  autoFocus
                />
                <div className="row-end">
                  <Button variant="ghost" onClick={() => setPasteOpen(false)}>취소</Button>
                  <Button variant="primary" onClick={importPaste} disabled={!paste.trim()}>불러오기</Button>
                </div>
              </div>
            ) : (
              <button className="text-link" onClick={() => setPasteOpen(true)}>
                <ClipboardPaste size={14} strokeWidth={1.9} aria-hidden /> 에이전트에서 직접 실행한 결과 붙여넣기
              </button>
            )}

            {scanning && <p className="hint">보통 1분 안팎 걸립니다. 창을 닫지 마세요.</p>}
            {error && <p className="msg msg-error">{error}</p>}
          </div>
        </div>
      </div>
    );
  }

  /* ---------- 스캔 후: 확인·편집 ---------- */
  const p = draft.profile;
  return (
    <div className="page">
      <PageHeader title={draft.id ? "카드 수정" : "카드 확인"}>
        <Button variant="ghost" icon={RotateCcw} onClick={() => { setDraft(null); setNotice(""); setError(""); }}>
          다시 읽기
        </Button>
      </PageHeader>
      <div className="split">
        <aside className="inspector">
          <div className="inspector-scroll">
            <label className="field">
              <span className="field-label">제목</span>
              <input value={p.title} maxLength={80} onChange={(e) => update({ title: e.target.value })} />
            </label>
            <label className="field">
              <span className="field-label">소개</span>
              <textarea value={p.summary} maxLength={280} rows={4} onChange={(e) => update({ summary: e.target.value })} />
            </label>
            <label className="field">
              <span className="field-label">태그</span>
              <input
                key={p.tags.join(",")}
                defaultValue={p.tags.join(", ")}
                placeholder="쉼표로 구분"
                onBlur={(e) => update({ tags: parseProfile({ ...p, tags: e.target.value.split(",") }).tags })}
              />
            </label>

            {inTauri && (
              <>
                <div className="inspector-label">함께 공유할 설정</div>
                <div className="share-list">
                  {(
                    [
                      ["ade", "ADE 설정 파일", localBundle?.files.filter((f) => f.path.startsWith("ade/")).length ?? 0],
                      ["mcp", "MCP 서버 설정 (비밀값 제외)", localBundle?.mcp.length ?? 0],
                      ["hooks", "훅과 스크립트", localBundle?.hooks.length ?? 0],
                    ] as const
                  ).map(([k, label, n]) => (
                    <label key={k} className={n ? "share-row" : "share-row disabled"}>
                      <input type="checkbox" checked={share[k] && n > 0} disabled={!n} onChange={(e) => setShare({ [k]: e.target.checked })} />
                      <span>{label}</span>
                      <span className="count">{n}</span>
                    </label>
                  ))}
                  <div className="share-sum">
                    {bundle ? `번들 ${bundle.files.length}개 파일 · ${(bundle.size / 1024).toFixed(0)}KB` : "번들 준비 중…"}
                    {!!bundle?.skipped.length && <span title={bundle.skipped.slice(0, 20).map((x) => `${x.path}: ${x.reason}`).join("\n")}> · 제외 {bundle.skipped.length}개</span>}
                  </div>
                </div>
              </>
            )}
            <div className="inspector-label">카드에 담을 항목</div>
            {(Object.keys(SECTION_LABELS) as ListKey[]).map((key) => {
              const items = p[key] as unknown[];
              if (!items.length) return null;
              if (key === "skills")
                return <SkillGroups
                    key={key}
                    skills={p.skills}
                    onRemove={(i) => removeItem("skills", i)}
                    onRemoveGroup={removeSkillGroup}
                    onResolve={inTauri ? resolveSources : undefined}
                    resolving={resolving}
                    files={share.files}
                    onToggleFile={inTauri ? toggleFile : undefined}
                  />;
              return (
                <div key={key} className="group">
                  <div className="group-head">
                    <span>{SECTION_LABELS[key]}</span>
                    <span className="count">{items.length}</span>
                  </div>
                  <ul className="item-list">
                    {items.map((item, i) => {
                      const { name, sub } = itemLabel(key, item);
                      return (
                        <li key={`${name}-${i}`} className="item">
                          <span className="item-name">{name}</span>
                          {sub && <span className="item-sub">{sub}</span>}
                          <button className="item-x" aria-label={`${name} 빼기`} title="카드에서 빼기" onClick={() => removeItem(key, i)}>
                            <X size={13} strokeWidth={2.2} aria-hidden />
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </div>
              );
            })}
          </div>

          <div className="inspector-foot">
            {notice && <p className="msg msg-ok">{notice}</p>}
            {error && <p className="msg msg-error">{error}</p>}
            <Segmented value={draft.visibility} options={VIS_OPTIONS} onChange={(v) => setDraft({ ...draft, visibility: v })} />
            <Button variant="primary" icon={saving ? undefined : Upload} onClick={publish} disabled={saving} className="wide">
              {saving ? "저장 중…" : draft.id ? "업데이트" : signedIn ? "카드 올리기" : "로그인하고 올리기"}
            </Button>
          </div>
        </aside>

        <section className="canvas">
          <div className="canvas-bar">
            <Segmented
              value={view}
              options={[
                { value: "card", label: "카드", icon: IdCard },
                { value: "install", label: "세팅 프롬프트", icon: Package },
              ]}
              onChange={setView}
            />
          </div>
          <div className="canvas-inner">
            {view === "card" ? <EnvCardView profile={p} author={author} /> : <div className="install-surface">
                <InstallPanel profile={p} author={author} cardId={draft.id} bundle={bundleSummary} api={publicApi} preview />
              </div>}
          </div>
        </section>
      </div>
    </div>
  );
}

