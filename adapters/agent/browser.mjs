#!/usr/bin/env node
// Read-only browser inspection. Network reads use DNS-pinned, allowlisted transport;
// Chromium renders only the fetched document and cannot contact the network.
import dns from "node:dns/promises";
import http from "node:http";
import https from "node:https";
import { BlockList, isIP } from "node:net";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const MAX_DOCUMENT_BYTES = 2 * 1024 * 1024;
const MAX_TEXT_CHARACTERS = 65536;
const MAX_INPUT_BYTES = 8192;
export class BrowserError extends Error {
  constructor(code) {
    super(code);
    this.code = code;
  }
}
const fail = (code) => {
  throw new BrowserError(code);
};
const reserved4 = new BlockList();
for (const [address, prefix] of [
  ["0.0.0.0", 8],
  ["10.0.0.0", 8],
  ["100.64.0.0", 10],
  ["127.0.0.0", 8],
  ["169.254.0.0", 16],
  ["172.16.0.0", 12],
  ["192.0.0.0", 24],
  ["192.0.2.0", 24],
  ["192.88.99.0", 24],
  ["192.168.0.0", 16],
  ["198.18.0.0", 15],
  ["198.51.100.0", 24],
  ["203.0.113.0", 24],
  ["224.0.0.0", 4],
  ["240.0.0.0", 4],
])
  reserved4.addSubnet(address, prefix, "ipv4");
const global6 = new BlockList();
global6.addSubnet("2000::", 3, "ipv6");
const reserved6 = new BlockList();
for (const [address, prefix] of [
  ["2001::", 23],
  ["2001:db8::", 32],
  ["2002::", 16],
  ["3fff::", 20],
])
  reserved6.addSubnet(address, prefix, "ipv6");
