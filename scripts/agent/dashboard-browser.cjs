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
  const contextEnabled = Boolean(process.env.ATRIUM_TEST_CONTEXT_SOURCE);
  const refreshPage = async () => {
    await page.getByRole("button", { name: "↻ 刷新", exact: true }).click();
    await page.waitForFunction(() => !document.getElementById("refresh").disabled);
  };
  const waitForContext = async (predicate) => {
    const deadline = Date.now() + 30000;
    while (Date.now() < deadline) {
      const response = await page.request.get(process.env.ATRIUM_TEST_ORIGIN + "/api/snapshot", {
        headers: { Authorization: "Bearer " + token },
      });
      if (!response.ok()) throw Error("context snapshot request failed");
      const data = await response.json();
      if (Array.isArray(data.context) && predicate(data.context)) return data;
      await page.waitForTimeout(200);
    }
    throw Error("real context ledger did not reach expected state");
  };
  if (contextEnabled) {
    const initial = await waitForContext((items) => items.length === 6);
    if (initial.context_count !== 6 || initial.context_truncated) throw Error("wrong context count");
    await refreshPage();
    await page.locator("[data-view=context]").click();
    await page.locator(".context-card").first().waitFor();
    if (!(await page.locator(".context-card").first().innerText()).includes("Synthetic urgent task"))
      throw Error("active context priority ordering incorrect");
    const conflict = page.locator(".context-card").filter({ hasText: "Synthetic conflicting task" });
    if (!(await conflict.innerText()).includes("状态冲突 · 待核对")) throw Error("conflict not explicit");
    await conflict.locator("summary").click();
    if ((await conflict.locator(".context-evidence-row").count()) !== 2) throw Error("conflicting evidence missing");
    await refreshPage();
    if (!(await conflict.locator("details").getAttribute("open") !== null)) throw Error("refresh collapsed evidence");
    if (!(await page.locator("#content").innerText()).includes("截止：2000-01-01")) throw Error("due date missing");
    if (!(await page.locator("#content").innerText()).includes("来源基础优先级")) throw Error("priority reasons missing");
    if (await page.locator("#content img").count()) throw Error("context interpreted as HTML");
    const literal = page.locator(".context-card").filter({ hasText: "Synthetic literal" });
    if (!(await literal.innerText()).includes("<img src=x onerror=alert(1)>")) throw Error("source literal lost");
    if (await page.locator(".context-card button").count()) throw Error("context unexpectedly editable");
    fs.writeFileSync(process.env.ATRIUM_TEST_CONTEXT_SOURCE,
      fs.readFileSync(process.env.ATRIUM_TEST_CONTEXT_SOURCE, "utf8").replace("- [ ] Synthetic disappearing task\n", ""));
    await waitForContext((items) => items.some((item) => item.text === "Synthetic disappearing task" && item.state === "not_observed" && item.present === false));
    await refreshPage();
    const missing = page.locator(".context-card").filter({ hasText: "Synthetic disappearing task" });
    if (!(await missing.innerText()).includes("本次未观察到") || (await missing.innerText()).includes("来源明确完成"))
      throw Error("missing context treated as completion");
    await missing.locator("summary").click();
    if (!(await missing.innerText()).includes("原文第 7 行")) throw Error("missing context lost prior evidence");
    await page.evaluate(() => window.scrollTo(0, 0));
    if (process.env.ATRIUM_SCREENSHOTS) await page.screenshot({ path: process.env.ATRIUM_SCREENSHOTS + "/context-desktop.png", fullPage: true, animations: "disabled" });
    // Presentation-only variants; the source/ledger checks above are real.
    let contextPresentation = "truncated";
    await page.route("**/api/snapshot", async (route) => {
      const response = await route.fetch();
      const data = await response.json();
      if (contextPresentation === "truncated") {
        data.context_count = 506;
        data.context_truncated = true;
      } else if (contextPresentation === "structured") {
        data.context=[{id:"synthetic-json-context",source:"atrium:family.members",key:"demo",text:"Synthetic JSON fact",kind:"fact",state:"observed",present:true,priority:30,reasons:[],evidence:[{type:"json",tool:"home_list_family_members",pointer:"/data/members/0/name",value:"<img src=x onerror=alert(1)>"}]}];
        data.context_count=1; data.context_truncated=false;
        data.context_sources=[{source:"atrium:family.members",active:true,generation:1,availability:"available",metadata:{tool:"home_list_family_members",fresh_until:"2000-01-01T00:00:00Z",coverage_complete:false,has_more:true}}];
      } else {
        data.context = [];
        data.context_count = 0;
        data.context_truncated = false;
      }
      await route.fulfill({ response, json: data });
    });
    await refreshPage();
    if (!(await page.locator(".context-count").innerText()).includes("共 506 项") ||
        !(await page.locator("#content").innerText()).includes("未显示的记录不代表不存在"))
      throw Error("truncated context presentation missing");
    contextPresentation = "empty";
    await refreshPage();
    if (!(await page.locator("#content").innerText()).includes("这不代表没有待办")) throw Error("empty context implies no tasks");
    contextPresentation = "structured";
    await refreshPage();
    await page.locator(".context-card summary").click();
    const structuredText=await page.locator("#content").innerText();
    if(!structuredText.includes("已过期") || !structuredText.includes("来源当前不可用") || !structuredText.includes("JSON pointer /data/members/0/name") || !structuredText.includes("存在后续页")) throw Error("structured source freshness or evidence missing");
    if(await page.locator("#content img").count()) throw Error("JSON evidence interpreted as HTML");
    await page.unroute("**/api/snapshot");
    await refreshPage();
    await page.locator("[data-view=overview]").click();
  }
  await page.getByRole("button", { name: "＋ 新建任务", exact: true }).click();
  if(await page.locator('#task-kind option[value="public.monitor.fetch"], #task-kind option[value="public.monitor.report"]').count()) throw Error("host-only monitor capability exposed in manual creation");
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
    if (await page.locator(".task-row").filter({ hasText: "准备下周家庭日程 · 合成验证" }).locator(".badge.succeeded").count()) break;
    await page.waitForTimeout(500);
  }
  await page
    .locator(".task-row")
    .filter({ hasText: "准备下周家庭日程" })
    .click();
  await page.getByRole("button", { name: /^↓ 下载/ }).waitFor({ state: "visible" });
  await page.locator(".task-assessment").getByText(/本项执行已结束/).waitFor();
  const assessmentText=await page.locator(".task-assessment").innerText();
  if (!assessmentText.includes("L1") || !assessmentText.includes("尚未执行提取出的待办") || !assessmentText.includes("历史登记 L1")) throw Error("task contract confused with autonomous goal completion");
  // Presentation failure must replace a previous assessment, not reuse it.
  await page.locator('#detail-dialog [data-close="detail-dialog"]').click();
  await page.route("**/api/tasks/*/assessment", route => route.fulfill({status:503,contentType:"application/json",body:'{"error":"internal_error"}'}));
  await page.locator(".task-row").filter({hasText:"准备下周家庭日程"}).click();
  await page.locator(".task-assessment").getByText(/无法获取当前判断/).waitFor();
  if ((await page.locator(".task-assessment").innerText()).includes("本项执行已结束")) throw Error("stale assessment survived failed refresh");
  await page.unroute("**/api/tasks/*/assessment");
  await page.locator('#detail-dialog [data-close="detail-dialog"]').click();
  await page.locator(".task-row").filter({hasText:"准备下周家庭日程"}).click();
  await page.locator(".task-assessment").getByText(/本项执行已结束/).waitFor();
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
    if (await page.locator(".task-row").filter({ hasText: "交付确认：准备下周家庭日程" }).locator(".badge.succeeded").count()) break;
    await page.waitForTimeout(500);
  }
  if (!(await page.locator(".task-row").filter({ hasText: "交付确认：准备下周家庭日程" }).locator(".badge.succeeded").count()))
    throw Error("approved delivery did not complete");
  await page.locator("[data-view=overview]").click();
  if (process.env.ATRIUM_SCREENSHOTS)
    await page.screenshot({
      path: process.env.ATRIUM_SCREENSHOTS + "/desktop.png",
      fullPage: true,
      animations: "disabled",
    });
  // First verify actual sampler and actual synthetic task outcome through the authenticated API.
  const observationsResponse = await page.request.get(process.env.ATRIUM_TEST_ORIGIN + "/api/observability", { headers: { Authorization: "Bearer " + token } });
  if (!observationsResponse.ok()) throw Error("real observation API unavailable");
  const actualObservability = await observationsResponse.json();
  if (!(actualObservability.observation_report?.sample_count >= 1) || !actualObservability.observation_report.latest) throw Error("real background sampler has no observation");
  if (actualObservability.runner_environment?.state !== "unconfigured") throw Error("synthetic daemon must report runner explicitly unconfigured");
  const digestHealth = actualObservability.capability_health?.find(entry => entry.name === "context.digest");
  if (digestHealth?.state !== "succeeded" || !digestHealth.latest?.run_id || !digestHealth.last_success) throw Error("completed synthetic task has no current-policy evidence");
  // The real authenticated endpoint is checked first; rich states below are
  // synthetic presentation fixtures and never fetch a public URL or run a model.
  const monitorResponse = await page.request.get(process.env.ATRIUM_TEST_ORIGIN + "/api/public-monitors", {headers:{Authorization:"Bearer "+token}});
  if (!monitorResponse.ok()) throw Error("real public-monitor API unavailable");
  const realMonitors = await monitorResponse.json();
  if (!Array.isArray(realMonitors.monitors) || !Array.isArray(realMonitors.cycles)) throw Error("invalid real monitor response");
  const monitorSnapshot = await (await page.request.get(process.env.ATRIUM_TEST_ORIGIN+"/api/snapshot", {headers:{Authorization:"Bearer "+token}})).json();
  const monitorLinkedTask = monitorSnapshot.tasks.find(task => task.title.includes("准备下周家庭日程"));
  if(!monitorLinkedTask) throw Error("monitor task link fixture absent");
  let monitorMode="normal", monitorConflict=false, monitorMutations=[];
  const monitorFixture={monitors:[
    {id:"synthetic-monitor",title:"Synthetic continuous <img src=x onerror=alert(1)>",state:"active",generation:7,interval_seconds:300,priority:50,consecutive_failures:0,next_due_at:new Date(Date.now()+300000).toISOString(),last_accepted_cycle_id:"synthetic-changed",sources:[{id:"release",url:"https://example.com/release?literal=<img src=x>"}]},
    {id:"synthetic-review",title:"Synthetic needs review",state:"needs_review",generation:3,interval_seconds:300,consecutive_failures:3,next_due_at:null,sources:[]},
    {id:"synthetic-retired",title:"Synthetic retired goal",state:"retired",generation:9,interval_seconds:300,consecutive_failures:0,next_due_at:null,sources:[]}
  ],cycles:[
    ...["initial","changed","unchanged"].map(classification=>({id:"synthetic-"+classification,monitor_id:"synthetic-monitor",state:"accepted",classification,generation:7,created_at:new Date().toISOString(),finished_at:new Date().toISOString(),tasks:{release:monitorLinkedTask.id},report_task_id:monitorLinkedTask.id})),
    {id:"synthetic-failed",monitor_id:"synthetic-monitor",state:"failed",generation:7,error_code:"source_failed",tasks:{},created_at:new Date().toISOString()}
  ],next_cursor:""};
  await page.route("**/api/public-monitors**", async route=>{
    const req=route.request();
    if(req.method()==="POST") {
      const body=req.postDataJSON();monitorMutations.push(body);
      if(monitorConflict) {monitorConflict=false;monitorFixture.monitors[0].generation++;await route.fulfill({status:409,contentType:"application/json",body:'{"error":"state_conflict"}'});return;}
      if(body.generation!==monitorFixture.monitors[0].generation) throw Error("UI used stale monitor generation");
      monitorFixture.monitors[0].state=req.url().endsWith("/pause")?"paused":"active";
      monitorFixture.monitors[0].generation++;
      await route.fulfill({status:200,contentType:"application/json",body:'{"ok":true}'});return;
    }
    if(monitorMode==="error") await route.fulfill({status:503,contentType:"application/json",body:'{"error":"internal_error"}'});
    else await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(monitorFixture)});
  });
  await page.locator("[data-view=monitors]").click();
  const monitorCard=page.locator('.monitor-card[data-monitor-id="synthetic-monitor"]');
  await monitorCard.waitFor();
  if(await page.locator("#content img").count()) throw Error("monitor data interpreted as HTML");
  if(!(await page.locator("#content").innerText()).includes("一次周期完成不代表长期目标结束")) throw Error("ongoing goal conflated with completed cycle");
  await monitorCard.locator(".monitor-history summary").click();
  for(const text of ["首次建立基线","检测到变化","未检测到变化","检查失败"]) if(!(await monitorCard.innerText()).includes(text)) throw Error("missing monitor classification "+text);
  await monitorCard.getByRole("button",{name:"查看报告与成果 ↗",exact:true}).first().click();
  await page.locator("#detail-dialog").waitFor({state:"visible"});
  if(!(await page.locator("#detail-title").innerText()).includes("准备下周家庭日程")) throw Error("monitor report task did not use existing detail UI");
  await page.locator('#detail-dialog [data-close="detail-dialog"]').click();
  await monitorCard.getByRole("button",{name:"暂停",exact:true}).click();
  await monitorCard.getByRole("button",{name:"恢复",exact:true}).waitFor();
  if(monitorMutations[0].generation!==7) throw Error("pause not generation-bound");
  monitorConflict=true;
  await monitorCard.getByRole("button",{name:"恢复",exact:true}).click();
  await page.locator("#notice").getByText(/状态已变化/).waitFor();
  if(!(await monitorCard.innerText()).includes("已暂停")) throw Error("conflicted resume applied optimistically");
  await monitorCard.getByRole("button",{name:"恢复",exact:true}).click();
  await monitorCard.getByRole("button",{name:"暂停",exact:true}).waitFor();
  if(await page.locator('.monitor-card[data-monitor-id="synthetic-retired"] button').count()) throw Error("retired monitor has controls");
  await page.setViewportSize({width:390,height:844});
  if(await page.evaluate(()=>document.documentElement.scrollWidth>window.innerWidth)) throw Error("monitor mobile overflow");
  if(process.env.ATRIUM_SCREENSHOTS) await page.screenshot({path:process.env.ATRIUM_SCREENSHOTS+"/monitors-mobile.png",fullPage:true,animations:"disabled"});
  await page.setViewportSize({width:1440,height:1000});
  monitorMode="error";await refreshPage();
  await page.getByText(/无法获取持续目标/).waitFor();
  if(await page.locator(".monitor-card").count()) throw Error("monitor fetch error retained stale cards");
  await page.unroute("**/api/public-monitors**");
  await page.locator("[data-view=observability]").click();
  await page.getByRole("heading", { name: "最近一次采样", exact: true }).waitFor();
  let observationText = await page.locator("#content").innerText();
  for (const phrase of ["采样覆盖不等于连续运行或健康时长", "进程采样覆盖时长", "采样年龄（相对报告时间）", "未采集 · 未知"])
    if (!observationText.includes(phrase)) throw Error("observation boundary missing " + phrase);
  if (process.env.ATRIUM_SCREENSHOTS) await page.screenshot({ path: process.env.ATRIUM_SCREENSHOTS + "/observability-desktop.png", fullPage: true, animations: "disabled" });
  // Explicit presentation fixtures for situations not manufactured in the live ledger.
  let observationMode = "stale";
  const observationFixture = () => {
    const data = structuredClone(actualObservability), report = data.observation_report;
    data.runner_environment={state:observationMode==="clock"?"invalid":"stale",reason:observationMode==="clock"?"status_future_observation":"status_stale",checked_at:"2026-11-07T12:00:00Z",recorded_state:"ready",observed_at:"2026-11-07T11:50:00Z",age_seconds:600,vm_state:"Running",docker_ready:true,image_ready:true,isolation_verified:true,attempt_count_hour:1,controller_version:"a".repeat(64)};
    if(observationMode==="clock") { delete data.runner_environment.docker_ready;delete data.runner_environment.image_ready;delete data.runner_environment.isolation_verified;delete data.runner_environment.recorded_state; }
    report.generated_at = "2026-11-07T12:00:00Z";
    if (observationMode === "empty") { report.sample_count = 0; delete report.latest; delete report.first_observed_at; delete report.last_observed_at; return data; }
    report.latest.observed_at = observationMode === "clock" ? "2026-11-07T12:01:00Z" : "2026-11-07T11:50:00Z";
    report.latest.counts.run_budget_limit = 7; report.latest.counts.run_budget_exhausted = true;
    report.latest.storage = { bytes: 1234, files: 2, complete: false, error_code: "synthetic_<img src=x onerror=alert(1)>" };
    report.truncated = true; report.pruned_by_count = 12; report.pruned_by_age = 7; report.discontinuities = 2;
    report.clock_anomalies = observationMode === "clock" ? 1 : 0; report.largest_gap_ms = 600000;
    data.capability_health.slice(0, 4).forEach((entry, index) => {
      entry.state = ["unknown", "succeeded", "failed", "interrupted"][index]; entry.configured = true;
      const record = { run_id: "synthetic-run", task_id: "synthetic-task", policy_digest: "a".repeat(64), outcome: entry.state, at: report.generated_at, sequence: 2, error_code: "synthetic_<img src=x onerror=alert(1)>" };
      delete entry.latest; delete entry.last_success; delete entry.last_failure; delete entry.historical_latest;
      if (index === 0) entry.historical_latest = { ...record, outcome: "succeeded", policy_digest: "b".repeat(64) };
      else entry.latest = record;
    });
    return data;
  };
  await page.route("**/api/observability", route => observationMode === "error" ? route.fulfill({ status: 503, contentType: "application/json", body: '{"error":"synthetic_unavailable"}' }) : route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(observationFixture()) }));
  await refreshPage();
  observationText = await page.locator("#content").innerText();
  for (const phrase of ["超过两个采样周期", "滚动一小时执行次数上限", "采样时已用尽", "部分采样 · 仅已测量部分", "不是完整历史", "synthetic_<img src=x onerror=alert(1)>"])
    if (!observationText.includes(phrase)) throw Error("incomplete/stale observation presentation missing " + phrase);
  if (await page.locator("#content img").count()) throw Error("observation metadata rendered as HTML");
  const runnerText=await page.locator(".runner-environment").innerText();
  for(const phrase of ["状态已过期","仅是历史证据","未与当前服务文件重新比对","不等于测试成功"]) if(!runnerText.includes(phrase)) throw Error("runner evidence boundary missing "+phrase);
  observationMode = "clock"; await refreshPage();
  if(!(await page.locator(".runner-environment").innerText()).includes("观察时间超出未来时钟容差") || (await page.locator(".runner-environment").innerText()).includes("是（记录）")) throw Error("invalid runner status retained readiness evidence");
  if (!(await page.locator("#content").innerText()).includes("时钟异常：采样时间晚于报告时间")) throw Error("negative sample age hidden");
  observationMode = "empty"; await refreshPage();
  if (!(await page.locator("#content").innerText()).includes("尚无采样。没有数据不等于服务健康")) throw Error("empty observation implied health");
  observationMode = "error"; await refreshPage();
  if((await page.locator(".runner-environment").innerText()).includes("就绪（最近记录）") || await page.locator(".runner-version").count()) throw Error("runner evidence survived failed request");
  if (!(await page.locator("#content").innerText()).includes("无法获取监控报告") || await page.getByRole("heading", { name: "最近一次采样", exact: true }).count()) throw Error("failed observation request retained stale report");
  observationMode = "stale";
  await page.locator("[data-view=capabilities]").click(); await refreshPage();
  const capabilityText = await page.locator("#content").innerText();
  for (const phrase of ["配置可用不代表安装、凭据或实际执行已验证", "尚无当前策略执行证据", "最近历史尝试成功", "最近历史尝试失败", "最近历史尝试中断", "未知或失败不改变任务权限与审批规则"])
    if (!capabilityText.includes(phrase)) throw Error("capability evidence boundary missing " + phrase);
  const unknownCapability = page.locator(".tool-card").filter({ has: page.getByRole("heading", { name: actualObservability.capability_health[0].name, exact: true }) });
  await unknownCapability.locator("summary").click();
  if (!(await unknownCapability.innerText()).includes("其他策略最近尝试 · 不验证当前策略")) throw Error("old policy masquerades as current evidence");
  await refreshPage();
  if (!(await unknownCapability.locator("details").evaluate(node => node.open))) throw Error("refresh collapsed capability evidence");
  if (await page.locator("#content img").count()) throw Error("capability metadata rendered as HTML");
  if (process.env.ATRIUM_SCREENSHOTS) await page.screenshot({ path: process.env.ATRIUM_SCREENSHOTS + "/capability-evidence-desktop.png", fullPage: true, animations: "disabled" });
  await page.unroute("**/api/observability");
  await page.locator("[data-view=overview]").click();
  let approvalPresentationKind = "document.draft";
  // Valid empty ZIP: synthetic presentation fixture, not a model-produced archive.
  const syntheticZip = Buffer.from("504b05060000000000000000000000000000000000000000", "hex");
  let syntheticProposal;
  let unexpectedWebRequest = false;
  page.on("request", (request) => { if (request.url().startsWith("https://docs.example.org/")) unexpectedWebRequest = true; });
  // Presentation-only fixture: verify explicit external-model sharing language
  // without configuring a provider, invoking a model, or granting an approval.
  await page.route("**/api/snapshot", async (route) => {
    const response = await route.fetch();
    const data = await response.json();
    const source = data.tasks.find((task) => task.kind === "context.digest");
    if (approvalPresentationKind === "development.propose") {
      for (const name of ["development.snapshot", "development.propose"]) {
        data.capabilities = data.capabilities.filter(c => c.name !== name);
        data.capabilities.push({ name, available: true, max_level: 3, risk: "read" });
      }
      syntheticProposal = { id: "synthetic-patch-proposal", title: "Synthetic completed patch candidate", kind: "development.propose", status: "succeeded", level: 3, input: { repository_id: "synthetic-repo", goal: "Fix synthetic greeting" }, updated_at: new Date().toISOString(), result: { summary: "Synthetic static candidate only", artifacts: Array.from({ length: 4 }, (_, index) => ({ path: `synthetic-artifact-${index}.txt`, media_type: ["text/markdown", "text/x-diff", "application/json", "application/zip"][index], bytes: index === 3 ? syntheticZip.length : index + 1, sha256: String(index).repeat(64) })) } };
      data.tasks.push(syntheticProposal);
      data.tasks.push({ id: "synthetic-source-snapshot", title: "Synthetic completed source snapshot", kind: "development.snapshot", status: "succeeded", level: 3, input: { repository_id: "synthetic-repo" }, updated_at: new Date().toISOString() });
    }
    data.outbox = [
      {
        id: "synthetic-model-approval",
        task_id: source.id,
        title: "Synthetic external model sharing",
        status: "pending",
        digest: "a".repeat(64),
        expires_at: new Date(Date.now() + 60000).toISOString(),
        payload: {
          kind: approvalPresentationKind,
          destination: ["document.draft", "development.propose"].includes(approvalPresentationKind) ? "synthetic-model" : "Allowed hosts, including redirects: docs.example.org, redirect.example.org",
          input: approvalPresentationKind === "development.propose" ? { repository_id: "synthetic-repo", goal: "Fix synthetic <img src=x onerror=alert(1)> greeting" } : approvalPresentationKind === "document.draft" ? { text: "Synthetic data only" } : { url: "https://docs.example.org/synthetic-path?query=synthetic-private-context" },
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
  await page.locator('#detail-dialog [data-close="detail-dialog"]').click();
  for (const kind of ["research.fetch", "browser.inspect"]) {
    approvalPresentationKind = kind;
    await refreshPage();
    await page.locator("[data-view=outbox]").click();
    await page.getByRole("button", { name: "查看具体操作 →", exact: true }).click();
    const detail = await page.locator("#detail-body").innerText();
    if (!detail.includes("模型生成的网页请求") || !detail.includes("包括路径和查询参数") ||
        !detail.includes("可能重定向到审批中列出的允许主机") ||
        !detail.includes("资料接收方 / Destination") || !detail.includes("redirect.example.org") ||
        !detail.includes("https://docs.example.org/synthetic-path?query=synthetic-private-context"))
      throw Error("web approval missing exact recipient/data explanation");
    if (!(await page.getByRole("button", { name: "确认访问此网址 →", exact: true }).isVisible()))
      throw Error("web approval action unclear");
    if (await page.locator('#detail-body a[href^="https://docs.example.org/"]').count())
      throw Error("web approval renders active outbound link");
    await page.locator('#detail-dialog [data-close="detail-dialog"]').click();
  }
  approvalPresentationKind = "development.propose";
  await refreshPage();
  await page.locator("[data-view=outbox]").click();
  await page.getByRole("button", { name: "查看具体操作 →", exact: true }).click();
  const sourceDisclosure = await page.locator("#detail-body").innerText();
  for (const phrase of ["源码共享与补丁候选", "完整源码", "不应用到原仓库", "本地交付确认也不授予应用权限", "synthetic-model", "Fix synthetic <img src=x onerror=alert(1)> greeting"])
    if (!sourceDisclosure.includes(phrase)) throw Error("development disclosure missing " + phrase);
  if (await page.locator("#detail-body img").count()) throw Error("development goal rendered as HTML");
  await page.getByRole("button", { name: "确认共享源码并生成候选 →", exact: true }).waitFor();
  await page.getByRole("button", { name: "查看完整证据 →", exact: true }).click();
  await page.getByRole("button", { name: /^↓ 下载/ }).first().waitFor();
  await page.locator('#detail-dialog [data-close="detail-dialog"]').click();
  // Form-only synthetic fixtures. Intercept creation; never approve or call a model.
  let developmentCreated;
  await page.route("**/api/tasks", async route => {
    if (route.request().method() !== "POST") return route.continue();
    developmentCreated = route.request().postDataJSON();
    await route.fulfill({ status: 201, contentType: "application/json", body: "{}" });
  });
  await page.getByRole("button", { name: "＋ 新建任务", exact: true }).click();
  await page.locator("#task-kind").selectOption("development.snapshot");
  const snapshotTemplate = JSON.parse(await page.locator("#task-input").inputValue());
  if (Object.keys(snapshotTemplate).join() !== "repository_id") throw Error("snapshot form invents source scope");
  await page.locator("#task-kind").selectOption("development.propose");
  await page.locator("#task-title").fill("Synthetic patch candidate");
  await page.locator("#task-input").fill(JSON.stringify({ repository_id: "synthetic-repo", goal: "Fix synthetic greeting" }));
  await page.getByRole("button", { name: "加入任务中心 →", exact: true }).click();
  if (developmentCreated) throw Error("proposal submitted without source dependency");
  await page.locator("#development-source").selectOption("synthetic-source-snapshot");
  await page.locator("#task-input").fill(JSON.stringify({ repository_id: "wrong-repo", goal: "Fix synthetic greeting" }));
  await page.getByRole("button", { name: "加入任务中心 →", exact: true }).click();
  if (developmentCreated) throw Error("proposal submitted with mismatched repository");
  await page.locator("#task-input").fill(JSON.stringify({ repository_id: "synthetic-repo", goal: "Fix synthetic greeting" }));
  await page.getByRole("button", { name: "加入任务中心 →", exact: true }).click();
  await page.locator("#create-dialog").waitFor({ state: "hidden" });
  if (developmentCreated?.kind !== "development.propose" || developmentCreated.dependencies.join() !== "synthetic-source-snapshot" || Object.keys(developmentCreated.input).sort().join() !== "goal,repository_id") throw Error("development form contract incorrect");
  developmentCreated = null;
  await page.route("**/api/tasks/synthetic-patch-proposal", route => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(syntheticProposal) }));
  await page.locator(".task-row").filter({ hasText: "Synthetic completed patch candidate" }).click();
  await page.route("**/api/tasks/synthetic-patch-proposal/artifacts/3", route => route.fulfill({ status: 200, contentType: "application/zip", body: syntheticZip }));
  const zipReady = page.waitForEvent("download");
  await page.getByRole("button", { name: /^↓ 下载 synthetic-artifact-3\.txt/ }).click();
  const zipDownload = await zipReady;
  if (zipDownload.suggestedFilename() !== "3".repeat(64) + ".zip") throw Error("candidate ZIP download has incorrect suffix");
  if (!fs.readFileSync(await zipDownload.path()).equals(syntheticZip)) throw Error("candidate ZIP download bytes changed");
  await page.unroute("**/api/tasks/synthetic-patch-proposal/artifacts/3");
  const candidateText = await page.locator("#detail-body").innerText();
  if (!candidateText.includes("static_validated") || !candidateText.includes("unverified") || !candidateText.includes("未应用到原仓库")) throw Error("candidate verification limits missing");
  await page.getByRole("button", { name: "提交交付确认 →", exact: true }).click();
  const deliveryInput = JSON.parse(await page.locator("#task-input").inputValue());
  if (deliveryInput.artifacts?.length !== 4 || deliveryInput.artifact) throw Error("candidate delivery omitted artifacts");
  await page.getByRole("button", { name: "加入任务中心 →", exact: true }).click();
  await page.locator("#create-dialog").waitFor({ state: "hidden" });
  if (developmentCreated?.kind !== "delivery.review" || developmentCreated.dependencies.join() !== "synthetic-patch-proposal" || developmentCreated.input.artifacts.length !== 4) throw Error("candidate delivery lost manifest dependencies");
  await page.unroute("**/api/tasks/synthetic-patch-proposal");
  await page.unroute("**/api/tasks");
  if (unexpectedWebRequest) throw Error("web approval triggered an unapproved outbound request");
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
  if (contextEnabled) {
    await page.locator("[data-view=context]").click();
    await page.locator(".context-card").first().waitFor();
    await page.locator(".context-card summary").first().click();
    if (process.env.ATRIUM_SCREENSHOTS) await page.screenshot({ path: process.env.ATRIUM_SCREENSHOTS + "/context-mobile.png", fullPage: true, animations: "disabled" });
  }
  await page.locator("[data-view=observability]").click();
  await page.getByRole("heading", { name: "最近一次采样", exact: true }).waitFor();
  if (process.env.ATRIUM_SCREENSHOTS) await page.screenshot({ path: process.env.ATRIUM_SCREENSHOTS + "/observability-mobile.png", fullPage: true, animations: "disabled" });
  await page.locator("[data-view=capabilities]").click();
  await page.locator(".capability-evidence summary").first().click();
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
  if (contextEnabled) {
    await page.unroute("**/api/tasks/history?**");
    await page.locator("#token").fill(token);
    await page.getByRole("button", { name: "连接 →", exact: true }).click();
    await page.locator("#workspace").waitFor({ state: "visible" });
    await page.locator("[data-view=context]").click();
    let releaseSnapshot, requestedSnapshot;
    const snapshotHeld = new Promise((resolve) => { releaseSnapshot = resolve; });
    const snapshotStarted = new Promise((resolve) => { requestedSnapshot = resolve; });
    await page.route("**/api/snapshot", async (route) => {
      const response = await route.fetch();
      requestedSnapshot();
      await snapshotHeld;
      await route.fulfill({ response });
    });
    await page.getByRole("button", { name: "↻ 刷新", exact: true }).click();
    await snapshotStarted;
    await page.locator("#lock-mobile").click();
    releaseSnapshot();
    await page.waitForTimeout(300);
    if (await page.locator("#content").textContent()) throw Error("context snapshot repopulated after lock");
    if (await page.locator(".context-evidence").count()) throw Error("private context evidence remains after lock");
    await page.unroute("**/api/snapshot");
  }
  await page.unroute("**/api/tasks/history?**");
  await page.locator("#token").fill(token);
  await page.getByRole("button", { name: "连接 →", exact: true }).click();
  await page.locator("#workspace").waitFor({ state: "visible" });
  let releaseObservation, observedRequest;
  const observationHeld = new Promise(resolve => { releaseObservation = resolve; });
  const observationStarted = new Promise(resolve => { observedRequest = resolve; });
  await page.route("**/api/observability", async route => {
    const response = await route.fetch(); observedRequest(); await observationHeld; await route.fulfill({ response });
  });
  await page.locator("[data-view=observability]").click();
  await observationStarted;
  await page.locator("#lock-mobile").click();
  releaseObservation();
  await page.waitForTimeout(300);
  if (await page.locator("#content").textContent() || await page.locator(".capability-evidence").count()) throw Error("late observation response repopulated locked UI");
  if(await page.locator(".runner-environment").count()) throw Error("runner panel survived lock or late response");
  await page.unroute("**/api/observability");
  // Failed fetch after reconnect must not uncover a previous session's report.
  await page.route("**/api/observability", route => route.fulfill({ status: 503, contentType: "application/json", body: '{"error":"synthetic_unavailable"}' }));
  await page.locator("#token").fill(token);
  await page.getByRole("button", { name: "连接 →", exact: true }).click();
  await page.locator("#workspace").waitFor({ state: "visible" });
  await page.getByText(/无法获取监控报告/).waitFor();
  if (await page.getByRole("heading", { name: "最近一次采样", exact: true }).count()) throw Error("observation cache survived lock");
  await page.locator("#lock-mobile").click();
  await page.unroute("**/api/observability");
  await page.locator("#token").fill(token);
  await page.getByRole("button",{name:"连接 →",exact:true}).click();
  await page.locator("#workspace").waitFor({state:"visible"});
  let releaseMonitors, monitorRequested;
  const monitorsHeld=new Promise(resolve=>{releaseMonitors=resolve;});
  const monitorsStarted=new Promise(resolve=>{monitorRequested=resolve;});
  await page.route("**/api/public-monitors**",async route=>{monitorRequested();await monitorsHeld;await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(monitorFixture)});});
  await page.locator("[data-view=monitors]").click();await monitorsStarted;
  await page.locator("#lock-mobile").click();releaseMonitors();await page.waitForTimeout(250);
  if(await page.locator("#content").textContent() || await page.locator(".monitor-card").count()) throw Error("late monitor response repopulated locked console");
  await page.unroute("**/api/public-monitors**");
  await page.route("**/api/public-monitors**",route=>route.fulfill({status:503,contentType:"application/json",body:'{"error":"internal_error"}'}));
  await page.locator("#token").fill(token);await page.getByRole("button",{name:"连接 →",exact:true}).click();await page.locator("#workspace").waitFor({state:"visible"});
  await page.getByText(/无法获取持续目标/).waitFor();
  if(await page.locator(".monitor-card").count()) throw Error("previous-session monitor cache survived reconnect");
  await page.locator("#lock-mobile").click();await page.unroute("**/api/public-monitors**");
  // Presentation fixtures only; real goal transitions and consent are tested by
  // the API/runtime suites and the separate live public research acceptance.
  const researchFixture={goals:[{id:"synthetic-research",title:"Synthetic research <img src=x>",objective:"Compare public package evidence",monitor_id:"synthetic-monitor",state:"active",generation:1},{id:"older-research",title:"Older research",objective:"Historical goal",monitor_id:"synthetic-monitor",state:"paused",generation:2,last_delivered_run_id:"outside-page"}],runs:[{id:"synthetic-run",goal_id:"synthetic-research",state:"awaiting_review",phase:"delivery",repair_round:1,created_at:"2026-01-01T00:00:00Z",validation_task_id:"synthetic-verification",delivery_task_id:"synthetic-delivery"}],next_cursor:"older-cursor"};
  await page.route("**/api/research-goals**",async route=>{
    if(route.request().method()==="POST") {
      const input=route.request().postDataJSON();
      if(input.generation!==researchFixture.goals[0].generation) throw Error("research generation omitted");
      researchFixture.goals[0].generation++;
      researchFixture.goals[0].state=route.request().url().endsWith("/pause")?"paused":"active";
      return route.fulfill({status:200,contentType:"application/json",body:'{"ok":true}'});
    }
    await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(researchFixture)});
  });
  await page.locator("#token").fill(token);await page.getByRole("button",{name:"连接 →",exact:true}).click();await page.locator("#workspace").waitFor({state:"visible"});
  await page.locator("[data-view=monitors]").click();
  const researchCard=page.locator('[data-research-goal-id="synthetic-research"]');
  await researchCard.waitFor();
  if(await researchCard.locator("img").count()) throw Error("research title interpreted as HTML");
  if(!(await researchCard.innerText()).includes("修订 1/2") || !(await researchCard.innerText()).includes("待交付确认")) throw Error("research phase missing");
  if(!(await page.locator('[data-research-goal-id="older-research"]').innerText()).includes("当前分页")) throw Error("research pagination misreported as never run");
  await researchCard.getByRole("button",{name:"暂停",exact:true}).click();
  await researchCard.getByRole("button",{name:"恢复",exact:true}).waitFor();
  await researchCard.getByRole("button",{name:"恢复",exact:true}).click();
  await researchCard.getByRole("button",{name:"暂停",exact:true}).waitFor();
  await page.evaluate(()=>showApproval({id:"synthetic-public-consent",task_id:"synthetic-plan",title:"Synthetic public disclosure",status:"pending",expires_at:"2099-01-01T00:00:00Z",digest:"synthetic-digest",payload:{kind:"public.research.plan",destination:"Synthetic model recipient",research:{goal:{objective:"Synthetic exact public objective"}},dependencies:[]}}));
  if(!(await page.locator("#detail-body").innerText()).includes("Synthetic exact public objective")) throw Error("research objective hidden from approval");
  if(!(await page.locator("#detail-body").innerText()).includes("公开证据模型共享")) throw Error("research model disclosure not explicit");
  await page.evaluate(()=>document.getElementById("detail-dialog").close());
  for(const width of [1440,390]) {
    await page.setViewportSize({width,height:1000});
    if(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)) throw Error("research horizontal overflow");
    if(process.env.ATRIUM_SCREENSHOTS) await page.screenshot({path:process.env.ATRIUM_SCREENSHOTS+`/research-${width}.png`,fullPage:true,animations:"disabled"});
  }
  await page.unroute("**/api/research-goals**");
  let releaseResearch,requestedResearch;
  const researchHeld=new Promise(resolve=>{releaseResearch=resolve;});
  const researchStarted=new Promise(resolve=>{requestedResearch=resolve;});
  await page.route("**/api/research-goals**",async route=>{requestedResearch();await researchHeld;await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(researchFixture)});});
  await page.getByRole("button",{name:"↻ 刷新",exact:true}).click();await researchStarted;
  await page.locator("#lock-mobile").click();releaseResearch();await page.waitForTimeout(250);
  if(await page.locator("#content").textContent()) throw Error("late research response repopulated locked console");
  await page.unroute("**/api/research-goals**");
  await page.route("**/api/research-goals**",route=>route.fulfill({status:503,contentType:"application/json",body:'{"error":"synthetic_unavailable"}'}));
  await page.locator("#token").fill(token);await page.getByRole("button",{name:"连接 →",exact:true}).click();await page.locator("#workspace").waitFor({state:"visible"});
  await page.getByText(/无法获取研究目标/).waitFor();
  if(await page.locator("[data-research-goal-id]").count()) throw Error("research cache survived reconnect");
  await page.locator("#lock-mobile").click();await page.unroute("**/api/research-goals**");
  // Project grant variants are presentation-only: no project directory is
  // selected, OS permission asserted, companion paired or project task submitted.
  const projectFixture = {grants:[{project_id:"synthetic-project",profile:"selected-text-v1 <img src=x onerror=alert(1)>",selection_digest:"a".repeat(64),companion_id:"synthetic-peer",state:"active",generation:7,sequence:2,connected_until:new Date(Date.now()+60000).toISOString(),updated_at:new Date().toISOString()}]};
  let projectStatus = 200;
  await page.route("**/api/project-grants",route=>route.fulfill({status:projectStatus,contentType:"application/json",body:JSON.stringify(projectStatus===200?projectFixture:{error:"synthetic_unavailable"})}));
  await page.locator("#token").fill(token);await page.getByRole("button",{name:"连接 →",exact:true}).click();await page.locator("#workspace").waitFor({state:"visible"});
  await page.locator("[data-view=capabilities]").click();
  const projectCard=page.locator(".project-grant");
  await projectCard.waitFor();
  if(!(await projectCard.innerText()).includes("<img src=x onerror=alert(1)>") || await projectCard.locator("img").count()) throw Error("project metadata interpreted as HTML");
  const readProject=projectCard.getByRole("button",{name:"读取已选文件",exact:true});
  if(await readProject.isDisabled()) throw Error("active synthetic grant disabled");
  await readProject.click();
  if(await page.locator("#task-kind").inputValue()!=="project.snapshot") throw Error("project button selected wrong capability");
  const projectInput=JSON.parse(await page.locator("#task-input").inputValue());
  if(JSON.stringify(projectInput)!==JSON.stringify({project_id:"synthetic-project",grant_generation:7,selection_digest:"a".repeat(64)})) throw Error("project prefill changed approved scope");
  if(Object.keys(projectInput).some(key=>["path","paths","root","command","token"].includes(key))) throw Error("project form leaks or selects filesystem scope");
  await page.evaluate(()=>document.getElementById("create-dialog").close());
  for(const [state,label] of [["needs_selection","等待目录选择"],["paused","已暂停"],["revoked","已撤销"],["retired","配置已移除"]]) {
    projectFixture.grants[0].state=state;await refreshPage();
    await projectCard.getByText(new RegExp(label)).waitFor();
    if(!(await readProject.isDisabled())) throw Error("inactive project grant enabled");
  }
  projectFixture.grants[0].state="active";projectFixture.grants[0].connected_until="2000-01-01T00:00:00Z";
  await refreshPage();await projectCard.getByText(/已授权 · 当前不可读取/).waitFor();
  if(!(await readProject.isDisabled())) throw Error("offline project grant enabled");
  for(const width of [1440,390]) {
    await page.setViewportSize({width,height:1000});
    if(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)) throw Error("project metadata horizontal overflow");
    if(process.env.ATRIUM_SCREENSHOTS) await page.screenshot({path:process.env.ATRIUM_SCREENSHOTS+`/project-${width}.png`,fullPage:true,animations:"disabled"});
  }
  projectStatus=503;await refreshPage();await page.getByText(/无法获取项目连接状态/).waitFor();
  if(await page.locator(".project-grant").count()) throw Error("failed project fetch retained usable cached grant");
  await page.unroute("**/api/project-grants");
  let releaseProject,requestedProject;
  const projectHeld=new Promise(resolve=>{releaseProject=resolve;});
  const projectStarted=new Promise(resolve=>{requestedProject=resolve;});
  await page.route("**/api/project-grants",async route=>{requestedProject();await projectHeld;await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify(projectFixture)});});
  await page.getByRole("button",{name:"↻ 刷新",exact:true}).click();await projectStarted;
  await page.locator("#lock-mobile").click();releaseProject();await page.waitForTimeout(250);
  if(await page.locator("#content").textContent() || await page.locator(".project-grant").count()) throw Error("late project response repopulated locked console");
  await page.unroute("**/api/project-grants");
  await page.route("**/api/project-grants",route=>route.fulfill({status:503,contentType:"application/json",body:'{"error":"synthetic_unavailable"}'}));
  await page.locator("#token").fill(token);await page.getByRole("button",{name:"连接 →",exact:true}).click();await page.locator("#workspace").waitFor({state:"visible"});
  await page.getByText(/无法获取项目连接状态/).waitFor();
  if(await page.locator(".project-grant").count()) throw Error("project grant cache survived reconnect");
  await page.locator("#lock-mobile").click();await page.unroute("**/api/project-grants");
  if (errors.length) throw Error(JSON.stringify(errors));
  console.log(
    JSON.stringify({
      projectGrantPresentationAndReadOnlyPrefill: true,
      projectGrantOfflineAndRevokedDisabled: true,
      projectGrantLockRaceAndCacheClear: true,
      projectGrantDesktopAndMobile: true,
      projectOSAuthorityVerified: false,
      publicMonitorsAPI: true,
      publicMonitorsPresentationAndGeneration: true,
      publicMonitorsLockRace: true,
      publicMonitorsMobile: true,
      researchPresentationAndGeneration: true,
      researchLockRaceAndPagination: true,
      researchDesktopAndMobile: true,
      researchDisclosurePresentation: true,
      desktop: true,
      mobile: true,
      horizontalOverflow: false,
      create: true,
      artifactDownload: true,
      artifactReview: true,
      approval: true,
      approvedDelivery: true,
      modelSharingPresentation: true,
      webRequestSharingPresentation: true,
      developmentSharingPresentation: true,
      developmentCreationPresentation: true,
      developmentModelInvoked: false,
      developmentBundleDeliveryPresentation: true,
      candidateZipDownloadNameAndBytes: true,
      history: true,
      runLog: true,
      lock: true,
      historyLockRace: true,
      personalContext: contextEnabled,
      contextEvidence: contextEnabled,
      contextTruncationPresentation: contextEnabled,
      contextEmptyPresentation: contextEnabled,
      contextMissingNotCompleted: contextEnabled,
      contextSnapshotLockRace: contextEnabled,
      actualBackgroundObservation: true,
      actualCapabilityRunEvidence: true,
      observationBoundaryPresentation: true,
      capabilityPolicyPresentation: true,
      observationLockRace: true,
      observationLockClearsCache: true,
      consoleErrors: errors.length,
    }),
  );
  await browser.close();
})().catch((e) => {
  console.error(e.message);
  process.exit(1);
});
