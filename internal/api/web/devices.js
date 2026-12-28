import { bindLanguage, locale, t } from "./ui/lab.js";
import { $, api, date, download, esc, seconds } from "./format.js";
import {
  choices,
  Diagram,
  icon,
  kinds,
  modes,
  route,
  scopes,
  template,
  templates,
  vlan,
} from "./wiring.js";

const get = (key) => $(key).value;
const backend = (path, data) => api("physical/" + path, data);
const entries = (types) => Object.entries(types).map(([k, v]) => [k, t(v)]);
const table = (head, rows) =>
  rows.length
    ? `<table><thead><tr>${head.map((v) => `<th>${t(v)}</th>`).join("")}</tr></thead><tbody>${rows.join("")}</tbody></table>`
    : `<p class="empty">${t("No matching records")}</p>`;
const cell = (value) => `<td title="${esc(value)}">${esc(value || "—")}</td>`;
const makeRow = (...cells) => `<tr>${cells.map(cell).join("")}</tr>`;
const button = (action, id, text, cls = "text") =>
  `<button type="button" data-action="${action}" data-id="${esc(id)}" class="${cls}">${esc(text)}</button>`;
const badge = (text, cls = "") =>
  `<span class="badge ${cls}">${esc(text)}</span>`;
const option = (id, values, selected = get(id)) => {
  const el = $(id);
  el.replaceChildren(...values.map(([key, label]) => new Option(label, key)));
  if (values.some(([k]) => k === selected)) el.value = selected;
};
function notify(error, box = "notice", good = false) {
  const area = $(box);
  area.hidden = !error;
  area.classList.toggle("error", !good);
  area.textContent = error ? t(String(error.message || error)) : "";
}
function handle(action, box = "notice") {
  return async (event) => {
    if (event?.type === "submit") event.preventDefault();
    notify(null, box);
    try {
      await action(event);
    } catch (error) {
      notify(error, box);
      if (draft) render();
    }
  };
}
const link = (page, params = {}) => {
  const url = new URL(page, location.href);
  if (new URLSearchParams(location.search).has("lang"))
    url.searchParams.set("lang", locale());
  for (const [key, value] of Object.entries(params))
    if (value) url.searchParams.set(key, value);
  return url;
};
function ask(title, body, action) {
  return new Promise((resolve) => {
    const dlg = $("ask-dialog");
    $("ask-title").textContent = t(title);
    $("ask-body").textContent = body;
    $("ok").textContent = t(action);
    $("ok").onclick = () => dlg.close("ok");
    $("cancel").onclick = () => dlg.close("cancel");
    dlg.returnValue = "";
    dlg.onclose = () => resolve(dlg.returnValue === "ok");
    dlg.showModal();
  });
}

let saved,
  draft,
  diagram,
  selected = "",
  tab = "devices",
  busy = false,
  connected = false,
  stale = false;
let polling = 0,
  previous = [],
  future = [],
  mapKey = "",
  tableKey = "",
  editing = "",
  connection = "",
  approved,
  move;
const extract = (w) => ({
  revision: w.revision,
  mode: w.mode,
  network: w.network,
});
const design = (w) => structuredClone(extract(w));
const dirty = () =>
  draft && JSON.stringify(extract(draft)) !== JSON.stringify(extract(saved));
const nodes = () => draft.network.devices;
const device = (id) => nodes().find((d) => d.id === id);
const cable = (id) => draft.network.connections.find((c) => c.from === id);
const name = (id) => device(id)?.name || id;
const label = (d) => d.name + " · " + d.id;
const testing = () => saved?.busy || !!saved?.pending;
const online = () => connected && saved?.agent.online;
const reviewable = () => connected && !busy && !stale && !dirty() && !testing();
const pendingEdit = () => !!document.querySelector("dialog[open]");
const currentRule = (id) => draft.paths.find((p) => p.link === id);

function liveState(d, changed) {
  const unknown = { text: t("Not verified"), color: "neutral" };
  if (!online()) return unknown;
  if (d.kind === "gateway") return { text: t("Gateway online"), color: "good" };
  if (changed || stale) return unknown;
  const matches = draft.paths.filter((p) =>
    d.kind === "switch" ? p.to === d.id : p.from === d.id,
  );
  const samples = saved.agent.readings.filter(
    (s) => s.status === "ok" && matches.some((p) => p.link === s.port),
  );
  if (d.kind === "ap" || d.kind === "router") {
    const wifi = samples.find((s) => s.kind === "wifi");
    if (wifi)
      return {
        text: t("Stations {count}", {
          count: wifi.count ?? wifi.stations?.length ?? "—",
        }),
        color: "good",
      };
  }
  if (d.kind === "switch") {
    const ports = samples.filter((s) => s.kind === "switch");
    if (ports.length)
      return {
        text: t("Ports reporting {count}", { count: ports.length }),
        color: ports.some((p) => p.up === false) ? "bad" : "good",
      };
  }
  return unknown;
}

