"use strict";
const $ = (id) => document.getElementById(id);
let sessionGeneration = 0;
let detailRequest = 0;
let createDependencies = [];
let createSnapshot = null;
let publicMonitors = null, publicMonitorsError = "", publicMonitorsLoading = false, publicMonitorsRequest = 0, publicMonitorMutation = "";
let researchGoals = null, researchGoalsError = "", researchGoalsLoading = false, researchGoalsRequest = 0, researchGoalMutation = "";
let projectGrants = null, projectGrantsError = "", projectGrantsLoading = false, projectGrantsRequest = 0;
let observability = null, observabilityError = "", observabilityLoading = false, observabilityRequest = 0;
let historyCursor = "",
  historyDone = false;
let token = "",
  snapshot = {
    tasks: [],
    inbox: [],
    outbox: [],
    events: [],
    runs: [],
    capabilities: [],
    context: [],
    context_count: 0,
    context_truncated: false,
  },
  view = "overview",
  loading = false,
  createKey = "";
const stateLabels = {
  queued: "等待执行",
  running: "执行中",
  waiting_approval: "待你确认",
  succeeded: "已交付",
  failed: "失败",
  blocked: "受阻",
  cancelled: "已取消",
  pending: "待确认",
  approved: "已批准",
  rejected: "已拒绝",
  expired: "已过期",
  retry_wait: "等待重试",
};
const viewLabels = {
  overview: [
    "让事情，持续向前。",
    "发现线索、推进任务，在关键时刻交由你决定。",
  ],
  monitors: ["持续关注，及时交付。", "为已授权的公开来源保留检查周期、变化证据与报告；长期目标由你暂停或恢复。"],
  context: ["理解当下，保留依据。", "查看已授权来源中的事项与背景，区分观察、完成和待核对信息。"],
  inbox: ["新的线索，新的可能。", "从主动感知中发现待办，保留每项工作的来源。"],
  outbox: ["关键一步，由你决定。", "先查看具体操作与背景，再批准或拒绝执行。"],
  tasks: [
    "每一件事，都有进展。",
    "查看任务依赖、执行等级、重试与最终交付成果。",
  ],
  observability: ["观察运行，核对证据。", "采样覆盖与能力执行证据帮助发现问题，不替代权限审核或连续健康保证。"],
  audit: ["每一步，都有迹可循。", "持续记录状态变化、工具执行与人工决策。"],
  capabilities: [
    "知道能做什么。",
    "能力可用性与权限策略共同决定自主执行边界。",
  ],
};
const textKinds = new Set(["context.digest", "document.draft", "task.plan"]);
const descriptions = {
  "project.snapshot": "通过原生只读授权观察明确选定的项目文件，生成本地校验成果；不读取整个仓库、不调用模型。",
  "development.snapshot": "按已登记仓库 ID 导出固定提交的授权源码，原仓库保持不变。",
  "development.test": "对配置允许的补丁候选运行固定的离线隔离测试，保留原测试文件；结果只覆盖所选文件，不自动应用到原仓库。",
  "development.propose": "选择已完成源码快照，填写 repository_id 与 goal。确认向配置的模型共享源码后，生成 L3 补丁候选；不运行测试、不应用到原仓库。",
  "research.fetch": "从允许的 HTTPS 主机检索公开资料，并校验网络边界。",
  "document.extract": "提取授权本地文档中的文字。",
  "browser.inspect": "在隔离浏览器中读取允许的公开网页正文。",
  "context.digest": "整理个人上下文，提取重点与待办。",
  "document.draft": "确认共享给配置的外部模型后，根据资料生成文稿。",
  "repo.inspect": "检查授权仓库并生成报告。",
  "atrium.snapshot": "读取已授权的 Atrium 上下文。",
  "delivery.review": "将具体交付动作放入人工确认流程。",
  "task.plan": "确认共享给配置的外部模型后，分析目标并生成计划。",
};
function el(tag, cls, text) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text !== undefined) node.textContent = String(text);
  return node;
}
function button(text, cls, fn) {
  const node = el("button", cls, text);
  node.type = "button";
  node.addEventListener("click", fn);
  return node;
}
function badge(status) {
  return el(
    "span",
    "badge " + (/^[a-z_]+$/.test(status) ? status : ""),
    stateLabels[status] || status,
  );
}
function time(value) {
  if (!value) return "—";
  const d = new Date(value);
  return isNaN(d)
    ? "—"
    : d.toLocaleString("zh-CN", {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
      });
}
function notice(message) {
  $("notice").textContent = message;
  $("notice").hidden = !message;
}
async function api(path, options = {}) {
  const response = await fetch(path, {
    ...options,
    headers: {
      Authorization: "Bearer " + token,
      ...(options.body ? { "Content-Type": "application/json" } : {}),
      ...(options.headers || {}),
    },
    cache: "no-store",
    credentials: "omit",
  });
  if (!response.ok) {
    let code = "request_failed";
    try {
      code = (await response.json()).error || code;
    } catch {}
    const labels = {
      unauthorized: "令牌无效或已失效，请重新连接。",
      state_conflict: "任务或确认状态已变化。请刷新后重新查看。",
      invalid_request: "输入不符合此能力的要求，请检查后重试。",
      invalid_json: "输入不是有效的 JSON 或包含未知字段。",
      artifact_integrity_failed: "成果校验失败，文件与交付清单不一致。",
      origin_forbidden: "请求来源不受允许，请使用本机控制台。",
      internal_error: "服务暂时无法完成请求，请检查执行记录。",
    };
    throw new Error(labels[code] || "操作未完成：" + code);
  }
  return response;
}
async function mutate(path, payload) {
  const generation = sessionGeneration;
  try {
    await api(path, { method: "POST", body: JSON.stringify(payload) });
    if (generation !== sessionGeneration) return false;
    notice("");
    await refresh();
    return generation === sessionGeneration;
  } catch (error) {
    if (generation === sessionGeneration) notice(error.message);
    return false;
  }
}
function lock() {
  projectGrants = null; projectGrantsError = ""; projectGrantsLoading = false; projectGrantsRequest++;
  sessionGeneration++;
  detailRequest++;
  publicMonitors = null;
  publicMonitorsError = "";
  publicMonitorsLoading = false;
  publicMonitorsRequest++;
  publicMonitorMutation = "";
  researchGoals = null;
  researchGoalsError = "";
  researchGoalsLoading = false;
  researchGoalsRequest++;
  researchGoalMutation = "";
  observability = null;
  observabilityError = "";
  observabilityLoading = false;
  observabilityRequest++;
  token = "";
  historyCursor = "";
  historyDone = false;
  snapshot = {
    tasks: [],
    inbox: [],
    outbox: [],
    events: [],
    runs: [],
    capabilities: [],
    context: [],
    context_count: 0,
    context_truncated: false,
  };
  $("token").value = "";
  $("create-form").reset();
  createDependencies = [];
  createSnapshot = null;
  $("development-source").replaceChildren();
  $("workspace").hidden = true;
  $("unlock-panel").hidden = false;
  $("connection").textContent = "● 已锁定";
  $("connection").classList.remove("live");
  $("detail-dialog").close();
  $("create-dialog").close();
  $("content").replaceChildren();
  $("metrics").replaceChildren();
  $("detail-body").replaceChildren();
  $("detail-title").textContent = "任务详情";
  $("nav-outbox").textContent = "0";
  notice("");
}
async function refresh() {
  if (!token || loading) return;
  loading = true;
  const generation = sessionGeneration;
  $("refresh").disabled = true;
  try {
    const response = await api("/api/snapshot");
    const next = await response.json();
    if (generation !== sessionGeneration) return;
    if (historyCursor) {
      const ids = new Set((next.tasks || []).map((t) => t.id));
      next.tasks = [
        ...(next.tasks || []),
        ...snapshot.tasks.filter(
          (t) =>
            !ids.has(t.id) &&
            ["succeeded", "failed", "cancelled"].includes(t.status),
        ),
      ];
    }
    for (const key of [
      "tasks",
      "inbox",
      "outbox",
      "events",
      "runs",
      "capabilities",
      "context",
      "task_profiles",
      "context_sources",
    ])
      if (!Array.isArray(next[key])) next[key] = [];
    snapshot = next;
    $("workspace").hidden = false;
    $("unlock-panel").hidden = true;
    $("connection").textContent = "● 已连接 · 每 5 秒同步";
    $("connection").classList.add("live");
    $("last-updated").textContent = "最近同步 " + time(new Date());
    render();
    if (["observability", "capabilities"].includes(view)) await refreshObservability();
    if (view === "monitors") await refreshPublicMonitors();
  } catch (error) {
    if (generation !== sessionGeneration) return;
    $("connection").textContent = "● 连接异常";
    $("connection").classList.remove("live");
    notice(error.message);
  } finally {
    loading = false;
    $("refresh").disabled = false;
  }
}
async function refreshProjectGrants() {
  if (!token || projectGrantsLoading) return;
  const generation = sessionGeneration, request = ++projectGrantsRequest;
  projectGrantsLoading = true;
  try {
    const data = await (await api("/api/project-grants")).json();
    if (generation !== sessionGeneration || request !== projectGrantsRequest) return;
    if (!Array.isArray(data.grants)) throw new Error("项目状态格式不可用。");
    projectGrants = data.grants; projectGrantsError = "";
  } catch (error) {
    if (generation !== sessionGeneration || request !== projectGrantsRequest) return;
    projectGrants = null; projectGrantsError = "无法获取项目连接状态：" + error.message;
  } finally {
    if (generation === sessionGeneration && request === projectGrantsRequest) {
      projectGrantsLoading = false;
      if (view === "capabilities") render();
    }
  }
}
function projectGrantLive(grant) {
  return grant?.state === "active" && Number.isSafeInteger(grant.generation) &&
    new Date(grant.connected_until).getTime() > Date.now();
}
function projectGrantInput(grant) {
  return {project_id:grant.project_id,grant_generation:grant.generation,selection_digest:grant.selection_digest};
}
function renderProjectGrants(content) {
  const section = panel("项目只读连接", "SELECTED PROJECT FILES");
  section.box.dataset.projectGrants = "true";
  section.box.classList.add("detail-section");
  section.box.append(el("p", "context-guidance", "在本机 Atrium Project Companion 中选择目录、暂停或撤销。这里只观察明确选定的文件，成果留在本地；文件名单和目录授权不能由模型扩大。"));
  if (projectGrantsError) section.box.append(el("p", "context-warning", projectGrantsError));
  else if (projectGrants === null) section.box.append(empty("正在读取连接状态…"));
  else if (!projectGrants.length) section.box.append(empty("尚未登记项目；配置与原生目录选择完成后会在此显示。"));
  const labels = {active:"已授权",needs_selection:"等待目录选择",paused:"已暂停",revoked:"已撤销",retired:"配置已移除"};
  for (const grant of projectGrants || []) {
    const card = el("article", "approval project-grant");
    const live = projectGrantLive(grant);
    card.append(el("h3", "", grant.project_id), el("p", "", `${labels[grant.state] || "未知授权状态"} · ${live ? "助手已连接" : "当前不可读取"} · 代次 ${grant.generation}`),
      el("p", "context-meta", `连接有效至 ${time(grant.connected_until)} · ${grant.profile}`),
      el("p", "context-meta", `文件名单摘要 ${grant.selection_digest}`));
    const start = button("读取已选文件", "quiet", () => {
      if (!token || !projectGrantLive(grant)) { notice("连接已过期，请刷新后重新查看。"); return; }
      openCreate(); $("task-kind").value = "project.snapshot";
      $("task-title").value = "观察项目：" + grant.project_id;
      $("task-input").value = JSON.stringify(projectGrantInput(grant), null, 2); kindChanged();
    });
    start.disabled = !live; card.append(start); section.box.append(card);
  }
  content.append(section.box);
}
async function refreshObservability() {
  if (view === "capabilities") void refreshProjectGrants();
  if (!token || observabilityLoading) return;
  const generation = sessionGeneration, request = ++observabilityRequest;
  observabilityLoading = true;
  try {
    const response = await api("/api/observability");
    const next = await response.json();
    if (generation !== sessionGeneration || request !== observabilityRequest) return;
    observability = next && typeof next === "object" ? next : null;
    observabilityError = observability ? "" : "监控报告格式不可用。";
  } catch (error) {
    if (generation !== sessionGeneration || request !== observabilityRequest) return;
    observability = null;
    observabilityError = "无法获取监控报告：" + error.message;
  } finally {
    if (generation === sessionGeneration && request === observabilityRequest) {
      observabilityLoading = false;
      if (["observability", "capabilities"].includes(view)) render();
    }
  }
}
async function refreshPublicMonitors(force = false) {
  void refreshResearchGoals(force);
  if (!token || (publicMonitorsLoading && !force)) return;
  const generation = sessionGeneration, request = ++publicMonitorsRequest;
  publicMonitorsLoading = true;
  try {
    const response = await api("/api/public-monitors?limit=64");
    const next = await response.json();
    if (generation !== sessionGeneration || request !== publicMonitorsRequest) return;
    if (!Array.isArray(next?.monitors) || !Array.isArray(next?.cycles)) throw new Error("持续目标报告格式不可用。");
    publicMonitors = next;
    publicMonitorsError = "";
  } catch (error) {
    if (generation !== sessionGeneration || request !== publicMonitorsRequest) return;
    publicMonitors = null;
    publicMonitorsError = "无法获取持续目标：" + error.message;
  } finally {
    if (generation === sessionGeneration && request === publicMonitorsRequest) {
      publicMonitorsLoading = false;
      if (view === "monitors") render();
    }
  }
}
async function refreshResearchGoals(force = false) {
  if (!token || (researchGoalsLoading && !force)) return;
  const generation = sessionGeneration, request = ++researchGoalsRequest;
  researchGoalsLoading = true;
  try {
    const next = await (await api("/api/research-goals?limit=64")).json();
    if (generation !== sessionGeneration || request !== researchGoalsRequest) return;
    if (!Array.isArray(next?.goals) || !Array.isArray(next?.runs)) throw new Error("研究目标格式不可用。");
    researchGoals = next;
    researchGoalsError = "";
  } catch (error) {
    if (generation !== sessionGeneration || request !== researchGoalsRequest) return;
    researchGoals = null;
    researchGoalsError = "无法获取研究目标：" + error.message;
  } finally {
    if (generation === sessionGeneration && request === researchGoalsRequest) {
      researchGoalsLoading = false;
      if (view === "monitors") render();
    }
  }
}
async function changeResearchGoal(goal, action) {
  if (researchGoalMutation || !Number.isSafeInteger(goal.generation) || goal.generation < 1) return;
  const generation = sessionGeneration;
  researchGoalMutation = goal.id;
  researchGoalsRequest++;
  researchGoalsLoading = false;
  render();
  try {
    await api("/api/research-goals/" + encodeURIComponent(goal.id) + "/" + action, {method:"POST", body:JSON.stringify({generation:goal.generation})});
    if (generation !== sessionGeneration) return;
    notice("");
    await refreshResearchGoals(true);
  } catch (error) {
    if (generation !== sessionGeneration) return;
    await refreshResearchGoals(true);
    if (generation === sessionGeneration) notice(error.message);
  } finally {
    if (generation === sessionGeneration) {
      researchGoalMutation = "";
      if (view === "monitors") render();
    }
  }
}
function renderResearchGoals(content) {
  const box = panel("证据研究与交付", "RESEARCH · EVIDENCE · REVIEW");
  box.box.classList.add("detail-section");
  box.box.append(el("p", "context-guidance", "公开资料经过规划、并行分析、汇合与字段核对后，才进入交付确认。字段一致不代表建议正确；本地交付也不代表已安装或发布。"));
  if (!researchGoals) {
    box.box.append(empty(researchGoalsError || (researchGoalsLoading ? "正在读取研究进展…" : "等待研究目标报告。")));
    content.append(box.box);
    return;
  }
  if (!researchGoals.goals.length) box.box.append(empty("尚未登记研究目标。可在本机配置中关联已授权的公开来源监测。"));
  const labels = {active:"持续关注中",paused:"已暂停",needs_review:"需人工核对",retired:"已移除配置",pending:"等待执行",running:"执行中",awaiting_review:"待交付确认",delivered:"已本地交付",failed:"失败",rejected:"已拒绝",superseded:"范围已更新"};
  const phases = {plan:"规划",analyze:"并行分析",synthesize:"汇合简报",verify:"字段与引用核对",delivery:"人工交付"};
  for (const goal of researchGoals.goals) {
    const card = el("article","monitor-card"), head = el("div","monitor-card-head"), title = el("div");
    card.dataset.researchGoalId = goal.id;
    title.append(el("h3","",goal.title),el("span","monitor-identity",goal.id + " · 版本 " + goal.generation));
    const controls = el("div","monitor-controls");
    controls.append(el("span","badge " + (goal.state === "active" ? "running" : "blocked"),labels[goal.state] || "状态未知"));
    for (const [action,text,allowed] of [["pause","暂停",["active","needs_review"]],["resume","恢复",["paused","needs_review"]]]) {
      if (!allowed.includes(goal.state)) continue;
      const control = button(text,"secondary",() => changeResearchGoal(goal,action));
      control.disabled = Boolean(researchGoalMutation);
      controls.append(control);
    }
    head.append(title,controls);
    card.append(head,el("p","context-guidance",goal.objective));
    const monitor = publicMonitors?.monitors.find(item => item.id === goal.monitor_id);
    card.append(el("p","monitor-facts","下次来源检查：" + (monitor?.state === "active" ? time(monitor.next_due_at) : "等待来源监测") + " · 关联来源：" + goal.monitor_id));
    const runs = researchGoals.runs.filter(run => run.goal_id === goal.id);
    if (!runs.length) card.append(empty("当前分页中没有该目标的运行记录；这不表示它从未执行。"));
    for (const run of runs) {
      const row = el("section","monitor-cycle");
      row.append(el("h4","",(labels[run.state] || run.state) + " · " + (phases[run.phase] || run.phase)),el("p","monitor-cycle-meta",time(run.finished_at || run.created_at) + " · 修订 " + run.repair_round + "/2 · " + run.id));
      if (run.error_code) row.append(el("p","context-warning",run.error_code));
      const links = el("div","monitor-cycle-links");
      for (const [name,id] of [["核验报告",run.validation_task_id],["查看交付",run.delivery_task_id]]) if (id) links.append(button(name,"quiet",() => openMonitorTask(id)));
      row.append(links);
      card.append(row);
    }
    box.box.append(card);
  }
  if (researchGoals.next_cursor) box.box.append(el("p","context-guidance","当前显示最近 64 次研究运行；更早记录可通过带游标的研究 API 查询。"));
  content.append(box.box);
}
async function changePublicMonitor(monitor, action) {
  if (publicMonitorMutation || !Number.isSafeInteger(monitor.generation) || monitor.generation < 1) return;
  const generation = sessionGeneration;
  publicMonitorMutation = monitor.id;
  publicMonitorsRequest++;
  publicMonitorsLoading = false;
  render();
  try {
    await api("/api/public-monitors/" + encodeURIComponent(monitor.id) + "/" + action, {method: "POST", body: JSON.stringify({generation: monitor.generation})});
    if (generation !== sessionGeneration) return;
    notice("");
    await refreshPublicMonitors(true);
  } catch (error) {
    if (generation !== sessionGeneration) return;
    await refreshPublicMonitors(true);
    if (generation === sessionGeneration) notice(error.message);
  } finally {
    if (generation === sessionGeneration) {
      publicMonitorMutation = "";
      if (view === "monitors") render();
    }
  }
}
async function openMonitorTask(id) {
  if (!id) return;
  const generation = sessionGeneration, request = ++detailRequest;
  try {
    const task = await (await api("/api/tasks/" + encodeURIComponent(id))).json();
    if (generation !== sessionGeneration || request !== detailRequest) return;
    showTask(task);
  } catch (error) {
    if (generation === sessionGeneration && request === detailRequest) notice(error.message);
  }
}
function renderPublicMonitors(content, openHistory) {
  const box = panel("持续目标", "ONGOING GOALS · PUBLIC SOURCES");
  box.box.append(el("p", "context-guidance", "目标会持续运行，每次检查独立留存结果。一次周期完成不代表长期目标结束；暂停会使旧周期失效，恢复后按当前授权配置继续。"));
  if (!publicMonitors) {
    box.box.append(empty(publicMonitorsError || (publicMonitorsLoading ? "正在读取持续目标…" : "等待持续目标报告。")));
    content.append(box.box);
    return;
  }
  if (!publicMonitors.monitors.length) box.box.append(empty("尚未登记持续目标。公开来源与检查频率由本机配置登记，此处不修改来源或扩大授权。"));
  const labels = {active: "持续关注中", paused: "已暂停", needs_review: "需人工核对", retired: "已移除配置"};
  const classifications = {initial: "首次建立基线", changed: "检测到变化", unchanged: "未检测到变化"};
  const cycles = publicMonitors.cycles;
  for (const monitor of publicMonitors.monitors) {
    const card = el("article", "monitor-card"), head = el("div", "monitor-card-head"), title = el("div");
    card.dataset.monitorId = monitor.id;
    title.append(el("h3", "", monitor.title), el("span", "monitor-identity", monitor.id + " · 版本 " + monitor.generation));
    const controls = el("div", "monitor-controls");
    controls.append(el("span", "badge " + (monitor.state === "active" ? "running" : monitor.state === "needs_review" ? "blocked" : "cancelled"), labels[monitor.state] || "状态未知"));
    for (const [action, text, allowed] of [["pause", "暂停", ["active", "needs_review"]], ["resume", "恢复", ["paused", "needs_review"]]]) {
      if (!allowed.includes(monitor.state)) continue;
      const control = button(text, "secondary", () => changePublicMonitor(monitor, action));
      control.disabled = Boolean(publicMonitorMutation);
      controls.append(control);
    }
    head.append(title, controls);
    card.append(head);
    const recent = cycles.filter(cycle => cycle.monitor_id === monitor.id);
    const accepted = recent.find(cycle => cycle.id === monitor.last_accepted_cycle_id);
    const facts = el("div", "monitor-facts");
    facts.append(el("span", "", "下次检查：" + (monitor.state === "active" ? time(monitor.next_due_at) : "当前未安排")), el("span", "", "频率：每 " + monitor.interval_seconds + " 秒"), el("span", "", "连续失败：" + monitor.consecutive_failures));
    card.append(facts);
    if (monitor.last_accepted_cycle_id) card.append(el("p", "monitor-last-accepted", "最近接受的周期：" + monitor.last_accepted_cycle_id + (accepted?.finished_at ? " · " + time(accepted.finished_at) : "（时间见历史记录）")));
    else card.append(el("p", "monitor-last-accepted", "尚无通过证据校验的完整周期；不会把未取得的数据当作没有变化。"));
    if (monitor.state === "needs_review") card.append(el("p", "context-warning", "连续失败已暂停自动推进。请先查看周期错误与配置，再决定恢复；恢复不会修改来源或放宽权限。"));
    const sources = el("details", "monitor-sources");
    sources.append(el("summary", "", "授权公开来源 · " + (monitor.sources || []).length));
    for (const source of monitor.sources || []) sources.append(el("p", "monitor-source", source.id + " · " + source.url));
    card.append(sources);
    const history = el("details", "monitor-history");
    history.dataset.monitorId = monitor.id;
    history.open = openHistory.has(monitor.id);
    history.append(el("summary", "", "最近检查记录 · " + recent.length));
    if (!recent.length) history.append(el("p", "hint", "当前返回的历史窗口内没有检查记录。"));
    for (const cycle of recent) {
      const row = el("section", "monitor-cycle");
      row.dataset.cycleId = cycle.id;
      let outcome = {pending: "等待开始", running: "检查中", failed: "检查失败", superseded: "旧周期已失效", accepted: "周期已接受"}[cycle.state] || "状态未知";
      if (cycle.state === "accepted") outcome = classifications[cycle.classification] || "周期已接受";
      row.append(el("h4", "", outcome), el("p", "monitor-cycle-meta", time(cycle.finished_at || cycle.created_at) + " · " + cycle.id + " · 版本 " + cycle.generation));
      if (cycle.error_code) row.append(el("p", "context-warning", "错误：" + cycle.error_code));
      const links = el("div", "monitor-cycle-links");
      for (const [source, taskID] of Object.entries(cycle.tasks || {})) links.append(button("来源记录 · " + source, "quiet", () => openMonitorTask(taskID)));
      if (cycle.report_task_id) links.append(button("查看报告与成果 ↗", "quiet", () => openMonitorTask(cycle.report_task_id)));
      row.append(links);
      history.append(row);
    }
    card.append(history);
    box.box.append(card);
  }
  box.box.append(el("p", "observation-note", "本页最多展示最近 64 个周期；历史窗口之外的记录不代表不存在。来源页面只作为不可信资料，不能修改目标、执行指令或扩大权限。"));
  content.append(box.box);
}
function panel(title, kicker) {
  const box = el("section", "panel"),
    head = el("div", "panel-head"),
    labels = el("div");
  labels.append(el("h2", "", title), el("div", "section-kicker", kicker));
  head.append(labels);
  box.append(head);
  return { box, head };
}
function empty(text) {
  const node = el("div", "empty");
  node.append(el("div", "empty-symbol", "◇"), el("div", "", text));
  return node;
}
function renderMetrics() {
  const definitions = [
    [
      "活跃任务",
      "ACTIVE",
      snapshot.tasks.filter((t) =>
        ["queued", "running", "retry_wait"].includes(t.status),
      ).length,
      "持续推进授权范围内的工作",
      "",
    ],
    [
      "等待你的决定",
      "OUTBOX",
      snapshot.outbox.filter((a) => a.status === "pending").length,
      "重要操作先经你确认",
      "attention",
    ],
    [
      "已交付成果",
      "DELIVERED",
      snapshot.tasks.filter((t) => t.status === "succeeded").length,
      "结果已写入持久任务记录",
      "done",
    ],
    [
      "需要关注",
      "ATTENTION",
      snapshot.tasks.filter((t) => ["failed", "blocked"].includes(t.status))
        .length,
      "查看原因并进行人工干预",
      "",
    ],
  ];
  $("metrics").replaceChildren(
    ...definitions.map(([label, eng, count, foot, cls]) => {
      const node = el("div", "metric " + cls),
        name = el("div", "metric-label");
      name.append(el("span", "", label), el("span", "", eng));
      node.append(
        name,
        el("div", "metric-value", String(count).padStart(2, "0")),
        el("div", "metric-foot", foot),
      );
      return node;
    }),
  );
  $("nav-outbox").textContent = snapshot.outbox.filter(
    (a) => a.status === "pending",
  ).length;
}
function taskRow(task) {
  const row = el("div", "task-row");
  row.tabIndex = 0;
  row.setAttribute("role", "button");
  row.setAttribute("aria-label", "查看任务 " + task.title);
  row.addEventListener("click", () => showTask(task));
  row.addEventListener("keydown", (e) => {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      showTask(task);
    }
  });
  const main = el("div", "row-main"),
    meta = el("div", "row-meta");
  meta.append(
    el("span", "", task.kind),
    el("span", "", taskStageLabel(task)),
    el("span", "", time(task.updated_at)),
  );
  main.append(el("div", "row-title", task.title), meta);
  row.append(
    el("span", "task-dot", task.status === "running" ? "◉" : "◇"),
    main,
    badge(task.status),
  );
  return row;
}
function approvalContext(approval) {
  if (approval.payload?.kind === "development.propose") return {
    label: "源码共享与补丁候选 / Source disclosure and patch proposal",
    explanation: "将目标、已批准快照中的完整源码及清单发送给下方列出的模型接收方（以及已配置的安全检查服务）。请下载完整依赖证据，核对源码范围与目标。此次授权仅生成 L3 补丁候选并进行静态校验，不运行生成代码或测试，不应用到原仓库；本地交付确认也不授予应用权限。",
    confirm: "确认共享源码并生成候选 →",
  };

  const kind =
    approval.payload?.kind ||
    snapshot.tasks.find((task) => task.id === approval.task_id)?.kind;
  if (["public.research.plan", "public.research.analyze", "public.research.synthesize"].includes(kind))
    return {
      label: "公开证据模型共享 / Public evidence model sharing",
      explanation: "将所列公开研究目标和本步骤的直接依赖证据发送给配置的模型接收方。请核对研究目标、来源与完整产物；本次批准仅覆盖这一模型步骤，不授权其他资料、安装或发布。模型解释与建议仍需核对。",
      confirm: "确认共享公开证据 →",
    };
  if (["document.draft", "task.plan"].includes(kind))
    return {
      label: "外部模型资料共享 / External model data sharing",
      explanation:
        "批准后，将把以下任务输入及已完成的依赖资料提供给配置的模型服务，用于生成文稿或执行计划。请检查具体输入和依赖证据。",
      confirm: "确认共享资料并执行 →",
    };
  if (["research.fetch", "browser.inspect"].includes(kind))
    return {
      label: "模型生成的网页请求 / Model-generated web request",
      explanation:
        "批准后，将把以下完整 URL（包括路径和查询参数）发送给此地址，并可能重定向到审批中列出的允许主机。URL 本身可能包含私人资料，请核对所有允许接收方和每个参数。此前批准生成计划，不等于批准这个网页请求。",
      confirm: "确认访问此网址 →",
    };
  if (kind === "delivery.review")
    return {
      label: "本地成果交付确认 / Local delivery review",
      explanation:
        "批准后，将核验指定成果并在本地任务中心生成交付回执。此操作不发送消息或公开发布。",
      confirm: "确认本地交付 →",
    };
  return {
    label: "重要操作确认 / Action approval",
    explanation:
      "批准后，Agent 将按以下具体内容执行。请核对任务输入、依赖资料和作用范围。",
    confirm: "确认并授权执行 →",
  };
}
function approvalCard(approval) {
  const expired =
    approval.status === "pending" &&
    new Date(approval.expires_at) <= new Date();
  const card = el("article", "approval");
  const approvalInfo = approvalContext(approval);
  card.append(
    badge(expired ? "expired" : approval.status),
    el("div", "section-kicker", approvalInfo.label),
    el("h3", "", approval.title),
    el(
      "p",
      "",
      `有效期至 ${time(approval.expires_at)} · 授权只适用于当前操作版本`,
    ),
  );
  const actions = el("div", "approval-actions");
  actions.append(
    button("查看具体操作 →", "secondary", () => showApproval(approval)),
  );
  card.append(actions);
  return card;
}
function eventRow(event) {
  const row = el("div", "timeline-row");
  row.append(
    el("div", "timeline-time", time(event.at)),
    el("div", "timeline-title", event.kind),
    el(
      "div",
      "timeline-detail",
      (event.task_id || "系统") + (event.detail ? " · " + event.detail : ""),
    ),
  );
  return row;
}
function switchView(next) {
  view = next;
  render();
  if (["observability", "capabilities"].includes(view)) refreshObservability();
  if (view === "monitors") refreshPublicMonitors();
  document
    .querySelectorAll(".nav-item")
    .forEach((node) =>
      node.classList.toggle("active", node.dataset.view === view),
    );
}
function render() {
  renderMetrics();
  $("view-title").textContent = viewLabels[view][0];
  $("view-description").textContent = viewLabels[view][1];
  const content = $("content");
  const filterText = $("task-search")?.value || "",
    filterStatus = $("task-status")?.value || "";
  const activeId = document.activeElement?.id;
  const openCapabilityEvidence = new Set([...content.querySelectorAll(".capability-evidence[open]")].map(node => node.dataset.capability));
  const openMonitorHistory = new Set([...content.querySelectorAll(".monitor-history[open]")].map(node => node.dataset.monitorId));
  const openEvidence = new Set([...content.querySelectorAll(".context-evidence[open]")].map((node) => node.dataset.contextId));
  content.replaceChildren();
  if (view === "overview") {
    const grid = el("div", "grid"),
      left = el("div"),
      right = el("div"),
      tasks = panel("正在推进", "TASK ACTIVITY"),
      outbox = panel("需要你的决定", "HUMAN IN THE LOOP");
    tasks.head.append(
      button("全部任务 ↗", "quiet", () => switchView("tasks")),
    );
    const ordered = [...snapshot.tasks]
      .sort((a, b) => new Date(b.updated_at) - new Date(a.updated_at))
      .slice(0, 6);
    ordered.length
      ? tasks.box.append(...ordered.map(taskRow))
      : tasks.box.append(empty("尚无任务。从新建任务开始，或等待上下文感知。"));
    left.append(tasks.box);
    const pending = snapshot.outbox.filter((a) => a.status === "pending");
    pending.length
      ? outbox.box.append(...pending.slice(0, 3).map(approvalCard))
      : outbox.box.append(empty("目前没有需要你确认的操作。"));
    right.append(outbox.box);
    grid.append(left, right);
    content.append(grid);
    const recent = panel("最近活动", "LATEST EVENTS");
    recent.box.classList.add("detail-section");
    const events = [...snapshot.events].reverse().slice(0, 5);
    events.length
      ? recent.box.append(...events.map(eventRow))
      : recent.box.append(empty("运行事件将在这里出现。"));
    content.append(recent.box);
  } else if (view === "monitors") {
    renderPublicMonitors(content, openMonitorHistory);
    renderResearchGoals(content);
  } else if (view === "observability") {
    renderObservability(content);
  } else if (view === "context") {
    renderContext(content, openEvidence);
  } else if (view === "tasks") {
    renderTasks(content, filterText, filterStatus);
    if (activeId === "task-search") {
      $("task-search").focus();
      $("task-search").setSelectionRange(filterText.length, filterText.length);
    }
  } else if (view === "outbox") {
    const box = panel("人工决策队列", "APPROVALS · EXACT ACTION & VERSION");
    snapshot.outbox.length
      ? box.box.append(...[...snapshot.outbox].reverse().map(approvalCard))
      : box.box.append(empty("尚无确认请求。"));
    content.append(box.box);
  } else if (view === "inbox") {
    const box = panel("已发现的信息", "DISCOVERY INBOX");
    for (const item of [...snapshot.inbox].reverse()) {
      const row = el("div", "task-row"),
        main = el("div", "row-main");
      main.append(
        el("div", "row-title", item.title),
        el("div", "row-meta", item.source_key + " · " + time(item.created_at)),
      );
      const task = snapshot.tasks.find((t) => t.id === item.task_id);
      row.append(el("span", "task-dot", "↓"), main);
      if (task) row.append(button("查看任务 →", "quiet", () => showTask(task)));
      box.box.append(row);
    }
    if (!snapshot.inbox.length)
      box.box.append(empty("上下文感知发现的事项将在这里出现。"));
    content.append(box.box);
  } else if (view === "audit") {
    const attempts = panel("执行尝试", "AGENT RUNS · WORKER · OUTCOME");
    for (const run of [...(snapshot.runs || [])].reverse()) {
      const row = el("div", "timeline-row");
      row.append(
        el("div", "timeline-time", time(run.started_at)),
        badge(run.status),
        el("div", "timeline-title", `${run.worker} · 第 ${run.attempt} 次尝试`),
        el(
          "div",
          "timeline-detail",
          run.task_id +
            " · " +
            (run.error_code || run.result?.summary || "等待结果"),
        ),
      );
      attempts.box.append(row);
    }
    if (!snapshot.runs?.length) attempts.box.append(empty("尚无执行尝试。"));
    attempts.box.classList.add("detail-section");
    content.append(attempts.box);
    const box = panel("执行与决策记录", "DURABLE AUDIT TRAIL");
    const events = [...snapshot.events].reverse();
    events.length
      ? box.box.append(...events.map(eventRow))
      : box.box.append(empty("暂无执行记录。"));
    content.append(box.box);
  } else {
    renderProjectGrants(content);
    const grid = el("div", "tool-grid");
    for (const capability of snapshot.capabilities) {
      const card = el("article", "tool-card panel");
      card.append(
        el(
          "div",
          "eyebrow",
          capability.available ? "CONFIGURED · 配置可用" : "UNAVAILABLE · 配置不可用",
        ),
        el("h3", "detail-section", capability.name),
        el(
          "p",
          "",
          descriptions[capability.name] || "已注册的受控任务执行器。",
        ),
        el(
          "p",
          "",
          `最高自主等级 L${capability.max_level} · 风险类别 ${capability.risk}`,
        ),
        el("p", "capability-boundary", "配置可用不代表安装、凭据或实际执行已验证。"),
      );
      appendCapabilityEvidence(card, capability.name, openCapabilityEvidence);
      grid.append(card);
    }
    content.append(el("p", "observation-note", "以下证据来自历史执行尝试，失败也可能发生在前置校验阶段。结果不代表实时在线、凭据有效或通用健康；未知或失败不改变任务权限与审批规则。"));
    if (observabilityError) content.append(el("p", "observation-note attention-note", observabilityError));
    content.append(grid);
    if (!snapshot.capabilities.length)
      content.append(empty("尚未注册工具能力。"));
  }
}
const contextStateLabels = {
  open: "待办",
  completed: "来源明确完成",
  conflict: "状态冲突 · 待核对",
  observed: "已观察",
  not_observed: "本次未观察到",
};
function contextPriority(item) {
  return Number.isFinite(item.priority) ? item.priority : 0;
}
const contextKindLabels = { action: "行动事项", goal: "目标", preference: "偏好", fact: "事实" };
const contextPriorityLabels = { high: "高", medium: "中", low: "低" };
function contextReason(value) {
  const reason = String(value);
  const labels = {base_priority: "来源基础优先级", explicit_priority: "来源明确优先级", overdue: "已逾期", due_today: "今天截止", due_soon: "近期截止", due_later: "较晚截止", clamped: "应用优先级范围上限/下限"};
  if (reason === "due_not_scored: requires open action") return "此项不是未完成行动，截止日期不增加优先级。";
  const split = reason.indexOf("=");
  return split > 0 && labels[reason.slice(0, split)] ? labels[reason.slice(0, split)] + "：" + reason.slice(split + 1).replace(/^(high|medium|low)\b/, (value) => contextPriorityLabels[value]) : reason;
}
function appendCapabilityEvidence(card, name, opened) {
  const entry = Array.isArray(observability?.capability_health) ? observability.capability_health.find(item => item.name === name) : null;
  const labels = { unknown: "尚无当前策略执行证据", succeeded: "最近历史尝试成功", failed: "最近历史尝试失败", interrupted: "最近历史尝试中断" };
  const state = Object.hasOwn(labels, entry?.state) ? entry.state : "unknown";
  card.append(el("div", "capability-state " + state, labels[state]));
  if (!entry) {
    card.append(el("p", "capability-boundary", observabilityLoading ? "正在读取执行证据…" : "没有可用的证据报告；不能据此判断执行是否成功。"));
    return;
  }
  card.append(el("p", "capability-boundary", "证据报告中的配置状态：" + (entry.configured === true ? "配置可用" : "配置不可用")));
  const detail = el("details", "capability-evidence");
  detail.dataset.capability = name;
  detail.open = opened.has(name);
  detail.append(el("summary", "", "查看策略与执行证据"), detailSection("当前策略摘要", entry.policy_digest || "未知"));
  for (const [key, title] of [["latest", "当前策略最近尝试"], ["last_success", "当前策略最近成功"], ["last_failure", "当前策略最近失败"], ["historical_latest", "其他策略最近尝试 · 不验证当前策略"]]) {
    const observation = entry[key];
    if (!observation) continue;
    const row = el("section", "detail-section capability-observation");
    row.append(el("h3", "", title), observationFacts([
      ["结果", labels[observation.outcome] || "未知"], ["结束时间", time(observation.at)],
      ["执行 ID", observation.run_id || "未知"], ["任务 ID", observation.task_id || "未知"],
      ["结束序号", observedNumber(observation.sequence)],
      ["策略摘要", observation.policy_digest || "未知"],
    ]));
    if (typeof observation.task_id === "string" && observation.task_id) row.append(button("查看执行任务 →", "secondary", async () => {
      const generation = sessionGeneration;
      try {
        const response = await api("/api/tasks/" + encodeURIComponent(observation.task_id));
        const task = await response.json();
        if (generation === sessionGeneration) showTask(task);
      } catch (error) { if (generation === sessionGeneration) notice(error.message); }
    }));
    detail.append(row);
  }
  card.append(detail);
}
function observedNumber(value) {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value.toLocaleString("zh-CN") : "未知";
}
function observedDuration(milliseconds) {
  if (typeof milliseconds !== "number" || !Number.isFinite(milliseconds) || milliseconds < 0) return "未知";
  const seconds = Math.floor(milliseconds / 1000);
  if (seconds < 60) return `${seconds} 秒`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
  return `${Math.floor(seconds / 3600)} 小时 ${Math.floor(seconds % 3600 / 60)} 分`;
}
function observationFacts(pairs) {
  const list = el("dl", "observation-facts");
  for (const [label, value] of pairs) {
    const entry = el("div", "observation-fact");
    entry.append(el("dt", "", label), el("dd", "", value));
    list.append(entry);
  }
  return list;
}
const runnerStateLabels = {ready:"就绪（最近记录）",starting:"启动中",stopped:"已停止",busy:"控制器忙碌",backoff:"等待重试",unavailable:"不可用",invalid:"无效或隔离验证失败",unconfigured:"未配置",missing:"尚无状态文件",stale:"状态已过期"};
const runnerReasonLabels = {not_checked:"尚未检查",controller_busy:"控制器锁被占用",verified:"最近探测已验证",start_dispatched:"已派发固定 VM 启动操作",start_rate_limited:"启动次数达到小时上限",startup_unknown:"上次启动结果未知，需人工核对",vm_missing:"已登记 VM 不存在",vm_state_unknown:"无法确认 VM 状态",isolation_mismatch:"隔离设置不匹配",vm_disk_missing:"VM 磁盘不存在",docker_mismatch:"Docker 环境不匹配",image_unavailable:"固定镜像不可用",command_timeout:"探测命令超时",command_output_limit:"探测输出超限",command_failed:"探测命令失败",interrupted:"观察被中断",verification_failed:"环境验证失败",runner_unconfigured:"未配置隔离运行器",status_missing:"未找到服务状态记录",status_file_unsafe:"状态路径、权限或文件类型不符合要求",status_schema_invalid:"服务状态格式不符合约定",status_identity_mismatch:"状态记录不属于当前运行器根目录",status_future_observation:"观察时间超出未来时钟容差",status_stale:"最近记录超过 180 秒",status_read_failed:"无法安全读取状态文件",status_read_cancelled:"状态读取被取消",status_path_invalid:"运行器路径配置无效"};
function renderRunnerEnvironment(content) {
  const box=panel("隔离运行器环境", "VM SERVICE · LAST RECORDED OBSERVATION");
  box.box.classList.add("runner-environment");
  box.box.append(el("p","observation-note","只读展示 VM 服务最近写入的状态，不会启动或探测 VM。环境就绪记录不等于测试成功、当前策略已验证或整体服务健康。"));
  content.append(box.box);
  const runner=observability?.runner_environment;
  if(!runner || typeof runner!=="object") {
    box.box.append(empty(observabilityError ? "状态请求失败，先前的运行器就绪记录已清除。" : (observabilityLoading ? "正在读取运行器状态…" : "没有可用的运行器状态；当前就绪情况未知。")));
    return;
  }
  const boolEvidence=value=>value===true?"是（记录）":value===false?"否（记录）":"未知";
  const age=runner.age_seconds;
  const ageLabel=typeof age!=="number"||!Number.isFinite(age)?"未知":age<0?`时钟偏差：记录晚于读取 ${Math.abs(age)} 秒`:`${observedDuration(age*1000)}（相对读取时间）`;
  box.box.append(observationFacts([
    ["状态与时效",runnerStateLabels[runner.state] || "未知"],
    ["最近记录的服务状态",runnerStateLabels[runner.recorded_state] || "未知"],
    ["原因",runnerReasonLabels[runner.reason] || "未识别的状态原因"],
    ["文件读取时间",time(runner.checked_at)], ["服务观察时间",time(runner.observed_at)], ["记录年龄",ageLabel],
    ["VM 状态（记录）",["Running","Stopped","Unknown"].includes(runner.vm_state)?runner.vm_state:"未知"],
    ["Docker 就绪",boolEvidence(runner.docker_ready)], ["固定镜像就绪",boolEvidence(runner.image_ready)],
    ["隔离验证",boolEvidence(runner.isolation_verified)], ["最近一小时启动尝试",observedNumber(runner.attempt_count_hour)],
    ["下次尝试时间",runner.next_attempt_at?time(runner.next_attempt_at):"未记录"],
  ]));
  if(runner.state==="stale") box.box.append(el("p","observation-note attention-note","状态记录已过期；所示就绪字段仅是历史证据，不能代表当前 VM 可用。"));
  if(runner.controller_version) box.box.append(el("p","observation-note runner-version",`记录的服务版本摘要：${runner.controller_version}。这是状态文件提供的版本证据，未与当前服务文件重新比对。`));
}
function renderObservability(content) {
  renderRunnerEnvironment(content);
  const report = observability?.observation_report;
  const intro = panel("后台运行观察", "SAMPLED OBSERVATIONS · NOT A HEALTH SLO");
  intro.box.append(el("p", "observation-note", "独立采样周期为 60 秒。采样之间可能发生未观察到的故障；采样覆盖不等于连续运行或健康时长。成功任务总数也不能证明所有能力健康。"));
  content.append(intro.box);
  if (!report) {
    intro.box.append(empty(observabilityError || (observabilityLoading ? "正在读取监控报告…" : "尚无监控报告，等待本机服务提供观察数据。")));
    return;
  }
  intro.box.append(observationFacts([
    ["报告生成", time(report.generated_at)], ["窗口开始", time(report.window_started_at)],
    ["保留窗口", `${observedNumber(report.retention_days)} 天`], ["行数上限", observedNumber(report.row_limit)],
    ["采样数", observedNumber(report.sample_count)], ["进程实例数", observedNumber(report.instance_count)],
    ["首次观察", time(report.first_observed_at)], ["最近观察", time(report.last_observed_at)],
    ["进程采样覆盖时长", observedDuration(report.sampled_coverage_ms)],
    ["最长进程采样连续段", observedDuration(report.longest_sampled_segment_ms)],
    ["采样之间未覆盖时长", observedDuration(report.uncovered_between_samples_ms)],
    ["采样断点", observedNumber(report.discontinuities)],
    ["最大采样间隔", observedDuration(report.largest_gap_ms)],
    ["时钟异常", observedNumber(report.clock_anomalies)],
    ["窗口外暂未清理采样", observedNumber(report.omitted_expired)],
    ["按时间清理的累计采样", observedNumber(report.pruned_by_age)],
    ["按行数清理的累计采样", observedNumber(report.pruned_by_count)],
    ["存储统计不完整的采样", observedNumber(report.incomplete_storage_samples)],
  ]));
  if (report.truncated) intro.box.append(el("p", "observation-note attention-note", "保留策略已清理或过滤过期采样；当前报告不是完整历史，未保留的数据不代表没有发生过任务或故障。"));
  const latest = report.latest;
  if (!latest) {
    intro.box.append(empty("尚无采样。没有数据不等于服务健康。"));
    return;
  }
  const age = new Date(report.generated_at).getTime() - new Date(latest.observed_at).getTime();
  const ageText = !Number.isFinite(age) ? "未知" : age < 0 ? "时钟异常：采样时间晚于报告时间" : observedDuration(age) + (age > 120000 ? " · 超过两个采样周期" : "");
  const current = panel("最近一次采样", "POINT-IN-TIME COUNTS");
  current.box.classList.add("detail-section");
  current.box.append(observationFacts([
    ["采样年龄（相对报告时间）", ageText], ["实例 ID", latest.instance_id || "未知"],
    ["序号", observedNumber(latest.sequence)], ["进程启动", time(latest.process_started_at)],
    ["采样开始", time(latest.sample_started_at)], ["采样完成", time(latest.observed_at)],
    ["进程单调时钟", observedDuration(latest.monotonic_ms)],
  ]));
  const counts = latest.counts || {}, tasks = counts.tasks || {}, runs = counts.runs || {};
  current.box.append(el("h3", "observation-subtitle", "任务与人工决策（采样时刻）"), observationFacts([
    ["任务总数", observedNumber(tasks.total)], ["等待执行", observedNumber(tasks.queued)],
    ["执行中", observedNumber(tasks.running)], ["等待重试", observedNumber(tasks.retry_wait)],
    ["受阻", observedNumber(tasks.blocked)], ["任务待确认", observedNumber(tasks.waiting_approval)],
    ["任务成功", observedNumber(tasks.succeeded)], ["任务失败", observedNumber(tasks.failed)],
    ["任务取消", observedNumber(tasks.cancelled)], ["待审批", observedNumber(counts.approvals_pending)],
    ["过期审批", observedNumber(counts.approvals_expired)], ["过期执行租约", observedNumber(counts.expired_leases)],
    ["执行结果未知", observedNumber(counts.outcome_unknown)], ["待交付", observedNumber(counts.delivery_pending)],
  ]));
  current.box.append(el("h3", "observation-subtitle", "执行尝试"), observationFacts([
    ["尝试总数", observedNumber(runs.total)], ["运行尝试", observedNumber(runs.running)],
    ["成功尝试", observedNumber(runs.succeeded)], ["失败尝试", observedNumber(runs.failed)],
    ["租约过期尝试", observedNumber(runs.lease_expired)], ["取消尝试", observedNumber(runs.cancelled)],
    ["最近一小时尝试", observedNumber(counts.runs_last_hour)],
    ["滚动一小时执行次数上限", counts.run_budget_limit === 0 ? "未设置执行次数上限" : observedNumber(counts.run_budget_limit)],
    ["执行次数预算状态", counts.run_budget_exhausted === true ? "采样时已用尽" : counts.run_budget_exhausted === false ? "采样时未用尽" : "未知"],
  ]));
  const storage = latest.storage || {};
  current.box.append(el("p", "observation-note", "采样不消耗执行次数。未设置次数上限不表示资源无限，其他权限与资源限制仍然有效。"));
  current.box.append(el("h3", "observation-subtitle", "私有状态存储"), observationFacts([
    ["受管私有状态逻辑字节", observedNumber(storage.bytes)], ["文件数", observedNumber(storage.files)],
    ["统计状态", storage.complete === true ? "完整采样" : storage.complete === false ? "部分采样 · 仅已测量部分" : "未知"],
    ["错误代码", storage.error_code || "—"], ["模型费用 / CPU / 内存", "未采集 · 未知"],
  ]), el("p", "observation-note", "逻辑字节是在扫描期间读取的非原子统计，不等于某一时刻的总量、磁盘实际分配量或总可用空间。报告只显示统计元信息，不显示私有文件路径。"));
  content.append(current.box);
}
function renderContext(content, openEvidence) {
  const sources = panel("来源状态", "OBSERVATION SCOPE & FRESHNESS");
  sources.box.append(el("p", "context-guidance", "显示最近记录的来源状态；有时效的来源过期后不能推进绑定任务。部分覆盖、无权限与没有记录分别保留。"));
  for (const source of (snapshot.context_sources || [])) {
    const row = el("article", "approval context-source"), m = source.metadata;
    const availability = sourceAvailability(source);
    row.append(el("h3", "", source.source), el("p", "", `${sourceStateLabels[availability] || availability} · 代次 ${source.generation}`));
    if (m) row.append(el("p", "context-meta", `工具 ${m.tool} · 观察 ${time(m.observed_at)} · 接收 ${time(m.received_at)} · 时效至 ${time(m.fresh_until)}`),
      el("p", "context-meta", `覆盖 ${m.coverage_complete ? "当前查询完整" : "不完整或未知"} · ${m.has_more ? "存在后续页" : "未声明后续页"} · ${m.reason || m.coverage_reason || "—"}`));
    sources.box.append(row);
  }
  if (!(snapshot.context_sources || []).length) sources.box.append(empty("暂无来源状态。"));
  content.append(sources.box);

  const box = panel("个人上下文", "CONTEXT · SOURCES & EVIDENCE");
  const items = [...snapshot.context].sort((a, b) => {
    const rank = (item) => item.present === false || item.state === "not_observed" ? 3 :
      ["open", "conflict"].includes(item.state) ? 0 : item.state === "observed" ? 1 : 2;
    return rank(a) - rank(b) || contextPriority(b) - contextPriority(a) ||
      String(a.id || a.key).localeCompare(String(b.id || b.key));
  });
  const count = Number.isSafeInteger(snapshot.context_count) && snapshot.context_count >= items.length
    ? snapshot.context_count : items.length;
  box.head.append(el("span", "section-kicker context-count", `已显示 ${items.length} / 共 ${count} 项`));
  box.box.append(el("p", "context-guidance", "这里只读展示来源中的记录。来源中缺失 ≠ 已完成；冲突需要人工核对原始证据。优先级来自记录的依据，不代表授权。"));
  if (snapshot.context_truncated)
    box.box.append(el("p", "context-guidance context-warning", "当前快照仅包含部分上下文，未显示的记录不代表不存在。"));
  for (const item of items) {
    const card = el("article", "context-card");
    card.dataset.contextId = String(item.id || item.key || "");
    const head = el("div", "context-card-head");
    const state = el("span", "badge", contextStateLabels[item.state] || "未知状态");
    if (item.state === "conflict") state.classList.add("blocked");
    else if (item.state === "completed") state.classList.add("succeeded");
    head.append(state, el("span", "context-priority", `优先级 ${contextPriority(item)}`));
    const source = (snapshot.context_sources || []).find(s => s.source === item.source);
    if (source && ["stale", "inactive", "unavailable", "invalid"].includes(sourceAvailability(source))) head.append(el("span", "badge blocked", "来源当前不可用 · 保留历史证据"));
    card.append(head, el("h3", "context-text", item.text || "（空记录）"));
    const meta = el("div", "context-meta");
    meta.append(el("span", "", "来源：" + (item.source || "未提供")),
      el("span", "", "类型：" + (contextKindLabels[item.kind] || item.kind || "未分类")));
    if (item.due_date) meta.append(el("span", "", "截止：" + item.due_date));
    if (item.explicit_priority) meta.append(el("span", "", "来源优先标记：" + (contextPriorityLabels[item.explicit_priority] || item.explicit_priority)));
    if (item.present === false) meta.append(el("span", "context-missing", "当前来源中未再出现"));
    card.append(meta);
    if (item.state === "conflict")
      card.append(el("p", "context-warning", "来源中的状态存在冲突，请核对下面的证据；系统未替你认定完成。"));
    const reasons = el("div", "context-reasons");
    reasons.append(el("span", "", "优先级依据"));
    const list = el("ul");
    const values = Array.isArray(item.reasons) ? item.reasons : [];
    if (values.length) for (const reason of values) list.append(el("li", "", contextReason(reason)));
    else list.append(el("li", "", "来源未提供优先级解释。"));
    reasons.append(list);
    card.append(reasons);
    const details = el("details", "context-evidence");
    details.dataset.contextId = card.dataset.contextId;
    details.open = openEvidence.has(details.dataset.contextId);
    const evidence = Array.isArray(item.evidence) ? item.evidence : [];
    details.append(el("summary", "", `查看来源证据与版本 · ${evidence.length} 条`));
    for (const entry of evidence) {
      const row = el("div", "context-evidence-row");
      if (entry.type === "json") row.append(el("span", "section-kicker", `${entry.tool || "—"} · JSON pointer ${entry.pointer || "/（根）"}`), el("pre", "", JSON.stringify(entry.value, null, 2)));
      else row.append(el("span", "section-kicker", Number.isSafeInteger(entry.line) && entry.line > 0 ? `原文第 ${entry.line} 行` : "原文摘录"),
        el("pre", "", entry.text || ""));
      details.append(row);
    }
    if (!evidence.length) details.append(el("p", "", "没有可显示的原文证据。"));
    details.append(el("p", "context-meta", `首次记录 ${time(item.first_seen)} · 最近观察 ${time(item.last_seen)} · 更新 ${time(item.updated_at)}`),
      el("p", "context-meta", `记录 ${item.id || "—"} · 键 ${item.key || "—"} · 来源版本 ${item.revision || "—"}`));
    card.append(details);
    box.box.append(card);
  }
  if (!items.length) box.box.append(empty("暂无已登记上下文。配置授权来源后，观察记录将在这里出现；这不代表没有待办。"));
  content.append(box.box);
}
function renderTasks(content, query, status) {
  const filters = el("div", "filter-row"),
    search = el("input"),
    select = el("select");
  search.id = "task-search";
  search.placeholder = "搜索任务名称或类型…";
  search.setAttribute("aria-label", "搜索任务");
  search.value = query;
  select.id = "task-status";
  select.setAttribute("aria-label", "按状态筛选");
  const all = el("option", "", "全部状态");
  all.value = "";
  select.append(all);
  for (const [key, label] of Object.entries(stateLabels)) {
    const option = el("option", "", label);
    option.value = key;
    select.append(option);
  }
  select.value = status;
  filters.append(search, select);
  content.append(filters);
  const list = panel("任务队列", "TASKS · DEPENDENCIES · RESULTS");
  const update = () => {
    while (list.box.children.length > 1) list.box.lastChild.remove();
    const tasks = snapshot.tasks
      .filter(
        (t) =>
          (!select.value || t.status === select.value) &&
          `${t.title} ${t.kind}`
            .toLowerCase()
            .includes(search.value.toLowerCase()),
      )
      .sort((a, b) => new Date(b.updated_at) - new Date(a.updated_at));
    tasks.length
      ? list.box.append(...tasks.map(taskRow))
      : list.box.append(empty("没有符合条件的任务。"));
  };
  search.addEventListener("input", update);
  select.addEventListener("change", update);
  update();
  content.append(list.box);
  const more = button(
    historyDone ? "已加载全部历史" : "加载更早的任务历史 ↓",
    "secondary detail-section",
    loadHistory,
  );
  more.disabled = historyDone;
  content.append(more);
}
function detailSection(title, body, isCode = false) {
  const node = el("section", "detail-section");
  node.append(
    el("h3", "", title),
    el(isCode ? "pre" : "p", "", isCode ? JSON.stringify(body, null, 2) : body),
  );
  return node;
}
function showTask(task) {
  const request = ++detailRequest;
  $("detail-title").textContent = task.title;
  const body = $("detail-body");
  body.replaceChildren();
  const meta = el("div", "detail-meta");
  meta.append(
    badge(task.status),
    el("span", "", taskStageLabel(task)),
    el("span", "", task.kind),
    el("span", "", `尝试 ${task.attempts}/${task.max_attempts}`),
  );
  body.append(
    meta,
    detailSection("任务 ID", task.id),
    detailSection("任务输入 / Input", task.input, true),
  );
  const assessment = el("section", "detail-section task-assessment");
  assessment.append(el("h3", "", "自主推进判断 / Assessment"), el("p", "", "正在核对当前任务、来源和权限…"));
  body.append(assessment);
  loadAssessment(task, assessment, request);
  if (task.kind === "development.propose") body.append(detailSection(
    "L3 补丁候选 / Patch candidate",
    "成功产物仅经过静态校验（static_validated），生成代码的测试状态为未验证（unverified）。未应用到原仓库。请核对审阅说明、补丁差异、哈希清单和候选 ZIP；本地交付确认仅确认候选成果。",
  ));
  if (task.kind === "development.test") {
    body.append(detailSection("隔离验证边界", "请下载报告核对基线、候选文件、固定命令结果与清理确认。命令通过不等于完整测试覆盖或整体目标完成。"));
    for (const job of snapshot.runner_jobs || []) if (job.task_id === task.id) body.append(detailSection("正在执行的隔离任务", job, true));
  }
  if (task.dependencies?.length)
    body.append(
      detailSection("前置任务 / Dependencies", task.dependencies.join("\n")),
    );
  if (task.error_code)
    body.append(detailSection("异常 / Error", task.error_code));
  if (task.result?.summary)
    body.append(detailSection("交付结果 / Result", task.result.summary));
  if (task.result?.data)
    body.append(detailSection("结构化结果", task.result.data, true));
  for (const [index, artifact] of (task.result?.artifacts || []).entries()) {
    body.append(
      button(
        `↓ 下载 ${artifact.path} · ${artifact.bytes} bytes`,
        "secondary artifact-button",
        () => download(task, index, artifact),
      ),
    );
  }
  const actions = el("div", "dialog-actions");
  if (task.kind === "development.snapshot" && task.status === "succeeded" && snapshot.capabilities.some(c => c.name === "development.propose" && c.available)) {
    actions.append(button("基于此快照生成补丁候选 →", "primary", () => {
      $("detail-dialog").close();
      openCreate();
      createSnapshot = { id: task.id, title: task.title, input: { repository_id: task.input?.repository_id }, kind: task.kind, status: task.status };
      createDependencies = [task.id];
      $("task-kind").value = "development.propose";
      $("task-title").value = "补丁候选：" + task.title;
      $("task-input").value = JSON.stringify({ repository_id: task.input?.repository_id, goal: "" }, null, 2);
      kindChanged();
    }));
  }
  if (
    task.status === "succeeded" &&
    !task.source_key?.startsWith("research:") &&
    task.result?.artifacts?.length &&
    snapshot.capabilities.some(
      (c) => c.name === "delivery.review" && c.available,
    )
  ) {
    actions.append(
      button("提交交付确认 →", "primary", () => {
        $("detail-dialog").close();
        openCreate();
        $("task-title").value = "交付确认：" + task.title;
        $("task-kind").value = "delivery.review";
        createDependencies = [task.id];
        $("task-input").value = JSON.stringify(
          {
            ...(task.kind === "development.propose" ? { artifacts: task.result.artifacts } : { artifact: task.result.artifacts[0] }),
            note: task.result.summary || task.title,
          },
          null,
          2,
        );
        kindChanged();
      }),
    );
  }
  const approval = snapshot.outbox.find(
    (a) => a.task_id === task.id && a.status === "pending",
  );
  if (approval)
    actions.append(
      button("查看待确认操作 →", "primary", () => showApproval(approval)),
    );
  if (
    ["failed", "blocked", "cancelled", "waiting_approval"].includes(task.status) && !task.source_key?.startsWith("research:")
  )
    actions.append(
      button(
        task.status === "waiting_approval" ? "重新发起确认" : "重试任务",
        "secondary",
        async () => {
          if (
            await mutate(
              "/api/tasks/" + encodeURIComponent(task.id) + "/retry",
              {},
            )
          )
            $("detail-dialog").close();
        },
      ),
    );
  if (
    ["queued", "running", "waiting_approval", "retry_wait", "blocked"].includes(
      task.status,
    )
  )
    actions.append(
      button("取消任务", "secondary danger", async () => {
        if (
          await mutate(
            "/api/tasks/" + encodeURIComponent(task.id) + "/cancel",
            {},
          )
        )
          $("detail-dialog").close();
      }),
    );
  body.append(actions);
  if (!$("detail-dialog").open) $("detail-dialog").showModal();
}
function showApproval(approval) {
  detailRequest++;
  const approvalInfo = approvalContext(approval);
  const expired =
    approval.status === "pending" &&
    new Date(approval.expires_at) <= new Date();
  $("detail-title").textContent = approval.title;
  const body = $("detail-body");
  body.replaceChildren(
    badge(expired ? "expired" : approval.status),
    detailSection(
      approvalInfo.label,
      approvalInfo.explanation +
        " 授权绑定当前摘要与任务版本；内容变化或过期后需要重新确认。",
    ),
    detailSection("操作内容 / Exact payload", approval.payload, true),
    detailSection("授权摘要 / Digest", approval.digest),
    detailSection("有效期 / Expires", time(approval.expires_at)),
  );
  if (
    typeof approval.payload?.destination === "string" &&
    approval.payload.destination
  )
    body.append(
      detailSection("资料接收方 / Destination", approval.payload.destination),
    );
  if (approval.payload?.research?.goal?.objective) body.append(detailSection("研究目标 / Research objective", approval.payload.research.goal.objective));
  const dependencies = approval.payload?.dependencies;
  if (Array.isArray(dependencies) && dependencies.length) {
    const evidence = el("section", "detail-section");
    evidence.append(
      el("h3", "", "已完成的依赖证据 / Completed dependency evidence"),
    );
    for (const dependency of dependencies) {
      if (typeof dependency.task_id !== "string") continue;
      const entry = el("div", "approval");
      entry.append(
        el("h3", "", dependency.title || dependency.task_id),
        el(
          "p",
          "",
          dependency.summary_excerpt || "查看完整任务结果与交付文件。",
        ),
        el(
          "div",
          "timeline-detail",
          "Result SHA-256: " + (dependency.result_sha256 || "—"),
        ),
      );
      entry.append(
        button("查看完整证据 →", "secondary", async () => {
          const generation = sessionGeneration;
          try {
            const response = await api(
              "/api/tasks/" + encodeURIComponent(dependency.task_id),
            );
            const task = await response.json();
            if (generation !== sessionGeneration) return;
            showTask(task);
          } catch (error) {
            if (generation === sessionGeneration) notice(error.message);
          }
        }),
      );
      evidence.append(entry);
    }
    body.append(evidence);
  }
  const task = snapshot.tasks.find((t) => t.id === approval.task_id);
  if (task?.result?.summary)
    body.append(detailSection("相关任务背景", task.result.summary));
  if (expired) {
    body.append(
      detailSection(
        "确认已过期",
        "重新发起确认会生成新的授权摘要。请再次核对具体操作。",
      ),
      button("重新发起确认", "primary", async () => {
        if (
          await mutate(
            "/api/tasks/" + encodeURIComponent(approval.task_id) + "/retry",
            {},
          )
        )
          $("detail-dialog").close();
      }),
    );
  } else if (approval.status === "pending") {
    const actions = el("div", "dialog-actions");
    const decide = async (approve) => {
      for (const btn of actions.querySelectorAll("button")) btn.disabled = true;
      const ok = await mutate(
        "/api/outbox/" + encodeURIComponent(approval.id) + "/decision",
        { digest: approval.digest, approve },
      );
      if (ok) $("detail-dialog").close();
      else {
        for (const btn of actions.querySelectorAll("button"))
          btn.disabled = false;
      }
    };
    actions.append(
      button("拒绝执行", "secondary danger", () => decide(false)),
      button(approvalInfo.confirm, "primary", () => decide(true)),
    );
    body.append(actions);
  }
  if (!$("detail-dialog").open) $("detail-dialog").showModal();
}
async function loadHistory() {
  const generation = sessionGeneration;
  try {
    const response = await api(
      "/api/tasks/history?limit=50" +
        (historyCursor ? "&before=" + encodeURIComponent(historyCursor) : ""),
    );
    const page = await response.json();
    if (generation !== sessionGeneration) return;
    const ids = new Set(snapshot.tasks.map((t) => t.id));
    snapshot.tasks.push(...page.tasks.filter((t) => !ids.has(t.id)));
    historyCursor = page.next_cursor || historyCursor;
    historyDone = !page.next_cursor;
    render();
  } catch (error) {
    notice(error.message);
  }
}
function artifactDownloadName(artifact) {
  const extensions = new Map([
    ["application/zip", ".zip"], ["application/json", ".json"],
    ["text/x-diff", ".patch"], ["text/markdown", ".md"], ["text/plain", ".txt"],
  ]);
  const stem = /^[a-f0-9]{64}$/.test(artifact.sha256 || "") ? artifact.sha256 : String(artifact.path || "artifact").split("/").pop()
    .replace(/\.[^.]*$/, "").replace(/[^A-Za-z0-9_-]/g, "_") || "artifact";
  return stem + (extensions.get(artifact.media_type) || ".txt");
}
async function download(task, index, artifact) {
  const generation = sessionGeneration;
  try {
    const response = await api(
      "/api/tasks/" + encodeURIComponent(task.id) + "/artifacts/" + index,
    );
    const blob = await response.blob();
    if (generation !== sessionGeneration) return;
    const url = URL.createObjectURL(blob);
    const link = el("a");
    link.href = url;
    link.download = artifactDownloadName(artifact);
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (error) {
    notice(error.message);
  }
}
function developmentSnapshots() {
  const sources = snapshot.tasks.filter(t => t.kind === "development.snapshot" && t.status === "succeeded");
  if (createSnapshot && !sources.some(t => t.id === createSnapshot.id)) sources.push(createSnapshot);
  return sources;
}
function kindChanged() {
  const kind = $("task-kind").value;
  const profile = (snapshot.task_profiles || []).find(p => p.kind === kind);
  for (const option of $("task-level").options) option.disabled = Number(option.value)>0 && profile && Number(option.value)<profile.default_level;
  if ($( "task-level").selectedOptions[0]?.disabled) $("task-level").value="0";
  const isText = textKinds.has(kind);
  const input = $("task-input");
  if (
    input.value.trim() === "{}" &&
    ["research.fetch", "browser.inspect"].includes(kind)
  )
    input.value = JSON.stringify(
      { url: "https://<allowed-host>/<path>" },
      null,
      2,
    );
  if (input.value.trim() === "{}" && kind === "project.snapshot") {
    const grant = (projectGrants || []).find(projectGrantLive);
    input.value = JSON.stringify(grant ? projectGrantInput(grant) : {project_id:"<configured-project-id>",grant_generation:0,selection_digest:"<current-selection-digest>"}, null, 2);
  }
  if (input.value.trim() === "{}" && kind === "document.extract")
    input.value = JSON.stringify(
      { source_id: "<configured-source-id>" },
      null,
      2,
    );
  if (input.value.trim() === "{}" && kind.startsWith("development."))
    input.value = JSON.stringify(kind === "development.propose" ? { repository_id: "<configured-repository-id>", goal: "" } : { repository_id: "<configured-repository-id>" }, null, 2);
  $("development-source-field").hidden = kind !== "development.propose";
  const sources = $("development-source");
  sources.replaceChildren();
  const placeholder = el("option", "", "选择同仓库的已完成快照"); placeholder.value = ""; sources.append(placeholder);
  if (kind === "development.propose") {
    for (const task of developmentSnapshots()) {
      const option = el("option", "", `${task.title} · ${task.input?.repository_id || "—"}`);
      option.value = task.id; sources.append(option);
    }
    sources.value = createDependencies[0] || "";
  }
  $("task-text").hidden = !isText;
  document.querySelector("label[for=task-text]").hidden = !isText;
  $("create-form").querySelector("details").open = !isText;
  $("create-form").querySelector(".hint").textContent =
    descriptions[kind] || "输入格式由所选能力定义。";
}
function openCreate() {
  createDependencies = [];
  createSnapshot = null;
  $("create-form").reset();
  $("task-input").value = "{}";
  if (!token) {
    $("token").focus();
    notice("先输入本机令牌连接控制台。");
    return;
  }
  const select = $("task-kind");
  select.replaceChildren();
  for (const capability of snapshot.capabilities) {
    if (["public.monitor.fetch", "public.monitor.report"].includes(capability.name) || capability.name.startsWith("public.research.")) continue;
    const option = el(
      "option",
      "",
      capability.name + (capability.available ? "" : " · 暂不可用"),
    );
    option.value = capability.name;
    select.append(option);
  }
  createKey = "dashboard:" + crypto.randomUUID();
  kindChanged();
  $("create-dialog").showModal();
}
$("development-source").addEventListener("change", () => {
  const source = developmentSnapshots().find(t => t.id === $("development-source").value);
  createDependencies = source ? [source.id] : [];
  if (source) {
    let input = {};
    try { input = JSON.parse($("task-input").value); } catch {}
    $("task-input").value = JSON.stringify({ repository_id: source.input.repository_id, goal: typeof input?.goal === "string" ? input.goal : "" }, null, 2);
  }
});
$("task-kind").addEventListener("change", () => {
  $("task-input").value = "{}";
  createDependencies = [];
  kindChanged();
});
$("unlock-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  sessionGeneration++;
  token = $("token").value.trim();
  $("token").value = "";
  notice("");
  await refresh();
});
$("lock").addEventListener("click", lock);
$("lock-mobile").addEventListener("click", lock);
$("refresh").addEventListener("click", refresh);
$("create").addEventListener("click", openCreate);
document
  .querySelectorAll("[data-view]")
  .forEach((node) =>
    node.addEventListener("click", () => switchView(node.dataset.view)),
  );
