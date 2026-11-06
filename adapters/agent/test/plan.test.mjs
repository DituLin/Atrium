import { test } from 'node:test';
import assert from 'node:assert/strict';
import { validatePlan, parseModelResult, readConfig } from '../adapter.mjs';
const step = (id, dependencies = []) => ({ id, title: 'Synthetic draft', kind: 'document.draft', input: { text: 'Write a sample' }, dependencies });
const invalid = (fn) => assert.throws(fn, (error) => error.code === 'invalid_result');

test('plan requires an explicit ID, not a coerced missing value', () => {
  const value = step('one'); delete value.id;
  invalid(() => validatePlan([value]));
});
test('plan rejects duplicate IDs, cycles and unknown dependencies', () => {
  invalid(() => validatePlan([step('one'), step('one')]));
  invalid(() => validatePlan([step('one', ['two']), step('two', ['one'])]));
  invalid(() => validatePlan([step('one', ['missing'])]));
});
test('bounded DAG preserves independent steps and dependency order', () => {
  const value = [step('one'), step('two'), step('three', ['one', 'two'])];
  assert.deepEqual(validatePlan(value), value);
  invalid(() => validatePlan(Array.from({ length: 9 }, (_, i) => step(`step${i}`))));
});
test('unknown capabilities and extra model fields fail closed', () => {
  invalid(() => validatePlan([{ ...step('one'), kind: 'shell.exec' }]));
  invalid(() => validatePlan([{ ...step('one'), approved: true }]));
  invalid(() => parseModelResult('```json\n{}\n```', 'plan'));
});
test('trusted config rejects unsafe endpoints and invalid budgets', () => {
  const env = { ATRIUM_AGENT_PROVIDER: 'custom', ATRIUM_AGENT_MODEL: 'synthetic', ATRIUM_AGENT_API_KEY: 'secret' };
  for (const baseUrl of ['file:///tmp/model', 'http://example.com', 'https://user:secret@example.com', 'https://example.com?key=secret']) {
    assert.throws(() => readConfig({ ...env, ATRIUM_AGENT_BASE_URL: baseUrl }), (e) => e.code === 'invalid_config');
  }
  assert.throws(() => readConfig({ ...env, ATRIUM_AGENT_MAX_TOKENS: '999999' }), (e) => e.code === 'invalid_config');
});
test('planner cannot manufacture approvals or executable/path inputs', () => {
  invalid(() => validatePlan([{ ...step('one'), kind: 'delivery.review' }]));
  invalid(() => validatePlan([{ ...step('one'), input: { prompt: 'incorrect runtime contract' } }]));
  invalid(() => validatePlan([{ ...step('one'), kind: 'repo.inspect', input: { path: '/private' } }]));
  invalid(() => validatePlan([step('one', ['two']), step('two')]));
});
test('planner supports bounded research, document extraction and browser inputs', () => {
  for (const [kind, input] of [
    ['research.fetch', { url: 'https://example.com/docs' }],
    ['browser.inspect', { url: 'https://example.com/app' }],
    ['document.extract', { source_id: 'synthetic-note' }],
  ]) {
    const value = [{ ...step('one'), kind, input }];
    assert.deepEqual(validatePlan(value), value);
  }
});
test('new capabilities reject arbitrary methods, paths and malformed URLs', () => {
  for (const [kind, input] of [
    ['research.fetch', { url: 'file:///private/document' }],
    ['research.fetch', { url: 'https://user:secret@example.com' }],
    ['research.fetch', { url: 'https://example.com', method: 'POST' }],
    ['browser.inspect', { url: 'javascript:alert(1)' }],
    ['browser.inspect', { url: 'https://example.com', script: 'untrusted' }],
    ['document.extract', { source_id: '../private' }],
    ['document.extract', { path: '/private' }],
  ]) invalid(() => validatePlan([{ ...step('one'), kind, input }]));
});
test('plan result obeys supplied capability availability and source/host inventory', () => {
  const plan = [{ ...step('one'), kind: 'research.fetch', input: { url: 'https://example.com/docs' } }];
  const raw = JSON.stringify({ summary: 'Synthetic research', plan });
  const context = { capabilities: [{ name: 'research.fetch', available: false }], research_hosts: ['example.com'] };
  invalid(() => parseModelResult(raw, 'plan', context));
  assert.deepEqual(parseModelResult(raw, 'plan', { ...context, capabilities: [{ name: 'research.fetch', available: true }] }).plan, plan);
  invalid(() => parseModelResult(raw, 'plan', { capabilities: [{ name: 'research.fetch', available: true }], research_hosts: ['other.example'] }));
  const document = JSON.stringify({ summary: 'Synthetic extraction', plan: [{ ...step('one'), kind: 'document.extract', input: { source_id: 'unregistered' } }] });
  invalid(() => parseModelResult(document, 'plan', { capabilities: [{ name: 'document.extract', available: true }], document_sources: ['registered'] }));
});
test('execution validates the returned plan against caller capability inventory', async () => {
  const { execute } = await import('../adapter.mjs');
  const request = { prompt: 'Synthetic browser task', mode: 'plan', context: {
    capabilities: [{ name: 'browser.inspect', available: false }], research_hosts: ['example.com'],
  } };
  const raw = JSON.stringify({ summary: 'Unavailable browser', plan: [{ ...step('one'), kind: 'browser.inspect', input: { url: 'https://example.com' } }] });
  await assert.rejects(() => execute(request, { safety: 'off', provider: 'synthetic', model: 'synthetic' }, async () => ({ text: raw })), (error) => error.code === 'invalid_result');
});
