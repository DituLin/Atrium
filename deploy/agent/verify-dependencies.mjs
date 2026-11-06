// No provider calls, authentication discovery, terminal or clipboard operations.
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { readFileSync } from 'node:fs';
import { resolve, dirname } from 'node:path';
import { pathToFileURL } from 'node:url';
const directory = resolve(process.argv[2]);
const require = createRequire(resolve(directory, 'package.json'));
const expected = JSON.parse(readFileSync(resolve(directory, 'package.json'), 'utf8'));
const lock = JSON.parse(readFileSync(resolve(directory, 'package-lock.json'), 'utf8'));
for (const [name, version] of Object.entries(expected.dependencies)) {
  assert.equal(lock.packages[`node_modules/${name}`].version, version);
  assert.equal(JSON.parse(readFileSync(resolve(directory, 'node_modules', name, 'package.json'), 'utf8')).version, version);
}
const packageEntry = (name) => {
  const root = resolve(directory, 'node_modules', name);
  const pkg = JSON.parse(readFileSync(resolve(root, 'package.json'), 'utf8'));
  return pathToFileURL(resolve(root, pkg.exports?.['.']?.import ?? pkg.main));
};
const sdk = await import(packageEntry('@earendil-works/pi-coding-agent'));
assert.equal(typeof sdk.createAgentSession, 'function');
const photon = require('@silvia-odwyer/photon-node'); // instantiates shipped WASM
assert.equal(typeof photon.PhotonImage, 'function');
const tuiRoot = dirname(dirname(require.resolve('@earendil-works/pi-tui')));
const platform = process.platform;
assert.ok(['darwin', 'linux'].includes(platform), 'release supports native macOS or Linux builds');
const filename = platform === 'darwin' ? 'darwin-platform.node' : 'linux-platform-x11.node';
const native = resolve(tuiRoot, 'native', platform, 'prebuilds', `${platform}-${process.arch}`, filename);
require(native); // dlopen only: no clipboard reads or terminal mutations
await import(pathToFileURL(resolve(directory, 'pi.mjs')));
await import(packageEntry('safety-agent'));
await import(pathToFileURL(require.resolve('playwright')));
process.stdout.write(JSON.stringify({ platform, arch: process.arch, node: process.version,
  checks: ['locked-direct-dependencies', 'pi-sdk-import', 'photon-wasm-load', 'pi-tui-native-load', 'pi-adapter-import', 'safety-agent-import', 'playwright-import'],
  provider_call: false, browser_binary_bundled: false }) + '\n');
