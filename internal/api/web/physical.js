import { bindLanguage, locale, t } from "./ui/lab.js";
import { linkInfo, scopes } from "./wiring.js";
import {
  $,
  api,
  date,
  download,
  esc,
  profile,
  seconds,
  size,
  title,
} from "./format.js";

const physical = (route, data) => api("physical/" + route, data);
const virtualPage = location.pathname.endsWith("/pve/physical.html");
let callPending = false;
const directions = {
  both: "Both directions",
  up: "Upstream",
  down: "Downstream",
};
const modes = {
  vlan: "VLAN switch",
  direct: "Direct cabling",
  routers: "Separate routers",
  roam: "Wi-Fi roaming",
};
const phases = {
  pending: "Pending",
  running: "Running",
  stopping: "Stopping",
  recovering: "Checking media recovery",
  completed: "Completed",
  stopped: "Stopped",
  failed: "Failed",
  expired: "Expired",
};
const translated = (map, key) => (Object.hasOwn(map, key) ? t(map[key]) : key);
const nameOf = (s) =>
  ["Manual condition", "Temporary VLAN change"].includes(s) ? t(s) : title(s);
const kind = (run) => (run.live ? t("Live test") : t("Rehearsal"));
const label = (item) => item.name + " · " + item.id;
const field = (id) => $(id).value;
const when = (ms) => (ms ? date(ms) : "—");
const count = (n) => (Number.isFinite(n) ? n.toLocaleString(locale()) : "—");
const bytes = (n) => (Number.isFinite(n) ? size(n) : "—");
const rate = (n) =>
  Number.isFinite(n)
    ? n >= 1e6
      ? +(n / 1e6).toFixed(2) + " Mbps"
      : n >= 1e3
        ? +(n / 1e3).toFixed(1) + " kbps"
        : n + " bps"
    : "—";
function message(id, error) {
  $(id).hidden = !error;
  $(id).textContent = error ? t(String(error.message || error)) : "";
}
function handle(fn, id = "notice") {
  return async (event) => {
    message(id);
    try {
      await fn(event);
    } catch (error) {
      message(id, error);
    }
  };
}
function options(id, entries, value = field(id)) {
  const control = $(id);
  control.replaceChildren(...entries.map(([k, v]) => new Option(v, k)));
  if (entries.some(([k]) => k === value)) control.value = value;
}
function table(headers, rows, cls = "") {
  return `<div class="scroll"><table class="${cls}"><thead><tr>${headers.map((s) => `<th>${t(s)}</th>`).join("")}</tr></thead><tbody>${rows.join("")}</tbody></table></div>`;
}
const row = (...cells) =>
  `<tr>${cells.map((value) => `<td>${esc(value)}</td>`).join("")}</tr>`;
const badge = (text, cls = "") =>
  `<span class="badge ${cls}">${esc(text)}</span>`;
let state,
  connected = false,
  catalog,
  saved = [],
  plan,
  imported,
  report,
  inspected,
  pending = false;
let poll = 0,
  loading = 0,
  selection = 0,
  draftRevision;
const historyByPort = new Map();
const targetLink = () =>
  state?.topology.links.find((l) => l.id === field("target"));
const endpoint = (id) =>
  connected && state?.agent.online
    ? state.agent.ports?.find((p) => p.id === id)
    : null;
const manual = () => field("source") === "manual";
const targets = (topology) =>
  topology.links.map((item) => [item.id, label(item)]);

