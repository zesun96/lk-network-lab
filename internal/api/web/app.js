import {
  $,
  api,
  guard,
  notify,
  download,
  esc,
  title,
  seconds,
  date,
} from "./format.js";
import { networkAt, preview, timeline } from "./diagram.js";
import { editor } from "./editor.js";
import { SceneLibrary } from "./library.js";
import { reference, renderReport, renderComparison } from "./results.js";

let catalog,
  plan,
  trace,
  runs = [],
  job = {},
  report,
  currentTab = "edit",
  lastBatch = "",
  livePlan,
  opening = 0;
const library = new SceneLibrary(
  (record, focus) => {
    trace = null;
    displayPlan(record.scenario, focus, { record });
  },
  () => selectPreset(0),
);
const phases = {
  queued: "准备中",
  starting: "启动独立 SFU",
  connecting: "等待首帧与中继验证",
  running: "正在施加网络条件",
  draining: "正在汇总数据",
  complete: "实验完成",
  cancelled: "实验已取消",
  failed: "实验失败",
};

function historyList() {
  $("history-count").textContent = runs.length;
  $("history").innerHTML = runs.length
    ? runs
        .map(
          (
            r,
          ) => `<button class="history-item ${r.id === report?.id ? "active" : ""}" data-run="${esc(r.id)}" title="${esc(r.id)}">
  <span class="row"><i class="dot ${r.warnings?.length ? "amber" : ""}"></i><b>${esc(title(r.name))}</b></span>
  <small>${date(r.start)} · ${esc(r.build)}</small></button>`,
        )
        .join("")
    : '<p class="sub">还没有完成的实验</p>';
}
function setTab(tab) {
  currentTab = tab;
  for (const k of ["edit", "report", "compare"]) {
    $(k).hidden = k !== tab;
    $("tab-" + k).classList.toggle("active", tab === k);
  }
  for (const id of ["json", "export"]) $(id).hidden = tab !== "edit";
  $("export").disabled = !plan;
  $("json").disabled = !plan;
  if (tab === "report") renderReport(report);
  if (tab === "compare") renderComparison(report, runs).catch(notify);
}
function displayPlan(
  next,
  focus,
  { preset = -1, record = null, dirty = false, keepLocation = false } = {},
) {
  if (!next.timeline) next = { ...next, timeline: [] };
  plan = next;
  library.select(record, dirty, preset !== -1);
  if (!keepLocation)
    history.replaceState(
      null,
      "",
      location.pathname + (record ? "#scenario-" + record.id : ""),
    );
  for (const el of $("presets").children)
    el.classList.toggle("active", Number(el.dataset.preset) === preset);
  $("title").textContent = record ? plan.name : title(plan.name);
  $("subtitle").textContent =
    seconds(plan.durationMs) +
    " · 种子 " +
    plan.seed +
    " · " +
    (plan.reference
      ? "基于观测值拟合的网络条件"
      : "真实 WebRTC 会话 · 合成视频");
  $("run").disabled = !!job.active;
  $("capture").hidden = !plan.reference && !trace;
  $("capture").innerHTML =
    (plan.reference ? reference(plan.reference) : "") +
    (trace
      ? `<div class="row trace-options">
 <label class="check"><input type="checkbox" id="estimate" ${trace.options.estimateInterruptions ? "checked" : ""}> 由成对重连事件假设短时中断</label>
 <label class="check"><input type="checkbox" id="rate" ${trace.options.estimateRate ? "checked" : ""}> 使用估计带宽限速</label>
 <label class="check"><input type="checkbox" id="handoff" ${trace.options.handoffs ? "checked" : ""}> 根据 Wi-Fi / 蜂窝切换路径和端口</label>
 <label class="check">采样窗口<select id="step">${[0, 250, 500, 1000, 2000, 5000].map((v) => `<option value="${v}" ${v === (trace.options.stepMs || 0) ? "selected" : ""}>${v ? v + " ms" : "自动"}</option>`).join("")}</select></label>
 <button id="fit">重新拟合</button><button id="download-trace">下载现场</button>
 <p class="sub">单向延迟按 RTT 一半估算，抖动取接收端测量值。可选中断取重连窗口前半段。重新拟合会替换当前编辑。</p></div>`
      : "");
  timeline(plan);
  preview(
    plan,
    Math.min(
      plan.durationMs,
      Math.max(0, focus ?? plan.timeline[0]?.atMs ?? 0),
    ),
  );
  setTab("edit");
}
function selectPreset(i) {
  trace = null;
  displayPlan(catalog.presets[i], undefined, { preset: i });
}
function edit(kind, index) {
  const target = library.current;
  editor(
    plan,
    kind,
    index,
    async (next, focus) => {
      if (!target) {
        displayPlan(next, focus, { dirty: true });
        return;
      }
      try {
        const saved = await library.write(next, target);
        displayPlan(saved.scenario, focus, { record: saved });
      } catch (error) {
        // Retain the exact edited plan locally if another tab won the race.
        displayPlan(next, focus, { record: target, dirty: true });
        notify(error);
      }
    },
    !!target,
  );
}
async function fit() {
  let measured;
  try {
    measured = await api("derive", trace);
  } catch (e) {
    if (!e.message.includes("no usable measurements")) throw e;
    // A log-only reconnect requires the user to opt in before inferring a fault.
    if (
      !trace.options.estimateInterruptions &&
      trace.trace.rows.some((x) =>
        [
          "reconnecting",
          "signalReconnecting",
          "resume_start",
          "full_reconnect",
          "ws_reconnect",
        ].includes(x.kind),
      )
    ) {
      $("capture").hidden = false;
      $("capture").innerHTML =
        '<div class="reference">缺少可用媒体样本和明确的离线记录。可以尝试以成对重连事件的前半段作为假设中断。<div class="row"><button id="try-infer">按假设拟合</button><button id="ignore">放弃这份现场</button></div></div>';
      $("run").disabled = true;
      setTab("edit");
      return;
    }
    throw Error("没有可用于拟合的媒体样本或成对事件，请更换时间窗口。");
  }
  displayPlan(
    measured,
    measured.timeline.find(
      (c) =>
        c.down?.blocked ||
        c.up?.blocked ||
        c.signalBlocked ||
        c.down?.lossPct ||
        c.up?.lossPct,
    )?.atMs,
  );
}
async function loadTrace(data) {
  const last = trace;
  trace = { trace: data, options: {} };
  try {
    await fit();
  } catch (e) {
    trace = last;
    throw e;
  }
}
async function openRun(id, focus = true) {
  const token = ++opening;
  const data = await api("runs/" + id);
  if (token !== opening) return;
  report = data;
  historyList();
  if (focus) {
    setTab("report");
    history.replaceState(null, "", "#run-" + report.id);
  }
}

