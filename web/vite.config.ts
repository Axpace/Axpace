import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  // 카드 페이지가 app/src 의 렌더러를 그대로 쓴다. React 는 하나만 쓰도록 맞춘다.
  resolve: { dedupe: ["react", "react-dom"] },
  server: {
    port: 5174,
    fs: { allow: [".."] },
  },
});