export function isPublicAddress(address) {
  const family = isIP(address);
  if (family === 4) return !reserved4.check(address, "ipv4");
  if (family === 6)
    return global6.check(address, "ipv6") && !reserved6.check(address, "ipv6");
  return false;
}
function loopback(address) {
  return (
    address === "127.0.0.1" || address === "::1" || address === "localhost"
  );
}
export function readBrowserConfig(env) {
  if (!env.ATRIUM_BROWSER_HOSTS) fail("browser_allowlist_required");
  if (env.ATRIUM_BROWSER_HOSTS.length > 4096) fail("browser_invalid_config");
  let hosts;
  try {
    hosts = JSON.parse(env.ATRIUM_BROWSER_HOSTS);
  } catch {
    fail("browser_invalid_config");
  }
  if (!Array.isArray(hosts) || hosts.length === 0 || hosts.length > 32)
    fail("browser_invalid_config");
  for (const host of hosts) {
    if (
      typeof host !== "string" ||
      host.length > 253 ||
      !host.match(/^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$/) ||
      host.includes("..")
    )
      fail("browser_invalid_config");
    let parsed;
    try {
      parsed = new URL("https://" + host);
    } catch {
      fail("browser_invalid_config");
    }
    if (parsed.hostname !== host) fail("browser_invalid_config");
  }
  const pins = new Map();
  if (env.ATRIUM_BROWSER_IPS) {
    if (env.ATRIUM_BROWSER_IPS.length > 16384) fail("browser_invalid_config");
    let values;
    try {
      values = JSON.parse(env.ATRIUM_BROWSER_IPS);
    } catch {
      fail("browser_invalid_config");
    }
    if (!values || typeof values !== "object" || Array.isArray(values))
      fail("browser_invalid_config");
    for (const [host, addresses] of Object.entries(values)) {
      if (
        !hosts.includes(host) ||
        !Array.isArray(addresses) ||
        addresses.length === 0 ||
        addresses.length > 8 ||
        addresses.some(
          (address) => typeof address !== "string" || !isPublicAddress(address),
        )
      )
        fail("browser_invalid_config");
      pins.set(
        host,
        addresses.map((address) => ({ address, family: isIP(address) })),
      );
    }
  }
  const channel = env.ATRIUM_BROWSER_CHANNEL || "";
  if (channel !== "" && channel !== "chrome") fail("browser_invalid_config");
  return {
    hosts: new Set(hosts),
    pins,
    testLoopback: env.ATRIUM_BROWSER_TEST_ALLOW_LOOPBACK === "1",
    channel,
  };
}
export function validateBrowserURL(raw, config) {
  if (typeof raw !== "string" || raw.length > 2048)
    fail("browser_invalid_request");
  let url;
  try {
    url = new URL(raw);
  } catch {
    fail("browser_url_forbidden");
  }
  const localTest = config.testLoopback && loopback(url.hostname);
  if (
    !config.hosts.has(url.hostname) ||
    url.username ||
    url.password ||
    (!localTest && (url.protocol !== "https:" || url.port)) ||
    (localTest && !["http:", "https:"].includes(url.protocol))
  )
    fail("browser_url_forbidden");
  if (isIP(url.hostname) && !isPublicAddress(url.hostname) && !localTest)
    fail("browser_url_forbidden");
  url.hash = "";
  return url;
}
export async function resolveBrowserHost(
  host,
  config,
  lookup = (hostname) => dns.lookup(hostname, { all: true, verbatim: true }),
) {
  let timer;
  try {
    const answers =
      config.pins?.get(host) ||
      (await Promise.race([
        lookup(host),
        new Promise((_, reject) => {
          timer = setTimeout(
            () => reject(new BrowserError("browser_dns_timeout")),
            5000,
          );
        }),
      ]));
    if (!Array.isArray(answers) || !answers.length || answers.length > 64)
      fail("browser_dns_failed");
    for (const answer of answers) {
      if (
        !isPublicAddress(answer.address) &&
        !(config.testLoopback && loopback(host) && loopback(answer.address))
      )
        fail("browser_address_forbidden");
    }
    const selected = answers.find((a) => isIP(a.address) === 4) || answers[0];
    return { address: selected.address, family: isIP(selected.address) };
  } catch (error) {
    if (error instanceof BrowserError) throw error;
    fail("browser_dns_failed");
  } finally {
    clearTimeout(timer);
  }
}
async function fetchOnce(url, address, signal) {
  const transport = url.protocol === "https:" ? https : http;
  return new Promise((resolveRequest, reject) => {
    let bytes = 0;
    const chunks = [];
    const request = transport.request(
      url,
      {
        method: "GET",
        agent: false,
        autoSelectFamily: false,
        maxHeaderSize: 16384,
        minVersion: "TLSv1.2",
        rejectUnauthorized: true,
        signal: AbortSignal.any([
          AbortSignal.timeout(10000),
          ...(signal ? [signal] : []),
        ]),
        // Never forward browser cookies, authorization, referrers, or proxy settings.
        headers: {
          accept: "text/html,application/xhtml+xml,text/plain;q=0.8",
          "accept-encoding": "identity",
          "user-agent": "AtriumAgent/1.0 (read-only inspection)",
        },
        lookup: (hostname, options, callback) => {
          if (hostname !== url.hostname) {
            callback(new BrowserError("browser_dns_failed"));
            return;
          }
          if (options.all) callback(null, [address]);
          else callback(null, address.address, address.family);
        },
      },
      (response) => {
        const status = response.statusCode || 0;
        if ([301, 302, 303, 307, 308].includes(status)) {
          const location = response.headers.location;
          response.destroy();
          if (typeof location !== "string" || location.length > 2048) {
            reject(new BrowserError("browser_redirect_invalid"));
            return;
          }
          resolveRequest({ location });
          return;
        }
        if (status < 200 || status >= 300) {
          response.destroy();
          reject(new BrowserError("browser_http_failed"));
          return;
        }
        const contentType = String(response.headers["content-type"] || "")
          .split(";")[0]
          .trim()
          .toLowerCase();
        const encoding = response.headers["content-encoding"];
        if (
          !["text/html", "application/xhtml+xml", "text/plain"].includes(
            contentType,
          ) ||
          (encoding && encoding !== "identity")
        ) {
          response.destroy();
          reject(new BrowserError("browser_content_type_forbidden"));
          return;
        }
        if (Number(response.headers["content-length"]) > MAX_DOCUMENT_BYTES) {
          response.destroy();
          reject(new BrowserError("browser_response_too_large"));
          return;
        }
        response.on("data", (chunk) => {
          bytes += chunk.length;
          if (bytes > MAX_DOCUMENT_BYTES) {
            response.destroy();
            reject(new BrowserError("browser_response_too_large"));
            return;
          }
          chunks.push(chunk);
        });
        response.on("end", () =>
          resolveRequest({ body: Buffer.concat(chunks), contentType }),
        );
        response.on("error", () =>
          reject(new BrowserError("browser_transport_failed")),
        );
      },
    );
    request.on("error", (error) =>
      reject(
        error instanceof BrowserError
          ? error
          : new BrowserError(
              error.name === "AbortError"
                ? "browser_timeout"
                : "browser_transport_failed",
            ),
      ),
    );
    request.end();
  });
}
export async function fetchBrowserDocument(raw, config, signal) {
  let url = validateBrowserURL(raw, config);
  for (let redirects = 0; redirects <= 3; redirects++) {
    if (signal?.aborted) fail("browser_timeout");
    const address = await resolveBrowserHost(url.hostname, config);
    const response = await fetchOnce(url, address, signal);
    if (response.location) {
      if (redirects === 3) fail("browser_redirect_limit");
      let target;
      try {
        target = new URL(response.location, url).href;
      } catch {
        fail("browser_redirect_invalid");
      }
      url = validateBrowserURL(target, config);
      continue;
    }
    return { ...response, url: url.href };
  }
  fail("browser_redirect_limit");
}
export async function inspectBrowser(input, config) {
  if (
    !input ||
    typeof input !== "object" ||
    Array.isArray(input) ||
    Object.keys(input).some((key) => key !== "url")
  )
    fail("browser_invalid_request");
  validateBrowserURL(input.url, config);
  const controller = new AbortController();
  let browser, isolatedHome;
  const abort = () => {
    controller.abort();
    if (browser) void browser.close().catch(() => {});
  };
  const deadline = setTimeout(abort, 35000);
  process.once("SIGTERM", abort);
  process.once("SIGINT", abort);
  try {
    const document = await fetchBrowserDocument(
      input.url,
      config,
      controller.signal,
    );
    if (controller.signal.aborted) fail("browser_timeout");
    const { chromium } = await import("playwright");
    isolatedHome = await mkdtemp(join(tmpdir(), "atrium-browser-"));
    browser = await chromium.launch({
      headless: true,
      chromiumSandbox: true,
      timeout: 15000,
      ...(config.channel ? { channel: config.channel } : {}),
      env: {
        PATH: process.env.PATH || "/usr/bin:/bin",
        HOME: isolatedHome,
        TMPDIR: isolatedHome,
      },
      args: [
        "--disable-extensions",
        "--dns-prefetch-disable",
        "--host-resolver-rules=MAP * ~NOTFOUND",
        "--disable-background-networking",
        "--no-first-run",
      ],
    });
    if (controller.signal.aborted) fail("browser_timeout");
    const context = await browser.newContext({
      javaScriptEnabled: false,
      offline: true,
      acceptDownloads: false,
      serviceWorkers: "block",
      permissions: [],
    });
    const page = await context.newPage();
    // Rendering never fetches resources: only the pinned, checked document is fulfilled.
    await context.route("**/*", async (route) => {
      const request = route.request();
      if (
        request.isNavigationRequest() &&
        request.frame() === page.mainFrame() &&
        request.url() === document.url &&
        request.method() === "GET"
      ) {
        await route.fulfill({
          status: 200,
          body: document.body,
          headers: {
            "content-type": document.contentType + "; charset=utf-8",
            "x-dns-prefetch-control": "off",
            "content-security-policy":
              "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-src 'none'",
          },
        });
      } else await route.abort("blockedbyclient");
    });
    await page.goto(document.url, {
      waitUntil: "domcontentloaded",
      timeout: 10000,
    });
    const result = await page.evaluate((max) => {
      const text = (document.body?.innerText || "")
        .replace(/\n{3,}/g, "\n\n")
        .trim();
      return {
        title: document.title.slice(0, 500),
        text: text.slice(0, max),
        truncated: text.length > max,
      };
    }, MAX_TEXT_CHARACTERS);
    if (controller.signal.aborted) fail("browser_timeout");
    return {
      text: result.text,
      summary: (
        "Inspected public page: " +
        (result.title || new URL(document.url).hostname)
      ).slice(0, 700),
      data: {
        url: document.url,
        title: result.title,
        characters: result.text.length,
        truncated: result.truncated,
        scripts_enabled: false,
        renderer_offline: true,
        chromium_sandbox: true,
        network_policy: "allowlisted_https_pinned_dns",
      },
    };
  } catch (error) {
    if (error instanceof BrowserError) throw error;
    fail(
      controller.signal.aborted
        ? "browser_timeout"
        : "browser_inspection_failed",
    );
  } finally {
    clearTimeout(deadline);
    process.removeListener("SIGTERM", abort);
    process.removeListener("SIGINT", abort);
    if (browser) await browser.close().catch(() => {});
    if (isolatedHome) await rm(isolatedHome, { recursive: true, force: true });
  }
}
async function main() {
  let watchdog = setTimeout(() => {
    process.stderr.write('{"error":{"code":"browser_input_timeout"}}\n');
    process.exit(2);
  }, 10000);
  try {
    const chunks = [];
    let bytes = 0;
    for await (const chunk of process.stdin) {
      bytes += chunk.length;
      if (bytes > MAX_INPUT_BYTES) fail("browser_invalid_request");
      chunks.push(chunk);
    }
    clearTimeout(watchdog);
    let input;
    try {
      input = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    } catch {
      fail("browser_invalid_request");
    }
    const result = await inspectBrowser(input, readBrowserConfig(process.env));
    process.stdout.write(JSON.stringify(result) + "\n");
  } catch (error) {
    clearTimeout(watchdog);
    const code = error instanceof BrowserError ? error.code : "browser_failed";
    process.stderr.write(JSON.stringify({ error: { code } }) + "\n");
    process.exitCode = 2;
  }
}
if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href
)
  await main();