function selectedDetails(states) {
  const d = device(selected);
  if (!d) {
    $("detail").innerHTML = `<p class="sub">${t("Add your first device")}</p>`;
    $("detail-buttons").replaceChildren();
    return;
  }
  const path = route(draft.network, d.id);
  const parent = cable(d.id);
  const bound = path.binding;
  const detail = states.get(d.id);
  const attrs = [
    ["Device ID", d.id],
    ["Model", d.model],
    ["IPv4", d.ip],
    ["SSID", d.ssid],
    [
      "Upstream device",
      parent && [name(parent.to), parent.port].filter(Boolean).join(" · "),
    ],
    ["Gateway port ID", bound && bound.link + " · " + vlan(bound.vlan)],
    ["Scope", bound && t(scopes[bound.scope])],
    ["Max duration", bound && bound.maxSeconds + " s"],
  ];
  if (bound && online() && !dirty() && !stale) {
    const port = saved.agent.ports.find((p) => p.id === bound.link);
    if (port) {
      attrs.push(
        ["Subnet", port.subnet],
        [
          "Gateway traffic",
          port.up
            ? t("Rates {up} / {down} kbps", {
                up: Math.round(port.rxBps / 1000),
                down: Math.round(port.txBps / 1000),
              })
            : t("Down"),
        ],
      );
    }
  }
  $("detail").innerHTML =
    `<div class="type">${icon(d.kind)}${t(kinds[d.kind])}${badge(detail.text, detail.color === "good" ? "ok" : "")}</div>
  <h2>${esc(d.name)}</h2>${d.notes ? `<p class="sub">${esc(d.notes)}</p>` : ""}
  <dl>${attrs
    .filter(([, v]) => v)
    .map(([k, v]) => `<dt>${t(k)}</dt><dd>${esc(v)}</dd>`)
    .join("")}</dl>
  <div class="sub">${t("Path to SFU")}</div>
  <div class="path">${path.devices.map((v) => esc(v.name)).join(" → ")}${path.ready ? "" : ` · ${t("Incomplete")}`}</div>`;
  const buttons = [
    button("edit", d.id, t("Edit"), ""),
    ...(d.kind === "sfu"
      ? []
      : [button("wire", d.id, t(parent ? "Edit connection" : "Connect"), "")]),
    button("remove", d.id, t("Delete"), "text danger"),
  ];
  if (bound && path.ready) {
    const missing = d.kind === "client" && !d.ip;
    const can = !missing && !dirty() && !stale;
    if (can)
      buttons.push(
        `<a class="full" href="${esc(link("physical.html", { revision: draft.revision, target: bound.link, device: d.kind === "client" ? d.id : "" }).href)}">${t("Traffic control")} →</a>`,
      );
    else
      buttons.push(
        `<span class="sub full">${t(missing ? "Enter a client IPv4 address to target this device." : "Save your design before opening traffic control.")}</span>`,
      );
  }
  if (
    d.kind !== "client" &&
    draft.paths.some(
      (p) =>
        p.ready &&
        p.vlan &&
        p.port &&
        device(p.to)?.kind === "switch" &&
        (p.link === bound?.link || p.to === d.id),
    )
  )
    buttons.push(button("move", d.id, t("Temporary VLAN change"), "full"));
  $("detail-buttons").innerHTML = buttons.join("");
}

