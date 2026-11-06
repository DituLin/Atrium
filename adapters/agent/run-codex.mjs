#!/usr/bin/env node
import { AdapterError, MAX_REQUEST_BYTES, execute, validateRequest } from './adapter.mjs';
import { invokeCodex, readCodexConfig } from './codex.mjs';

function errorExit(error) {
  const safe = error instanceof AdapterError ? error : new AdapterError('internal_error');
  process.stderr.write(`${JSON.stringify({ error: { code: safe.code, message: safe.message } })}\n`, () => process.exit(2));
}
let watchdog = setTimeout(() => errorExit(new AdapterError('timeout')), 10000);
try {
  const chunks = []; let size = 0;
  for await (const chunk of process.stdin) {
    size += chunk.length;
    if (size > MAX_REQUEST_BYTES) throw new AdapterError('invalid_request');
    chunks.push(chunk);
  }
  let input;
  try { input = JSON.parse(Buffer.concat(chunks).toString('utf8')); } catch { throw new AdapterError('invalid_request'); }
  const request = validateRequest(input);
  const config = readCodexConfig(process.env);
  clearTimeout(watchdog);
  watchdog = setTimeout(() => errorExit(new AdapterError('timeout')), config.timeoutMs);
  const result = await execute(request, config, invokeCodex);
  clearTimeout(watchdog);
  process.stdout.write(`${JSON.stringify(result)}\n`, () => process.exit(0));
} catch (error) {
  clearTimeout(watchdog);
  errorExit(error);
}
