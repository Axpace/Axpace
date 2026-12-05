// 앱(app/src/App.css)에서 카드·세팅 프롬프트에 필요한 규칙만 골라 web 쪽으로 복사한다.
// 모든 선택자 앞에 .cv 를 붙여 랜딩 페이지 스타일과 섞이지 않게 한다. 빌드 전에 자동으로 돈다.
import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const here = (p) => fileURLToPath(new URL(p, import.meta.url));
const src = readFileSync(here("../../app/src/App.css"), "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

const KEEP = /^\.(a2-|install|pick|part|parts|prompt-|copy-btn|btn|segmented|seg|cmd|badge|spinner|avatar|count|hint|msg)/;
const out = [];
// @media·@keyframes 블록을 건너뛰고 최상위 규칙만 읽는다.
let depth = 0, buf = "", start = 0;
for (let i = 0; i < src.length; i++) {
  const ch = src[i];
  if (ch === "{") depth++;
  if (ch === "}") {
    depth--;
    if (depth === 0) {
      const rule = src.slice(start, i + 1).trim();
      start = i + 1;
      if (rule.startsWith("@keyframes spin")) out.push(rule);
      if (rule.startsWith("@")) continue;
      const brace = rule.indexOf("{");
      const sels = rule.slice(0, brace).split(",").map((s) => s.trim()).filter(Boolean);
      if (!sels.length || !sels.every((s) => KEEP.test(s))) continue;
      out.push(`${sels.map((s) => `.cv ${s}`).join(", ")} ${rule.slice(brace)}`);
    }
  }
}
void buf;
writeFileSync(
  here("../src/card/card-shared.css"),
  `/* 자동 생성: scripts/sync-card-css.mjs (원본 app/src/App.css). 직접 고치지 마세요. */\n${out.join("\n")}\n`,
);
console.log(`card-shared.css: ${out.length} rules`);
