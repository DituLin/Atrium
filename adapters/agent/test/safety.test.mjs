import { test } from 'node:test';
import assert from 'node:assert/strict';
import { checkSafety } from '../adapter.mjs';

test('Superagent receives URL-shaped model text as text, without fetching it', async () => {
  const originalFetch = globalThis.fetch;
  const requests = [];
  globalThis.fetch = async (url, options) => {
    requests.push({ url: String(url), body: options?.body });
    return new Response(JSON.stringify({ message: { role: 'assistant', content: JSON.stringify({ classification: 'pass', reasoning: 'synthetic', violation_types: [], cwe_codes: [] }) }, prompt_eval_count: 5, eval_count: 2, done_reason: 'stop' }), { status: 200, headers: { 'content-type': 'application/json' } });
  };
  try {
    const result = await checkSafety('http://127.0.0.1/private', { safety: 'guard', safetyKey: 'synthetic-guard-key' });
    assert.equal(result.status, 'passed');
    assert.equal(requests.some((request) => request.url.includes('127.0.0.1')), false);
    assert.ok(requests.some((request) => request.body?.includes('http://127.0.0.1/private')));
  } finally { globalThis.fetch = originalFetch; }
});

test('Superagent block prevents downstream use and omits reasoning contents', async () => {
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async () => new Response(JSON.stringify({ message: { role: 'assistant', content: JSON.stringify({ classification: 'block', reasoning: 'private provider detail', violation_types: [], cwe_codes: [] }) }, prompt_eval_count: 5, eval_count: 2 }), { status: 200 });
  try {
    await assert.rejects(() => checkSafety('synthetic unsafe text', { safety: 'guard', safetyKey: 'synthetic' }), (error) => error.code === 'safety_blocked' && !error.message.includes('private provider detail'));
  } finally { globalThis.fetch = originalFetch; }
});
