// axpace.app: 정적 랜딩 + 카드 공유 링크(/c/<id>)를 같은 index.html 로 보낸다. 나머지 경로는 정적 파일(없으면 404).
const CARD = /^\/c\/[0-9a-f-]{36}\/?$/i;

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (CARD.test(url.pathname)) {
      const res = await env.ASSETS.fetch(new Request(new URL("/", url), request));
      const headers = new Headers(res.headers);
      headers.set("cache-control", "no-cache");
      return new Response(res.body, { status: res.status, headers });
    }
    return env.ASSETS.fetch(request);
  },
};
