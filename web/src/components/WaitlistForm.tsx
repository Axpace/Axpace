import { useState, type FormEvent } from "react";
import { CheckCircle2, Loader2 } from "lucide-react";

type Role = "both" | "worker" | "client";

// 공개용 publishable 키. 대기 명단 테이블은 넣기만 되고 읽을 수 없다.
const SUPABASE_URL = import.meta.env.VITE_SUPABASE_URL ?? "https://riaskzxshhhaedqdeejy.supabase.co";
const SUPABASE_KEY = import.meta.env.VITE_SUPABASE_PUBLISHABLE_KEY ?? "sb_publishable_M3XKM_ClwcVdWz3OWbkHMw_aJAMZNYY";

async function joinWaitlist(email: string, role: Role) {
  const res = await fetch(`${SUPABASE_URL}/rest/v1/waitlist`, {
    method: "POST",
    headers: {
      apikey: SUPABASE_KEY,
      "Content-Type": "application/json",
      Prefer: "return=minimal",
    },
    body: JSON.stringify({ email, role }),
  });
  // 409: 이미 등록된 이메일
  if (!res.ok && res.status !== 409) throw new Error(`HTTP ${res.status}`);
}

export function WaitlistForm() {
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("both");
  const [status, setStatus] = useState<"idle" | "submitting" | "done">("idle");
  const [error, setError] = useState("");

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    const trimmed = email.trim();
    if (!trimmed || !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmed)) {
      setError("Enter a valid email address so we can send your invite.");
      return;
    }
    setError("");
    setStatus("submitting");
    joinWaitlist(trimmed, role).then(
      () => setStatus("done"),
      () => {
        setStatus("idle");
        setError("Something went wrong. Please try again in a moment.");
      },
    );
  };

  if (status === "done") {
    return (
      <div className="ax-success-box" role="status">
        <div className="ax-success-title">
          <CheckCircle2 size={17} strokeWidth={2.1} />
          You are on the list
        </div>
        <p className="ax-success-body">
          We saved <strong>{email.trim()}</strong>. We will email you when your beta access to the Axpace desktop app is ready.
        </p>
      </div>
    );
  }

  return (
    <form className="ax-form" onSubmit={handleSubmit} noValidate>
      <div className="ax-field">
        <label className="ax-label" htmlFor="waitlist-email">
          Work or personal email
        </label>
        <input
          id="waitlist-email"
          name="email"
          type="email"
          autoComplete="email"
          className="ax-input"
          placeholder="you@domain.com"
          value={email}
          onChange={(e) => {
            setEmail(e.target.value);
            if (error) setError("");
          }}
          aria-invalid={Boolean(error)}
          aria-describedby={error ? "waitlist-error" : "waitlist-helper"}
        />
        {error ? (
          <span id="waitlist-error" className="ax-error">
            {error}
          </span>
        ) : (
          <span id="waitlist-helper" className="ax-helper">
            One email when your beta access is ready. No newsletters.
          </span>
        )}
      </div>

      <div className="ax-field">
        <label className="ax-label" htmlFor="waitlist-role">
          How you plan to use Axpace
        </label>
        <select
          id="waitlist-role"
          name="role"
          className="ax-select"
          value={role}
          onChange={(e) => setRole(e.target.value as Role)}
        >
          <option value="both">Both run tasks and post briefs</option>
          <option value="worker">Run AI tasks on my machine</option>
          <option value="client">Post briefs for other setups</option>
        </select>
      </div>

      <button type="submit" className="ax-btn ax-btn-primary" disabled={status === "submitting"}>
        {status === "submitting" ? (
          <>
            <Loader2 size={15} className="ax-spin" />
            Saving...
          </>
        ) : (
          "Request beta access"
        )}
      </button>
    </form>
  );
}