function setTab(key) {
  tab = key;
  for (const k of ["devices", "wires", "events"]) {
    $("tab-" + k).classList.toggle("active", k === key);
    $("tab-" + k).setAttribute("aria-pressed", k === key);
  }
  $("filters").hidden = tab !== "devices";
  tableKey = "";
  if (draft) render();
}
function drawRows(states) {
  const query = get("search").trim().toLowerCase(),
    kind = get("filter-kind");
  const list = nodes().filter(
    (d) =>
      (!kind || d.kind === kind) &&
      (!query ||
        [d.id, d.name, d.ip, d.model, d.ssid, d.notes, t(kinds[d.kind])]
          .filter(Boolean)
          .join(" ")
          .toLowerCase()
          .includes(query)),
  );
  $("matches").textContent = list.length + " / " + nodes().length;
  $("count-devices").textContent = nodes().length;
  $("count-wires").textContent = draft.network.connections.length;
  if (tab === "devices") {
    $("rows").innerHTML = table(
      [
        "Device",
        "Device type",
        "IPv4",
        "SSID / model",
        "Upstream device",
        "Telemetry",
        "Actions",
      ],
      list.map((d) => {
        const c = cable(d.id),
          s = states.get(d.id);
        return `<tr class="${d.id === selected ? "selected" : ""}"><td>${button("focus", d.id, d.name)}<span class="small">${esc(d.id)}</span></td>
      ${cell(t(kinds[d.kind]))}${cell(d.ip)}${cell([d.ssid, d.model].filter(Boolean).join(" · "))}${cell(c && [name(c.to), c.port].filter(Boolean).join(" · "))}
      <td>${badge(s.text, s.color === "good" ? "ok" : "")}</td>
      <td>${button("edit", d.id, t("Edit"))}${button("remove", d.id, t("Delete"), "text danger")}</td></tr>`;
      }),
    );
  } else if (tab === "wires") {
    $("rows").innerHTML = table(
      [
        "From device",
        "Local port",
        "Upstream device",
        "Upstream port",
        "VLAN",
        "Gateway port ID",
        "Scope",
        "Actions",
      ],
      draft.network.connections.map(
        (c) =>
          `<tr><td>${button("focus", c.from, name(c.from))}</td>${cell(c.outlet)}${cell(name(c.to))}${cell(c.port)}${cell(c.link && vlan(c.vlan))}${cell(c.link)}
      ${cell(c.link && t(scopes[c.scope]) + " · " + c.maxSeconds + " s")}<td>${button("wire", c.from, t("Edit"))}${button("unlink", c.from, t("Disconnect"), "text danger")}</td></tr>`,
      ),
    );
  } else {
    const deployments = [
      ...(saved.pending ? [saved.pending] : []),
      ...saved.deployments,
    ];
    const states = {
      pending: "Pending",
      failed: "Failed",
      unknown: "Unconfirmed",
      applied: "Applied",
    };
    $("rows").innerHTML = table(
      [
        "Revision",
        "Requested",
        "Finished",
        "State",
        "Configuration digest",
        "Details",
      ],
      deployments.map((d) =>
        makeRow(
          "v" + d.revision,
          date(d.requested),
          d.finished && date(d.finished),
          t(states[d.state]),
          d.digest,
          d.error && t(d.error),
        ),
      ),
    );
  }
}

function render() {
  if (!draft) return;
  $("content").hidden = false;
  if (!device(selected))
    selected = nodes().find((d) => d.kind === "ap")?.id || nodes()[0]?.id || "";
  const changed = dirty();
  $("revision").textContent =
    t("Revision {number}", { number: saved.revision }) +
    (changed ? " · " + t("Unsaved changes") : "");
  $("health").textContent = t(
    !connected
      ? "Connection lost. Retrying…"
      : online()
        ? "Gateway online"
        : saved.agent.configured
          ? "Gateway offline"
          : "No gateway connected",
  );
  $("health").className = online() ? "online" : "offline";
  const status = changed
    ? "Draft"
    : saved.pending
      ? "Deploying…"
      : online() && saved.current
        ? "Applied"
        : !online()
          ? "Offline design"
          : saved.fromLegacy
            ? "Imported wiring"
            : !saved.managed
              ? "Local management only"
              : "Not deployed";
  $("sync-state").textContent = t(status);
  $("sync-state").className =
    "badge " + (status === "Applied" ? "ok" : changed ? "amber" : "");
  $("stale").hidden = !stale && connected;
  $("stale-info").textContent = t(
    connected
      ? "A newer design was saved elsewhere. Export this draft before reloading."
      : "Connection lost. Retrying…",
  );
  $("save").disabled =
    busy || stale || !connected || testing() || (!changed && !saved.fromLegacy);
  $("review").disabled = busy || !connected || stale;
  $("history").disabled = busy || !connected || stale;
  $("undo").disabled = busy || !previous.length;
  $("redo").disabled = busy || !future.length;
  $("new").disabled = busy || stale || nodes().length >= 512;
  $("templates").disabled = busy || stale;
  $("arrange").disabled = busy || stale || !nodes().some((d) => d.position);
  $("mode").disabled = busy || stale;
  $("connect").disabled = busy || stale || nodes().length < 2;
  $("mode").value = draft.mode;
  $("job").hidden = !saved.active;
  if (saved.active) {
    const v = saved.active;
    $("job-name").textContent =
      t(v.live ? "Live test" : "Rehearsal") +
      " · " +
      (v.move
        ? v.move.port +
          " · " +
          vlan(v.move.oldVlan) +
          " → " +
          vlan(v.move.newVlan)
        : v.name);
    $("job-time").textContent =
      v.state === "recovering"
        ? t("Checking media recovery")
        : seconds(v.elapsedMs) + " / " + seconds(v.durationMs);
    $("progress").value = Math.min(1, v.elapsedMs / v.durationMs);
    $("stop").disabled =
      busy || ["stopping", "recovering"].includes(v.state) || !connected;
  }
  $("help").textContent =
    (draft.unmapped.length
      ? t("Unmapped devices {count}", { count: draft.unmapped.length }) + " · "
      : "") + t("Drag devices to arrange them. Select a cable to edit it.");
  const states = new Map(nodes().map((d) => [d.id, liveState(d, changed)]));
  const next = JSON.stringify([locale(), selected, draft.network, [...states]]);
  if (next !== mapKey && !diagram.drag) {
    diagram.render(draft.network, selected, states);
    mapKey = next;
  }
  const key =
    next +
    JSON.stringify([
      tab,
      get("filter-kind"),
      get("search"),
      saved.pending,
      saved.deployments,
    ]);
  if (key !== tableKey) {
    drawRows(states);
    tableKey = key;
  }
  selectedDetails(states);
  if ($("review-dialog").open) deploymentButtons();
  if ($("move-dialog").open) moveButtons();
}

