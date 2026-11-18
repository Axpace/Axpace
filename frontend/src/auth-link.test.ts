import assert from 'node:assert/strict';
import { test } from 'node:test';
import { parseAuthLink } from './auth-link.ts';
test('recovery and invite links, expired links and untrusted types', () => {
  assert.equal(parseAuthLink('#token_hash=abc&type=recovery').tokenHash, 'abc');
  assert.equal(parseAuthLink('#token_hash=abc&type=invite').type, 'invite');
  assert.equal(parseAuthLink('#access_token=legacy&type=recovery').accessToken, 'legacy');
  assert.equal(parseAuthLink('#error=access_denied&error_code=otp_expired').error, true);
  assert.equal(parseAuthLink('#access_token=abc&type=signup').type, 'signup');
  assert.equal(parseAuthLink('#access_token=abc&type=unknown').type, null);
  assert.equal(parseAuthLink('').present, false);
  assert.equal(parseAuthLink('', '?token_hash=abc&type=recovery').present, true);
});