function selectedSegment() {
  const network = state?.topology.network;
  if (!network) return null;
  return linkInfo(network, field("target"));
}
function registered() {
  const path = selectedSegment();
  $("segment").hidden = !path;
  if (!path) return;
  const clients = path.clients.filter((d) => d.ip);
  const selected = clients.find((d) => d.ip === field("client"))?.id || "";
  options(
    "registered",
    [
      ["", t("Select a client")],
      ...clients.map((d) => [d.id, d.name + " · " + d.ip]),
    ],
    selected,
  );
  $("scope-detail").textContent =
    t(scopes[path.binding.scope]) +
    " · " +
    t("Max duration") +
    " " +
    path.binding.maxSeconds +
    " s";
}
function fromDesigner() {
  const url = new URL(location.href),
    params = url.searchParams;
  const id = params.get("device"),
    target = params.get("target");
  if (!target) return;
  $("target").value = target;
  const client = selectedSegment()?.clients.find((d) => d.id === id);
  if (
    String(state.topology.revision) !== params.get("revision") ||
    !targetLink() ||
    (id && !client?.ip)
  ) {
    $("target").value = "";
    $("client").value = "";
    message(
      "plan-error",
      t("The wiring has changed. Select a physical link again."),
    );
  } else $("client").value = client?.ip || "";
}
function renderTopology() {
  const { topology: top, agent } = state;
  $("layout-type").textContent = translated(modes, top.mode);
  $("layout-type").hidden = false;
  $("revision").textContent = t("Revision {number}", { number: top.revision });
  const online = connected && agent.online;
  $("health").className = online ? "online" : "offline";
  $("health").textContent = !connected
    ? t("Connection lost. Retrying…")
    : online
      ? t("Gateway online")
      : agent.configured
        ? t("Gateway offline")
        : t("No gateway connected");
  $("hint").textContent = !agent.configured
    ? t(
        "Register your wiring and rehearse plans now. Connect a gateway for measurements and live tests.",
      )
    : !online
      ? t("Waiting for gateway measurements. The diagram shows saved wiring.")
      : agent.enabled
        ? t("Check the test port and media direction before applying a plan.")
        : t("Monitoring only. Live traffic control is disabled.");
  $("edit-topology").hidden = !!top.network;
  const buttons = top.links
    .map((link) => {
      const port = endpoint(link.id);
      const tags = [link.port, link.vlan ? "VLAN " + link.vlan : t("Untagged")]
        .filter(Boolean)
        .join(" · ");
      if (top.network) {
        const path = linkInfo(top.network, link.id);
        const via = path.devices.map((d) => d.name).join(" → ");
        const info = [
          tags,
          t(scopes[path.binding.scope]),
          t("Clients {count}", { count: path.clients.length }),
        ]
          .filter(Boolean)
          .join(" · ");
        return `<button class="choice" data-id="${esc(link.id)}" aria-pressed="${link.id === field("target")}"><span><i class="dot ${port ? (port.up ? "ok" : "bad") : ""}"></i>${esc(label(link))}</span>
          <small>${esc(via)}${path.ready ? "" : " · " + t("Incomplete")}</small><small>${esc(info)}</small></button>`;
      }
      const status = port ? (port.up ? "ok" : "bad") : "";
      const name = [link.name, link.id, link.ssid, tags]
        .filter(Boolean)
        .join(" · ");
      return `<button class="choice" data-id="${esc(link.id)}" title="${esc(name)}" aria-pressed="${link.id === field("target")}">
   <span><i class="dot ${status}"></i>${esc(label(link))}</span><small>${esc(link.ssid || t("No SSID"))}</small><small>${esc(tags)}</small></button>`;
    })
    .join("");
  const hop = (cls, name, sub) =>
    `<div class="hop ${cls}" title="${esc(name)}"><b>${esc(name)}</b><small>${esc(sub)}</small></div>`;
  const switchNode =
    top.mode === "direct"
      ? ""
      : hop(
          "patch",
          top.switch || t("Switch"),
          top.mode === "vlan" ? "802.1Q" : t("Switch"),
        );
  const map = $("map");
  map.classList.toggle("custom", !!top.network);
  const html = top.network
    ? buttons ||
      `<p class="sub">${t("Map a connection to a gateway test port to enable traffic control.")}</p>`
    : `<div class="nodes">${buttons}</div>` +
      switchNode +
      hop("gateway", top.gateway, t("Gateway")) +
      hop("sfu", "LiveKit", "QA SFU");
  if (map.innerHTML !== html) {
    const focused = map.contains(document.activeElement)
      ? document.activeElement.dataset.id
      : null;
    map.innerHTML = html;
    if (focused)
      map
        .querySelector('[data-id="' + focused + '"]')
        ?.focus({ preventScroll: true });
  }
}
function record(agent) {
  if (!agent.online || !agent.lastSeen) return;
  for (const port of agent.ports || []) {
    const previous = historyByPort.get(port.id) || [];
    const latest = previous.at(-1);
    if (latest && agent.lastSeen <= latest.at) continue;
    const samples = previous.filter(
      (sample) => sample.at >= agent.lastSeen - 60000,
    );
    samples.push({ at: agent.lastSeen, ...port });
    historyByPort.set(port.id, samples);
  }
}
function trend(port) {
  const samples = port?.up ? historyByPort.get(port.id) || [] : [];
  const paired = samples.some(
    (s, i) => s.up && samples[i - 1]?.up && s.at - samples[i - 1].at <= 5000,
  );
  if (!paired)
    return `<div class="trend waiting">${t(port?.up ? "Waiting for consecutive samples" : "No live samples for this port")}</div>`;
  const max = Math.max(1, ...samples.flatMap((s) => [s.rxBps, s.txBps]));
  const first = samples[0].at;
  const span = samples.at(-1).at - first;
  const series = (key) =>
    samples
      .map((s, i) => {
        if (!s.up) return "";
        const line = samples[i - 1]?.up && s.at - samples[i - 1].at <= 5000;
        return (
          (line ? "L" : "M") +
          (((s.at - first) * 600) / span).toFixed(1) +
          " " +
          (65 - (s[key] * 57) / max).toFixed(1)
        );
      })
      .join("");
  return `<svg class="trend" viewBox="0 0 600 72" preserveAspectRatio="none" role="img" aria-label="${t("Port traffic over the last minute")}"><path d="${series("rxBps")}"/><path class="down" d="${series("txBps")}"/></svg>`;
}
function devices(id, agent) {
  const find = (kind) =>
    agent.online && connected
      ? agent.readings?.find(
          (r) => r.port === id && r.kind === kind && r.status === "ok",
        )
      : null;
  const wifi = find("wifi"),
    sw = find("switch");
  const stations = wifi?.stations || [];
  let html = `<p><b>Wi-Fi</b> · ${wifi ? t("Stations {count}", { count: count(wifi.count ?? stations.length) }) + " · " + when(wifi.at) : t("No readings")}</p>`;
  if (stations.length)
    html += table(
      ["Station", "RSSI", "RX kbps", "TX kbps", "Retries", "Failed TX"],
      stations.map((s) =>
        row(
          s.id,
          Number.isFinite(s.signal) ? s.signal + " dBm" : "—",
          count(s.rxKbps),
          count(s.txKbps),
          count(s.retries),
          count(s.failed),
        ),
      ),
    );
  html += `<p><b>${t("Switch")}</b> · ${sw ? when(sw.at) : t("No readings")}</p>`;
  if (sw)
    html += table(
      ["Link", "RX", "TX", "Errors", "Discards"],
      [
        row(
          sw.up == null ? "—" : t(sw.up ? "Up" : "Down"),
          bytes(sw.rxBytes),
          bytes(sw.txBytes),
          count(sw.errors),
          count(sw.discards),
        ),
      ],
    );
  return html;
}
function renderMetrics() {
  const link = targetLink(),
    port = endpoint(link?.id);
  $("metrics-name").textContent = link
    ? link.name + " · " + t("Gateway traffic")
    : t("Gateway traffic");
  $("last-seen").textContent = state.agent.lastSeen
    ? t("Last seen {time}", { time: when(state.agent.lastSeen) })
    : "";
  const totals = port?.up ? port : null;
  const metric = (cls, name, bps, n) =>
    `<div><span class="marker ${cls}"></span>${t(name)}<strong>${rate(bps)}</strong><small>${t("Total {size}", { size: bytes(n) })}</small></div>`;
  $("metrics").innerHTML =
    `<div class="flow-stats">${metric("up", "Upstream", totals?.rxBps, totals?.rxBytes)}${metric("down", "Downstream", totals?.txBps, totals?.txBytes)}</div>` +
    trend(port) +
    `<p class="sub">${port ? badge(t(port.up ? "Up" : "Down"), port.up ? "ok" : "bad") + " " + esc(port.subnet) + " · " + t("Last minute · All port traffic") : t("Missing counters are shown as dashes.")}</p>`;
  if ($("telemetry").open) {
    const area = $("readings");
    const scroll = [...area.querySelectorAll(".scroll")].map((el) => [
      el.scrollLeft,
      el.scrollTop,
    ]);
    area.innerHTML = devices(link?.id, state.agent);
    area.querySelectorAll(".scroll").forEach((el, i) => {
      if (scroll[i]) el.scrollTo(...scroll[i]);
    });
  }
}

