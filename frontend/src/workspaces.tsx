import {
  ConfigurationImport,
  type ImportPreview,
} from "./configuration-import";
import { useState, useEffect, type FormEvent } from "react";
import {
  Link,
  useParams,
  useNavigate,
  useSearchParams,
} from "react-router-dom";
import {
  Plus,
  Search,
  ArrowUpRight,
  ArrowLeft,
  SlidersHorizontal,
  Check,
  LockKeyhole,
  Pencil,
  Clock3,
  Layers3,
} from "lucide-react";
import { api, send, rows } from "./api";
import {
  useApp,
  useResource,
  PageHeader,
  Loading,
  ErrorBox,
  Empty,
  EnvironmentCard,
  Avatar,
  Workflow,
  ProductCard,
  Field,
  Modal,
  FileUpload,
  lines,
} from "./ui";
import { money } from "./workflow";
import type {
  Catalog,
  Environment,
  Product,
  User,
  Agent,
  Connection,
  Attachment,
  Order,
} from "./types";

export function Gallery() {
  const { t } = useApp(),
    { data, error, loading, reload } = useResource<Catalog>("/catalog");
  const [search, setSearch] = useState(""),
    [category, setCategory] = useState("all");
  if (loading) return <Loading />;
  if (error) return <ErrorBox error={error} retry={reload} />;
  const catalog = data!;
  const categories = [
    ...new Set(catalog.environments.map((x) => x.category).filter(Boolean)),
  ];
  const environments = [...catalog.environments]
    .sort((a, b) => (b.created_at || "").localeCompare(a.created_at || ""))
    .filter(
      (x) =>
        (category === "all" || x.category === category) &&
        [
          x.title,
          x.summary,
          ...(x.tools || []),
          catalog.profiles.find((p) => p.id === x.creator_id)?.display_name ||
            "",
        ]
          .join(" ")
          .toLowerCase()
          .includes(search.toLowerCase()),
    );
  return (
    <>
      <PageHeader
        title={t("exploreTitle")}
        subtitle={t("exploreSub")}
        action={
          <Link to="/workspaces/new" className="button primary">
            <Plus size={18} />
            {t("shareWorkspace")}
          </Link>
        }
      />
      <div className="gallery-intro">
        <div className="gallery-count">
          <span className="section-symbol">
            <Layers3 size={18} />
          </span>
          <strong>{t("environments")}</strong>
          <span className="count-badge">{catalog.environments.length}</span>
        </div>
        <div className="gallery-stats">
          <span>
            <strong>{catalog.profiles.length}</strong> {t("creators")}
          </span>
          <span>
            <strong>{catalog.products.length}</strong> {t("products")}
          </span>
        </div>
      </div>
      <div className="gallery-toolbar">
        <div className="search-box">
          <Search size={19} />
          <input
            aria-label={t("search")}
            placeholder={t("search")}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {search && (
            <button className="text-button" onClick={() => setSearch("")}>
              {t("clear")}
            </button>
          )}
        </div>
        <span className="sort-label">
          <SlidersHorizontal size={16} />
          {t("newest")}
        </span>
      </div>
      <div className="category-tabs" aria-label={t("category")}>
        <button
          onClick={() => setCategory("all")}
          className={category === "all" ? "selected" : ""}
        >
          {t("all")}
          <span>{catalog.environments.length}</span>
        </button>
        {categories.map((c) => (
          <button
            key={c}
            className={category === c ? "selected" : ""}
            onClick={() => setCategory(c)}
          >
            {c}
          </button>
        ))}
      </div>
      {environments.length ? (
        <div className="environment-grid">
          {environments.map((e) => (
            <EnvironmentCard
              key={e.id}
              environment={e}
              creator={catalog.profiles.find((p) => p.id === e.creator_id)}
              products={catalog.products}
            />
          ))}
        </div>
      ) : (
        <Empty
          title={t(catalog.environments.length ? "noResults" : "emptyGallery")}
          hint={t(
            catalog.environments.length ? "noResultsHint" : "emptyGalleryHint",
          )}
        >
          {catalog.environments.length > 0 ? (
            <button
              className="button secondary"
              onClick={() => {
                setSearch("");
                setCategory("all");
              }}
            >
              {t("clear")}
            </button>
          ) : (
            <Link to="/workspaces/new" className="button primary">
              <Plus size={17} />
              {t("newEnvironment")}
            </Link>
          )}
        </Empty>
      )}
    </>
  );
}
export function WorkspaceDetail() {
  const { id } = useParams(),
    { t, user } = useApp();
  const { data, error, loading, reload } = useResource<
    Environment & { creator: User; products: Product[] }
  >(`/environments/${id}`);
  const [ordering, setOrdering] = useState<Product | null>(null);
  if (loading) return <Loading />;
  if (error) return <ErrorBox error={error} retry={reload} />;
  const env = data!;
  const creator = env.creator;
  const products = env.products;
  const own = env.creator_id === user.id;
  return (
    <>
      <Link to="/app" className="back-link">
        <ArrowLeft size={16} />
        {t("allWorkspaces")}
      </Link>
      <div className="detail-heading">
        <div>
          <span className="category-label">{env.category}</span>
          <h1>{env.title}</h1>
          <p>{env.summary}</p>
          <Link to={`/creators/${env.creator_id}`} className="person-link">
            <Avatar name={creator?.display_name || "A"} small />
            {creator?.display_name || t("creator")}
            <ArrowUpRight size={15} />
          </Link>
        </div>
        {own && (
          <Link to={`/workspaces/${id}/edit`} className="button secondary">
            <Pencil size={16} />
            {t("edit")}
          </Link>
        )}
      </div>
      <Workflow environment={env} large />
      <div className="workspace-detail-layout">
        <div className="detail-sections">
          {(["tools", "roles", "steps", "use_cases"] as const).map((key) => (
            <section key={key}>
              <h2>{t(key === "use_cases" ? "useCases" : key)}</h2>
              {!(env.public_fields || []).includes(key) && !own ? (
                <p className="private-field">
                  <LockKeyhole size={16} />
                  {t("hiddenField")}
                </p>
              ) : env[key]?.length ? (
                key === "tools" ? (
                  <div className="tool-chips">
                    {env[key].map((x, i) => (
                      <span key={i}>
                        <span className="tool-letter">{x.slice(0, 1)}</span>
                        {x}
                      </span>
                    ))}
                  </div>
                ) : (
                  <ol
                    className={
                      key === "steps" ? "workflow-steps" : "simple-list"
                    }
                  >
                    {env[key].map((x, i) => (
                      <li key={i}>
                        {key === "steps" ? (
                          <span className="step-num">{i + 1}</span>
                        ) : (
                          <Check size={16} />
                        )}
                        <span>{x}</span>
                      </li>
                    ))}
                  </ol>
                )
              ) : (
                <p className="muted">{t("noContent")}</p>
              )}
            </section>
          ))}
        </div>
        <aside className="creator-summary">
          <Avatar name={creator?.display_name || "A"} />
          <h3>{creator?.display_name || t("creator")}</h3>
          <p>{creator?.bio || t("profileSub")}</p>
          <Link to={`/creators/${env.creator_id}`} className="button secondary">
            {t("viewProfile")}
            <ArrowUpRight size={15} />
          </Link>
          <div className="creator-summary-bottom">
            <LockKeyhole size={15} />
            {t("privateBeta")}
          </div>
        </aside>
      </div>
      <section className="services-section">
        <div className="section-heading">
          <h2>
            {t("availableServices")}
            <span className="count-badge">{products.length}</span>
          </h2>
          {own && (
            <Link
              to={`/products/new?environment=${env.id}`}
              className="text-button"
            >
              <Plus size={16} />
              {t("newProduct")}
            </Link>
          )}
        </div>
        {products.length ? (
          <div className="product-list">
            {products.map((p) => (
              <ProductCard
                key={p.id}
                product={p}
                onOrder={own ? undefined : () => setOrdering(p)}
              />
            ))}
          </div>
        ) : (
          <Empty title={t("noServices")} />
        )}
      </section>
      {ordering && (
        <OrderModal product={ordering} onClose={() => setOrdering(null)} />
      )}
    </>
  );
}
export function CreatorProfile() {
  const { id } = useParams(),
    { t } = useApp();
  const {
    data: profile,
    error,
    loading,
    reload,
  } = useResource<User & { environments: Environment[]; products: Product[] }>(
    `/profiles/${id}`,
  );
  if (loading) return <Loading />;
  if (error) return <ErrorBox error={error} retry={reload} />;
  if (!profile) return <Empty title={t("noProfile")} />;
  const { environments, products } = profile;
  return (
    <>
      <Link to="/app" className="back-link">
        <ArrowLeft size={16} />
        {t("discover")}
      </Link>
      <div className="profile-heading">
        <Avatar name={profile.display_name} />
        <div>
          <span className="category-label">{t("creator")}</span>
          <h1>{profile.display_name}</h1>
          <p>{profile.bio || t("profileSub")}</p>
        </div>
        <div className="profile-counts">
          <div>
            <strong>{environments.length}</strong>
            <span>{t("environments")}</span>
          </div>
          <div>
            <strong>{products.length}</strong>
            <span>{t("products")}</span>
          </div>
        </div>
      </div>
      <h2 className="standalone-heading">{t("environments")}</h2>
      {environments.length ? (
        <div className="environment-grid">
          {environments.map((e) => (
            <EnvironmentCard
              key={e.id}
              environment={e}
              creator={profile}
              products={products}
            />
          ))}
        </div>
      ) : (
        <Empty title={t("noOwn")} />
      )}
    </>
  );
}
export function MyWorkspace() {
  const { t, user } = useApp(),
    { data, error, loading, reload } = useResource<Catalog>("/catalog");
  const [tab, setTab] = useState("environments");
  if (loading) return <Loading />;
  if (error) return <ErrorBox error={error} retry={reload} />;
  const envs = data!.environments.filter((x) => x.creator_id === user.id),
    products = data!.products.filter((x) => x.creator_id === user.id);
  return (
    <>
      <PageHeader
        title={t("myWorkspaceTitle")}
        subtitle={t("myWorkspaceSub")}
        action={
          <Link
            to={tab === "environments" ? "/workspaces/new" : "/products/new"}
            className="button primary"
          >
            <Plus size={18} />
            {t(tab === "environments" ? "newEnvironment" : "newProduct")}
          </Link>
        }
      />
      <div className="underline-tabs">
        <button
          className={tab === "environments" ? "selected" : ""}
          onClick={() => setTab("environments")}
        >
          {t("environments")}
          <span>{envs.length}</span>
        </button>
        <button
          className={tab === "products" ? "selected" : ""}
          onClick={() => setTab("products")}
        >
          {t("products")}
          <span>{products.length}</span>
        </button>
      </div>
      {tab === "environments" ? (
        envs.length ? (
          <div className="environment-grid">
            {envs.map((e) => (
              <EnvironmentCard
                key={e.id}
                environment={e}
                creator={user}
                products={products}
              />
            ))}
          </div>
        ) : (
          <Empty title={t("noOwn")} hint={t("noOwnHint")}>
            <Link to="/workspaces/new" className="button primary">
              <Plus size={17} />
              {t("newEnvironment")}
            </Link>
          </Empty>
        )
      ) : products.length ? (
        <div className="product-list">
          {products.map((p) => (
            <ProductCard key={p.id} product={p} />
          ))}
        </div>
      ) : (
        <Empty title={t("noServices")}>
          <Link to="/products/new" className="button primary">
            <Plus size={17} />
            {t("newProduct")}
          </Link>
        </Empty>
      )}
    </>
  );
}
const blankEnvironment: Omit<Environment, "id" | "creator_id"> = {
  title: "",
  summary: "",
  category: "",
  tools: [],
  roles: [],
  steps: [],
  use_cases: [],
  public_fields: ["tools", "roles", "steps", "use_cases"],
  cover_color: "#edf1fc",
};
export function EnvironmentEditor() {
  const { id } = useParams(),
    { t, notify, language } = useApp(),
    navigate = useNavigate();
  const tr = (ko: string, en: string) => (language === "ko" ? ko : en);
  const [stage, setStage] = useState(id ? "edit" : "import");
  function applyImport(result: ImportPreview) {
    setValue((v) => ({
      ...v,
      title: result.title || v.title,
      summary: result.summary || v.summary,
      configuration: result.configuration,
      public_fields: [],
    }));
    setTextFields((v) => ({
      ...v,
      tools: result.tools.join("\n"),
      roles: result.roles.join("\n"),
    }));
    setStage("edit");
  }
  const [value, setValue] = useState(blankEnvironment),
    [busy, setBusy] = useState(false),
    [loading, setLoading] = useState(!!id),
    [loaded, setLoaded] = useState(!id),
    [error, setError] = useState("");
  const [textFields, setTextFields] = useState({
    tools: "",
    roles: "",
    steps: "",
    use_cases: "",
  });
  useEffect(() => {
    if (id)
      void api<Environment | { environment: Environment }>(
        `/environments/${id}`,
      )
        .then((data) => {
          const e = "environment" in data ? data.environment : data;
          setValue({
            title: e.title,
            summary: e.summary,
            category: e.category,
            tools: e.tools || [],
            roles: e.roles || [],
            steps: e.steps || [],
            use_cases: e.use_cases || [],
            public_fields: e.public_fields || [],
            cover_color: e.cover_color,
            configuration: e.configuration,
          });
          setLoaded(true);
          setTextFields({
            tools: (e.tools || []).join("\n"),
            roles: (e.roles || []).join("\n"),
            steps: (e.steps || []).join("\n"),
            use_cases: (e.use_cases || []).join("\n"),
          });
        })
        .catch((e) => setError(e.message))
        .finally(() => setLoading(false));
  }, [id]);
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const result = await send<Environment>(
        id ? `/environments/${id}` : "/environments",
        {
          ...value,
          ...Object.fromEntries(
            Object.entries(textFields).map(([k, v]) => [k, lines(v)]),
          ),
        },
        id ? "PUT" : "POST",
      );
      notify(t("saved"));
      navigate(`/workspaces/${result.id || id}`);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  if (loading) return <Loading />;
  return (
    <>
      <Link to="/my-workspaces" className="back-link">
        <ArrowLeft size={16} />
        {t("workspace")}
      </Link>
      <PageHeader
        title={t(id ? "workspaceEditor" : "newEnvironment")}
        subtitle={tr(
          "기존 구성을 가져오고, 공유할 내용을 선택하세요.",
          "Bring your configuration, then choose what to share.",
        )}
      />
      {stage === "import" ? (
        <ConfigurationImport
          onApply={applyImport}
          onManual={() => setStage("edit")}
          onCancel={id || value.title ? () => setStage("edit") : undefined}
        />
      ) : (
        <>
          <div className="import-edit-bar">
            <span>{tr("02 / 공유할 내용", "02 / Sharing details")}</span>
            <button
              type="button"
              className="button secondary"
              onClick={() => setStage("import")}
            >
              {tr("구성 가져오기", "Import configuration")}
            </button>
          </div>
          {value.configuration && (
            <details className="form-panel import-private">
              <summary>
                {tr(
                  "가져온 구성 · 제작자만 볼 수 있습니다",
                  "Imported configuration · creator only",
                )}
              </summary>
              <p>
                {tr(
                  "모델·지침·연결 설정은 공개 페이지에 포함되지 않습니다. 실행은 서비스 설정에서 별도로 연결하세요.",
                  "Models, instructions and connection settings are not published. Connect execution separately in service settings.",
                )}
              </p>
              <pre>{JSON.stringify(value.configuration, null, 2)}</pre>
              <button
                type="button"
                className="button ghost"
                onClick={() => setValue({ ...value, configuration: null })}
              >
                {tr("가져온 구성 제거", "Remove imported configuration")}
              </button>
            </details>
          )}
          <form className="editor-layout" onSubmit={submit}>
            <div className="form-stack">
              <section className="form-panel">
                <h2>{t("overview")}</h2>
                <Field label={t("title")}>
                  <input
                    required
                    maxLength={180}
                    value={value.title}
                    onChange={(e) =>
                      setValue({ ...value, title: e.target.value })
                    }
                  />
                </Field>
                <Field label={t("summary")}>
                  <textarea
                    required
                    rows={3}
                    maxLength={4000}
                    value={value.summary}
                    onChange={(e) =>
                      setValue({ ...value, summary: e.target.value })
                    }
                  />
                </Field>
                <div className="field-row">
                  <Field label={t("category")}>
                    <input
                      required
                      value={value.category}
                      maxLength={80}
                      onChange={(e) =>
                        setValue({ ...value, category: e.target.value })
                      }
                      placeholder={t("categoryPlaceholder")}
                    />
                  </Field>
                  <Field label={t("coverColor")}>
                    <div className="color-picker">
                      {[
                        "#edf1fc",
                        "#e8f1ec",
                        "#faf0e3",
                        "#f2eafb",
                        "#e6f1f4",
                      ].map((color) => (
                        <button
                          key={color}
                          type="button"
                          style={{ background: color }}
                          className={
                            value.cover_color === color ? "chosen" : ""
                          }
                          aria-label={color}
                          onClick={() =>
                            setValue({ ...value, cover_color: color })
                          }
                        >
                          {value.cover_color === color && <Check size={17} />}
                        </button>
                      ))}
                    </div>
                  </Field>
                </div>
              </section>
              <section className="form-panel">
                <h2>
                  {tr("공개할 구성 요약", "Public configuration summary")}
                </h2>
                {(["tools", "roles", "steps", "use_cases"] as const).map(
                  (key) => (
                    <Field
                      key={key}
                      label={t(key === "use_cases" ? "useCases" : key)}
                      hint={
                        key === "steps" || key === "use_cases"
                          ? tr(
                              "선택 입력 · 구성에 없는 작업 순서는 자동으로 만들지 않습니다.",
                              "Optional · workflow order is not inferred from configuration.",
                            )
                          : t("lineHint")
                      }
                    >
                      <textarea
                        rows={3}
                        value={textFields[key]}
                        onChange={(e) =>
                          setTextFields({
                            ...textFields,
                            [key]: e.target.value,
                          })
                        }
                      />
                    </Field>
                  ),
                )}
              </section>
            </div>
            <aside className="editor-aside">
              <div className="form-panel">
                <h2>
                  <LockKeyhole size={18} />
                  {t("publicFields")}
                </h2>
                <p className="muted small-copy">{t("publicFieldsHint")}</p>
                {(["tools", "roles", "steps", "use_cases"] as const).map(
                  (key) => (
                    <label key={key} className="checkbox-row">
                      <input
                        type="checkbox"
                        checked={value.public_fields.includes(key)}
                        onChange={(e) =>
                          setValue({
                            ...value,
                            public_fields: e.target.checked
                              ? [...value.public_fields, key]
                              : value.public_fields.filter((x) => x !== key),
                          })
                        }
                      />
                      <span>{t(key === "use_cases" ? "useCases" : key)}</span>
                    </label>
                  ),
                )}
              </div>
              {error && <ErrorBox error={error} />}
              <button
                className="button primary full-width"
                disabled={busy || !loaded}
              >
                {t(busy ? "saving" : "save")}
              </button>
              <Link to="/my-workspaces" className="button ghost full-width">
                {t("cancel")}
              </Link>
            </aside>
          </form>
        </>
      )}
    </>
  );
}
export function ProductEditor() {
  const { id } = useParams(),
    [search] = useSearchParams(),
    { t, user, notify, managedExecution } = useApp(),
    navigate = useNavigate();
  const { data: catalog } = useResource<Catalog>("/catalog"),
    { data: agentData } = useResource<Agent[]>("/agents"),
    { data: connectionData } = useResource<Connection[]>("/connections");
  const [value, setValue] = useState({
      title: "",
      description: "",
      environment_id: search.get("environment") || "",
      price_usd: 25,
      delivery_days: 3,
      execution_mode: "manual" as Product["execution_mode"],
      review_required: true,
      revision_limit: 1,
      input_requirements: "",
      agent_id: "",
      connection_id: "",
    }),
    [busy, setBusy] = useState(false),
    [loading, setLoading] = useState(!!id),
    [loaded, setLoaded] = useState(!id),
    [error, setError] = useState("");
  useEffect(() => {
    if (id)
      void api<Product[] | { items: Product[] }>("/products")
        .then((data) => {
          const product = rows(data).find((p) => p.id === id);
          if (!product) throw new Error(t("notFound"));
          setValue({
            title: product.title,
            description: product.description,
            environment_id: product.environment_id,
            price_usd: product.price_usd,
            delivery_days: product.delivery_days,
            execution_mode: product.execution_mode,
            review_required: product.review_required,
            revision_limit: product.revision_limit,
            input_requirements: product.input_requirements,
            agent_id: product.agent_id || "",
            connection_id: product.connection_id || "",
          });
          setLoaded(true);
        })
        .catch((e) => setError(e.message))
        .finally(() => setLoading(false));
  }, [id]);
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await send(
        id ? `/products/${id}` : "/products",
        {
          ...value,
          agent_id: value.execution_mode === "openai" ? value.agent_id : null,
          connection_id:
            value.execution_mode === "external" ? value.connection_id : null,
        },
        id ? "PUT" : "POST",
      );
      notify(t("saved"));
      navigate("/my-workspaces");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  if (loading) return <Loading />;
  return (
    <>
      <Link to="/my-workspaces" className="back-link">
        <ArrowLeft size={16} />
        {t("workspace")}
      </Link>
      <PageHeader title={t(id ? "productEditor" : "newProduct")} />
      <form className="editor-layout" onSubmit={submit}>
        <div className="form-stack">
          <section className="form-panel">
            <h2>{t("overview")}</h2>
            <Field label={t("environments")}>
              <select
                required
                value={value.environment_id}
                onChange={(e) =>
                  setValue({ ...value, environment_id: e.target.value })
                }
              >
                <option value="">{t("selectWorkspace")}</option>
                {catalog?.environments
                  .filter((x) => x.creator_id === user.id)
                  .map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.title}
                    </option>
                  ))}
              </select>
            </Field>
            <Field label={t("title")}>
              <input
                required
                maxLength={180}
                value={value.title}
                onChange={(e) => setValue({ ...value, title: e.target.value })}
              />
            </Field>
            <Field label={t("description")}>
              <textarea
                required
                maxLength={8000}
                rows={5}
                value={value.description}
                onChange={(e) =>
                  setValue({ ...value, description: e.target.value })
                }
              />
            </Field>
            <Field label={t("inputRequirements")}>
              <textarea
                maxLength={4000}
                rows={3}
                value={value.input_requirements}
                onChange={(e) =>
                  setValue({ ...value, input_requirements: e.target.value })
                }
              />
            </Field>
          </section>
          <section className="form-panel">
            <h2>{t("executionMode")}</h2>
            <div className="execution-options">
              {(["manual", "openai", "external"] as const).map((mode) => (
                <label
                  className={value.execution_mode === mode ? "selected" : ""}
                  key={mode}
                >
                  <input
                    type="radio"
                    name="mode"
                    value={mode}
                    disabled={mode === "openai" && !managedExecution}
                    checked={value.execution_mode === mode}
                    onChange={() =>
                      setValue({ ...value, execution_mode: mode })
                    }
                  />
                  <span>{t(mode)}</span>
                </label>
              ))}
            </div>
            {!managedExecution && <p className="muted">{t("connectedExecutionOnly")}</p>}
            {value.execution_mode === "openai" && (
              <Field label={t("agents")}>
                <select
                  required
                  value={value.agent_id}
                  onChange={(e) =>
                    setValue({ ...value, agent_id: e.target.value })
                  }
                >
                  <option value="">{t("selectAgent")}</option>
                  {rows(agentData || [], "agents").map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name}
                    </option>
                  ))}
                </select>
              </Field>
            )}
            {value.execution_mode === "external" && (
              <Field label={t("connections")}>
                <select
                  required
                  value={value.connection_id}
                  onChange={(e) =>
                    setValue({ ...value, connection_id: e.target.value })
                  }
                >
                  <option value="">{t("selectConnection")}</option>
                  {rows(connectionData || [], "connections")
                    .filter((c) => !c.revoked)
                    .map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.name}
                      </option>
                    ))}
                </select>
              </Field>
            )}
            <label className="checkbox-row review-checkbox">
              <input
                type="checkbox"
                checked={value.review_required}
                onChange={(e) =>
                  setValue({ ...value, review_required: e.target.checked })
                }
              />
              <span>
                <strong>{t("reviewRequired")}</strong>
                <small>{t("reviewHint")}</small>
              </span>
            </label>
          </section>
        </div>
        <aside className="editor-aside">
          <section className="form-panel">
            <h2>{t("serviceTerms")}</h2>
            <Field label={t("price")}>
              <input
                required
                type="number"
                min="0"
                max="1000000"
                step="0.01"
                value={value.price_usd}
                onChange={(e) =>
                  setValue({ ...value, price_usd: Number(e.target.value) })
                }
              />
            </Field>
            <Field label={t("deliveryDays")}>
              <input
                required
                type="number"
                min="1"
                max="365"
                value={value.delivery_days}
                onChange={(e) =>
                  setValue({ ...value, delivery_days: Number(e.target.value) })
                }
              />
            </Field>
            <Field label={t("revisionLimit")}>
              <input
                required
                type="number"
                min="0"
                max="20"
                value={value.revision_limit}
                onChange={(e) =>
                  setValue({ ...value, revision_limit: Number(e.target.value) })
                }
              />
            </Field>
            <p className="field-hint">{t("noCharge")}</p>
          </section>
          {error && <ErrorBox error={error} />}
          <button
            className="button primary full-width"
            disabled={busy || !loaded}
          >
            {t(busy ? "saving" : "save")}
          </button>
          <Link to="/my-workspaces" className="button ghost full-width">
            {t("cancel")}
          </Link>
        </aside>
      </form>
    </>
  );
}
function OrderModal({
  product,
  onClose,
}: {
  product: Product;
  onClose: () => void;
}) {
  const { t, language, notify } = useApp(),
    navigate = useNavigate();
  const [brief, setBrief] = useState(""),
    [files, setFiles] = useState<Attachment[]>([]),
    [busy, setBusy] = useState(false),
    [uploading, setUploading] = useState(false),
    [error, setError] = useState(""),
    [idempotency] = useState(() => crypto.randomUUID());
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const result = await send<Order>("/orders", {
        product_id: product.id,
        brief,
        input_file_ids: files.map((f) => f.id),
        idempotency_key: idempotency,
      });
      notify(t("orderCreated"));
      navigate(`/orders/${result.id}`);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title={t("orderService")} onClose={onClose} wide>
      <div className="test-notice">{t("testOnly")}</div>
      <form onSubmit={submit}>
        <div className="order-modal-product">
          <div>
            <h3>{product.title}</h3>
            <span>
              <Clock3 size={15} />
              {product.delivery_days} {t("days")}
              <span className="dot-separator" />
              {t(product.review_required ? "humanReview" : "automatic")}
            </span>
          </div>
          <strong>{money(Number(product.price_usd), language)}</strong>
        </div>
        {product.input_requirements && (
          <div className="input-requirements">
            <strong>{t("inputRequirements")}</strong>
            <p>{product.input_requirements}</p>
          </div>
        )}
        <Field label={t("request")} hint={t("requestHint")}>
          <textarea
            required
            maxLength={20000}
            rows={5}
            value={brief}
            onChange={(e) => setBrief(e.target.value)}
          />
        </Field>
        <Field label={t("attachments")}>
          <FileUpload files={files} onChange={setFiles} onBusy={setUploading} />
        </Field>
        {error && <ErrorBox error={error} />}
        <p className="muted small-copy">{t("productFrozen")}</p>
        <div className="modal-actions">
          <button className="button ghost" onClick={onClose} type="button">
            {t("cancel")}
          </button>
          <button className="button primary" disabled={busy || uploading}>
            {t(busy ? "placing" : "placeOrder")}
            <ArrowUpRight size={16} />
          </button>
        </div>
      </form>
    </Modal>
  );
}
