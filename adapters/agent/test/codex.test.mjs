import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, writeFile, readFile, rm } from 'node:fs/promises';
import { watch } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname } from 'node:path';
import { spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
const runner = fileURLToPath(new URL('../run-codex.mjs', import.meta.url));
async function fixture(t, event) {
  const directory = await mkdtemp(join(tmpdir(), 'atrium-codex-test-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const binary = join(directory, 'codex');
  await writeFile(binary, `#!${process.execPath}\nif(process.argv.includes('--version')){console.log('codex-cli 0.163.0-alpha.11.1');process.exit(0)}\nconst a=process.argv.slice(2);if(!a.includes('--ignore-user-config')||!a.includes('read-only')||!a.includes('shell_tool')||process.env.UNRELATED_SECRET){process.exit(5)}\nprocess.stdin.resume();process.stdin.on('end',()=>{console.log(JSON.stringify(${JSON.stringify(event)}));console.log(JSON.stringify({type:'turn.completed',usage:{input_tokens:5,output_tokens:2}}));});`, { mode: 0o700 });
  return { PATH: process.env.PATH, ATRIUM_AGENT_CODEX_PATH: binary, ATRIUM_AGENT_CODEX_HOME: directory, ATRIUM_AGENT_MODEL: 'synthetic', UNRELATED_SECRET: 'must-not-forward' };
}
test('Codex fallback shares protocol and enforces sandbox and environment policy', async (t) => {
  const env = await fixture(t, { type: 'item.completed', item: { type: 'agent_message', text: 'Synthetic Codex draft' } });
  const result = spawnSync(process.execPath, [runner], { input: JSON.stringify({ mode: 'draft', prompt: 'Synthetic task' }), encoding: 'utf8', env, timeout: 10000 });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).text, 'Synthetic Codex draft');
  assert.equal(JSON.parse(result.stdout).usage.costKnown, false);
  assert.equal(result.stderr, '');
});
test('unexpected tool execution events fail closed', async (t) => {
  const env = await fixture(t, { type: 'item.started', item: { type: 'command_execution', command: 'synthetic forbidden tool' } });
  const result = spawnSync(process.execPath, [runner], { input: JSON.stringify({ mode: 'draft', prompt: 'Synthetic task' }), encoding: 'utf8', env, timeout: 10000 });
  assert.equal(result.status, 2);
  assert.equal(JSON.parse(result.stderr).error.code, 'invalid_result');
  assert.equal(result.stdout, '');
});
test('only known harmless disabled-feature startup diagnostics may precede a result', async (t) => {
  const env = await fixture(t, { type: 'item.completed', item: { type: 'error', message: 'Code Mode is unavailable because code-mode host is disabled. Code mode will fail closed; enable `features.code_mode_host` and install `codex-code-mode-host`.' } });
  const binary = env.ATRIUM_AGENT_CODEX_PATH;
  const { readFile } = await import('node:fs/promises');
  let source = await readFile(binary, 'utf8');
  source = source.replace("console.log(JSON.stringify({type:'turn.completed'", "console.log(JSON.stringify({type:'item.completed',item:{type:'agent_message',text:'Synthetic after safe warning'}}));console.log(JSON.stringify({type:'turn.completed'");
  await writeFile(binary, source, { mode: 0o700 });
  const result = spawnSync(process.execPath, [runner], { input: JSON.stringify({ mode: 'draft', prompt: 'Synthetic task' }), encoding: 'utf8', env, timeout: 10000 });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).text, 'Synthetic after safe warning');
});
// Fixture startup can be delayed by concurrent Go builds. Wait for an atomic
// readiness publication, not a short wall-clock guess. The cancellation/death
// deadline below is deliberately independent and unchanged.
function waitForFixturePID(adapter, pidFile) {
  return new Promise((resolve, reject) => {
    let settled = false;
    let watcher;
    let deadline;
    const finish = (error, pid) => {
      if (settled) return;
      settled = true;
      clearTimeout(deadline);
      watcher?.close();
      adapter.removeListener('error', onError);
      adapter.removeListener('close', onClose);
      if (error) reject(error); else resolve(pid);
    };
    const onError = (error) => finish(new Error(`Adapter startup failed: ${error.code ?? error.name}`));
    const onClose = (code, signal) => finish(new Error(`Adapter closed before fixture readiness (code=${code}, signal=${signal})`));
    const check = async () => {
      try {
        const pid = Number(await readFile(pidFile, 'utf8'));
        if (!Number.isSafeInteger(pid) || pid <= 0) throw new Error('Invalid fixture readiness PID');
        finish(null, pid);
      } catch (error) {
        if (error.code !== 'ENOENT') finish(error);
      }
    };
    adapter.once('error', onError);
    adapter.once('close', onClose);
    watcher = watch(dirname(pidFile), () => { void check(); });
    watcher.once('error', onError);
    deadline = setTimeout(() => finish(new Error('Codex fixture readiness exceeded 30s')), 30000);
    if (adapter.exitCode !== null || adapter.signalCode !== null) onClose(adapter.exitCode, adapter.signalCode);
    else void check(); // Covers publication just before the watcher was installed.
  });
}
for (const signal of ['SIGKILL', 'SIGTERM', 'SIGINT']) test(`cancellation ${signal} leaves no Codex child`, { skip: process.platform === 'win32' }, async (t) => {
  const { spawn } = await import('node:child_process');
  const { readFile } = await import('node:fs/promises');
  const env = await fixture(t, { type: 'unused' });
  const pidFile = join(env.ATRIUM_AGENT_CODEX_HOME, 'child.pid');
  await writeFile(env.ATRIUM_AGENT_CODEX_PATH, `#!${process.execPath}\nif(process.argv.includes('--version')){console.log('codex-cli 0.163.0-alpha.11.1');process.exit(0)}\nsetTimeout(()=>{const fs=require('node:fs');fs.writeFileSync(${JSON.stringify(pidFile + '.tmp')},String(process.pid));fs.renameSync(${JSON.stringify(pidFile + '.tmp')},${JSON.stringify(pidFile)});},${signal === 'SIGKILL' ? 2300 : 0});process.stdin.resume();setInterval(()=>{},1000);`, { mode: 0o700 });
  const adapter = spawn(process.execPath, [runner], { env, detached: true, stdio: ['pipe', 'ignore', 'ignore'] });
  adapter.stdin.end(JSON.stringify({ mode: 'draft', prompt: 'Synthetic cancellation check' }));
  let childPID;
  t.after(() => { try { process.kill(-adapter.pid, 'SIGKILL'); } catch {} try { if (childPID) process.kill(childPID, 'SIGKILL'); } catch {} });
  childPID = await waitForFixturePID(adapter, pidFile);
  assert.ok(childPID, 'Codex fixture published readiness');
  process.kill(signal === 'SIGKILL' ? -adapter.pid : adapter.pid, signal);
  let alive = true;
  for (let i = 0; i < 100; i++) {
    try { process.kill(childPID, 0); } catch { alive = false; break; }
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  assert.equal(alive, false, 'Codex child must not survive host cancellation');
});
test('explicit Codex auth directory supplies HOME when host environment omits it', async () => {
  const { readCodexConfig } = await import('../codex.mjs');
  const config = readCodexConfig({ PATH: '/usr/bin:/bin', ATRIUM_AGENT_CODEX_PATH: '/opt/codex', ATRIUM_AGENT_CODEX_HOME: '/private/synthetic-user/.codex', ATRIUM_AGENT_MODEL: 'synthetic' });
  assert.equal(config.childEnv.CODEX_HOME, '/private/synthetic-user/.codex');
  assert.equal(config.childEnv.HOME, '/private/synthetic-user');
  assert.equal(Object.keys(config.childEnv).some((key) => key.includes('KEY') || key.includes('TOKEN')), false);
});
