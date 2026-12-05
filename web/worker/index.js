// axpace.app: 정적 랜딩 + 앱 경로(카드 공유, 작업환경, 외주, 로그인)를 같은 index.html 로 보낸다.
// 나머지 경로는 정적 파일(없으면 404).
const APP_ROUTE = /^\/(c\/[0-9a-f-]{36}|explore|dashboard(\/(explore|cards|cards\/[0-9a-f-]{36}|profile|requests|work|jobs|jobs\/[0-9a-f-]{36}|workers\/[0-9a-f-]{36}))?|jobs|jobs\/new|jobs\/[0-9a-f-]{36}|workers\/[0-9a-f-]{36}|login|signup)\/?$/i;

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (APP_ROUTE.test(url.pathname)) {
      const res = await env.ASSETS.fetch(new Request(new URL("/", url), request));
      const headers = new Headers(res.headers);
      headers.set("cache-control", "no-cache");
      return new Response(res.body, { status: res.status, headers });
    }
    return env.ASSETS.fetch(request);
  },
};
