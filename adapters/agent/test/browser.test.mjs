import assert from "node:assert/strict";
import { createServer } from "node:http";
import test from "node:test";

const adapter = await import("../browser.mjs").catch(() => null);

test("browser implementation is available", () => assert.ok(adapter));

function config(hosts = ["docs.example.org"], extra = {}) {
  return adapter.readBrowserConfig({
    ATRIUM_BROWSER_HOSTS: JSON.stringify(hosts),
    ...extra,
  });
}

test("requires an exact explicit allowlist and HTTPS without URL credentials", () => {
  assert.ok(adapter);
  assert.throws(
    () => adapter.readBrowserConfig({}),
    /browser_allowlist_required/,
  );
  assert.throws(() => config(["*.example.org"]), /browser_invalid_config/);
  const cfg = config();
  assert.equal(
    adapter.validateBrowserURL(
      "https://docs.example.org/read?q=1#fragment",
      cfg,
    ).href,
    "https://docs.example.org/read?q=1",
  );
  for (const url of [
    "http://docs.example.org",
    "https://user:pass@docs.example.org",
    "https://docs.example.org:444",
    "https://docs.example.org.attacker.test",
    "https://127.0.0.1",
    "file:///etc/passwd",
  ])
    assert.throws(() => adapter.validateBrowserURL(url, cfg));
});

test("rejects private, metadata, mapped, documentation and reserved addresses", () => {
  assert.ok(adapter);
  for (const address of [
    "127.0.0.1",
    "10.0.0.1",
    "100.64.0.1",
    "169.254.169.254",
    "172.16.2.1",
    "192.168.2.1",
    "192.0.2.1",
    "198.18.0.1",
    "224.0.0.1",
    "0.0.0.0",
    "255.255.255.255",
    "::1",
    "::ffff:127.0.0.1",
    "fe80::1",
    "fc00::1",
    "2001:db8::1",
    "2002:7f00:1::",
  ])
    assert.equal(adapter.isPublicAddress(address), false, address);
  for (const address of [
    "1.1.1.1",
    "8.8.8.8",
    "2606:4700:4700::1111",
    "2001:4860:4860::8888",
  ])
    assert.equal(adapter.isPublicAddress(address), true, address);
});

test("fails closed when any DNS result is private", async () => {
  assert.ok(adapter);
  await assert.rejects(
    adapter.resolveBrowserHost("docs.example.org", config(), async () => [
      { address: "1.1.1.1", family: 4 },
      { address: "127.0.0.1", family: 4 },
    ]),
    /browser_address_forbidden/,
  );
  const answer = await adapter.resolveBrowserHost(
    "docs.example.org",
    config(),
    async () => [{ address: "1.1.1.1", family: 4 }],
  );
  assert.equal(answer.address, "1.1.1.1");
});

test("test loopback opt-in never permits other private networks", () => {
  assert.ok(adapter);
  const cfg = config(["127.0.0.1", "169.254.169.254"], {
    ATRIUM_BROWSER_TEST_ALLOW_LOOPBACK: "1",
  });
  assert.equal(
    adapter.validateBrowserURL("http://127.0.0.1:1234/path", cfg).port,
    "1234",
  );
  assert.throws(() =>
    adapter.validateBrowserURL("http://169.254.169.254", cfg),
  );
});

async function fixture(t) {
  const requests = [];
  const server = createServer((req, res) => {
    requests.push({
      url: req.url,
      authorization: req.headers.authorization,
      cookie: req.headers.cookie,
    });
    if (req.url === "/redirect") {
      res.writeHead(302, {
        location: "/page",
        "set-cookie": "sensitive=redirect-cookie",
      });
      res.end();
      return;
    }
    if (req.url === "/escape") {
      res.writeHead(302, {
        location: "http://169.254.169.254/latest/meta-data/",
      });
      res.end();
      return;
    }
    if (req.url === "/large") {
      res.writeHead(200, { "content-type": "text/html" });
      res.end("x".repeat(2 * 1024 * 1024 + 1));
      return;
    }
    if (req.url === "/secret") {
      res.writeHead(500);
      res.end("must never be requested");
      return;
    }
    res.writeHead(200, {
      "content-type": "text/html",
      "set-cookie": "sensitive=should-not-persist",
    });
    res.end(
      '<!doctype html><title>Synthetic Atrium browser task</title><main><h1>Public source</h1><p>Read-only evidence.</p><script>document.body.innerHTML="SCRIPT RAN";fetch("/secret")</script><img src="/secret"></main>',
    );
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => server.close(resolve)));
  const origin = "http://127.0.0.1:" + server.address().port;
  return {
    origin,
    requests,
    cfg: config(["127.0.0.1"], {
      ATRIUM_BROWSER_TEST_ALLOW_LOOPBACK: "1",
      ATRIUM_BROWSER_CHANNEL: process.env.ATRIUM_BROWSER_CHANNEL || "",
    }),
  };
}

test("bounded transport follows safe redirects and rejects metadata redirects", async (t) => {
  assert.ok(adapter);
  const { origin, cfg, requests } = await fixture(t);
  const response = await adapter.fetchBrowserDocument(
    origin + "/redirect",
    cfg,
  );
  assert.equal(response.url, origin + "/page");
  assert.match(response.body.toString(), /Read-only evidence/);
  assert.equal(
    requests.some((request) => request.authorization || request.cookie),
    false,
  );
  await assert.rejects(
    adapter.fetchBrowserDocument(origin + "/escape", cfg),
    /browser_url_forbidden/,
  );
  await assert.rejects(
    adapter.fetchBrowserDocument(origin + "/large", cfg),
    /browser_response_too_large/,
  );
});

test(
  "real isolated browser extracts text without running scripts or fetching resources",
  { skip: process.env.ATRIUM_BROWSER_E2E !== "1" },
  async (t) => {
    assert.ok(adapter);
    const { origin, cfg, requests } = await fixture(t);
    const result = await adapter.inspectBrowser({ url: origin + "/page" }, cfg);
    assert.match(result.text, /Read-only evidence/);
    assert.doesNotMatch(result.text, /SCRIPT RAN/);
    assert.equal(result.data.title, "Synthetic Atrium browser task");
    assert.equal(result.data.scripts_enabled, false);
    assert.equal(result.data.renderer_offline, true);
    assert.equal(result.data.chromium_sandbox, true);
    assert.equal(
      requests.some((request) => request.url === "/secret"),
      false,
    );
    assert.equal(
      requests.some((request) => request.authorization || request.cookie),
      false,
    );
    assert.equal(result.data.url, origin + "/page");
  },
);

test("public operator pins bypass fake DNS without weakening private-address policy", async () => {
  const cfg = config(["docs.example.org"], {
    ATRIUM_BROWSER_IPS: JSON.stringify({ "docs.example.org": ["1.1.1.1"] }),
  });
  const selected = await adapter.resolveBrowserHost(
    "docs.example.org",
    cfg,
    async () => {
      throw Error("DNS must not be used");
    },
  );
  assert.equal(selected.address, "1.1.1.1");
  for (const pins of [
    { "docs.example.org": ["198.18.0.1"] },
    { "attacker.example": ["1.1.1.1"] },
    { "docs.example.org": [] },
    { "docs.example.org": ["not-an-ip"] },
  ])
    assert.throws(
      () =>
        config(["docs.example.org"], {
          ATRIUM_BROWSER_IPS: JSON.stringify(pins),
        }),
      /browser_invalid_config/,
    );
});
