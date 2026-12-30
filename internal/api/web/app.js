import { t as tr, labels, bindLanguage, locale } from "./ui/lab.js";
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
import { interconnect } from "./interconnect.js";
import { SceneLibrary } from "./library.js";
import { CaseLibrary } from "./cases.js";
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
const phases = labels({
  queued: "Queued",
  starting: "Starting isolated SFU",
  connecting: "Waiting for first frame and relay checks",
  running: "Applying network conditions",
  draining: "Aggregating results",
  complete: "Test complete",
  cancelled: "Test canceled",
  failed: "Test failed",
});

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
    : `<p class="sub">${tr("No completed runs yet")}</p>`;
}
const incidents = new CaseLibrary({
  edit: (snapshot) => {
    if (!library.canReplace()) return;
    trace = null;
    displayPlan(snapshot, 0, { dirty: true });
  },
  started: (current) => {
    job = current;
    lastBatch = "";
    showStatus();
  },
});
function setTab(tab) {
  currentTab = tab;
  for (const k of ["edit", "report", "compare", "cases"]) {
    $(k).hidden = k !== tab;
    $("tab-" + k).classList.toggle("active", tab === k);
  }
  for (const id of ["json", "export", "mesh-export"]) $(id).hidden = tab !== "edit";
  $("export").disabled = $("mesh-export").disabled = !plan;
  $("json").disabled = !plan;
  if (tab === "report") renderReport(report);
  if (tab === "compare") renderComparison(report, runs).catch(notify);
  if (tab === "cases")
    incidents
      .show(plan, catalog.builds, job, runs, report?.caseId)
      .catch(notify);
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
  renderPlan(record, focus);
  setTab("edit");
}