async function refresh(replace = false) {
  if (busy && !replace) return;
  const token = ++polling;
  try {
    const v = await backend("network");
    if (token !== polling) return;
    connected = true;
    if (!saved || replace) {
      draft = saved = v;
      previous = [];
      future = [];
      stale = false;
    } else if (v.revision !== saved.revision) {
      if (!dirty() && !pendingEdit()) {
        draft = saved = v;
        previous = [];
        future = [];
        stale = false;
      } else {
        // Keep the operator's draft even after another tab saved a change.
        stale = true;
        saved = {
          ...saved,
          agent: v.agent,
          active: v.active,
          busy: v.busy,
          pending: v.pending,
          fingerprint: "",
        };
      }
    } else {
      if (saved.pending && !v.pending) {
        const log = v.deployments.find((x) => x.id === saved.pending.id);
        if (log)
          notify(
            log.state === "applied"
              ? "The gateway confirmed the new policy."
              : log.error,
            "notice",
            log.state === "applied",
          );
      }
      if (
        v.active?.id !== saved.active?.id &&
        saved.active?.move &&
        !v.active
      ) {
        const live = saved.active.live;
        const report = await backend("runs/" + saved.active.id);
        if (token !== polling) return;
        if (report.error) notify(report.error);
        else
          notify(
            live
              ? "VLAN test ended. The gateway confirmed cleanup."
              : "Rehearsal ended.",
            "notice",
            true,
          );
      }
      if (!dirty()) draft = v;
      saved = v;
    }
  } catch (err) {
    if (token !== polling) return;
    connected = false;
    if (!saved) notify(err);
    if (replace) throw err;
  } finally {
    if (token === polling) render();
  }
}
async function locked(task) {
  if (busy) return;
  busy = true;
  polling++;
  try {
    await task();
  } finally {
    busy = false;
    render();
  }
}
async function change(mutate, focus, step = "edit") {
  if (stale || busy) throw Error("Reload the saved design before editing.");
  await locked(async () => {
    let next = design(draft);
    mutate(next);
    const v = await backend("network/check", next);
    if (step === "undo") {
      previous.pop();
      future.push(design(draft));
    } else if (step === "redo") {
      future.pop();
      previous.push(design(draft));
    } else {
      previous.push(design(draft));
      previous = previous.slice(-30);
      future = [];
    }
    draft = v;
    if (focus) selected = focus;
    approved = move = null;
  });
}
async function save() {
  if ($("save").disabled) return;
  if (
    saved.fromLegacy &&
    saved.agent.configured &&
    !(await ask(
      "Save design",
      t(
        "Live tests will require managed mode and a matching gateway policy after this first save. Existing wiring will be kept in version history.",
      ),
      "Save design",
    ))
  )
    return;
  await locked(async () => {
    await backend("network", extract(draft));
    await refresh(true);
    notify("Design saved. No equipment was changed.", "notice", true);
  });
}
async function reload() {
  if (
    dirty() &&
    !(await ask(
      "Reload saved design",
      t("Discard the unsaved edits in this tab?"),
      "Reload",
    ))
  )
    return;
  await refresh(true);
}
async function importDesign() {
  const file = $("file").files[0];
  if (!file) return;
  $("file").value = "";
  if (file.size > 4 * 1024 * 1024)
    throw Error("Select a design file up to 4 MiB.");
  let data;
  try {
    data = JSON.parse(await file.text());
  } catch {
    throw Error("Use a device design JSON file.");
  }
  if (
    data?.format !== "lk-network-v1" ||
    !data.network ||
    !Object.hasOwn(modes, data.mode)
  )
    throw Error("Use a device design JSON file.");
  if (
    !(await ask(
      "Import design",
      t(
        "Replace the draft with the selected design? Nothing will be deployed.",
      ),
      "Import design",
    ))
  )
    return;
  await change((v) => {
    v.mode = data.mode;
    v.network = data.network;
  });
}
function showTemplates() {
  notify(null, "template-error");
  $("template-list").innerHTML = Object.entries(templates)
    .map(
      ([key, [title, hint]]) =>
        `<label><input type="radio" name="layout" value="${key}" ${key === "bridge" ? "checked" : ""} /><span><b>${esc(t(title))}</b><span class="sub">${esc(t(hint))}</span></span></label>`,
    )
    .join("");
  $("template-dialog").showModal();
}
async function useTemplate() {
  const key = $("template-form").elements.layout.value;
  if (!Object.hasOwn(templates, key)) return;
  const preset = template(key);
  await change(
    (v) => Object.assign(v, preset),
    preset.network.devices.find((d) => d.kind === "ap" || d.kind === "router")
      ?.id || "",
  );
  $("template-dialog").close();
  $("search").value = $("filter-kind").value = "";
  setTab("devices");
  diagram.scale(0);
}
function showDevice(id = "") {
  const d = device(id);
  editing = id;
  notify(null, "asset-error");
  $("asset-title").textContent = t(d ? "Edit device" : "Add device");
  $("kind").value = d?.kind || "client";
  $("device-id").disabled = !!d;
  $("device-id").value = d?.id || "";
  $("device-name").value = d?.name || "";
  $("model").value = d?.model || "";
  $("address").value = d?.ip || "";
  $("notes").value = d?.notes || "";
  $("ssid").value = d?.ssid || "";
  $("device-id").dataset.generated = "";
  deviceKind();
  $("asset-dialog").showModal();
  $("device-name").focus();
}
function deviceKind() {
  const k = get("kind"),
    id = $("device-id");
  if (!editing && (!id.value || id.value === id.dataset.generated)) {
    let i = 1;
    while (device(k + "-" + i)) i++;
    id.dataset.generated = id.value = k + "-" + i;
  }
  $("ssid-label").hidden = !["ap", "router"].includes(k);
  $("ip-title").textContent = t(
    k === "client" ? "Client IPv4 (optional)" : "Management IPv4 (optional)",
  );
  $("address").placeholder = k === "client" ? "10.61.10.20" : "192.168.50.11";
}
async function submitDevice() {
  const data = {
    id: get("device-id").trim(),
    name: get("device-name").trim(),
    kind: get("kind"),
    model: get("model").trim(),
    ip: get("address").trim(),
    ssid: $("ssid-label").hidden ? "" : get("ssid").trim(),
    notes: get("notes").trim(),
  };
  await change(({ network: n }) => {
    if (editing)
      Object.assign(
        n.devices.find((d) => d.id === editing),
        data,
      );
    else n.devices.push(data);
  }, data.id);
  $("asset-dialog").close();
  setTab("devices");
  diagram.focus(data.id);
}
async function removeDevice(id) {
  const count = draft.network.connections.filter(
    (c) => c.to === id || c.from === id,
  ).length;
  if (
    !(await ask(
      "Delete device",
      t("Remove {device} and {count} connections from this design?", {
        device: label(device(id)),
        count,
      }),
      "Delete",
    ))
  )
    return;
  await change(({ network: n }) => {
    n.devices = n.devices.filter((d) => d.id !== id);
    n.connections = n.connections.filter((c) => c.from !== id && c.to !== id);
  });
}
const nodeOptions = (items) => items.map((d) => [d.id, label(d)]);
function showWire(id = "") {
  const edge = cable(id);
  connection = edge?.from || "";
  notify(null, "wire-error");
  option(
    "from",
    nodeOptions(
      nodes().filter((d) => d.kind !== "sfu" && (d.id === id || !cable(d.id))),
    ),
    id,
  );
  $("from").disabled = !!edge;
  if (!get("from"))
    throw Error("Select a device and edit its existing connection.");
  $("disconnect").hidden = !edge;
  $("outlet").value = edge?.outlet || "";
  $("socket").value = edge?.port || "";
  $("bound").checked = !!edge?.link;
  $("link").value = edge?.link || "";
  $("vlan").value = edge?.vlan || 0;
  $("scope").value = edge?.scope || "monitor";
  $("limit").value = edge?.maxSeconds || 60;
  $("port-list").replaceChildren(
    ...(online() ? saved.agent.ports : []).map(
      (p) => new Option(p.subnet, p.id),
    ),
  );
  wireFrom(edge?.to);
  $("wire-dialog").showModal();
}
function wireFrom(to = "") {
  const id = get("from"),
    d = device(id);
  const parents = nodes().filter(
    (item) => choices[d.kind].includes(item.kind) && item.id !== id,
  );
  option(
    "to",
    [["", t("Choose upstream device")], ...nodeOptions(parents)],
    to,
  );
  wireTo();
}
function wireTo() {
  $("binding-row").hidden = !["switch", "gateway"].includes(
    device(get("to"))?.kind,
  );
  const off = $("binding-row").hidden || !$("bound").checked;
  $("binding").hidden = off;
  for (const id of ["link", "vlan", "scope", "limit"]) $(id).disabled = off;
}
async function submitWire() {
  const c = {
    from: get("from"),
    to: get("to"),
    outlet: get("outlet").trim(),
    port: get("socket").trim(),
  };
  if (!$("binding").hidden)
    Object.assign(c, {
      link: get("link").trim(),
      vlan: $("vlan").valueAsNumber,
      scope: get("scope"),
      maxSeconds: $("limit").valueAsNumber,
    });
  await change(({ network: n }) => {
    if (connection)
      n.connections[n.connections.findIndex((e) => e.from === connection)] = c;
    else n.connections.push(c);
  }, c.from);
  $("wire-dialog").close();
}
async function disconnect(id) {
  if (
    !(await ask(
      "Disconnect",
      t("Remove the connection from {a} to {b}?", {
        a: name(id),
        b: name(cable(id).to),
      }),
      "Disconnect",
    ))
  )
    return;
  await change(({ network: n }) => {
    n.connections = n.connections.filter((c) => c.from !== id);
  }, id);
  $("wire-dialog").close();
}
function versions() {
  notify(null, "version-error");
  $("versions").innerHTML = table(
    ["Revision", "Saved", "Devices", "Connections", "Actions"],
    saved.versions.map(
      (v) =>
        `<tr>${cell("v" + v.revision)}${cell(v.saved ? date(v.saved) : t("Initial"))}${cell(String(v.devices))}${cell(String(v.connections))}
    <td>${button("version", v.revision, t("Download JSON"))}${button("restore", v.revision, t("Restore"))}</td></tr>`,
    ),
  );
  $("versions-dialog").showModal();
}
const exportVersion = (d) =>
  download("network-v" + d.revision + ".json", {
    format: "lk-network-v1",
    mode: d.mode,
    network: d.network,
  });