document
  .querySelectorAll("[data-close]")
  .forEach((node) =>
    node.addEventListener("click", () => $(node.dataset.close).close()),
  );
$("create-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  let input;
  try {
    input = JSON.parse($("task-input").value);
    if (!input || typeof input !== "object" || Array.isArray(input))
      throw new Error();
  } catch {
    notice("任务输入必须是 JSON 对象。");
    return;
  }
  if (textKinds.has($("task-kind").value)) {
    if ($("task-text").value.trim()) input.text = $("task-text").value.trim();
    if (!input.title) input.title = $("task-title").value.trim();
  }
  if ($("task-kind").value === "development.propose") {
    const source = developmentSnapshots().find(t => t.id === $("development-source").value);
    if (!source || source.input?.repository_id !== input.repository_id) {
      notice("请选择与 repository_id 一致的已完成源码快照。");
      return;
    }
    createDependencies = [source.id];
  }
  const submit = event.submitter;
  submit.disabled = true;
  const ok = await mutate("/api/tasks", {
    kind: $("task-kind").value,
    title: $("task-title").value.trim(),
    input,
    source_key: createKey,
    requested_level: Number($("task-level").value),
    dependencies: createDependencies,
    priority: 50,
    category: "manual",
  });
  submit.disabled = false;
  if (ok) {
    $("create-dialog").close();
    $("task-title").value = "";
    $("task-text").value = "";
    $("task-input").value = "{}";
    switchView("tasks");
  }
});
setInterval(() => {
  if (!document.hidden) refresh();
}, 5000);

