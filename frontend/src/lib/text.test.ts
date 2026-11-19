import assert from 'node:assert/strict';
import {test} from 'node:test';
import {documentBody, languageOf, safeNext} from './text.ts';

test('safeNext keeps internal app paths only', () => {
  assert.equal(safeNext('/app/mine'), '/app/mine');
  assert.equal(safeNext('/app?x=1'), '/app?x=1');
  for (const value of [null, '', '/', '//evil.example', 'https://evil.example', '/application', '/app\\evil', '/auth/login']) assert.equal(safeNext(value), '/app');
});

test('documentBody strips frontmatter and a repeated title', () => {
  const doc = '---\nname: A\n---\n# Careful reviewer\n\n## Working style\n- x\n';
  assert.equal(documentBody(doc, 'Careful reviewer'), '## Working style\n- x\n');
  assert.equal(documentBody('# Other\ntext', 'Careful reviewer'), '# Other\ntext');
});

test('languageOf maps bundle extensions', () => {
  assert.equal(languageOf('mcp/servers.json'), 'json');
  assert.equal(languageOf('settings/codex.toml'), 'toml');
  assert.equal(languageOf('skills/x/SKILL.md'), 'markdown');
  assert.equal(languageOf('notes.txt'), 'plaintext');
});
