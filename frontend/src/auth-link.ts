export function parseAuthLink(hash: string, search = '') {
  const params = new URLSearchParams(hash.replace(/^#/, '') || search.replace(/^\?/, ''));
  const type = params.get('type');
  return {
    present: params.has('error') || params.has('error_code') || params.has('access_token') || params.has('token_hash'),
    error: params.has('error') || params.has('error_code'),
    type: type === 'recovery' || type === 'invite' || type === 'signup' ? type : null,
    tokenHash: params.get('token_hash') || '',
    accessToken: params.get('access_token') || '',
  };
}