const sourceStateLabels = {explicit:"明确文本来源（未设置时效）",available:"可用",partial:"部分覆盖",stale:"已过期",unavailable:"不可用",invalid:"响应无效",inactive:"已停用"};
function sourceAvailability(source) {
 const value=source.availability, until=source.metadata?.fresh_until;
 return ["available","partial"].includes(value) && until && new Date(until)<=new Date() ? "stale" : value;
}
function taskStageLabel(task) {
 const p=(snapshot.task_profiles || []).find(p=>p.kind===task.kind);
 return p ? `L${p.default_level} 能力阶段` : `历史登记 L${task.level}`;
}
const advanceLabels={waiting_companion:"等待本机项目读取助手连接",needs_selection:"需要重新确认项目选择",waiting_runner:"等待隔离执行或清理完成",ready:"可自动推进",waiting_dependencies:"等待依赖",waiting_budget:"等待次数预算",waiting_retry:"等待重试时间",needs_approval:"需要人工确认",needs_configuration:"需要配置或范围调整",needs_replan:"需要基于当前来源重新规划",needs_outcome_review:"结果不确定，需要核对",running:"正在执行",finished:"本项执行已结束",stopped:"已停止"};
const ownerLabels={system:"系统",human:"你",wait:"等待"};
async function loadAssessment(task,node,request) {
 const generation=sessionGeneration;
 try {
  const response=await api("/api/tasks/"+encodeURIComponent(task.id)+"/assessment");
  const data=await response.json();
  if (generation!==sessionGeneration || request!==detailRequest || !node.isConnected) return;
  const a=data.assessments?.[0];
  if (!a || a.task_id!==task.id) throw new Error("判断报告不可用。");
  node.replaceChildren(el("h3","","自主推进判断 / Assessment"),el("p","",`L${a.level} · ${a.category} · ${advanceLabels[a.advance] || a.advance}`),el("p","", descriptions[task.kind] || a.scope || ""));
  node.append(el("p","context-meta",`判断时间 ${time(a.as_of)} · 任务版本 ${a.task_version} · 历史登记 L${task.level}。等级表示工作范围；执行前仍会重新检查。`));
  if(a.task_version!==task.version) node.append(el("p","context-warning","任务状态已变化；此判断基于新版本，请刷新任务详情。"));
  const reasons=el("ul");
  for(const r of a.reasons || []) reasons.append(el("li","",`${ownerLabels[r.owner] || r.owner}：${assessmentReason(r.code)}${r.related_id ? " · "+r.related_id : ""}`));
  node.append(reasons);
  if(a.verification_gaps?.length) node.append(detailSection("尚未证明的结果",a.verification_gaps.map(code => verificationGapLabels[code] || code).join("\n")));
 } catch(error) {
  if(generation===sessionGeneration && request===detailRequest && node.isConnected) node.replaceChildren(el("h3","","自主推进判断 / Assessment"),el("p","context-warning","无法获取当前判断："+error.message));
 }
}
function assessmentReason(code) { return assessmentReasonLabels[code] || code; }
const assessmentReasonLabels={
project_scope_changed:"项目授权或文件名单已改变，需要重新选择",project_companion_unavailable:"只读助手尚未连接或连接已过期",project_observation_active:"当前项目已有读取正在进行",
runner_job_active:"隔离执行尚未结束或清理未确认，暂缓领取新任务",context_not_current:"来源已改变、失效或过期",execution_succeeded:"本项执行已成功；业务验收范围见下方缺口",context_replan_required:"需要根据当前来源重新建立任务",task_failed:"执行失败，检查错误后决定是否重试",task_cancelled:"任务已取消",lease_expired:"执行租约已过期",outcome_unknown:"执行结果不确定，先核对实际状态",attempts_exhausted:"已达到尝试次数上限",lease_recovery_pending:"等待执行租约恢复处理",lease_active:"执行租约有效",unrecognized_task_state:"任务状态无法识别",capability_unregistered:"未登记所需能力",capability_unavailable:"所需能力尚未配置",capability_scope_unsupported:"配置的等级上限不足以完成该项工作",dependency_missing:"依赖任务不存在",dependency_pending:"等待前置任务完成",dependency_blocked:"前置任务受阻，请查看其判断",manual_retry_required:"需要明确重试操作",approval_after_dependencies:"依赖完成后才能准备准确确认内容",approval_state_requires_retry:"需重新发起当前操作确认",retry_backoff:"等待重试间隔结束",hourly_run_budget:"本小时运行次数预算已用完",eligible_for_claim:"符合当前任务领取条件",runtime_preflight_not_evaluated:"工具、文件和存储等运行前检查将在执行时完成",approval_missing:"缺少具体操作授权",approval_policy_changed:"能力策略已变化，需要新确认",approval_expired:"原操作授权已过期",approval_evidence_changed:"授权绑定的输入或依赖证据已变化",approval_pending:"具体操作等待你确认",approval_not_granted:"当前操作没有有效授权"
};

