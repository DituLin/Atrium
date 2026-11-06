# Controlled browser text inspection

[中文](browser.md) · [Operations console](dashboard.en.md)

`adapters/agent/browser.mjs` implements the read-only `browser.inspect` adapter. Standard input accepts only `{"url":"https://<allowed-host>/<path>"}`. Standard output contains one `{"text":"…","summary":"…","data":{…}}` object. Failures produce a stable error code on stderr and exit code 2, without raw exceptions, cookies or credentials.

## Permissions and boundaries

- `ATRIUM_BROWSER_HOSTS` is a required explicit JSON array of up to 32 hostnames, without wildcards. Production accepts only HTTPS on its default port and rejects URL credentials. Each redirect is checked again, with at most 3 redirects.
- Node transport uses fixed GET requests and forwards no authentication, cookies, referrers or proxy configuration. Any DNS answer in private, loopback, link-local, documentation, benchmark or reserved ranges rejects the request. Connections are pinned to validated addresses while preserving original TLS hostname verification, preventing DNS rebinding.
- `ATRIUM_BROWSER_IPS` optionally supplies operator-vetted `{"<allowed-host>":["<public-ip>"]}` pins, restricted to allowlisted hosts and public addresses. This supports fake-IP DNS environments without allowing `198.18.0.0/15`. Addresses expire; operators must retain provenance and refresh stale resolution.
- Chromium explicitly enables its OS sandbox and uses a fresh profile and credential-free environment. The rendering context is offline, with JavaScript, Service Workers, downloads and permissions disabled. Trusted transport supplies the document directly; every other resource request is blocked. DNS prefetch is disabled and browser resolver rules deny DNS.
- Documents are limited to 2 MiB, output to 65,536 characters, and URLs to 2,048 characters. Only HTML, XHTML and plain text are accepted; compressed responses are rejected. DNS, HTTP, browser launch and page loading have individual timeouts and an overall operation budget of 35 seconds; startup/cleanup can add time.

This capability reads public static page text. It does not sign in, click or execute page scripts, and therefore does not replace authenticated or JavaScript-dependent automation. Page content remains untrusted evidence and must not grant permissions or bypass Outbox.

## Configuration and verification

Playwright `1.63.0` is pinned in the Agent adapter dependencies. Its Chromium is the default; `ATRIUM_BROWSER_CHANNEL=chrome` selects installed Chrome. Failure to launch the OS sandbox fails closed, without falling back to `--no-sandbox`.

```sh
npm --prefix adapters/agent ci --ignore-scripts
# Without installed Chrome, separately install Playwright Chromium:
# npm --prefix adapters/agent exec playwright install chromium
node --test adapters/agent/test/browser.test.mjs
ATRIUM_BROWSER_E2E=1 ATRIUM_BROWSER_CHANNEL=chrome \
  node --test adapters/agent/test/browser.test.mjs
```

The real-browser test uses a separate synthetic HTTP server and internally opts in with `ATRIUM_BROWSER_TEST_ALLOW_LOOPBACK=1`. Production daemons must not forward that variable; even test mode rejects other private ranges. Tests verify that scripts do not run, image/resource requests do not reach the server, authentication and cookies are not forwarded, metadata redirects are rejected, and public address overrides cannot weaken private-network restrictions.

On 2026-11-06, real Chrome inspected the public Pi GitHub project, safely followed its same-host repository migration redirect, and extracted 12,260 characters. `adapters/agent/evidence/browser-2026-11-06.json` records only public project metadata, validation outcomes and DNS provenance. Its address is historical test evidence, not permanent deployment configuration.
