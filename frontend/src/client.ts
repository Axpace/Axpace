type Client = {
  request: (path: string, options?: RequestInit) => Promise<Response>;
  saveFile: (blob: Blob, filename: string) => Promise<void>;
  openUrl: (url: string) => Promise<void>;
};

const base = import.meta.env?.VITE_API_URL || '/api/v1';
let native: Client | undefined;

// The app supplies OS integration; every screen and API operation stays shared.
export function configureClient(client: Client) { native = client; }
export function request(path: string, options: RequestInit = {}) {
  return native ? native.request(path, options) : fetch(`${base}${path}`, { ...options, credentials: 'include' });
}
export async function openUrl(url: string) {
  if (new URL(url).protocol !== 'https:') throw new Error('Invalid download URL');
  if (native) return native.openUrl(url);
  window.open(url, '_blank', 'noopener,noreferrer');
}
export async function saveFile(blob: Blob, filename: string) {
  const name = filename.replace(/\\/g, '/').split('/').pop()?.replace(/[\x00-\x1f]/g, '') || 'download';
  if (native) return native.saveFile(blob, name);
  const url = URL.createObjectURL(blob), link = document.createElement('a');
  link.href = url; link.download = name; link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
