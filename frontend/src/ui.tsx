import {
  createContext,
  useContext,
  useEffect,
  useState,
  useCallback,
  useRef,
  useId,
  cloneElement,
  isValidElement,
  type ReactElement,
  type ReactNode,
  type CSSProperties,
} from "react";
import { Link } from "react-router-dom";
import {
  ArrowUpRight,
  ArrowRight,
  X,
  Upload,
  FileText,
  LoaderCircle,
  Layers3,
  AlertCircle,
  Check,
  Bot,
  Compass,
} from "lucide-react";
import { api } from "./api";
import { safeColor, money } from "./workflow";
import type { Language } from "./i18n";
import type { User, Environment, Product, Attachment } from "./types";
export type AppContextType = {
  managedExecution: boolean;
  maxFileBytes?: number;
  user: User;
  language: Language;
  t: (key: string) => string;
  notify: (message: string) => void;
};
export const AppContext = createContext<AppContextType>(null!);
export const useApp = () => useContext(AppContext);
export function useResource<T>(url: string, poll = 0) {
  const [data, setData] = useState<T | null>(null),
    [error, setError] = useState(""),
    [loading, setLoading] = useState(true);
  const generation = useRef(0);
  const load = useCallback(
    async (quiet = false) => {
      const current = ++generation.current;
      if (!quiet) setLoading(true);
      try {
        const result = await api<T>(url);
        if (generation.current === current) {
          setData(result);
          setError("");
        }
      } catch (e) {
        if (generation.current === current) setError((e as Error).message);
      } finally {
        if (generation.current === current) setLoading(false);
      }
    },
    [url],
  );
  useEffect(() => {
    void load();
    const timer = poll
      ? window.setInterval(() => void load(true), poll)
      : undefined;
    return () => {
      ++generation.current;
      if (timer) clearInterval(timer);
    };
  }, [load, poll]);
  return { data, error, loading, reload: () => load(true), setData };
}
export function PageHeader({
  title,
  subtitle,
  action,
}: {
  title: string;
  subtitle?: string;
  action?: ReactNode;
}) {
  return (
    <header className="page-heading">
      <div>
        <h1>{title}</h1>
        {subtitle && <p>{subtitle}</p>}
      </div>
      {action}
    </header>
  );
}
export function Loading() {
  const { t } = useApp();
  return (
    <div className="loading" role="status">
      <LoaderCircle className="spin" size={22} />
      {t("loading")}
    </div>
  );
}
export function ErrorBox({
  error,
  retry,
}: {
  error: string;
  retry?: () => void;
}) {
  const { t } = useApp();
  return (
    <div className="error-box" role="alert">
      <AlertCircle size={18} />
      <div>
        <strong>{t("error")}</strong>
        <p>{error}</p>
        {retry && (
          <button className="text-button" onClick={retry}>
            {t("retry")}
          </button>
        )}
      </div>
    </div>
  );
}
export function Empty({
  title,
  hint,
  children,
}: {
  title: string;
  hint?: string;
  children?: ReactNode;
}) {
  return (
    <div className="empty">
      <div className="empty-icon">
        <Layers3 size={28} />
      </div>
      <h3>{title}</h3>
      {hint && <p>{hint}</p>}
      {children}
    </div>
  );
}
export function Avatar({
  name,
  small = false,
}: {
  name: string;
  small?: boolean;
}) {
  const colors = ["#e8eafd", "#e4efea", "#f4e8e0", "#e6eff8"];
  const index =
    [...(name || "?")].reduce((a, c) => a + c.charCodeAt(0), 0) % colors.length;
  return (
    <span
      className={`avatar ${small ? "small" : ""}`}
      style={{ background: colors[index] }}
    >
      {(name || "?").slice(0, 1).toUpperCase()}
    </span>
  );
}
export function Workflow({
  environment,
  large = false,
}: {
  environment: Environment;
  large?: boolean;
}) {
  const context = useContext(AppContext);
  const t = context?.t || ((key: string) => key);
  const steps = environment.steps?.length
    ? environment.steps.slice(0, large ? 5 : 3)
    : environment.roles?.length
      ? environment.roles.slice(0, 3)
      : [];
  const tools = environment.tools || [];
  return (
    <div
      className={`workflow ${large ? "large" : ""}`}
      style={
        { "--cover-color": safeColor(environment.cover_color) } as CSSProperties
      }
    >
      <div className="workflow-grid" />
      <div className="flow-track">
        {steps.length === 0 && <p className="muted">{t("noContent")}</p>}
        {steps.map((step, i) => (
          <div className="flow-part" key={i}>
            <div className={`flow-node node-${i}`}>
              <span className="node-icon">
                {i === 0 ? (
                  <FileText size={large ? 21 : 17} />
                ) : i === steps.length - 1 ? (
                  <Check size={large ? 21 : 17} />
                ) : (
                  <Bot size={large ? 21 : 17} />
                )}
              </span>
              <span>{step}</span>
            </div>
            {!!environment.steps?.length && i < steps.length - 1 && (
              <span className="flow-line">
                <ArrowRight size={13} />
              </span>
            )}
          </div>
        ))}
      </div>
      {tools.length > 0 && (
        <div className="flow-tools">
          {tools.slice(0, 3).map((tool, i) => (
            <span key={i}>{tool}</span>
          ))}
          {tools.length > 3 && <span>+{tools.length - 3}</span>}
        </div>
      )}
    </div>
  );
}
export function EnvironmentCard({
  environment,
  creator,
  products,
}: {
  environment: Environment;
  creator?: User;
  products: Product[];
}) {
  const { t, language } = useApp();
  const available = products.filter((p) => p.environment_id === environment.id);
  const lowest = available.length
    ? Math.min(...available.map((p) => Number(p.price_usd)))
    : null;
  return (
    <article className="environment-card">
      <Link
        to={`/workspaces/${environment.id}`}
        className="card-visual"
        aria-label={`${t("openWorkspace")}: ${environment.title}`}
      >
        <Workflow environment={environment} />
        <span className="card-open">
          <ArrowUpRight size={19} />
        </span>
      </Link>
      <div className="card-body">
        <span className="category-label">{environment.category || "AI"}</span>
        <Link to={`/workspaces/${environment.id}`} className="card-title">
          <h3>{environment.title}</h3>
        </Link>
        <p className="card-summary">{environment.summary}</p>
        <div className="card-bottom">
          <Link
            className="person-link"
            to={`/creators/${environment.creator_id}`}
          >
            <Avatar name={creator?.display_name || "A"} small />
            <span>{creator?.display_name || t("creator")}</span>
          </Link>
          {lowest !== null && (
            <span className="from-price">
              <small>{t("from")}</small> {money(lowest, language)}
            </span>
          )}
        </div>
      </div>
    </article>
  );
}
export function ProductCard({
  product,
  onOrder,
}: {
  product: Product;
  onOrder?: () => void;
}) {
  const { t, language } = useApp();
  return (
    <article className="product-card">
      <div className="product-icon">
        <Compass size={22} />
      </div>
      <div className="product-copy">
        <span className="category-label">{t(product.execution_mode)}</span>
        <h3>{product.title}</h3>
        <p>{product.description}</p>
        <div className="product-meta">
          <span>
            {product.delivery_days} {t("days")}
          </span>
          <span>
            {t("revision")} {product.revision_limit} {t("times")}
          </span>
          <span>
            {t(product.review_required ? "humanReview" : "automatic")}
          </span>
        </div>
      </div>
      <div className="product-buy">
        <strong>{money(Number(product.price_usd), language)}</strong>
        {onOrder ? (
          <button className="button primary" onClick={onOrder}>
            {t("orderService")}
            <ArrowUpRight size={16} />
          </button>
        ) : (
          <Link
            to={`/products/${product.id}/edit`}
            className="button secondary"
          >
            {t("edit")}
          </Link>
        )}
      </div>
    </article>
  );
}
export function Field({
  label,
  children,
  hint,
  className = "",
}: {
  label: string;
  children: ReactNode;
  hint?: string;
  className?: string;
}) {
  const id = useId();
  const input =
    isValidElement(children) &&
    typeof children.type === "string" &&
    ["input", "textarea", "select"].includes(children.type);
  return (
    <div
      className={`field ${className}`}
      role={input ? undefined : "group"}
      aria-labelledby={input ? undefined : `${id}-label`}
    >
      {input ? (
        <label htmlFor={id} className="field-label">
          {label}
        </label>
      ) : (
        <span id={`${id}-label`} className="field-label">
          {label}
        </span>
      )}
      {input
        ? cloneElement(children as ReactElement<{ id?: string }>, { id })
        : children}
      {hint && <span className="field-hint">{hint}</span>}
    </div>
  );
}
export function Modal({
  title,
  children,
  onClose,
  wide = false,
}: {
  title: string;
  children: ReactNode;
  onClose: () => void;
  wide?: boolean;
}) {
  const { t } = useApp();
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);
  return (
    <dialog
      ref={ref}
      className={`modal ${wide ? "wide" : ""}`}
      onCancel={onClose}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal-heading">
        <h2>{title}</h2>
        <button
          className="icon-button"
          onClick={onClose}
          aria-label={t("close")}
        >
          <X size={21} />
        </button>
      </div>
      {children}
    </dialog>
  );
}
export function FileUpload({
  files,
  onChange,
  orderId,
  onBusy,
}: {
  files: Attachment[];
  onChange: (files: Attachment[]) => void;
  orderId?: string;
  onBusy?: (busy: boolean) => void;
}) {
  const { t, maxFileBytes } = useApp();
  const [busy, setBusy] = useState(false),
    [error, setError] = useState("");
  return (
    <div className="file-upload">
      <label className={`upload-area ${busy ? "disabled" : ""}`}>
        <Upload size={20} />
        <span>{t(busy ? "uploading" : "attachFiles")}</span>
        <input
          type="file"
          multiple
          disabled={busy}
          onChange={async (e) => {
            const selected = Array.from(e.target.files || []);
            if (!selected.length) return;
            setBusy(true);
            onBusy?.(true);
            setError("");
            const added: Attachment[] = [];
            try {
              for (const file of selected) {
                const body = new FormData();
                body.append("file", file);
                if (orderId) body.append("order_id", orderId);
                added.push(
                  await api<Attachment>("/files", { method: "POST", body }),
                );
              }
            } catch (err) {
              setError((err as Error).message);
            } finally {
              onChange([...files, ...added]);
              setBusy(false);
              onBusy?.(false);
              e.target.value = "";
            }
          }}
        />
      </label>
      <span className="field-hint">{t("uploadNotice")}</span>
      {maxFileBytes && <span className="field-hint">{t("maxFileSize")} {Math.floor(maxFileBytes / 1024 / 1024)} MiB</span>}
      {files.map((f) => (
        <div className="attachment" key={f.id}>
          <FileText size={15} />
          <span>{f.name || f.filename}</span>
          <button
            className="icon-button"
            aria-label={t("deleteFile")}
            onClick={() => onChange(files.filter((x) => x.id !== f.id))}
            type="button"
          >
            <X size={15} />
          </button>
        </div>
      ))}
      {error && (
        <div className="inline-error" role="alert">
          {error}
        </div>
      )}
    </div>
  );
}
export function Status({ status }: { status: string }) {
  const { t } = useApp();
  return (
    <span className={`status status-${status}`}>
      <span />
      {t(status)}
    </span>
  );
}
export const lines = (text: string) =>
  text
    .split("\n")
    .map((x) => x.trim())
    .filter(Boolean);
export const dateText = (
  date: string | undefined,
  language: Language,
  time = false,
) =>
  date
    ? new Intl.DateTimeFormat(language === "ko" ? "ko-KR" : "en-US", {
        dateStyle: "medium",
        ...(time ? { timeStyle: "short" as const } : {}),
      }).format(new Date(date))
    : "—";