function renderPlan(record, focus) {
  $("title").textContent = record ? plan.name : title(plan.name);
  $("subtitle").textContent =
    seconds(plan.durationMs) +
    tr(" · Seed ") +
    plan.seed +
    " · " +
    (plan.reference
      ? tr("Network conditions estimated from observations")
      : tr("Live WebRTC sessions · Synthetic video"));
  $("run").disabled = !!job.active;
  $("capture").hidden = !plan.reference && !trace;
  $("capture").innerHTML =
    (plan.reference ? reference(plan.reference) : "") +
    (trace
      ? `<div class="row trace-options">
 <label class="check"><input type="checkbox" id="estimate" ${trace.options.estimateInterruptions ? "checked" : ""}>${tr(" Infer short outages from paired reconnect events")}</label>
 <label class="check"><input type="checkbox" id="rate" ${trace.options.estimateRate ? "checked" : ""}>${tr(" Limit throughput to the estimated bandwidth")}</label>
 <label class="check"><input type="checkbox" id="handoff" ${trace.options.handoffs ? "checked" : ""}>${tr(" Switch route and port on Wi-Fi / cellular handoff")}</label>
 <label class="check"><input type="checkbox" id="align-clocks" ${trace.options.alignClocks ? "checked" : ""}>${tr(" Align client clocks to the collector")}</label>
 <label class="check">${tr("Sample interval")}<select id="step">${[0, 250, 500, 1000, 2000, 5000].map((v) => `<option value="${v}" ${v === (trace.options.stepMs || 0) ? "selected" : ""}>${v ? v + " ms" : tr("Auto")}</option>`).join("")}</select></label>
 ${trace.trace.format === "lk-traces-v1" ? `<label class="check">${tr("Shared link")} <select id="shared-kbps">${[0, 512, 1024, 2048, 4096, 8192].map((v) => `<option value="${v}" ${v === (trace.sharedKbps || 0) ? "selected" : ""}>${v ? v + " kbit/s" : tr("Independent paths")}</option>`).join("")}</select></label>` : ""}
 <button id="fit">${tr("Refit")}</button><button id="download-trace">${tr("Download trace")}</button>
 <p class="sub">${tr("One-way delay is estimated as half the RTT. Jitter comes from the receiver. Optional outages use the first half of each reconnect interval. Refitting replaces your edits.")}</p></div>`
      : "");
  timeline(plan);
  preview(
    plan,
    Math.min(
      plan.durationMs,
      Math.max(0, focus ?? plan.timeline[0]?.atMs ?? 0),
    ),
  );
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
let fitRequest = 0;
async function fit(candidate) {
  const request = ++fitRequest, previous = trace, priorPlan = plan;
  const stale = () => request !== fitRequest || previous !== trace || priorPlan !== plan;
  let measured;
  try {
    measured = await api(
      candidate.trace.format === "lk-traces-v1" ? "derive-group" : "derive",
      candidate,
    );
  } catch (e) {
    if (stale()) return;
    if (!e.message.includes("no usable measurements")) throw e;
    // A log-only reconnect requires the user to opt in before inferring a fault.
    if (
      !candidate.options.estimateInterruptions &&
      (candidate.trace.rows || candidate.trace.traces.flatMap((t) => t.rows)).some(
        (x) =>
          [
            "reconnecting",
            "signalReconnecting",
            "resume_start",
            "full_reconnect",
            "ws_reconnect",
          ].includes(x.kind),
      )
    ) {
      trace = candidate;
      showInferenceChoice();
      setTab("edit");
      return;
    }
    throw Error(
      tr(
        "No media samples or paired events for fitting. Try another time window.",
      ),
    );
  }
  if (stale()) return;
  trace = candidate;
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
function loadTrace(data) {
  return fit({ trace: data, options: {} });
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
  $("health").textContent = running ? tr("Test running") : tr("Online");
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
 <span class="push">${running ? tr("Run {index} / {total} · {elapsed} / {duration} · Changes applied {applied}", { index: job.index, total: job.total, elapsed: seconds(job.elapsedMs), duration: seconds(job.durationMs), applied: job.applied }) : tr("Completed {done} / {total} runs", { done: completed, total: job.total })}</span>
 ${running ? `<button id="stop" class="danger">${tr("Stop test")}</button>` : completed ? `<button data-run="${esc(job.runs.at(-1))}">${tr("View report")}</button>` : ""}</div>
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
    if (currentTab === "cases") incidents.update(job, runs);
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
    $("health").textContent = tr("Connection lost. Retrying…");
    $("health").className = "";
  } finally {
    setTimeout(watch, job.active ? 850 : 4000);
  }
}
function renderPresets() {
  $("count").textContent = catalog.presets.length;
  $("presets").innerHTML = catalog.presets
    .map(
      (p, i) =>
        `<button data-preset="${i}"><span>${esc(title(p.name))}</span><small>${p.durationMs / 1000}s</small></button>`,
    )
    .join("");
}

function showInferenceChoice() {
  $("capture").hidden = false;
  $("capture").innerHTML =
    `<div class="reference">${tr("There are no usable media samples or explicit offline events. Try modeling an outage during the first half of a reconnect interval.")}<div class="row"><button id="try-infer">${tr("Fit with inferred outages")}</button><button id="ignore">${tr("Discard trace")}</button></div></div>`;
  $("run").disabled = true;
}

// Redraw only the view. The plan, draft, run and timeline selection are unchanged.
function changeLanguage() {
  $("physical").href = physicalURL();
  $("devices").href = physicalURL("devices.html");
  $("pve").href = physicalURL("pve/physical.html");
  if (!catalog || !plan) return;
  const preset = $("presets").querySelector(".active")?.dataset.preset;
  const at = Number($("seek").value);
  const needsInference = !!$("try-infer");
  const controls = [
    "estimate",
    "rate",
    "handoff",
    "align-clocks",
    "step",
    "observed-peer",
    "shared-kbps",
  ]
    .map((id) => $(id))
    .filter(Boolean);
  const selectedRuns = new Set(
    [...$("compare").querySelectorAll("input:checked")].map((n) => n.value),
  );
  renderPresets();
  if (preset !== undefined)
    $("presets").children[Number(preset)]?.classList.add("active");
  library.render();
  historyList();
  renderPlan(library.current, at);
  if (needsInference) showInferenceChoice();
  showStatus();
  if (currentTab === "report") renderReport(report);
  if (currentTab === "cases") incidents.translate();
  if (currentTab === "compare")
    renderComparison(report, runs, selectedRuns).catch(notify);
  for (const old of controls) {
    const input = $(old.id);
    if (!input) continue;
    if (input.type === "checkbox") input.checked = old.checked;
    else input.value = old.value;
  }
}

function physicalURL(page = "physical.html") {
  const url = new URL(page, location.href);
  if (new URLSearchParams(location.search).has("lang"))
    url.searchParams.set("lang", locale());
  return url;
}

function previewHardware(plan, page = "physical.html") {
  const tab = window.open("about:blank", "_blank");
  if (!tab) throw Error(tr("Allow pop-ups to open the hardware preview."));
  try {
    tab.opener = null;
    // The new tab owns the handoff, so the editor can keep an unsaved draft.
    tab.sessionStorage.setItem("lk-physical-plan", JSON.stringify(plan));
    const url = physicalURL(page);
    url.hash = "draft";
    tab.location.replace(url);
  } catch (error) {
    tab.close();
    throw error;
  }
}

bindLanguage(changeLanguage);
$("physical").href = physicalURL();
$("devices").href = physicalURL("devices.html");

async function init() {
  $("return").hidden = !location.pathname.startsWith("/lab/");
  catalog = await api("catalog");
  $("tab-cases").hidden = !catalog.cases;
  $("pve").hidden = $("send-pve").hidden = !catalog.pve;
  $("pve").href = physicalURL("pve/physical.html");
  $("builds").textContent = catalog.builds
    .map((b) => b.name + " · " + b.revision)
    .join(" / ");
  $("candidate-label").hidden = catalog.builds.length < 2;
  $("candidate-label").title = $("builds").textContent;
  renderPresets();
  selectPresetOnLoad();
  await Promise.all([update(true), library.refresh().catch(notify)]);
  const cached = sessionStorage.getItem("lk-trace-v1");
  const match = location.hash.match(/^#run-([a-f0-9]{16})$/);
  const saved = location.hash.match(/^#scenario-([a-f0-9]{16})$/);
  const incident = location.hash.match(/^#case-([a-f0-9]{16})$/);
  if (job.active && !cached && !match && !saved && !incident) {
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
  } else if (incident && catalog.cases) setTab("cases");
  else if (saved) await library.open(saved[1]);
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
      case "send-pve":
        previewHardware(plan, "pve/physical.html");
        break;
      case "send-physical":
        previewHardware(plan);
        break;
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
      case "mesh-export":
        interconnect(plan);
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
        await fit({ ...trace, options: { ...trace.options, estimateInterruptions: true } });
        break;
      case "fit": {
        if (!library.canReplace()) break;
        const candidate = { ...trace };
        if ($("shared-kbps")) candidate.sharedKbps = Number($("shared-kbps").value);
        candidate.options = {
          estimateInterruptions: $("estimate").checked,
          estimateRate: $("rate").checked,
          handoffs: $("handoff").checked,
          alignClocks: $("align-clocks").checked,
          stepMs: Number($("step").value),
        };
        try {
          await fit(candidate);
        } catch (e) {
          // Match the controls to the plan still on screen after a rejected fit.
          renderPlan(library.current, Number($("seek").value));
          throw e;
        }
        break;
      }
      case "run": {
        if (!$("repeat").reportValidity() || !$("repeat").value)
          throw Error(tr("Enter a whole number of runs between 1 and 20."));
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
  if (f.size > 48 * 1024 * 1024) throw Error(tr("File exceeds 48 MiB."));
  const data = JSON.parse(await f.text());
  if (["lk-trace-v1", "lk-traces-v1"].includes(data.format))
    await loadTrace(data);
  else {
    const raw = data.scenario || data;
    if (raw.version !== 1 || !Array.isArray(raw.peers))
      throw Error(
        tr(
          "Choose a trace, scenario or report in JSON format. Use lab derive -logs to convert raw logs.",
        ),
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
