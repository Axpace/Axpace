import assert from 'node:assert/strict';
import { test } from 'node:test';
import { landingDestination, safeReturnTo } from './navigation.ts';

test('return navigation keeps internal paths and rejects external/auth destinations', () => {
  assert.equal(safeReturnTo('/orders/123?tab=files#secret'), '/orders/123?tab=files');
  for (const path of ['https://evil.example', '//evil.example', '/\\evil.example', '/auth/login', '/', null]) {
    assert.equal(safeReturnTo(path), '/app');
  }
});
test('legacy auth links take priority without making session requests', async () => {
  const noFetch = (() => { throw new Error('Session must not be queried'); }) as typeof fetch;
  assert.equal(await landingDestination({hash:'#access_token=abc&type=recovery',search:''},noFetch), '/auth/password#access_token=abc&type=recovery');
  assert.equal(await landingDestination({hash:'',search:'?token_hash=abc&type=signup'},noFetch), '/auth/confirm?token_hash=abc&type=signup');
  assert.equal(await landingDestination({hash:'#error=expired',search:''},noFetch), '/auth/password#error=expired');
});
test('landing redirects only on a valid refresh and stays usable on failures', async () => {
  const location = {hash:'',search:''};
  for (const status of [401, 429, 503]) {
    assert.equal(await landingDestination(location, (async () => new Response('{}',{status})) as typeof fetch), null);
  }
  for (const error of [new Error('offline'), new DOMException('Timed out','TimeoutError')]) {
    let calls = 0;
    assert.equal(await landingDestination(location, (async () => { calls++; throw error; }) as typeof fetch), null);
    assert.equal(calls, 1);
  }
  assert.equal(await landingDestination(location, (async (_url, options) => {
    assert.equal(options?.credentials, 'include');
    assert.equal(options?.method, 'POST');
    assert.ok(options?.signal);
    return Response.json({access_token:'verified'});
  }) as typeof fetch), '/app');
  assert.equal(await landingDestination(location, (async () => Response.json({})) as typeof fetch), null);
});
