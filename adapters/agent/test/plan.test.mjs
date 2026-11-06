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

const developmentContext = {
  capabilities: ['development.snapshot', 'development.propose'].map((name) => ({ name, available: true })),
  development_sources: ['synthetic-repo', 'other-repo'],
};
const developmentPlan = () => [
  { id: 'source', title: 'Read approved snapshot', kind: 'development.snapshot', input: { repository_id: 'synthetic-repo' }, dependencies: [] },
  { id: 'patch', title: 'Draft static patch candidate', kind: 'development.propose', input: { repository_id: 'synthetic-repo', goal: 'Fix the synthetic greeting' }, dependencies: ['source'] },
];
test('development planner uses only registered repository IDs and matching snapshot dependencies', () => {
  const plan = developmentPlan();
  assert.deepEqual(validatePlan(plan, developmentContext), plan);
  assert.deepEqual(parseModelResult(JSON.stringify({ summary: 'Static candidate only', plan }), 'plan', developmentContext).plan, plan);
  invalid(() => validatePlan(plan));
  invalid(() => validatePlan(plan, { ...developmentContext, development_sources: [] }));
  invalid(() => validatePlan(plan, { ...developmentContext, development_sources: 'synthetic-repo' }));
  invalid(() => validatePlan(plan, { ...developmentContext, capabilities: [{ name: 'development.snapshot', available: false }] }));
});
test('development planner rejects source paths, commits, commands and malformed goals', () => {
  for (const extra of [{ path: '/private/project' }, { commit: 'HEAD' }, { command: 'git status' }, { approved: true }]) {
    const plan = developmentPlan(); plan[0].input = { ...plan[0].input, ...extra };
    invalid(() => validatePlan(plan, developmentContext));
  }
  for (const goal of ['', ' ', 1, 'x'.repeat(4097)]) {
    const plan = developmentPlan(); plan[1].input.goal = goal;
    invalid(() => validatePlan(plan, developmentContext));
  }
  const plan = developmentPlan(); plan[1].input.changes = [];
  invalid(() => validatePlan(plan, developmentContext));
});
test('development proposal cannot omit, duplicate or substitute its snapshot evidence', () => {
  for (const dependencies of [[], ['source', 'source'], ['missing']]) {
    const plan = developmentPlan(); plan[1].dependencies = dependencies;
    invalid(() => validatePlan(plan, developmentContext));
  }
  const wrongRepo = developmentPlan(); wrongRepo[1].input.repository_id = 'other-repo';
  invalid(() => validatePlan(wrongRepo, developmentContext));
  const wrongKind = developmentPlan(); wrongKind[0] = { ...step('source') };
  invalid(() => validatePlan(wrongKind, { ...developmentContext, capabilities: [...developmentContext.capabilities, { name: 'document.draft', available: true }] }));
});
test('draft protocol preserves patch JSON without claiming validation or applying changes', async () => {
  const { execute, buildPrompt } = await import('../adapter.mjs');
  const raw = JSON.stringify({ changes: [{ path: 'src/example.txt', operation: 'create', content: 'Synthetic example' }] });
  const request = { prompt: 'Return the specified JSON patch candidate', mode: 'draft', context: developmentContext };
  const output = await execute(request, { safety: 'off', provider: 'synthetic', model: 'synthetic' }, async () => ({ text: raw }));
  assert.equal(output.text, raw);
  assert.equal(output.plan, undefined);
  assert.equal(output.validation, undefined);
  const prompt = buildPrompt({ ...request, mode: 'plan' });
  assert.match(prompt, /exactly one earlier development.snapshot/);
  assert.match(prompt, /not tested or applied/);
});

test('development goal and repository limits match the host UTF-8 contract', () => {
  const plan = developmentPlan(); plan[1].input.goal = '界'.repeat(1366);
  invalid(() => validatePlan(plan, developmentContext));
  for (const id of ['repo.name', 'repo:path', 'r'.repeat(65)]) {
    const next = developmentPlan(); next[0].input.repository_id = id;
    invalid(() => validatePlan(next, { ...developmentContext, development_sources: [id] }));
  }
});
