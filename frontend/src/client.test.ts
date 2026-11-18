import assert from 'node:assert/strict';
import { test } from 'node:test';
import { configureClient, openUrl } from './client.ts';
import { api, download, login, logout, refresh, setToken } from './api.ts';

test('shared auth, refresh, multipart upload and download use the native transport', async () => {
  let authorizedCalls = 0, saved = '', uploads = 0;
  const form = new FormData();
  form.set('file', new Blob(['contents']), 'sample.txt');
  configureClient({
    async request(path, options = {}) {
      if (path === '/auth/login') return Response.json({ access_token: 'old', user: { id: 'test-user' } });
      if (path === '/auth/refresh') return Response.json({ access_token: 'new' });
      if (path === '/auth/logout') return new Response(null, { status: 204 });
      if (path === '/me') {
        authorizedCalls++;
        if (new Headers(options.headers).get('authorization') === 'Bearer old') return new Response(null, { status: 401 });
        assert.equal(new Headers(options.headers).get('authorization'), 'Bearer new');
        return Response.json({ id: 'test-user' });
      }
      if (path === '/files') {
        uploads++;
        assert.equal(options.body, form);
        assert.equal(new Headers(options.headers).has('content-type'), false);
        return Response.json({ id: 'file-id' });
      }
      assert.equal(path, '/files/file-id/download');
      return new Response('contents');
    },
    async saveFile(blob, name) { saved = `${name}:${await blob.text()}`; },
    async openUrl() { throw new Error('No external download expected'); },
  });
  await login('test@example.invalid', 'fixture-only');
  assert.deepEqual(await api('/me'), { id: 'test-user' });
  assert.equal(authorizedCalls, 2);
  await api('/files', { method: 'POST', body: form });
  assert.equal(uploads, 1);
  await download('file-id', '../sample.txt');
  assert.equal(saved, 'sample.txt:contents');
  await assert.rejects(openUrl('file:///etc/passwd'), /Invalid download/);
  await logout();
});

test('a refresh finishing after sign-out cannot restore the old access token', async () => {
  let finish!: (response: Response) => void;
  configureClient({
    request: async () => new Promise<Response>(resolve => { finish = resolve; }),
    saveFile: async () => {}, openUrl: async () => {},
  });
  const pending = refresh();
  setToken(null);
  finish(Response.json({ access_token: 'stale' }));
  assert.equal(await pending, null);
});
