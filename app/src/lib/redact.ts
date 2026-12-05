import type { Profile } from "./profile";

// 공유 전에 프로필 문자열에서 비밀값처럼 보이는 것을 지운다.
// 스킬이 비밀을 넣지 말라고 지시하지만, 앱에서 한 번 더 막는다.

const PATTERNS: [RegExp, string][] = [
  [/\b(sk|rk|pk)-[A-Za-z0-9_-]{16,}/g, "[비밀값]"], // OpenAI/Anthropic/Stripe 형태
  [/\bsk-ant-[A-Za-z0-9_-]{10,}/g, "[비밀값]"],
  [/\bgh[pousr]_[A-Za-z0-9]{20,}/g, "[비밀값]"], // GitHub
  [/\bgithub_pat_[A-Za-z0-9_]{20,}/g, "[비밀값]"],
  [/\bxox[abprs]-[A-Za-z0-9-]{10,}/g, "[비밀값]"], // Slack
  [/\bAKIA[0-9A-Z]{16}\b/g, "[비밀값]"], // AWS
  [/\bAIza[0-9A-Za-z_-]{30,}/g, "[비밀값]"], // Google
  [/\bsb_(secret|publishable)_[A-Za-z0-9_-]{10,}/g, "[비밀값]"], // Supabase
  [/\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/g, "[비밀값]"], // JWT
  [/-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)/g, "[비밀값]"],
  [/\b[A-Fa-f0-9]{40,}\b/g, "[비밀값]"], // 긴 16진수 토큰
  [/(https?:\/\/)[^\s/:@]+:[^\s/@]+@/g, "$1"], // URL 안의 자격 증명
  [/\b(api[_-]?key|token|secret|password|passwd|bearer)\s*[:=]\s*\S+/gi, "$1=[비밀값]"],
  [/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/g, "[이메일]"],
  [/\/(Users|home)\/[^/\s"']+/g, "~"], // 홈 경로의 사용자 이름
  [/C:\\Users\\[^\\\s"']+/gi, "~"],
];

export function redactText(s: string): string {
  return PATTERNS.reduce((acc, [re, rep]) => acc.replace(re, rep), s);
}

// 스킬 출처의 폴더 해시는 비밀값이 아니다 (공개 저장소 내용의 해시).
const SAFE_KEYS = new Set(["hash"]);

function walk<T>(v: T): T {
  if (typeof v === "string") return redactText(v) as T;
  if (Array.isArray(v)) return v.map(walk) as T;
  if (v && typeof v === "object") {
    return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, SAFE_KEYS.has(k) ? x : walk(x)])) as T;
  }
  return v;
}

/** 객체 안의 모든 문자열 값에서 비밀값을 지운다. */
export function redactDeep<T>(v: T): T {
  return walk(v);
}

export function redactProfile(p: Profile): Profile {
  return walk(p);
}

/** 지워진 곳이 있는지 (사용자에게 알려주기 위해). */
export function countRedactions(before: Profile, after: Profile): number {
  const a = JSON.stringify(before);
  const b = JSON.stringify(after);
  if (a === b) return 0;
  return (b.match(/\[(비밀값|이메일)\]/g) ?? []).length || 1;
}
