import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const runner = fileURLToPath(new URL('../run.mjs', import.meta.url));
function run(input, extra = {}) {
  return spawnSync(process.execPath, [runner], {
    input, encoding: 'utf8', timeout: 15000,
    env: { PATH: process.env.PATH, ...extra },
  });
}

test('invalid JSON produces one sanitized error and no stdout', () => {
  const result = run('{secret-not-to-echo');
  assert.equal(result.status, 2);
  assert.equal(result.stdout, '');
  assert.deepEqual(JSON.parse(result.stderr), { error: { code: 'invalid_request', message: 'Expected one valid JSON request.' } });
});

test('missing explicit provider configuration fails closed', () => {
  const result = run(JSON.stringify({ prompt: 'Synthetic task', mode: 'draft' }));
  assert.equal(result.status, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'model_unavailable');
  assert.equal(result.stdout, '');
});

test('untrusted request cannot choose endpoint, model or tools', () => {
  const result = run(JSON.stringify({ prompt: 'Synthetic task', mode: 'draft', provider: 'evil', tools: ['bash'] }));
  assert.equal(result.status, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'invalid_request');
});

test('request size is bounded before model access', () => {
  const result = run(JSON.stringify({ prompt: 'x'.repeat(140000), mode: 'draft' }));
  assert.equal(result.status, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'invalid_request');
});

test('required safety guard reports unavailable when key missing', () => {
  const result = run(JSON.stringify({ prompt: 'Synthetic task', mode: 'draft' }), {
    ATRIUM_AGENT_PROVIDER: 'openai', ATRIUM_AGENT_MODEL: 'synthetic-model',
    ATRIUM_AGENT_API_KEY: 'synthetic-key', ATRIUM_AGENT_SAFETY: 'guard',
  });
  assert.equal(result.status, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'safety_unavailable');
});