function portForm(link = {}) {
  const fields = [
    [
      "id",
      "Port ID",
      'required maxlength="20" pattern="[a-z][a-z0-9\\-]{0,19}"',
    ],
    ["name", "Access point", "required"],
    ["ssid", "SSID", ""],
    ["port", "Port label", ""],
    ["vlan", "VLAN", 'type="number" required min="0" max="4094"'],
  ];
  return (
    `<fieldset class="port">` +
    fields
      .map(
        ([key, name, attrs]) =>
          `<label>${t(name)}<input name="${key}" value="${esc(link[key] ?? (key === "vlan" ? 0 : ""))}" ${attrs} ${key === "id" ? "" : 'maxlength="64"'}></label>`,
      )
      .join("") +
    `<button class="danger" type="button">${t("Remove")}</button></fieldset>`
  );
}
function limitPorts() {
  const list = $("ports");
  $("add").disabled = list.children.length >= 8;
  list
    .querySelectorAll("button")
    .forEach((b) => (b.disabled = list.children.length === 1));
}
function edit() {
  const top = state.topology;
  draftRevision = top.revision;
  $("gateway").value = top.gateway;
  $("switch").value = top.switch;
  $("mode").value = top.mode;
  $("ports").innerHTML = top.links.map(portForm).join("");
  limitPorts();
  message("edit-error");
  $("edit-dialog").showModal();
}
function readPorts() {
  return [...$("ports").children].map((block) =>
    Object.fromEntries(
      [...block.querySelectorAll("input")].map((el) => [
        el.name,
        el.type === "number" ? el.valueAsNumber : el.value.trim(),
      ]),
    ),
  );
}
async function saveTopology(event) {
  event.preventDefault();
  $("topology-save").disabled = true;
  try {
    await physical("topology", {
      revision: draftRevision,
      mode: field("mode"),
      gateway: field("gateway").trim(),
      switch: field("switch").trim(),
      links: readPorts(),
    });
    $("edit-dialog").close();
    invalidate();
    await refresh();
  } finally {
    $("topology-save").disabled = false;
  }
}

