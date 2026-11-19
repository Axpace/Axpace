/** Pure helpers shared by screens; no browser or API dependencies so they run under node --test. */

/** Only internal app paths are accepted as a post-login destination. */
export function safeNext(value: string | null) {
  if (!value || !/^\/app(?:[/?]|$)/.test(value) || /[\\\r\n]/.test(value)) return '/app';
  return value;
}

/** Body for display: no frontmatter, and no leading H1 that repeats the page title. */
export function documentBody(document: string, title: string) {
  const body = document.replace(/^---\s*\n[\s\S]*?\n---\s*\n?/, '').trimStart();
  const heading = body.match(/^#\s+(.+)\n?/);
  return heading && heading[1].trim() === title.trim() ? body.slice(heading[0].length).trimStart() : body;
}

export function languageOf(path: string) {
  const extension = path.split('.').pop()?.toLowerCase();
  if (extension === 'json') return 'json';
  if (extension === 'yaml' || extension === 'yml') return 'yaml';
  if (extension === 'toml') return 'toml';
  if (extension === 'md' || extension === 'markdown') return 'markdown';
  return 'plaintext';
}
