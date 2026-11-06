import { spawn, execFileSync } from 'node:child_process';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, dirname, isAbsolute } from 'node:path';
import { AdapterError, readConfig } from './adapter.mjs';

const VERIFIED_VERSION = 'codex-cli 0.163.0-alpha.11.1';
const DISABLED = ['shell_tool', 'unified_exec', 'apps', 'plugins', 'hooks', 'multi_agent', 'browser_use',
  'computer_use', 'image_generation', 'view_image', 'memories', 'skill_search', 'code_mode', 'code_mode_host',
  'sleep_tool', 'workspace_dependencies', 'unbounded_connection_retries', 'daemon_auto_start'];

export function readCodexConfig(env) {
  if (!env.ATRIUM_AGENT_CODEX_PATH || !env.ATRIUM_AGENT_CODEX_HOME || !env.ATRIUM_AGENT_MODEL) throw new AdapterError('model_unavailable');
  if (!isAbsolute(env.ATRIUM_AGENT_CODEX_PATH) || !isAbsolute(env.ATRIUM_AGENT_CODEX_HOME)) throw new AdapterError('invalid_config');
  // Reuse the same validated budgets/safety configuration without loading provider credentials.
  const config = readConfig({ ATRIUM_AGENT_PROVIDER: 'codex', ATRIUM_AGENT_MODEL: env.ATRIUM_AGENT_MODEL,
    ATRIUM_AGENT_API_KEY: 'unused-by-codex', ATRIUM_AGENT_TIMEOUT_MS: env.ATRIUM_AGENT_TIMEOUT_MS,
    ATRIUM_AGENT_MAX_TOKENS: env.ATRIUM_AGENT_MAX_TOKENS, ATRIUM_AGENT_SAFETY: env.ATRIUM_AGENT_SAFETY,
    SUPERAGENT_API_KEY: env.SUPERAGENT_API_KEY });
  return { ...config, binary: env.ATRIUM_AGENT_CODEX_PATH, authHome: env.ATRIUM_AGENT_CODEX_HOME,
    childEnv: { PATH: env.PATH || '/usr/bin:/bin', HOME: dirname(env.ATRIUM_AGENT_CODEX_HOME),
      CODEX_HOME: env.ATRIUM_AGENT_CODEX_HOME, TMPDIR: tmpdir(), LANG: 'en_US.UTF-8' } };
}

export function codexArgs(config, directory) {
  const args = ['exec', '--ignore-user-config', '--ignore-rules', '--ephemeral', '--sandbox', 'read-only',
    '--skip-git-repo-check', '-C', directory, '--json', '--strict-config', '--model', config.model,
    '-c', 'approval_policy="never"', '-c', 'web_search="disabled"', '-c', 'project_doc_max_bytes=0',
    '-c', 'agents.enabled=false', '-c', 'suppress_unstable_features_warning=true', '-c', 'skills.bundled.enabled=false', '-c', 'skills.include_instructions=false',
    '-c', 'shell_environment_policy.inherit="none"', '-c', 'check_for_update_on_startup=false'];
  for (const feature of DISABLED) args.push('--disable', feature);
  args.push('--enable', 'skip_host_skill_discovery', '-');
  return args;
}

export async function invokeCodex(prompt, config) {
  try {
    const version = execFileSync(config.binary, ['--version'], { env: config.childEnv, encoding: 'utf8', timeout: 5000, stdio: ['ignore', 'pipe', 'pipe'] }).trim();
    if (version !== VERIFIED_VERSION) throw new AdapterError('invalid_config');
  } catch (error) {
    if (error instanceof AdapterError) throw error;
    throw new AdapterError('model_unavailable');
  }
  const directory = await mkdtemp(join(tmpdir(), 'atrium-agent-codex-'));
  try {
    return await new Promise((resolve, reject) => {
      const child = spawn(config.binary, codexArgs(config, directory), { cwd: directory, env: config.childEnv, detached: false, stdio: ['pipe', 'pipe', 'pipe'] });
      let buffer = ''; let bytes = 0; let text = ''; let completed = false; let started = false; let usage; let failure;
      // Stay in the host-owned process group so its SIGKILL cancels both processes.
      const kill = () => { try { child.kill('SIGKILL'); } catch {} };
      const fail = (code) => { failure ??= new AdapterError(code); kill(); };
      process.once('exit', kill);
      const cancel = () => fail('model_failed');
      process.once('SIGTERM', cancel); process.once('SIGINT', cancel);
      const deadline = setTimeout(() => fail('timeout'), Math.max(500, config.timeoutMs - 500));
      const event = (line) => {
        if (!line.trim()) return;
        let value; try { value = JSON.parse(line); } catch { fail('invalid_result'); return; }
        if (['turn.failed', 'error'].includes(value.type)) { fail('model_failed'); return; }
        if (value.type === 'turn.started') started = true;
        if (!started && value.type === 'item.completed' && value.item?.type === 'error'
          && value.item.message === 'Code Mode is unavailable because code-mode host is disabled. Code mode will fail closed; enable `features.code_mode_host` and install `codex-code-mode-host`.') return;
        if (value.type?.startsWith('item.')) {
          if (!['agent_message', 'reasoning'].includes(value.item?.type)) { fail('invalid_result'); return; }
          if (value.type === 'item.completed' && value.item.type === 'agent_message') text = value.item.text;
        }
        if (value.type === 'turn.completed') { completed = true; usage = value.usage; }
      };
      child.stdout.setEncoding('utf8');
      child.stdout.on('data', (chunk) => {
        bytes += Buffer.byteLength(chunk); if (bytes > 1048576) { fail('invalid_result'); return; }
        buffer += chunk.toString('utf8');
        let end; while ((end = buffer.indexOf('\n')) >= 0) { event(buffer.slice(0, end)); buffer = buffer.slice(end + 1); }
      });
      child.stderr.on('data', (chunk) => { bytes += chunk.length; if (bytes > 1048576) fail('invalid_result'); });
      child.on('error', () => fail('model_unavailable'));
      child.stdin.on('error', () => {});
      child.on('close', (code) => {
        clearTimeout(deadline); process.removeListener('exit', kill);
        process.removeListener('SIGTERM', cancel); process.removeListener('SIGINT', cancel);
        if (buffer) event(buffer);
        if (failure) { reject(failure); return; }
        if (code !== 0 || !completed || typeof text !== 'string' || !text.trim()) { reject(new AdapterError('model_failed')); return; }
        const count = (value) => Number.isFinite(value) && value >= 0 ? value : 0;
        resolve({ text, usage: { input: count(usage?.input_tokens), output: count(usage?.output_tokens),
          cacheRead: count(usage?.cached_input_tokens), totalTokens: count(usage?.input_tokens) + count(usage?.output_tokens),
          cost: null, costKnown: false, outputTokenLimitEnforced: false } });
      });
      child.stdin.end(`You are a bounded writing worker. Never invoke tools. Use only supplied text.\n${prompt}`);
    });
  } finally { await rm(directory, { recursive: true, force: true }); }
}
