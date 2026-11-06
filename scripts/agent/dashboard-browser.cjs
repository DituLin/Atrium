// Synthetic end-to-end acceptance. Run through dashboard-smoke.py.
const { chromium } = require(
  process.env.ATRIUM_PLAYWRIGHT_MODULE ||
    require("node:path").join(__dirname, "../e2e/node_modules/playwright"),
);
const fs = require("node:fs");
(async () => {
  const browser = await chromium.launch({
    headless: true,
    ...(process.env.ATRIUM_BROWSER_CHANNEL
      ? { channel: process.env.ATRIUM_BROWSER_CHANNEL }
      : {}),
  });
  let page = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
  await page.emulateMedia({ reducedMotion: "reduce" });
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.goto(process.env.ATRIUM_TEST_ORIGIN);
  await page.waitForLoadState("networkidle");
  if (!(await page.locator("#unlock-panel").isVisible()))
    throw Error("missing unlock");
  const token = fs.readFileSync(
    process.env.ATRIUM_TEST_STATE + "/dashboard.token",
    "utf8",
  );
  await page.locator("#token").fill(token);
  await page.getByRole("button", { name: "连接 →", exact: true }).click();
  await page.locator("#workspace").waitFor({ state: "visible" });
  await page.getByRole("button", { name: "＋ 新建任务", exact: true }).click();
  await page.locator("#task-title").fill("准备下周家庭日程 · 合成验证");
  await page.locator("#task-kind").selectOption("context.digest");
  await page
    .locator("#task-text")
    .fill(
      "# Synthetic household planning\n- [ ] 整理下周活动计划\n- [ ] 草拟家庭会议议程\nOnly synthetic material.",
    );
  await page
    .getByRole("button", { name: "加入任务中心 →", exact: true })
    .click();
  await page.locator("#create-dialog").waitFor({ state: "hidden" });
  await page
    .locator(".task-row")
    .filter({ hasText: "准备下周家庭日程" })
    .waitFor();
  for (let i = 0; i < 20; i++) {
    await page.getByRole("button", { name: "↻ 刷新", exact: true }).click();
    if (await page.locator(".task-row .badge.succeeded").count()) break;
    await page.waitForTimeout(500);
  }
  await page
    .locator(".task-row")
    .filter({ hasText: "准备下周家庭日程" })
    .click();
  const downloadReady = page.waitForEvent("download");
  await page.getByRole("button", { name: /^↓ 下载/ }).click();
  const download = await downloadReady;
  if (
    !fs
      .readFileSync(await download.path(), "utf8")
      .includes("Synthetic household planning")
  )
    throw Error("download did not contain verified source");
  await page
    .getByRole("button", { name: "提交交付确认 →", exact: true })
    .click();
  await page
    .getByRole("button", { name: "加入任务中心 →", exact: true })
    .click();
  await page.locator("#create-dialog").waitFor({ state: "hidden" });
  await page.locator("[data-view=outbox]").click();
  await page
    .getByRole("button", { name: "查看具体操作 →", exact: true })
    .first()
    .click();
  await page
    .getByRole("button", { name: "确认本地交付 →", exact: true })
    .click();
  await page.locator("#detail-dialog").waitFor({ state: "hidden" });
  await page.locator("[data-view=tasks]").click();
  for (let i = 0; i < 30; i++) {
    await page.getByRole("button", { name: "↻ 刷新", exact: true }).click();
    if ((await page.locator(".task-row .badge.succeeded").count()) === 2) break;
    await page.waitForTimeout(500);
  }
  if ((await page.locator(".task-row .badge.succeeded").count()) !== 2)
    throw Error("approved delivery did not complete");
  await page.locator("[data-view=overview]").click();
  if (process.env.ATRIUM_SCREENSHOTS)
    await page.screenshot({
      path: process.env.ATRIUM_SCREENSHOTS + "/desktop.png",
      fullPage: true,
      animations: "disabled",
    });
  // Presentation-only fixture: verify explicit external-model sharing language
  // without configuring a provider, invoking a model, or granting an approval.
  await page.route("**/api/snapshot", async (route) => {
    const response = await route.fetch();
    const data = await response.json();
    const source = data.tasks.find((task) => task.kind === "context.digest");
    data.outbox = [
      {
        id: "synthetic-model-approval",
        task_id: source.id,
        title: "Synthetic external model sharing",
        status: "pending",
        digest: "a".repeat(64),
        expires_at: new Date(Date.now() + 60000).toISOString(),
        payload: {
          kind: "document.draft",
          input: { text: "Synthetic data only" },
          dependencies: [
            {
              task_id: source.id,
              title: source.title,
              summary_excerpt: "Synthetic completed evidence",
              result_sha256: "b".repeat(64),
              artifacts_preview: source.result.artifacts,
            },
          ],
        },
      },
    ];
    await route.fulfill({ response, json: data });
  });
  await page.getByRole("button", { name: "↻ 刷新", exact: true }).click();
  await page.locator("[data-view=outbox]").click();
  await page
    .getByRole("button", { name: "查看具体操作 →", exact: true })
    .click();
  if (
    !(await page
      .getByRole("button", { name: "确认共享资料并执行 →", exact: true })
      .isVisible())
  )
    throw Error("missing explicit external sharing approval");
  await page
    .getByRole("button", { name: "查看完整证据 →", exact: true })
    .click();
  await page
    .getByRole("button", { name: /^↓ 下载/ })
    .first()
    .waitFor({ state: "visible" });
  await page.unroute("**/api/snapshot");
  await page.close();
  page = await browser.newPage({ viewport: { width: 390, height: 844 } });
  await page.emulateMedia({ reducedMotion: "reduce" });
  page.on("pageerror", (e) => errors.push(e.message));
  await page.goto(process.env.ATRIUM_TEST_ORIGIN);
  await page.waitForLoadState("networkidle");
  await page.locator("#token").fill(token);
  await page.getByRole("button", { name: "连接 →", exact: true }).click();
  await page.locator("#workspace").waitFor({ state: "visible" });
  if (process.env.ATRIUM_SCREENSHOTS)
    await page.screenshot({
      path: process.env.ATRIUM_SCREENSHOTS + "/mobile.png",
      fullPage: false,
      animations: "disabled",
    });
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth > window.innerWidth,
  );
  if (overflow) throw Error("mobile horizontal overflow");
  await page.locator("[data-view=tasks]").click();
  await page
    .getByRole("button", { name: "加载更早的任务历史 ↓", exact: true })
    .click();
  await page.locator("[data-view=audit]").click();
  if (
    !(await page
      .getByRole("heading", { name: "执行尝试", exact: true })
      .count())
  )
    throw Error("missing run history");
  await page.reload();
  await page.locator("#token").fill(token);
  await page.getByRole("button", { name: "连接 →", exact: true }).click();
  await page.locator("#workspace").waitFor({ state: "visible" });
  await page.locator("[data-view=tasks]").click();
  let release;
  const held = new Promise((resolve) => {
    release = resolve;
  });
  let requested;
  const requestStarted = new Promise((resolve) => {
    requested = resolve;
  });
  await page.route("**/api/tasks/history?**", async (route) => {
    const response = await route.fetch();
    requested();
    await held;
    await route.fulfill({ response });
  });
  await page
    .getByRole("button", { name: "加载更早的任务历史 ↓", exact: true })
    .click();
  await requestStarted;
  await page.locator("#lock-mobile").click();
  release();
  await page.waitForTimeout(300);
  if (await page.locator("#content").textContent())
    throw Error("history repopulated after lock");
  if (!(await page.locator("#unlock-panel").isVisible()))
    throw Error("lock failed");
  if (await page.evaluate(() => localStorage.length || sessionStorage.length))
    throw Error("unexpected browser persistence");
  if (errors.length) throw Error(JSON.stringify(errors));
  console.log(
    JSON.stringify({
      desktop: true,
      mobile: true,
      horizontalOverflow: false,
      create: true,
      artifactDownload: true,
      artifactReview: true,
      approval: true,
      approvedDelivery: true,
      modelSharingPresentation: true,
      history: true,
      runLog: true,
      lock: true,
      historyLockRace: true,
      consoleErrors: errors.length,
    }),
  );
  await browser.close();
})().catch((e) => {
  console.error(e.message);
  process.exit(1);
});