function showStatus() {
  const running = !!job.active;
  $("run").disabled = running || !!$("try-infer");
  $("health").textContent = running ? "实验运行中" : "服务在线";
  $("health").className = "online";
  $("status").hidden = !job.id;
  if (!job.id) return;
  const completed = job.runs?.length || 0;
  const ratio =
    running && job.total
      ? Math.min(
          100,
          (100 *
            ((job.index ? job.index - 1 : 0) +
              Math.min(1, job.elapsedMs / job.durationMs))) /
            job.total,
        )
      : (100 * completed) / job.total;
  $("status").innerHTML =
    `<div class="row"><strong>${esc(phases[job.phase] || job.phase)}</strong><span>${esc(title(job.name))} · ${esc(job.build)}</span>
 <span class="push">${running ? "第 " + job.index + " / " + job.total + " 轮 · " + seconds(job.elapsedMs) + " / " + seconds(job.durationMs) + " · 已变更 " + job.applied + " 次" : "已完成 " + completed + " / " + job.total + " 轮"}</span>
 ${running ? '<button id="stop" class="danger">停止实验</button>' : completed ? `<button data-run="${esc(job.runs.at(-1))}">查看报告</button>` : ""}</div>
 ${running ? `<progress max="100" value="${ratio}"></progress>` : ""}
 ${job.error ? `<p class="error">${esc(job.error)}</p>` : ""}`;
  if (
    running &&
    currentTab === "edit" &&
    lastBatch === job.id &&
    livePlan === plan &&
    plan &&
    job.phase === "running"
  )
    preview(plan, Math.min(job.elapsedMs, plan.durationMs));
}
let fetching = false;
async function update(initial = false) {
  if (fetching) return;
  fetching = true;
  try {
    const data = await api("status");
    const changed = runs[0]?.id !== data.history?.[0]?.id;
    runs = data.history || [];
    job = data.job || {};
    showStatus();
    if (changed || initial) historyList();
    if (!job.active && job.id && job.id === lastBatch) {
      lastBatch = "";
      if (job.phase === "complete" && job.runs.length) {
        await openRun(job.runs.at(-1));
        if (job.runs.length > 1) setTab("compare");
      }
    }
    if (!initial && changed && currentTab === "compare")
      await renderComparison(report, runs);
  } finally {
    fetching = false;
  }
}
async function watch() {
  try {
    await update();
  } catch {
    $("health").textContent = "连接中断，正在重试";
    $("health").className = "";
  } finally {
    setTimeout(watch, job.active ? 850 : 4000);
  }
}
async function init() {
  $("return").hidden = !location.pathname.startsWith("/lab/");
  catalog = await api("catalog");
  $("builds").textContent = catalog.builds
    .map((b) => b.name + " · " + b.revision)
    .join(" / ");
  $("candidate-label").hidden = catalog.builds.length < 2;
  $("candidate-label").title = $("builds").textContent;
  $("count").textContent = catalog.presets.length;
  $("presets").innerHTML = catalog.presets
    .map(
      (p, i) =>
        `<button data-preset="${i}"><span>${esc(title(p.name))}</span><small>${p.durationMs / 1000}s</small></button>`,
    )
    .join("");
  selectPresetOnLoad();
  await Promise.all([update(true), library.refresh().catch(notify)]);
  const cached = sessionStorage.getItem("lk-trace-v1");
  const match = location.hash.match(/^#run-([a-f0-9]{16})$/);
  const saved = location.hash.match(/^#scenario-([a-f0-9]{16})$/);
  if (job.active && !cached && !match && !saved) {
    const active = await api("active/" + job.id).catch(() => null);
    if (active) {
      lastBatch = job.id;
      livePlan = active;
      displayPlan(active, job.elapsedMs);
    }
  }
  if (cached) {
    await loadTrace(JSON.parse(cached));
    sessionStorage.removeItem("lk-trace-v1");
    history.replaceState(null, "", location.pathname);
  } else if (saved) await library.open(saved[1]);
  else if (match) await openRun(match[1]);
  else if (runs[0]) await openRun(runs[0].id, false);
}
function selectPresetOnLoad() {
  displayPlan(catalog.presets[0], undefined, { preset: 0, keepLocation: true });
}
document.addEventListener(
  "click",
  guard(async (e) => {
    const b = e.target.closest("button,[data-node]");
    if (!b || !catalog || b.closest("dialog")) return;
    const d = b.dataset;
    if (d.tab) {
      if (d.tab === "edit" && library.current)
        history.replaceState(
          null,
          "",
          location.pathname + "#scenario-" + library.current.id,
        );
      setTab(d.tab);
      return;
    }
    if (d.scene) {
      await library.open(d.scene);
      return;
    }
    if (d.preset !== undefined) {
      if (library.canReplace()) selectPreset(+d.preset);
      return;
    }
    if (d.run) {
      await openRun(d.run);
      return;
    }
    if (d.node) {
      const k = plan.links.findIndex((l) => l.id === d.node);
      if (k < 0)
        edit(
          "peer",
          plan.peers.findIndex((c) => c.id === d.node),
        );
      else {
        const link = networkAt(plan, +$("seek").value).get(d.node);
        const last = Math.max(-1, ...Object.values(link.appliedBy));
        if (last < 0) edit("link", k);
        else edit("linkStep", last);
      }
      return;
    }
    if (d.step !== undefined) {
      edit(plan.timeline[+d.step].peer ? "peerStep" : "linkStep", +d.step);
      return;
    }
    if (d.at !== undefined) {
      preview(plan, +d.at);
      return;
    }
    switch (b.id) {
      case "new-scene":
      case "copy-scene":
      case "save-scene":
      case "delete-scene":
        library.manage(b.id.split("-")[0], plan, catalog.blank);
        break;
      case "refresh-scenes":
        await library.refresh();
        break;
      case "new-peer":
        edit("peer");
        break;
      case "new-link":
        edit("link");
        break;
      case "new-effect":
        edit("linkStep");
        break;
      case "new-action":
        edit("peerStep");
        break;
      case "settings":
      case "json":
        edit(b.id);
        break;
      case "export":
        download("network-scenario.json", plan);
        break;
      case "save-run":
        download("trial-" + report.id + ".json", report);
        break;
      case "download-trace":
        download("network-trace.json", trace.trace);
        break;
      case "observed": {
        if (!library.canReplace()) break;
        const peer = $("observed-peer").value;
        const t = await api(
          "runs/" + report.id + "/trace/" + encodeURIComponent(peer),
        );
        await loadTrace(t);
        break;
      }
      case "load-run":
        if (!library.canReplace()) break;
        trace = null;
        displayPlan(report.scenario);
        break;
      case "import":
        $("upload").click();
        break;
      case "ignore":
        trace = null;
        displayPlan(plan, +$("seek").value, {
          record: library.current,
          dirty: library.dirty,
        });
        break;
      case "try-infer":
        trace.options.estimateInterruptions = true;
        await fit();
        break;
      case "fit":
        if (!library.canReplace()) break;
        trace.options = {
          estimateInterruptions: $("estimate").checked,
          estimateRate: $("rate").checked,
          handoffs: $("handoff").checked,
          stepMs: Number($("step").value),
        };
        await fit();
        break;
      case "run": {
        if (!$("repeat").reportValidity() || !$("repeat").value)
          throw Error("轮次应为 1 到 20 的整数。");
        $("run").disabled = true;
        try {
          job = await api("run", {
            scenario: plan,
            repeat: Number($("repeat").value),
            compare: $("candidate").checked,
          });
          lastBatch = job.id;
          livePlan = plan;
          showStatus();
          await update();
        } finally {
          $("run").disabled = !!job.active;
        }
        break;
      }
      case "stop":
        await api("cancel", { id: job.id });
        await update();
        break;
    }
  }),
);
$("map").addEventListener("keydown", (e) => {
  if (e.key === "Enter" || e.key === " ") {
    const node = e.target.closest("[data-node]");
    if (node) {
      e.preventDefault();
      node.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    }
  }
});
$("seek").oninput = (e) => preview(plan, +e.target.value);
$("upload").onchange = guard(async (e) => {
  const f = e.target.files[0];
  e.target.value = "";
  if (!f || !library.canReplace()) return;
  if (f.size > 48 * 1024 * 1024) throw Error("文件超过 48 MiB。");
  const data = JSON.parse(await f.text());
  if (data.format === "lk-trace-v1") await loadTrace(data);
  else {
    const raw = data.scenario || data;
    if (raw.version !== 1 || !Array.isArray(raw.peers))
      throw Error(
        "请选择网络现场、场景或实验报告 JSON。原始日志可通过 lab derive -logs 转换。",
      );
    const checked = await api("validate", raw);
    trace = null;
    displayPlan(checked);
  }
});
matchMedia("(max-width: 660px)").addEventListener("change", () => {
  if (plan) preview(plan, Number($("seek").value));
});
init()
  .catch(notify)
  .finally(() => setTimeout(watch, 900));