function sources(value) {
  const items = [["manual", t("Manual condition")]];
  if (imported)
    items.push(["import", t("Imported · ") + nameOf(imported.name)]);
  catalog?.presets.forEach((p, i) =>
    items.push(["preset-" + i, nameOf(p.name)]),
  );
  saved.forEach((p) => items.push(["saved-" + p.id, t("Saved · ") + p.name]));
  options("source", items, value);
}
function loadPlan(next, link) {
  plan = next;
  const key =
    link ||
    next?.timeline?.find((s) => s.link && (s.up || s.down))?.link ||
    next?.links.find((l) => l.id === "wifi")?.id;
  options("link", next?.links.map((l) => [l.id, l.id]) || [], key);
  $("link-field").hidden = $("link").disabled = manual();
  $("manual").disabled = $("manual").hidden = !manual();
  permissions();
}
async function sourceChanged() {
  const token = ++loading;
  invalidate();
  loadPlan(null);
  const key = field("source");
  if (key.startsWith("saved-")) {
    const record = await api("scenarios/" + encodeURIComponent(key.slice(6)));
    if (token === loading) loadPlan(record.scenario);
  } else if (key.startsWith("preset-"))
    loadPlan(catalog.presets[+key.slice(7)]);
  else if (key === "import") loadPlan(imported);
}
function loadImported(next, link) {
  ++loading;
  invalidate();
  imported = next;
  sources("import");
  loadPlan(next, link);
}
async function chooseFile() {
  const file = $("file").files[0];
  if (!file) return;
  invalidate();
  $("file").value = "";
  if (file.size > 8 * 1024 * 1024)
    throw Error(t("Choose a JSON file up to 8 MiB."));
  const token = ++loading;
  let data;
  try {
    data = JSON.parse(await file.text());
  } catch {
    throw Error(t("Choose a trace or scenario in JSON format."));
  }
  const next =
    data?.format === "lk-trace-v1"
      ? await api("derive", { trace: data, options: {} })
      : await api("validate", data);
  if (token === loading) loadImported(next);
}
const controls = ["delayMs", "jitterMs", "lossPct", "kbps"];
function manualPlan() {
  const effect = $("blocked").checked
    ? { blocked: true }
    : Object.fromEntries(controls.map((id) => [id, $(id).valueAsNumber]));
  return {
    ...catalog.blank,
    name: "Manual condition",
    durationMs: $("duration").valueAsNumber * 1000,
    links: catalog.blank.links.map((l) =>
      l.id === "wifi" ? { ...l, up: effect, down: effect } : l,
    ),
  };
}
function request() {
  return {
    target: field("target"),
    client: field("client").trim(),
    direction: field("direction"),
    joinId: field("join").trim(),
    link: manual() ? "wifi" : field("link"),
    plan: manual() ? manualPlan() : plan,
    revision: state.topology.revision,
  };
}
function summary(q, top) {
  if (q.move)
    return [
      q.move.device,
      q.move.port,
      "VLAN " + q.move.oldVlan + " → " + q.move.newVlan,
    ].join(" · ");
  const link = top.links.find((l) => l.id === q.target);
  return [
    link ? label(link) : q.target,
    q.client || t("All clients on this link"),
    translated(directions, q.direction),
    q.link,
  ].join(" · ");
}
function warnings(list) {
  return list?.length
    ? `<div class="caution">` +
        list.map((v) => `<div>${esc(t(v))}</div>`).join("") +
        "</div>"
    : "";
}
function steps(plan) {
  if (plan.move)
    return table(
      ["Upstream port", "VLAN", "Time"],
      [
        row(
          plan.move.port,
          plan.move.oldVlan + " → " + plan.move.newVlan,
          plan.confirmedMs?.length ? seconds(plan.confirmedMs[0]) : "—",
        ),
      ],
    );
  const rows = (plan.steps || []).map((step, i) => {
    const at = seconds(step.atMs),
      confirmed = plan.confirmedMs?.[i];
    const stamp = confirmed == null ? at : `${at} / ${seconds(confirmed)}`;
    return row(stamp, profile(step.up), profile(step.down));
  });
  return table(
    [
      plan.confirmedMs?.length ? "Plan / actual" : "Time",
      "Upstream",
      "Downstream",
    ],
    rows,
    "timeline",
  );
}
function renderPreview() {
  $("compiled").hidden = !inspected;
  $("pending").hidden = !!inspected;
  $("preview-label").textContent = inspected
    ? seconds(inspected.durationMs)
    : "";
  if (!inspected) {
    $("compiled").replaceChildren();
    return;
  }
  const name = summary(inspected.input, state.topology);
  $("compiled").innerHTML =
    `<p class="sub">${esc(name)}</p>` +
    steps(inspected) +
    warnings(inspected.warnings);
}
function invalidate() {
  ++selection;
  inspected = null;
  if ($("confirm").open) $("confirm").close();
  message("plan-error");
  renderPreview();
  permissions();
}
async function preview(event) {
  event.preventDefault();
  invalidate();
  const token = selection;
  const input = request();
  $("preview").disabled = true;
  try {
    const result = await physical("preview", input);
    if (token !== selection) return;
    inspected = { ...result, input };
    renderPreview();
  } finally {
    permissions();
  }
}
function unavailable() {
  if (!connected) return t("Connection lost. Retrying…");
  if (state.active || state.publishing)
    return t("Another run or deployment is in progress.");
  if (!state.agent.online)
    return t("A connected gateway is required for live tests.");
  if (!state.agent.enabled)
    return t("Monitoring only. Live traffic control is disabled.");
  if (!state.policyReady)
    return t("deploy the current device configuration before live tests");
  if (state.virtual) {
    const v = state.virtual;
    if (
      !v.call ||
      !v.peers.every(
        (p) =>
          p.fresh &&
          p.joined &&
          p.call === v.call &&
          p.received &&
          p.gapMs < 1000,
      )
    )
      return t(
        "start a virtual call and wait for both phones to receive audio",
      );
    if (inspected && v.until - state.now < inspected.durationMs + 2000)
      return t("start a new call to cover the full test duration");
    const phones = { a: "10.61.10.20", b: "10.61.20.20" };
    if (
      field("client").trim() &&
      phones[field("target")] !== field("client").trim()
    )
      return t("choose the virtual phone on the selected test link");
  }
  const path = selectedSegment();
  if (path) {
    const b = path.binding;
    if (b.scope === "monitor") return t("this segment is monitor-only");
    if (
      b.scope === "clients" &&
      !path.clients.some((d) => d.ip && d.ip === field("client").trim())
    )
      return t("select a registered client on this segment");
    if (inspected?.durationMs > b.maxSeconds * 1000)
      return t("run exceeds the segment duration limit");
  }
  if (!endpoint(field("target"))?.up)
    return t("The selected gateway port is down or missing.");
  return "";
}
function permissions() {
  $("preview").disabled =
    pending || !connected || !catalog || !targetLink() || (!manual() && !plan);
  $("edit-topology").disabled = pending || !connected || !!state?.active;
  $("dry-run").disabled =
    pending ||
    !connected ||
    !!state?.active ||
    !!state?.publishing ||
    !inspected;
  const reason = unavailable();
  $("gate").textContent = reason;
  $("live-run").disabled = $("dry-run").disabled || !!reason;
  $("confirm-live").disabled = $("live-run").disabled || !$("approve").checked;
  $("stop").disabled =
    pending || ["stopping", "recovering"].includes(state?.active?.state);
  if (
    $("confirm").open &&
    !pending &&
    (reason ||
      $("confirm").dataset.subnet !== endpoint(field("target"))?.subnet)
  ) {
    invalidate();
    message("plan-error", reason || t("Preview the current plan again."));
  }
}
function review() {
  if ($("live-run").disabled) return;
  const q = inspected.input;
  $("confirm").dataset.subnet = endpoint(q.target).subnet;
  $("approve").checked = false;
  message("confirm-error");
  $("review").innerHTML =
    `<p><b>${esc(summary(q, state.topology))}</b></p>
 <p>${esc(nameOf(q.plan.name))} · ${seconds(q.plan.durationMs)} · ${esc(endpoint(q.target).subnet)}</p>` +
    warnings(inspected.warnings) +
    steps(inspected);
  $("confirm").showModal();
  permissions();
}
async function start(live) {
  if ($(live ? "confirm-live" : "dry-run").disabled) return;
  if (
    !inspected ||
    JSON.stringify(inspected.input) !== JSON.stringify(request())
  ) {
    invalidate();
    message("plan-error", t("Preview the current plan again."));
    return;
  }
  pending = true;
  permissions();
  try {
    const run = await physical("run", {
      ...inspected.input,
      live,
      expectedSubnet: live ? $("confirm").dataset.subnet : undefined,
      fingerprint: inspected.fingerprint,
    });
    state.active = run;
    active();
    invalidate();
    await refresh();
    $("active").scrollIntoView({ block: "nearest" });
  } finally {
    pending = false;
    permissions();
  }
}
async function stop() {
  if (!state?.active || pending) return;
  pending = true;
  permissions();
  try {
    await physical("stop", { id: state.active.id });
    await refresh();
  } finally {
    pending = false;
    permissions();
  }
}

