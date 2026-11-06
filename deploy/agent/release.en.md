# Agent release from a fixed commit

[中文](release.md)

Build a new directory from a clean Git checkout with an explicit commit. Tracked changes and untracked files are rejected; ignored local caches are excluded. The script reads source exclusively through `git archive`, builds the Go service in temporary storage, and runs `npm ci --ignore-scripts --include=optional` against the committed lockfile. It never copies workspace `node_modules`.

```sh
sh deploy/agent/build-release.sh /absolute/releases/agent-COMMIT COMMIT
```

Requirements: Git, tar, Python 3.9+, the Go version required by `go.mod`, Node 22.19+, npm, and dependency network access or complete caches. Node defaults to PATH; set `ATRIUM_RELEASE_NODE=/absolute/bin/node` explicitly if needed, and optionally set `ATRIUM_RELEASE_NPM_CACHE=/absolute/cache/npm`. Only native macOS/Linux builds are supported, with CGO disabled; cross-compilation is unsupported. Builds use an isolated HOME and ignore user npm configuration. Failed output retains `.atrium-agent-release-incomplete` and must not be deployed; inspect it, then remove it manually or choose a new output directory.

Output includes `bin/atrium-agent`, standalone `adapters/agent/` with locked dependencies, public example configuration, service installation scripts, bilingual instructions, `dependency-verification.json`, and `manifest.json`. The manifest records commit, adapter version, dependency versions, build-tool versions, platform, and file SHA-256 hashes (symlinks record their targets and must remain within the package). It excludes host paths, environment variables, authentication, and private configuration. It is not a digital signature or a substitute for trusted distribution. Validation actually loads the Pi SDK, Photon WASM, the current platform's Pi TUI native module, safety SDK, and Playwright; it makes no model request and opens no browser. Linux needs system shared libraries required by the native module.

To build the committed macOS PDF/archive parser, set `ATRIUM_RELEASE_NATIVE=1` on Darwin arm64 with Xcode Command Line Tools installed. Output is `tools/archive-parser/helper`, alongside `lib/` libraries and licenses, all covered by the manifest. This optional module is disabled by default. All committed symlinks are rejected before extraction to prevent reading files outside the archive.

Runtime still requires external Node; the Codex fallback requires a supported Codex CLI. Browser capability requires separately installed and explicitly configured compatible Chromium. Neither these executables nor host authentication are copied. Set private `adapter_path` and `browser_adapter_path` to this release and `node_path` to the runtime host's Node. Configure credential references, state directories, and reviewed source allowlists outside the package. Runtime does not depend on the source worktree; update private absolute paths if moving the release. The script starts no service; run or install it using the [Agent deployment instructions](../../docs/agent/README.en.md) after configuration.

Pre-release checks:

```sh
python3 -m unittest discover -s deploy/agent -p 'test_release.py'
node deploy/agent/verify-dependencies.mjs adapters/agent
```

These separately verify rejection rules, copying boundaries and inventory, and currently installed dependencies. The real release build must still run after committing. Packaging does not replace integration tests, model connectivity checks, or browser verification.
