import { invoke } from '@tauri-apps/api/core';
import { save } from '@tauri-apps/plugin-dialog';
import { writeFile } from '@tauri-apps/plugin-fs';
import { openUrl } from '@tauri-apps/plugin-opener';

export const nativeClient = {
  async request(path: string, options: RequestInit = {}): Promise<Response> {
    options.signal?.throwIfAborted();
    // Request serializes FormData with the matching multipart boundary.
    const request = new Request('https://axpace.app/api/v1' + path, options);
    const body = request.body ? Array.from(new Uint8Array(await request.arrayBuffer())) : null;
    const result = await invoke<{ status: number; headers: Record<string, string>; body: number[] }>('cloud_request', {
      request: { path, method: request.method, headers: Object.fromEntries(request.headers), body },
    });
    options.signal?.throwIfAborted();
    return new Response(result.status === 204 || result.status === 304 ? null : new Uint8Array(result.body), {
      status: result.status, headers: result.headers,
    });
  },
  async saveFile(blob: Blob, filename: string) {
    const path = await save({ defaultPath: filename });
    if (path) await writeFile(path, new Uint8Array(await blob.arrayBuffer()));
  },
  async openUrl(url: string) { await openUrl(url); },
};
