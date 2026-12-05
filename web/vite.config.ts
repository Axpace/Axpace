import { defineConfig, loadEnv } from "vite";
import react from "@vitejs/plugin-react";

// 공개용 Supabase 값 (publishable 키는 브라우저에 노출되는 용도). app/src/lib/api.ts 가 읽는다.
const SUPABASE_URL =
  process.env.VITE_SUPABASE_URL ?? "https://riaskzxshhhaedqdeejy.supabase.co";
const SUPABASE_KEY =
  process.env.VITE_SUPABASE_PUBLISHABLE_KEY ??
  "sb_publishable_M3XKM_ClwcVdWz3OWbkHMw_aJAMZNYY";

export default defineConfig(({ mode }) => {
  // 개발 서버 접속 설정은 git 에 올라가지 않는 .env.local 에서만 읽는다 (.env.example 참고).
  // DEV_HOST=127.0.0.1, DEV_ALLOWED_HOSTS=a.example,b.example
  const env = loadEnv(mode, process.cwd(), "DEV_");
  const allowedHosts = (env.DEV_ALLOWED_HOSTS ?? "")
    .split(",")
    .map((h) => h.trim())
    .filter(Boolean);

  return {
    define: {
      "import.meta.env.VITE_SUPABASE_URL": JSON.stringify(SUPABASE_URL),
      "import.meta.env.VITE_SUPABASE_PUBLISHABLE_KEY":
        JSON.stringify(SUPABASE_KEY),
    },
    plugins: [react()],
    // 카드 페이지가 app/src 의 렌더러를 그대로 쓴다. React 는 하나만 쓰도록 맞춘다.
    resolve: { dedupe: ["react", "react-dom"] },
    server: {
      port: 5174,
      fs: { allow: [".."] },
      host: env.DEV_HOST || undefined,
      allowedHosts: allowedHosts.length ? allowedHosts : undefined,
    },
  };
});