function counters(run) {
  if (!run.live || run.move) return "";
  if (!run.applied && !run.up?.packets && !run.down?.packets)
    return `<p class="sub">${t(run.finished ? "No readings" : "Waiting for queue counters")}</p>`;
  return table(
    ["Direction", "Bytes", "Packets", "Drops", "Backlog"],
    ["up", "down"].map((dir) => {
      const c = run[dir];
      return row(
        translated(directions, dir),
        bytes(c?.bytes),
        count(c?.packets),
        count(c?.drops),
        bytes(c?.backlog),
      );
    }),
  );
}
function phase(run) {
  const cls = ["failed", "expired"].includes(run.state)
    ? "bad"
    : run.state === "completed"
      ? "ok"
      : "";
  return badge(translated(phases, run.state), cls);
}
function active() {
  const run = state.active;
  $("active").hidden = !run;
  if (!run) return;
  $("active-type").className = "badge " + (run.live ? "bad" : "");
  $("active-type").textContent = kind(run);
  $("active-name").textContent =
    nameOf(run.name) + " · " + summary(run, state.topology);
  $("progress").value = Math.max(
    0,
    Math.min(1, run.elapsedMs / run.durationMs),
  );
  $("active-state").textContent = translated(phases, run.state);
  $("elapsed").textContent =
    seconds(run.elapsedMs) + " / " + seconds(run.durationMs);
  $("applied").textContent = t("Steps applied {count}", {
    count: count(run.applied),
  });
  $("counters").innerHTML =
    warnings(run.error ? [run.error] : []) + counters(run);
}
function historyList() {
  const runs = state.history || [];
  $("run-count").textContent = runs.length;
  $("runs").innerHTML = runs.length
    ? table(
        ["Scenario", "Target", "Started", "Duration", "State", "Report"],
        runs.map(
          (run) =>
            `<tr><td>${esc(nameOf(run.name))}</td><td>${esc(run.target)} · ${esc(run.client || t("All clients"))}</td><td>${when(run.started)}</td>
  <td>${seconds(run.durationMs)}</td><td>${esc(kind(run))} · ${phase(run)}</td>
  <td><button data-report="${esc(run.id)}">${t("View report")}</button></td></tr>`,
        ),
      )
    : `<p class="empty">${t("No physical tests or rehearsals yet.")}</p>`;
}
// One request behind the heartbeat. The gateway connection bypasses
// media shaping, and its HTTP duration includes server processing.
function controlTime(point) {
  if (!point) return "—";
  return point.failures
    ? t("{count} consecutive failures", { count: count(point.failures) })
    : point.elapsedMs + " ms";
}
function slowControl(point) {
  return point && (point.failures > 0 || point.elapsedMs >= 250);
}
function controlSummary(run) {
  const values = run.samples.map((s) => s.control).filter(Boolean);
  if (!run.controlStart && !values.length) return "";
  const peak = values
    .filter((v) => !v.failures)
    .sort((a, b) => b.elapsedMs - a.elapsedMs)[0];
  const failures = values.length
    ? Math.max(...values.map((v) => v.failures))
    : undefined;
  const summary = table(
    ["Control at start", "Peak control time", "Max consecutive failures"],
    [row(controlTime(run.controlStart), controlTime(peak), count(failures))],
  );
  return (
    summary +
    (slowControl(run.controlStart) || values.some(slowControl)
      ? warnings([
          "Gateway requests took at least 250 ms or failed. This path bypasses media shaping. Check the underlying network and controller load.",
        ])
      : "")
  );
}
function samples(run) {
  if (!run.live || !run.samples?.length) return "";
  const rows = run.samples.map((s) => {
    const wifi = s.readings?.find(
      (r) => r.kind === "wifi" && r.status === "ok",
    );
    const sw = s.readings?.find(
      (r) => r.kind === "switch" && r.status === "ok",
    );
    return row(
      when(s.at),
      controlTime(s.control),
      rate(s.port?.up ? s.port.rxBps : null),
      rate(s.port?.up ? s.port.txBps : null),
      count(s.up?.drops) + " / " + count(s.down?.drops),
      count(wifi?.count ?? wifi?.stations?.length),
      count(sw?.errors),
    );
  });
  return (
    controlSummary(run) +
    `<details><summary>${t("Gateway samples {count}", { count: rows.length })}</summary>${table(["Time", "Gateway request", "Upstream", "Downstream", "Drops ↑ / ↓", "Stations", "Switch errors"], rows)}</details>`
  );
}
function callSamples(r) {
  if (!r.virtualStart) return "";
  const frames = [
    r.virtualStart,
    ...r.samples
      .map((s) => s.virtual)
      .filter((v) => v && v.call === r.virtualStart.call),
  ];
  if (r.recovery?.after?.call === r.virtualStart.call)
    frames.push(r.recovery.after);
  const last = frames.at(-1);
  const outcome = r.recovery
    ? badge(
        t(
          r.recovery.confirmed
            ? "Both phones receiving after cleanup"
            : "Media recovery not confirmed",
        ),
        r.recovery.confirmed ? "ok" : "bad",
      ) +
      " " +
      esc(
        t("Checked {time} after gateway cleanup", {
          time: seconds(r.recovery.checkedAt - r.recovery.removedAt),
        }),
      )
    : esc(t("No post-test media check recorded"));
  const summaryRows = last.peers.map((p, i) => {
    const start = r.virtualStart.peers[i];
    const comparable =
      p.call === start.call &&
      p.received >= start.received &&
      p.reconnects >= start.reconnects;
    return row(
      t("Virtual phone {id}", { id: p.id.toUpperCase() }),
      comparable ? count(p.received - start.received) : "—",
      p.received ? p.longestMs + " ms" : "—",
      comparable ? count(p.reconnects - start.reconnects) : "—",
      comparable && p.missedPolls >= start.missedPolls
        ? count(p.missedPolls - start.missedPolls)
        : "—",
      when(p.seen),
    );
  });
  const rows = frames.map((v) =>
    row(
      ...v.peers.flatMap((p) => [
        when(p.seen),
        count(p.received),
        p.received ? p.gapMs + " ms" : "—",
      ]),
      count(v.sfuRows),
    ),
  );
  const totals = r.sfuRows || [];
  const format = (value) => (Number.isFinite(value) ? +value.toFixed(2) : "—");
  const events = totals.map((x) =>
    row(
      when(x.at),
      x.peer || "—",
      x.kind === "sample" ? t("Sample") : x.kind,
      x.source === "microphone"
        ? t("Opus audio")
        : x.source === "signal"
          ? t("Signaling")
          : x.source || "—",
      translated(directions, x.dir || "—"),
      count(x.packets),
      count(x.lost),
      count(x.rtx),
      count(x.nacks),
      format(x.rtt),
      format(x.jitter),
    ),
  );
  return (
    `<div><h2>${t("Virtual call")}</h2><p>${outcome}</p>
    ${table(["Participant", "RTP received in window", "Call max gap", "Reconnects in window", "Missed polls", "Last seen"], summaryRows)}</div>
    <details><summary>${t("Virtual call · RTP samples")}</summary>
  <p class="sub">${t("Cumulative counters for call {id}", { id: esc(r.virtualStart.call) })}</p>
  ${table(["Time A", "RTP ↓ A", "Packet age A", "Time B", "RTP ↓ B", "Packet age B", "SFU events"], rows)}</details>` +
    (events.length
      ? `<details><summary>${t("SFU events")} · ${events.length}</summary>${table(["Time", "Participant", "Event", "Source", "Direction", "Packets", "Lost", "RTX (B)", "NACK", "RTT (ms)", "Jitter (ms)"], events)}</details>`
      : "")
  );
}
function renderReport() {
  const r = report;
  $("reload").hidden = !!r.move;
  const linkInfo = summary(r, r.topology) + (r.subnet ? " · " + r.subnet : "");
  $("details").innerHTML =
    `<div><h2>${esc(nameOf(r.name))}</h2><p>${esc(kind(r))} · ${phase(r)} · ${when(r.started)} – ${when(r.finished)}</p>
 <p>${esc(linkInfo)} · ${t("Revision {number}", { number: r.revision })}</p>
 <div class="sub">${t("Run ID ")}${esc(r.id)}${r.joinId ? " · joinId " + esc(r.joinId) : ""}</div></div>` +
    warnings(r.error ? [r.error] : []) +
    counters(r) +
    (r.burstModel === "gemodel"
      ? `<p class="sub">${t("Gilbert–Elliott burst loss · lengths are averages")}</p>`
      : "") +
    samples(r) +
    callSamples(r) +
    `<div><p>${t("Steps applied {count}", { count: count(r.applied) })} · ${seconds(r.durationMs)}</p>${steps(r)}</div>` +
    warnings(r.warnings);
}
async function openReport(e) {
  const id = e.target.closest("[data-report]")?.dataset.report;
  if (!id || $("report-dialog").open) return;
  report = await physical("runs/" + encodeURIComponent(id));
  renderReport();
  $("report-dialog").showModal();
}
function reload() {
  $("report-dialog").close();
  loadImported(report.plan, report.link);
  $("target").value = report.target;
  $("client").value = report.client;
  $("direction").value = report.direction;
  $("join").value = "";
  registered();
  if (report.revision !== state.topology.revision) {
    $("target").value = "";
    message(
      "plan-error",
      t("The wiring has changed. Select a physical link again."),
    );
  }
  renderTopology();
  renderMetrics();
  permissions();
  $("replay").scrollIntoView({ block: "start" });
}
function callView() {
  const v = state?.virtual;
  if (!v) return;
  $("virtual").hidden = false;
  const running = !!v.call;
  const ready =
    connected &&
    state.agent.online &&
    state.agent.enabled &&
    state.policyReady &&
    v.peers.every((p) => p.fresh) &&
    !state.publishing;
  $("start-call").hidden = running;
  $("start-call").disabled =
    callPending || v.starting || !ready || !!state.active;
  $("stop-call").hidden = !running;
  $("stop-call").disabled = callPending || !connected;
  $("virtual-state").textContent = t(
    v.starting ? "Starting" : running ? "In call" : ready ? "Ready" : "Waiting",
  );
  $("virtual-duration").textContent = running
    ? t("{seconds} s left · {count} SFU events", {
        seconds: Math.max(0, Math.ceil((v.until - state.now) / 1000)),
        count: count(v.sfuRows),
      })
    : t("10 min maximum");
  const control = state.agent.control;
  $("control-time").hidden = !connected || !state.agent.online || !control;
  $("control-time").classList.toggle("bad", !!slowControl(control));
  $("control-time").textContent = t("Gateway request · {time}", {
    time: controlTime(control),
  });
  $("virtual-hint").textContent = t(
    running
      ? "Select a test link below, preview a condition, then apply it. Ending the call does not stop an active network test."
      : !state.policyReady
        ? "Publish the current virtual design in Devices & topology before starting a call."
        : "Two isolated software endpoints send synthetic Opus audio through the lab SFU. No microphones or Wi-Fi radios are used.",
  );
  $("virtual-peers").innerHTML = v.peers
    .map((p) => {
      const online = connected && p.online,
        active = running && p.call === v.call;
      const label = !online
        ? "Offline"
        : !p.fresh
          ? "Heartbeat delayed"
          : !running
            ? "Ready"
            : !active || !p.joined
              ? "Connecting"
              : !p.received
                ? "Waiting for media"
                : p.gapMs >= 500
                  ? "Media gap"
                  : "Receiving";
      const metrics = [
        ["RTP received", count(p.received)],
        ["Last packet", p.received ? p.gapMs + " ms" : "—"],
        ["Call max gap", p.received ? p.longestMs + " ms" : "—"],
        ["Reconnects", count(p.reconnects)],
      ];
      return `<article><div class="row"><strong>${t("Virtual phone {id}", { id: esc(p.id.toUpperCase()) })}</strong>${badge(t(label), ["Offline", "Media gap", "Heartbeat delayed"].includes(label) ? "bad" : online && (!running || label === "Receiving") ? "ok" : "")}</div>
    <dl>${metrics.map(([k, val]) => `<div><dt>${t(k)}</dt><dd>${active && online ? val : "—"}</dd></div>`).join("")}</dl></article>`;
    })
    .join("");
}
async function changeCall(start) {
  if (callPending || !state?.virtual) return;
  callPending = true;
  callView();
  try {
    await physical(
      "call",
      start ? { start: true } : { start: false, id: state.virtual.call },
    );
  } finally {
    callPending = false;
    await refresh();
  }
}
function view() {
  if (!state) return;
  callView();
  renderTopology();
  renderMetrics();
  active();
  permissions();
}
async function refresh() {
  const current = ++poll;
  try {
    const data = await physical("status");
    if (current !== poll) return;
    const first = !state;
    const changed = data.topology.revision !== state?.topology.revision;
    const records =
      JSON.stringify(data.history) !== JSON.stringify(state?.history);
    connected = true;
    state = data;
    $("connection-error").hidden = true;
    if (changed) {
      historyByPort.clear();
      options("target", targets(state.topology));
      invalidate();
      if (first) fromDesigner();
      else {
        $("target").value = "";
        $("client").value = "";
        message(
          "plan-error",
          t("The wiring has changed. Select a physical link again."),
        );
      }
      registered();
    }
    if (data.recent) {
      historyByPort.clear();
      for (const point of data.recent)
        record({ online: true, lastSeen: point.at, ports: point.ports });
    }
    record(data.agent);
    if (records) historyList();
  } catch {
    if (current !== poll) return;
    connected = false;
    $("connection-error").hidden = false;
    if (!state) $("health").textContent = t("Offline");
  }
  view();
}
function language() {
  $("physical-title").hidden = virtualPage;
  $("virtual-title").hidden = !virtualPage;
  if (virtualPage) document.title = t("PVE virtual network") + " · LiveKit";
  const editor = new URL(virtualPage ? "../" : "./", location.href);
  if (new URLSearchParams(location.search).has("lang"))
    editor.searchParams.set("lang", locale());
  $("editor").href = editor;
  const devices = new URL("devices.html", location.href);
  devices.search = editor.search;
  $("devices").href = devices;
  if (state) registered();
  options(
    "mode",
    Object.entries(modes).map(([key, name]) => [key, t(name)]),
  );
  if (catalog) sources(field("source"));
  if ($("edit-dialog").open) {
    $("ports").innerHTML = readPorts().map(portForm).join("");
    limitPorts();
  }
  if (!state) return;
  view();
  historyList();
  renderPreview();
}
async function initialize() {
  bindLanguage(language);
  language();
  $("map").onclick = (event) => {
    const id = event.target.closest(".choice")?.dataset.id;
    if (id && id !== field("target")) {
      $("target").value = id;
      $("target").dispatchEvent(new Event("input", { bubbles: true }));
    }
  };
  $("telemetry").ontoggle = () => {
    if (state) renderMetrics();
  };
  $("refresh").onclick = handle(async () => {
    await refresh();
    if (!catalog) catalog = await api("catalog");
    const before = saved;
    saved = await api("scenarios");
    const current = field("source");
    sources(current || "preset-0");
    if (
      !current ||
      field("source") !== current ||
      (current.startsWith("saved-") &&
        saved.find((s) => s.id === current.slice(6))?.updated !==
          before.find((s) => s.id === current.slice(6))?.updated)
    ) {
      await sourceChanged();
    }
  });
  $("edit-topology").onclick = edit;
  $("add").onclick = () => {
    $("ports").insertAdjacentHTML("beforeend", portForm());
    limitPorts();
    $("ports").lastElementChild.querySelector("input").focus();
  };
  $("ports").onclick = (e) => {
    if (e.target.tagName === "BUTTON") {
      e.target.closest("fieldset").remove();
      limitPorts();
    }
  };
  $("topology-form").onsubmit = handle(saveTopology, "edit-error");
  for (const button of document.querySelectorAll("[data-close]"))
    button.onclick = () => button.closest("dialog").close();
  $("controls").oninput = (e) => {
    invalidate();
    if (e.target === $("registered")) {
      const selected = selectedSegment()?.clients.find(
        (d) => d.id === field("registered"),
      );
      $("client").value = selected?.ip || "";
    }
    if (e.target === $("client")) registered();
    if (e.target === $("target")) {
      $("client").value = "";
      registered();
      renderTopology();
      renderMetrics();
    }
  };
  $("registered").onchange = () => permissions();
  $("blocked").onchange = () => {
    for (const key of controls) $(key).disabled = $("blocked").checked;
  };
  $("source").onchange = handle(sourceChanged, "plan-error");
  $("controls").onsubmit = handle(preview, "plan-error");
  $("file-button").onclick = () => $("file").click();
  $("file").onchange = handle(chooseFile, "plan-error");
  $("dry-run").onclick = handle(() => start(false), "plan-error");
  $("live-run").onclick = review;
  $("approve").onchange = permissions;
  $("confirm-live").onclick = handle(() => start(true), "confirm-error");
  $("stop").onclick = handle(stop);
  $("start-call").onclick = handle(() => changeCall(true));
  $("stop-call").onclick = handle(() => changeCall(false));
  $("runs").onclick = handle(openReport);
  $("export-report").onclick = () =>
    download("physical-" + report.id + ".json", report);
  $("reload").onclick = reload;
  const heartbeat = async () => {
    try {
      await refresh();
    } finally {
      setTimeout(heartbeat, 2000);
    }
  };
  heartbeat();
  catalog = await api("catalog");
  saved = await api("scenarios");
  sources("preset-0");
  await sourceChanged();
  if (location.hash === "#draft") {
    const key = "lk-physical-plan",
      value = sessionStorage.getItem(key);
    if (!value) throw Error(t("Open the draft again from the editor."));
    const draft = await api("validate", JSON.parse(value));
    sessionStorage.removeItem(key);
    history.replaceState(null, "", location.pathname + location.search);
    loadImported(draft);
  }
}
initialize().catch((e) => message("notice", e));