async function restore(version) {
  if (!reviewable())
    throw Error("Save or discard changes and stop active tests first.");
  if (
    !(await ask(
      "Restore version",
      t(
        "Save revision {n} as a new draft on the server? The gateway will keep its current policy.",
        { n: version },
      ),
      "Restore",
    ))
  )
    return;
  await locked(async () => {
    await backend("network/restore", {
      revision: saved.revision,
      version: Number(version),
    });
    $("versions-dialog").close();
    await refresh(true);
  });
}

function summaryRule(r) {
  if (!r) return t("Not bound");
  return [
    vlan(r.vlan),
    t(scopes[r.scope]),
    r.maxSeconds + " s",
    r.scope === "clients" ? r.clients.join(", ") : "",
  ]
    .filter(Boolean)
    .join(" · ");
}
function deploymentReason(w) {
  if (dirty() || w.fromLegacy) return "Save the design before deployment.";
  if (!online())
    return "Offline preview. Connect a gateway to verify subnets and deploy.";
  if (!saved.managed)
    return "Enable managed mode locally on the gateway first.";
  if (!saved.agent.enabled)
    return "Monitoring only. Live traffic control is disabled.";
  if (testing()) return "Another run or deployment is in progress.";
  if (w.current) return "The gateway already has this design.";
  if (!w.fingerprint && !w.problems.length)
    return "Reload the saved design before editing.";
  return "";
}
async function review() {
  await refresh();
  if (!connected || stale) return;
  const w = dirty() ? await backend("network/check", extract(draft)) : saved;
  approved = w;
  $("verified").checked = false;
  notify(null, "deploy-error");
  $("review-revision").textContent = dirty() ? t("Draft") : "v" + w.revision;
  const rules = w.policy.rules,
    old = w.applied?.rules || [];
  const ids = new Set([...rules, ...old].map((r) => r.port));
  $("changes").innerHTML = table(
    ["Gateway port ID", "Subnet", "Last reported", "Proposed"],
    [...ids].map((key) => {
      const a = old.find((r) => r.port === key),
        b = rules.find((r) => r.port === key);
      return `<tr class="${JSON.stringify(a) === JSON.stringify(b) ? "" : "changed"}">${cell(key)}${cell(b?.subnet || a?.subnet)}${cell(summaryRule(a))}${cell(summaryRule(b))}</tr>`;
    }),
  );
  const reason = deploymentReason(w);
  const issues = [
    ...(reason ? [t(reason)] : []),
    ...w.problems.map((p) =>
      [p.subject, t(p.reason)].filter(Boolean).join(" · "),
    ),
  ];
  if (!rules.length)
    issues.push(
      t("No control points. Publishing will disable all QA traffic tests."),
    );
  if (w.unmapped.length)
    issues.push(t("Unmapped devices {count}", { count: w.unmapped.length }));
  $("issues").hidden = issues.length === 0;
  $("issues").innerHTML = issues.map((x) => `<div>${esc(x)}</div>`).join("");
  $("reported-ports").hidden = !w.agent.online || !w.agent.ports.length;
  $("reported").innerHTML = table(
    [
      "Gateway port ID",
      "State",
      "Subnet",
      "VLAN",
      "Access port",
      "Allowed destination ports",
    ],
    w.agent.ports.map((port) => {
      const ports = (w.access || []).filter((v) => v.home === port.id);
      return makeRow(
        port.id,
        t(port.up ? "Up" : "Down"),
        port.subnet,
        w.managed ? vlan(port.vlan || 0) : t("Not verified"),
        ports.map((v) => v.device + " · " + v.label).join(", "),
        ports.map((v) => v.label + " → " + v.allow.join(", ")).join(" / "),
      );
    }),
  );
  $("checklist").innerHTML = table(
    [
      "Device",
      "SSID",
      "Upstream device",
      "Upstream port",
      "VLAN",
      "Gateway port ID",
    ],
    w.network.connections.map((c) =>
      makeRow(
        name(c.from),
        device(c.from)?.ssid,
        name(c.to),
        c.port,
        c.link && vlan(c.vlan),
        c.link,
      ),
    ),
  );
  $("policy").textContent = JSON.stringify(w.policy, null, 2);
  $("confirm-row").hidden = !w.fingerprint;
  deploymentButtons();
  $("review-dialog").showModal();
}
function deploymentButtons() {
  const valid = !!(
    approved?.fingerprint &&
    approved.fingerprint === saved.fingerprint &&
    reviewable()
  );
  $("verified").disabled = !valid;
  $("deploy").disabled = !valid || !$("verified").checked;
  if (!valid && approved?.fingerprint && !busy)
    notify(
      "Gateway state changed. Review the configuration again.",
      "deploy-error",
    );
}
async function publish() {
  deploymentButtons();
  if ($("deploy").disabled) return;
  await locked(async () => {
    deploymentButtons();
    await backend("network/publish", {
      revision: approved.revision,
      fingerprint: approved.fingerprint,
      confirm: true,
    });
    $("review-dialog").close();
    notify("Waiting for a gateway receipt…", "notice", true);
    await refresh(true);
    setTab("events");
  });
}

