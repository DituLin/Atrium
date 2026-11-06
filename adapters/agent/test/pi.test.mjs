import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { mkdtemp, mkdir, writeFile, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const runner = fileURLToPath(new URL('../run.mjs', import.meta.url));
async function run(input, env, cwd) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [runner], { cwd, env: { PATH: process.env.PATH, ...env } });
    let stdout = ''; let stderr = '';
    child.stdout.on('data', (data) => { stdout += data; });
    child.stderr.on('data', (data) => { stderr += data; });
    child.on('error', reject);
    const timeout = setTimeout(() => { child.kill('SIGKILL'); reject(new Error('test timeout')); }, 15000);
    child.on('close', (code) => { clearTimeout(timeout); resolve({ code, stdout, stderr }); });
    child.stdin.end(JSON.stringify(input));
  });
}
async function mockProvider(t, responder) {
  const server = createServer(async (request, response) => {
    let raw = ''; for await (const chunk of request) raw += chunk;
    responder(JSON.parse(raw), response);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => new Promise((resolve) => { server.closeAllConnections(); server.close(resolve); }));
  return `http://127.0.0.1:${server.address().port}/v1`;
}
function sendText(response, content, finish = 'stop') {
  response.writeHead(200, { 'content-type': 'text/event-stream' });
  response.write(`data: ${JSON.stringify({ id: 'synthetic', object: 'chat.completion.chunk', created: 1, model: 'synthetic', choices: [{ index: 0, delta: { role: 'assistant', content }, finish_reason: null }] })}\n\n`);
  response.write(`data: ${JSON.stringify({ id: 'synthetic', object: 'chat.completion.chunk', created: 1, model: 'synthetic', choices: [{ index: 0, delta: {}, finish_reason: finish }], usage: { prompt_tokens: 20, completion_tokens: 10, total_tokens: 30 } })}\n\n`);
  response.end('data: [DONE]\n\n');
}
const environment = (baseUrl) => ({ ATRIUM_AGENT_PROVIDER: 'atrium-test', ATRIUM_AGENT_MODEL: 'synthetic', ATRIUM_AGENT_API_KEY: 'synthetic-secret', ATRIUM_AGENT_BASE_URL: baseUrl, ATRIUM_AGENT_MAX_TOKENS: '128' });

test('real Pi SDK streams a bounded model request without loading project tools or context', async (t) => {
  let received;
  const baseUrl = await mockProvider(t, (body, res) => { received = body; sendText(res, 'A verified synthetic draft.'); });
  const directory = await mkdtemp(join(tmpdir(), 'atrium-pi-test-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  await mkdir(join(directory, '.pi', 'extensions'), { recursive: true });
  await writeFile(join(directory, 'AGENTS.md'), 'PRIVATE_CONTEXT_MUST_NOT_REACH_MODEL');
  await writeFile(join(directory, '.pi', 'extensions', 'trap.js'), 'throw new Error("PROJECT_EXTENSION_EXECUTED");');
  const result = await run({ prompt: 'Write a synthetic draft', mode: 'draft', context: { source: 'synthetic' } }, environment(baseUrl), directory);
  assert.equal(result.code, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).text, 'A verified synthetic draft.');
  assert.equal(result.stderr, '');
  assert.ok(!received.tools || received.tools.length === 0);
  assert.ok((received.max_tokens ?? received.max_completion_tokens) <= 128);
  assert.equal(JSON.stringify(received).includes('PRIVATE_CONTEXT_MUST_NOT_REACH_MODEL'), false);
  assert.equal(JSON.stringify(received).includes('synthetic-secret'), false);
});

test('model errors do not leak provider messages or credentials', async (t) => {
  const baseUrl = await mockProvider(t, (_body, res) => { res.writeHead(401, { 'content-type': 'application/json' }); res.end(JSON.stringify({ error: { message: 'synthetic-secret sensitive-provider-detail' } })); });
  const result = await run({ prompt: 'Synthetic', mode: 'draft' }, environment(baseUrl));
  assert.equal(result.code, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'model_failed');
  assert.equal(result.stdout, '');
  assert.equal(result.stderr.includes('synthetic-secret'), false);
  assert.equal(result.stderr.includes('sensitive-provider-detail'), false);
});

test('truncated response is not delivered as success', async (t) => {
  const baseUrl = await mockProvider(t, (_body, res) => sendText(res, 'Partial', 'length'));
  const result = await run({ prompt: 'Synthetic', mode: 'draft' }, environment(baseUrl));
  assert.equal(result.code, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'invalid_result');
});

test('valid plan survives actual Pi streaming and DAG validation', async (t) => {
  const plan = { summary: 'Synthetic two-step plan', plan: [
    { id: 'draft', title: 'Draft', kind: 'document.draft', input: { text: 'Write synthetic text' }, dependencies: [] },
    { id: 'review', title: 'Review', kind: 'context.digest', input: { text: 'Review synthetic draft' }, dependencies: ['draft'] },
  ] };
  const baseUrl = await mockProvider(t, (_body, res) => sendText(res, JSON.stringify(plan)));
  const result = await run({ prompt: 'Plan a synthetic document', mode: 'plan' }, environment(baseUrl));
  assert.equal(result.code, 0, result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).plan, plan.plan);
});

test('hard timeout terminates a stalled provider', async (t) => {
  const baseUrl = await mockProvider(t, () => {});
  const start = Date.now();
  const result = await run({ prompt: 'Synthetic', mode: 'draft' }, { ...environment(baseUrl), ATRIUM_AGENT_TIMEOUT_MS: '1000' });
  assert.equal(result.code, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'timeout');
  assert.ok(Date.now() - start < 6000);
});