const verificationGapLabels={worktree_atomicity_unverified:"文件观察不是原子工作树快照",git_commit_not_verified:"未证明对应某个 Git 提交",project_understanding_unverified:"读取文件不代表理解整个项目",external_disclosure_not_authorized:"本地读取不授予外部模型分享权限",test_coverage_unverified:"尚未证明测试覆盖完整",semantic_completeness_unverified:"尚未证明信息提取完整",actions_not_executed:"尚未执行提取出的待办",source_truth_unverified:"未验证来源内容真实性",research_coverage_unverified:"未验证检索覆盖完整性",interactive_actions_not_supported:"此能力不支持网页交互操作",code_correctness_unverified:"未验证代码正确性",tests_not_executed:"未执行生成代码或测试",context_completeness_unverified:"上下文覆盖可能不完整",personal_goals_not_completed:"未证明个人目标已完成",plan_effectiveness_unverified:"尚未验证方案有效性",child_execution_not_implied:"计划成功不代表子任务已完成",goal_completion_unverified:"尚未证明整体目标完成",content_truth_unverified:"未验证生成内容事实",human_acceptance_required:"内容仍需人工验收",external_delivery_not_supported:"此能力不支持对外发送或发布",repository_not_modified:"尚未应用到原仓库",behavior_correctness_unverified:"未验证修改后的行为",content_correctness_unverified:"未验证成果内容正确性"};