function moveTargets() {
  const src = currentRule(get("move-from"));
  const targets = src
    ? draft.paths.filter(
        (p) =>
          p.ready && p.to === src.to && p.vlan && p.vlan !== src.vlan && p.port,
      )
    : [];
  option(
    "move-to",
    targets.map((p) => [p.link, vlan(p.vlan) + " · " + p.link]),
  );
  $("move-preview").disabled = !targets.length;
  notify(
    targets.length
      ? null
      : "choose two different VLANs with labeled ports on the same switch",
    "move-error",
  );
  invalidateMove();
}
function invalidateMove() {
  move = null;
  $("move-verified").checked = false;
  $("move-details").hidden = true;
  $("move-check").hidden = true;
  moveButtons();
}
function showMove(id) {
  if (!reviewable())
    throw Error("Save or discard changes and stop active tests first.");
  const path = route(draft.network, id);
  const own = path.binding?.link;
  const sources = draft.paths.filter(
    (p) =>
      p.ready &&
      p.vlan &&
      p.port &&
      device(p.to)?.kind === "switch" &&
      (p.link === own || p.to === id),
  );
  option(
    "move-from",
    sources.map((p) => [
      p.link,
      [name(p.to), p.port, vlan(p.vlan)].join(" · "),
    ]),
    own || sources[0]?.link,
  );
  moveTargets();
  $("move-dialog").showModal();
}
const moveInput = () => ({
  from: get("move-from"),
  to: get("move-to"),
  durationMs: 1000 * $("move-time").valueAsNumber,
  revision: draft.revision,
});
async function previewMove() {
  invalidateMove();
  const q = moveInput();
  const response = await backend("switch/preview", q);
  if (JSON.stringify(q) !== JSON.stringify(moveInput())) return;
  move = { ...response, input: q };
  const m = move.move;
  const title = [
    name(m.device),
    m.port,
    vlan(m.oldVlan) + " → " + vlan(m.newVlan),
    seconds(move.durationMs),
  ].join(" · ");
  $("move-details").innerHTML = `<strong>${esc(title)}</strong>
    <p>${t("Registered clients")} · ${esc(move.clients.map(label).join(", ") || "—")}</p>
    <div class="warn">${esc(t(move.blocked || "All devices on this access port may lose connectivity."))}</div>`;
  $("move-details").hidden = false;
  $("move-check").hidden = !!move.blocked;
  moveButtons();
}
function moveButtons() {
  $("move-rehearse").disabled =
    !reviewable() || !move || move.input.revision !== saved.revision;
  $("move-apply").disabled =
    $("move-rehearse").disabled ||
    !!move?.blocked ||
    !$("move-verified").checked ||
    !online() ||
    !saved.current ||
    !saved.agent.enabled;
}
async function startMove(live) {
  moveButtons();
  if (
    $(live ? "move-apply" : "move-rehearse").disabled ||
    JSON.stringify(move.input) !== JSON.stringify(moveInput())
  )
    return;
  await locked(async () => {
    moveButtons();
    const v = await backend("switch/run", {
      ...move.input,
      live,
      confirm: live,
      fingerprint: move.fingerprint,
    });
    saved.active = v;
    saved.busy = true;
    $("move-dialog").close();
    $("job").scrollIntoView({ block: "nearest" });
  });
}
async function stop() {
  const id = saved?.active?.id;
  if (!id || busy) return;
  await backend("stop", { id });
  await refresh();
}

