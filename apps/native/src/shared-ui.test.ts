import assert from 'node:assert/strict';
import { test } from 'node:test';
import { createServer } from 'vite';
import { createElement as h } from 'react';
import { renderToString } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';

test('web and app share routes; only the app adds its device tab', async () => {
  const server = await createServer({ server: { middlewareMode: true }, appType: 'custom' });
  // Auth-link parsing happens once at startup; this test contains no real account or tokens.
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { location: { hash: '', search: '', pathname: '/app' } } });
  try {
    const { Shell } = await server.ssrLoadModule('../../frontend/src/App.tsx');
    const props = { user: { id: 'test', email: 'test@example.invalid', display_name: 'Test' }, language: 'ko', setLanguage() {}, onLogout() {}, health: { mode: 'supabase', managed_execution: false } };
    const render = (nativeTools?: object) => renderToString(h(MemoryRouter, { initialEntries: ['/device'] }, h(Shell, { ...props, nativeTools })));
    const web = render(), app = render({ title: { ko: '로컬 Codex', en: 'Local Codex' }, content: h('div', {}, 'Local agent fixture') });
    for (const route of ['/app', '/my-workspaces', '/orders', '/connections']) {
      assert.ok(web.includes(`href="${route}"`));
      assert.ok(app.includes(`href="${route}"`));
    }
    assert.ok(!web.includes('href="/device"'));
    assert.ok(!web.includes('Local agent fixture'));
    assert.ok(app.includes('href="/device"'));
    assert.ok(app.includes('Local agent fixture'));
    assert.ok(!app.includes('href="/agents"'));
  } finally { delete (globalThis as { window?: unknown }).window; await server.close(); }
});