function select(id, focus = false) {
  selected = id;
  render();
  if (focus) diagram.focus(id);
}
function language() {
  const virtual = location.pathname.endsWith("/pve/devices.html");
  $("virtual-label").hidden = !virtual;
  $("scenes").href = link(virtual ? "../" : "./");
  $("traffic").href = link("physical.html");
  option("mode", entries(modes));
  option("kind", entries(kinds));
  option("scope", entries(scopes));
  option("filter-kind", [["", t("All types")], ...entries(kinds)]);
  if (draft) render();
}
async function init() {
  bindLanguage(language);
  language();
  diagram = new Diagram({
    select,
    wire: (id) => handle(() => showWire(id))(),
    place: (id, pos) =>
      handle(async () => {
        try {
          await change(({ network: n }) => {
            n.devices.find((d) => d.id === id).position = pos;
          }, id);
        } finally {
          mapKey = "";
          render();
        }
      })(),
  });
  const actions = {
    focus: (id) => select(id, true),
    edit: (id) => showDevice(id),
    wire: (id) => showWire(id),
    remove: removeDevice,
    unlink: disconnect,
    restore,
    move: showMove,
    version: async (id) =>
      exportVersion(await backend("network/versions/" + id)),
  };
  document.addEventListener("click", (e) => {
    const b = e.target.closest("button");
    if (!b) return;
    if (b.hasAttribute("data-close")) {
      b.closest("dialog").close();
      return;
    }
    if (b.dataset.action)
      handle(
        () => actions[b.dataset.action](b.dataset.id),
        b.closest("#versions-dialog") ? "version-error" : "notice",
      )();
  });
  $("templates").onclick = handle(showTemplates);
  $("template-form").onsubmit = handle(useTemplate, "template-error");
  $("new").onclick = handle(() => showDevice());
  $("connect").onclick = handle(() => {
    const available = (d) => d.kind !== "sfu" && !cable(d.id);
    const source =
      nodes().find((d) => d.id === selected && available(d)) ||
      nodes().find(available);
    showWire(source?.id || (device(selected)?.kind === "sfu" ? "" : selected));
  });
  $("arrange").onclick = handle(() =>
    change(({ network: n }) => {
      for (const d of n.devices) delete d.position;
    }),
  );
  $("mode").onchange = handle(() =>
    change((d) => {
      d.mode = get("mode");
    }),
  );
  $("undo").onclick = handle(() =>
    change((d) => Object.assign(d, previous.at(-1)), "", "undo"),
  );
  $("redo").onclick = handle(() =>
    change((d) => Object.assign(d, future.at(-1)), "", "redo"),
  );
  $("less").onclick = () => diagram.scale(0.85);
  $("more").onclick = () => diagram.scale(1 / 0.85);
  $("fit").onclick = () => diagram.scale(0);
  $("kind").onchange = deviceKind;
  $("asset-form").onsubmit = handle(submitDevice, "asset-error");
  $("wire-form").onsubmit = handle(submitWire, "wire-error");
  $("from").onchange = () => wireFrom();
  $("to").onchange = $("bound").onchange = wireTo;
  $("disconnect").onclick = handle(() => disconnect(connection), "wire-error");
  $("save").onclick = handle(save);
  $("refresh").onclick = handle(reload);
  $("import").onclick = () => $("file").click();
  $("file").onchange = handle(importDesign);
  $("export").onclick = () => exportVersion(draft);
  $("history").onclick = handle(versions);
  $("review").onclick = handle(review);
  $("policy-export").onclick = () =>
    download("gateway-policy-v" + approved.revision + ".json", approved.policy);
  $("deploy").onclick = handle(publish, "deploy-error");
  $("verified").onchange = deploymentButtons;
  $("move-from").onchange = moveTargets;
  $("move-time").oninput = $("move-to").onchange = invalidateMove;
  $("move-verified").onchange = moveButtons;
  $("move-form").onsubmit = handle(previewMove, "move-error");
  $("move-rehearse").onclick = handle(() => startMove(false), "move-error");
  $("move-apply").onclick = handle(() => startMove(true), "move-error");
  $("stop").onclick = handle(stop);
  $("filter-kind").onchange = $("search").oninput = render;
  $("clear-search").onclick = () => {
    $("search").value = $("filter-kind").value = "";
    render();
  };
  for (const id of ["devices", "wires", "events"])
    $("tab-" + id).onclick = () => setTab(id);
  addEventListener("beforeunload", (event) => {
    if (dirty()) {
      event.preventDefault();
      event.returnValue = true;
    }
  });
  const poll = async () => {
    try {
      await refresh();
    } finally {
      setTimeout(poll, 2000);
    }
  };
  await poll();
}
init().catch((e) => notify(e));
