import { t as tx, labels, bindLanguage, locale } from "./ui/portal.js";
const $ = (id) => document.getElementById(id);
const modes = labels({
  relay: "Private",
  group: "Shared",
  direct: "Direct path",
  vpn: "VPN",
});
const states = labels({
  starting: "Preparing",
  ramp: "Joining",
  warming: "Waiting for media",
  holding: "Steady state",
  draining: "Finishing",
  reconciling: "Reconciling",
  isolating: "Isolated run active",
  passed: "Passed",
  interrupted: "Interrupted",
  failed: "Failed",
  canceled: "Stopped",
  incomplete: "Incomplete observations",
});
const shown = (id, yes) => {
  $(id).hidden = !yes;
};
function elem(tag, text) {
  const el = document.createElement(tag);
  if (text != null) el.textContent = String(text);
  return el;
}
function cell(row, text) {
  let el = elem("td", text);
  row.append(el);
  return el;
}
function action(el, run) {
  el.onclick = async (e) => {
    e.preventDefault();
    el.disabled = true;
    try {
      await run();
    } catch (e) {
      say(e.message);
    } finally {
      el.disabled = false;
    }
  };
}
function button(name, fn) {
  const b = elem("button", name);
  b.type = "button";
  b.className = "quiet";
  action(b, fn);
  return b;
}
function form(id, fn) {
  const f = $(id);
  f.onsubmit = async (e) => {
    e.preventDefault();
    const b = f.querySelector("button:not([type=button])");
    b.disabled = true;
    try {
      await fn(Object.fromEntries(new FormData(f)));
    } catch (e) {
      say(e.message);
    } finally {
      b.disabled = false;
    }
  };
}
let notice,
  chosen,
  current,
  catalog = [],
  busy = false;
function say(text) {
  $("message").textContent = text;
  shown("message", true);
  clearTimeout(notice);
  notice = setTimeout(() => shown("message", false), 5700);
}
function time(t) {
  return new Date(t).toLocaleString(locale(), { hourCycle: "h23" });
}
async function api(path, body) {
  const res = await fetch(path.startsWith("/") ? path : "/qa/" + path, {
    method: body ? "POST" : "GET",
    headers: { "Content-Type": "application/json" },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    if (res.status === 403 && path === "overview") login(true);
    throw Error(data.error || tx("Service temporarily unavailable"));
  }
  return res.json();
}
function login(yes) {
  shown("login", yes);
  for (const id of ["dashboard", "reports", "lab", "logout"]) shown(id, !yes);
}
function tab(t) {
  for (const id of ["load", "kernel", "timeline", "members"])
    shown(id, t === id);
  shown("jobs", t === "kernel" || t === "load");
  document
    .querySelectorAll("[data-tab]")
    .forEach((b) => b.classList.toggle("active", b.dataset.tab === t));
}
document
  .querySelectorAll("[data-tab]")
  .forEach((b) => (b.onclick = () => tab(b.dataset.tab)));
function codes(list) {
  $("codes").replaceChildren(
    elem("small", tx("Save these invites. They disappear on refresh.")),
  );
  list.forEach((code) => {
    const link = location.origin + "/#invite=" + code;
    const row = elem("div");
    row.className = "bar invite";
    const v = elem("input");
    v.readOnly = true;
    v.value = code;
    v.onclick = () => v.select();
    row.append(
      v,
      button(tx("Copy link"), async () => {
        await navigator.clipboard.writeText(link);
        say(tx("Invite link copied"));
      }),
    );
    $("codes").append(row);
  });
}
form("invite", async (q) => {
  q.seats = +q.seats;
  q.minutes = +q.minutes;
  const data = await api("invite", q);
  codes(data.codes);
  say(tx("Created batch ") + data.runId);
  await refresh();
});
function seatRow(s, calls, expired) {
  const tr = elem("tr");
  const who = cell(tr, s.name || s.id);
  who.append(elem("small", s.room));
  if (s.runId) {
    who.append(elem("small", [s.runId, s.build].filter(Boolean).join(" · ")));
    const last = s.attempts?.at(-1);
    if (last?.failure)
      who.append(
        elem(
          "small",
          tx("Last join failed · ") + last.failure + " · " + time(last.at),
        ),
      );
    who.append(
      button(tx("Batch manifest"), async () =>
        download(await api("run?id=" + s.runId), s.runId + ".json"),
      ),
    );
  }
  if (s.bindings?.length) {
    const latest = s.bindings.at(-1);
    const stamp = latest.at * 1000;
    const link = observerLink(
      latest.room,
      stamp - 15000,
      Math.min(Date.now(), s.expires * 1000 + 5000),
      tx("Observer ↗"),
    );
    who.append(link);
  }
  cell(tr, modes[s.mode]);
  cell(
    tr,
    expired
      ? tx("Expired")
      : calls
        ? calls.signaling
          ? tx("Online")
          : tx("Waiting to connect")
        : s.redeemed
          ? tx("Redeemed")
          : tx("Not yet redeemed"),
  );
  const tools = cell(tr);
  if (calls && calls.mode !== "direct") {
    tools.append(
      button(tx("Control"), () => {
        chosen = calls.joinId;
        pick(calls);
        $("control").scrollIntoView({ behavior: "smooth", block: "nearest" });
      }),
    );
  }
  for (const [text, renew] of [
    [tx("Reissue"), true],
    [tx("Revoke"), false],
  ]) {
    if (!renew && expired) continue;
    tools.append(
      button(text, async () => {
        if (
          !confirm(
            text + tx(" will end this tester’s current connection. Continue?"),
          )
        )
          return;
        const ret = await api("access", { id: s.id, renew });
        if (ret.code) codes([ret.code]);
        await refresh();
      }),
    );
  }
  return tr;
}
function pick(c) {
  shown("control", !!c);
  if (!c) return;
  const shared = $("scope");
  if (shared.dataset.join !== c.joinId) {
    shared.dataset.join = c.joinId;
    shared.value = "no";
  }
  shared.disabled = c.mode !== "group";
  $("picked").textContent = c.user + " · " + c.joinId;
  $("pathstats").textContent =
    (c.transport ? c.transport + " · " : "") +
    tx("Up ") +
    c.up.packets +
    tx(" packets · Down ") +
    c.down.packets +
    tx(" packets · ") +
    c.network +
    " · " +
    (c.verified
      ? tx("Traffic verified in both directions")
      : tx("Controlled path unverified")) +
    (c.ends
      ? tx(" · Remaining ") +
        Math.max(0, Math.ceil((c.ends - Date.now()) / 1000)) +
        tx(" s")
      : "");
}
const factors = [
  ["delayMs", "Delay (ms)", 3000],
  ["jitterMs", "Jitter (ms)", 1000],
  ["lossPct", "Loss (%)", 100],
  ["burstPackets", "Burst packets", 200],
  ["kbps", "Rate limit (kbps)", 1000000],
  ["queueMs", "Queue (ms)", 3000],
  ["reorderPct", "Reorder (%)", 100],
  ["duplicatePct", "Duplicate (%)", 50],
];
function number(parent, title, key, value, min, max) {
  const label = elem("label");
  const caption = elem("span", tx(title));
  caption.dataset.caption = title;
  label.append(caption);
  const i = elem("input");
  i.type = "number";
  i.name = key;
  i.min = min;
  i.max = max;
  i.value = value;
  i.required = true;
  if (key.endsWith("Pct")) i.step = "0.01";
  label.append(i);
  parent.append(label);
}
for (const d of ["up", "down"]) {
  const el = elem("div");
  el.className = "stack";
  const title = d === "up" ? "Upstream" : "Downstream";
  const caption = elem("strong", tx(title));
  caption.dataset.caption = title;
  el.append(caption);
  for (const [key, label, max] of factors)
    number(el, label, d + key, 0, 0, max);
  $("directions").append(el);
}
$("controlName").onchange = () => {
  shown("directions", $("controlName").value === "custom");
  shown("slotFiles", $("controlName").value === "slots");
  shown("traceLabel", $("controlName").value === "trace");
};
async function read(input) {
  const file = $(input).files[0];
  if (!file || file.size > 4 << 20)
    throw Error(tx("Select a JSON file no larger than 4 MiB"));
  return JSON.parse(await file.text());
}
form("control", async (q) => {
  const v = {
    joinId: chosen,
    shared: q.shared === "yes",
    name: q.name,
    seconds: +q.seconds,
  };
  if (q.name === "custom")
    for (const dir of ["up", "down"])
      v[dir] = Object.fromEntries(factors.map(([k]) => [k, +q[dir + k]]));
  if (q.name === "trace") {
    v.trace = await read("trace");
    v.options = {
      handoffs: !!q.handoffs,
      estimateInterruptions: !!q.estimateInterruptions,
      estimateRate: !!q.estimateRate,
    };
  }
  if (q.name === "slots") {
    let count = 0;
    for (const dir of ["up", "down"]) {
      const file = $(dir + "File").files[0];
      if (!file) continue;
      if (file.size > 2 << 20)
        throw Error(tx("Each trace file may be up to 2 MiB"));
      const raw = (await file.text()).trim();
      if (!raw || !/^\d+(?:\s+\d+)*$/.test(raw))
        throw Error(
          tx("Provide a text file with one integer timestamp per line"),
        );
      const timesMs = raw.split(/\s+/).map(Number);
      count += timesMs.length;
      v[dir] = {
        opportunities: { timesMs, periodMs: Number($("period").value) },
        queueMs: Number($("queue").value),
      };
    }
    if (count === 0 || count > 240000)
      throw Error(tx("Upload 1 to 240,000 send opportunities"));
  }
  await api("control", v);
  say(tx("Network conditions applied"));
  await refresh();
});
action($("restore"), async () => {
  await api("control", {
    joinId: chosen,
    name: "clean",
    shared: $("control").elements.shared.value === "yes",
  });
  await refresh();
});
const fields = [
  ["rooms", "Room count", 1, 300],
  ["peers", "People per room", 2, 300],
  ["publishers", "Publishers per room", 1, 300],
  ["subscriptions", "Subscription limit per user", 1, 16],
  ["rate", "Joins per second", 1, 30],
  ["seconds", "Steady state (s)", 5, 3600],
];
const presets = {
  small: [2, 2, 1, 1, 4, 12],
  many: [300, 2, 1, 1, 15, 25],
  large: [1, 300, 1, 1, 10, 25],
  stage: [1, 300, 4, 4, 12, 40],
  grid: [1, 30, 10, 9, 4, 30],
};
function estimate() {
  const q = Object.fromEntries(new FormData($("batch")));
  const n = +q.rooms * +q.peers,
    p = +q.publishers,
    k = +q.subscriptions;
  const edges = +q.rooms * ((+q.peers - p) * k + p * Math.min(p - 1, k));
  $("estimate").textContent = tx(
    "Users {users} · Subscriptions {subscriptions}",
    { users: n, subscriptions: edges },
  );
}
function preset() {
  const a = presets[$("preset").value];
  $("loadfields").replaceChildren();
  fields.forEach(([key, label, min, max], i) =>
    number($("loadfields"), label, key, a[i], min, max),
  );
  estimate();
}
$("preset").onchange = preset;
$("batch").oninput = estimate;
preset();
form("batch", async (q) => {
  for (const [k] of fields) q[k] = +q[k];
  if (
    q.peers * q.rooms > 80 &&
    !confirm(
      tx("This adds ") +
        q.peers * q.rooms +
        tx(" users to the dedicated test SFU. Start?"),
    )
  )
    return;
  await api("task", { kind: "load", load: q });
  await refresh();
});
async function scenario() {
  const p = $("scenarioFile").files.length
    ? await read("scenarioFile")
    : catalog[+$("scenarios").value];
  if (!p) throw Error(tx("Choose a scenario"));
  return {
    scenario: p,
    tcp: $("transport").value !== "udp",
    fallback: $("transport").value === "fallback",
    probeKbps: +$("probe").value,
    nat: $("nat").checked,
    approximate: $("approx").checked,
  };
}
let renderTopology;
async function compile() {
  const k = await scenario();
  const t = await api("task", { kind: "preflight", kernel: k });
  renderTopology = () => {
    $("topology").replaceChildren(
      elem(
        "h3",
        t.namespaces +
          tx(" namespaces · ") +
          t.vethPairs +
          tx(" veth pairs · ") +
          t.bridges +
          tx(" bridges"),
      ),
    );
    for (const p of k.scenario.peers)
      $("topology").append(elem("p", [p.id, ...p.path, "SFU"].join("  →  ")));
    for (const w of t.warnings || []) $("topology").append(elem("strong", w));
  };
  renderTopology();
  return k;
}
action($("compile"), compile);
form("isolate", async () => {
  const k = await compile();
  await api("task", { kind: "kernel", kernel: k });
  await refresh();
});
action($("cancel"), async () => {
  if (current) await api("cancel", { id: current });
  await refresh();
});
function metrics(parent, entries) {
  $(parent).replaceChildren();
  for (const [title, num] of entries) {
    const d = elem("div");
    d.append(elem("small", title), elem("b", num));
    $(parent).append(d);
  }
}
function download(obj, file) {
  const a = elem("a");
  a.download = file;
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(obj, null, 2)], { type: "application/json" }),
  );
  a.href = url;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
function observerLink(room, from, until, title) {
  const a = elem("a", title || room);
  const query = new URLSearchParams({ room });
  if (from && until) {
    query.set("from", String(from));
    query.set("until", String(until));
  }
  a.href = "/observer/?" + query;
  a.target = "_blank";
  a.rel = "noreferrer";
  return a;
}
function table(parent, names) {
  const scroll = elem("div"),
    table = elem("table"),
    head = elem("tr"),
    body = elem("tbody");
  scroll.className = "scroll";
  for (const name of names) head.append(elem("th", name));
  const header = elem("thead");
  header.append(head);
  table.append(header, body);
  scroll.append(table);
  parent.append(scroll);
  return (values) => {
    const row = elem("tr");
    for (const v of values) {
      if (v instanceof Node) cell(row).append(v);
      else cell(row, v);
    }
    body.append(row);
  };
}
function counts(d, items) {
  const box = elem("div");
  box.className = "stats";
  for (const [title, value] of items) {
    const x = elem("div");
    x.append(elem("small", title), elem("b", value));
    box.append(x);
  }
  d.append(box);
}
function chart(d, title, data, series) {
  if (!data || data.length < 2) return;
  const ns = "http://www.w3.org/2000/svg";
  function svg(name, attrs) {
    const el = document.createElementNS(ns, name);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    return el;
  }
  const box = elem("div");
  box.className = "plot stack";
  box.append(elem("strong", title));
  const view = svg("svg", {
    viewBox: "0 0 900 146",
    preserveAspectRatio: "none",
    "aria-hidden": true,
  });
  const colors = [
    "#00736f",
    "#ab5406",
    "#254ba5",
    "#ac3570",
    "#6557af",
    "#494e59",
    "#77881b",
    "#1b849f",
  ];
  const maxX = Math.max(1, data.at(-1).atMs),
    scale = Math.max(1, ...series.map((s) => Math.max(...data.map(s[1]))));
  const x = (i) => (data[i].atMs / maxX) * 894 + 3;
  const y = (v) => 140 - (Math.max(0, v) / scale) * 134;
  for (let i = 0; i <= 4; i++)
    view.append(
      svg("line", {
        x1: 3,
        x2: 897,
        y1: y((scale * i) / 4),
        y2: y((scale * i) / 4),
        stroke: "#dbe4ec",
      }),
    );
  for (const [i, [, get]] of series.entries()) {
    const points = data.map((v, j) => x(j) + "," + y(get(v))).join(" ");
    view.append(
      svg("polyline", {
        points,
        fill: "none",
        stroke: colors[i],
        "stroke-width": 2.6,
        "vector-effect": "non-scaling-stroke",
      }),
    );
  }
  const cursor = svg("line", {
    stroke: "#415670",
    "stroke-dasharray": "4 5",
    y1: 0,
    y2: 146,
  });
  view.append(cursor);
  const pos = elem("input");
  pos.type = "range";
  pos.min = 0;
  pos.max = data.length - 1;
  pos.value = pos.max;
  pos.setAttribute("aria-label", title + tx(" · Time"));
  const key = elem("div");
  key.className = "actions";
  function draw() {
    const i = Number(pos.value),
      v = data[i];
    cursor.setAttribute("x1", x(i));
    cursor.setAttribute("x2", x(i));
    key.replaceChildren(elem("strong", (v.atMs / 1000).toFixed(1) + " s"));
    for (const [j, [label, get]] of series.entries()) {
      const name = elem("span", label + " " + get(v).toLocaleString(locale()));
      name.className = "series series-" + j;
      key.append(name);
    }
  }
  pos.oninput = draw;
  view.onpointermove = (e) => {
    const ratio = e.offsetX / view.getBoundingClientRect().width;
    pos.value = String(
      data.findIndex((v) => v.atMs >= Math.min(1, ratio) * maxX),
    );
    draw();
  };
  draw();
  box.append(key, view, pos);
  d.append(box);
}
function capacity(d, j) {
  const x = j.load,
    p = x.plan,
    h = j.history || [];
  counts(d, [
    [tx("SDK online"), x.active + " / " + p.rooms * p.peers],
    [tx("SFU online"), x.serverActive < 0 ? tx("Unverified") : x.serverActive],
    [tx("Received / subscribed"), x.recentEdges + " / " + x.edges],
    [tx("Join P95"), x.joinP95Ms + " ms"],
    [tx("First packet P95"), x.firstRtpP95Ms + " ms"],
    [tx("Observed rooms"), x.observerRooms + " / " + p.rooms],
  ]);
  d.append(
    elem(
      "p",
      tx("Observed participants ") +
        x.observerPeers +
        tx(" SIDs · ") +
        (x.observerPartial ? tx("Incomplete data") : tx("Query complete")) +
        " · " +
        x.reconnects +
        tx(" reconnects · ") +
        x.failed +
        tx(" failures"),
    ),
  );
  if (j.pressure) {
    const b = j.pressure;
    const summary = elem(
      "p",
      [
        tx("QA collector · Written ") + b.rows + tx(" rows"),
        tx("Peak pending ") +
          b.peakPendingRows +
          " / " +
          b.limits.maxPendingRows +
          tx(" rows"),
        tx("Rejected ") + b.rejected,
        tx("Write errors ") +
          b.storageErrors +
          " / " +
          b.limits.maxStorageErrors,
        tx("Samples ") + b.samples + tx(" checks"),
        tx("Failed samples ") + b.metricsFailures,
        ...(b.counterResets
          ? [tx("Counter resets ") + b.counterResets + tx(" checks")]
          : []),
        ...(b.minFreeMiB
          ? [
              tx("Minimum available ") +
                b.minFreeMiB +
                tx(" MiB (limit ") +
                b.limits.minAvailableMiB +
                " MiB）",
            ]
          : []),
      ].join(" · "),
    );
    summary.title = tx(
      "Host-wide QA collector counters during this job include other test sessions.",
    );
    d.append(summary);
    if (b.stopReason)
      d.append(elem("p", tx("Load protection triggered · ") + b.stopReason));
  }
  chart(d, tx("Joins and subscriptions"), h, [
    [tx("Online"), (v) => v.active],
    [tx("Recent streams"), (v) => v.recentEdges],
    [tx("Receivers"), (v) => v.receivers],
  ]);
  chart(d, tx("Aggregate receiver bitrate · Mbps"), h, [
    [tx("Video payload"), (v) => Math.round(v.receivedKbps / 10) / 100],
  ]);
  const services = Object.keys(h.at(-1)?.services || {});
  if (services.length) {
    const names = {
      worker: tx("Load clients"),
      sfu: tx("Test SFU"),
      collector: tx("Collector"),
      ch: tx("Database"),
      portal: tx("Console"),
      device: tx("VPN SFU"),
    };
    chart(
      d,
      tx("Local CPU · cores"),
      h,
      services.map((k) => [
        names[k] || k,
        (v) => v.services?.[k]?.cpuCores || 0,
      ]),
    );
    chart(
      d,
      tx("Local memory · MiB"),
      h,
      services.map((k) => [
        names[k] || k,
        (v) => v.services?.[k]?.memoryMiB || 0,
      ]),
    );
  }
  if (!x.observed?.length) return;
  const list = elem("details");
  list.append(
    elem(
      "summary",
      tx(
        "Room reconciliation · Select a room to review media and reconnects at that time",
      ),
    ),
  );
  const add = table(list, [
    tx("Room"),
    tx("SIDs"),
    tx("Up MB"),
    tx("Down MB"),
    "RTX MB",
    "NACK",
    tx("Source"),
  ]);
  const mb = (n) => (n / 1000000).toFixed(2);
  for (const r of x.observed)
    add([
      observerLink(r.room, j.start - 1000, j.end, r.name || r.room),
      r.peers,
      mb(r.up),
      mb(r.down),
      mb(r.rtx),
      r.nacks,
      r.origin,
    ]);
  d.append(list);
}
let openedJob;
async function details(id) {
  openedJob = await api("job?id=" + id);
  renderDetails(openedJob);
}
function renderDetails(j) {
  const d = $("detail");
  d.replaceChildren(elem("h2", j.id + " · " + states[j.stage]));
  if (j.error) d.append(elem("p", j.error));
  const metrics = elem("pre");
  d.className = "stack";
  const r = j.result;
  if (r) {
    const last = r.windows?.at(-1)?.clients || [];
    if (last.length) {
      const colors = last.map((c, i) => [c.id, (v) => v.clients[i].maxGapMs]);
      chart(d, tx("Longest RTP gap per client · ms"), r.windows, colors);
      chart(
        d,
        tx("Total RTP packets received"),
        r.windows,
        last.map((c, i) => [c.id, (v) => v.clients[i].packets]),
      );
      if (last.some((c) => c.probePackets))
        chart(
          d,
          tx("Calibration RTT · ms"),
          r.windows,
          last.map((c, i) => [c.id, (v) => v.clients[i].probeRttMs || 0]),
        );
    }
    metrics.textContent = [
      tx("Resource cleanup  ") +
        (r.released ? tx("Confirmed") : tx("Unconfirmed")),
      tx("SFU samples ") +
        r.sfuSamples +
        "   RTX " +
        r.rtx +
        " B   NACK " +
        r.nacks,
      ...last.map(
        (c) =>
          c.id +
          "   " +
          c.state +
          "   " +
          c.packets +
          tx(" packets   Max gap ") +
          c.maxGapMs +
          " ms",
      ),
      ...last
        .filter((c) => c.probePackets)
        .map(
          (c) =>
            c.id +
            tx("  Calibration ") +
            c.probePackets +
            tx(" packets · Reordered ") +
            (c.probeReordered || 0) +
            tx(" · Duplicates ") +
            (c.probeDuplicates || 0) +
            tx(" · Sequence gaps ") +
            (c.probeHoles || 0) +
            " · RTT " +
            (c.probeRttMs || 0) +
            " ms",
        ),
      ...Object.entries(r.links || {}).map(
        ([id, c]) =>
          id +
          tx("  Sent ") +
          c.packets +
          tx(" packets · Queue drops ") +
          c.drops +
          tx(" · Blocked by isolation ") +
          c.blocked,
      ),
      ...(r.mappings || []).map(
        (m) =>
          m.peer +
          "  " +
          m.path +
          "  " +
          m.address +
          "  " +
          (m.ports || tx("Direct routing")) +
          tx(" · SFU ingress ") +
          m.packets +
          tx(" packets"),
      ),
      ...Object.entries(r.udpAttempts || {}).map(
        ([id, n]) =>
          id +
          tx("   TCP connected · Blocked UDP probes ") +
          n +
          tx(" packets"),
      ),
      ...Object.entries(r.signalDrops || {}).map(
        ([id, n]) => id + tx(" Signaling blocked ") + n + tx(" packets"),
      ),
      ...(r.warnings || []),
    ].join("\n");
  } else if (j.load) {
    capacity(d, j);
    metrics.hidden = true;
  }
  d.append(
    metrics,
    button(tx("Download full report"), () => download(j, j.id + ".json")),
    button(tx("Retest original job"), async () => {
      if (confirm(tx("Run again with the same settings?"))) {
        await api("task", j.task);
        await refresh();
      }
    }),
  );
  d.scrollIntoView({ behavior: "smooth", block: "start" });
}
function jobs(list) {
  current = list.find((j) => !j.end)?.id;
  shown("cancel", !!current);
  const x = list.find((j) => j.load)?.load;
  if (x)
    metrics("live", [
      [tx("SDK connections"), x.active],
      [
        tx("Active SFU sessions"),
        x.serverActive < 0 ? tx("Pending verification") : x.serverActive,
      ],
      [tx("Active subscriptions"), x.edges],
      [tx("Recent streams"), x.recentEdges],
      [tx("Join P95"), x.joinP95Ms + " ms"],
      [tx("Observed rooms"), x.observerRooms],
    ]);
  $("tasks").replaceChildren(
    ...list.map((j) => {
      const tr = elem("tr");
      cell(tr, j.id).append(elem("small", time(j.start)));
      cell(tr, j.task.kind === "load" ? tx("Bulk joins") : tx("Linux network"));
      cell(tr, states[j.stage] || j.stage);
      cell(
        tr,
        j.error ||
          (j.load
            ? j.load.joined +
              tx(" joined · ") +
              j.load.recentEdges +
              tx(" streams received")
            : tx("Isolated topology")),
      );
      cell(tr).append(button(tx("View"), () => details(j.id)));
      return tr;
    }),
  );
}
const reasons = labels({
  active: "Running",
  expired: "Expired and restored",
  left: "Left meeting",
  restored: "Restored manually",
  interrupted: "Service interrupted",
  failed: "Apply failed",
  replaced: "Conditions changed",
});
const networks = labels({
  media: "Downstream isolation",
  signal: "Signaling isolation",
  switch: "Rebind",
  offline: "Offline",
  slots: "Send opportunities",
  delay: "Delay",
  loss: "Burst loss",
  limited: "Rate cap",
  reorder: "Reordering",
  custom: "Custom",
  replay: "Fitted trace",
});
function trials(list, sessions, seats) {
  const sel = $("retryTarget"),
    current = sel.value;
  const verified = sessions.filter((c) => c.verified);
  const key = [locale(), ...verified.map((c) => c.joinId).sort()].join();
  if (key !== sel.dataset.key) {
    const options = verified.map((c) => {
      const s = seats.find((s) => s.id === c.user);
      return new Option(
        [s?.room, s?.name || c.user, modes[c.mode], c.joinId.slice(-6)].join(
          " · ",
        ),
        c.joinId,
      );
    });
    sel.replaceChildren(
      new Option(tx("Choose an online session with a verified media path"), ""),
      ...options,
    );
    if (options.some((o) => o.value === current)) sel.value = current;
    sel.dataset.key = key;
  }
  const root = $("trials");
  root.replaceChildren();
  if (!list.length) {
    root.append(elem("p", tx("Waiting for the first network test")));
    return;
  }
  const add = table(root, [
    tx("Time and session"),
    tx("Room"),
    tx("Conditions"),
    tx("Restoration"),
    tx("Blocked / lost / overflow"),
    tx("Actions"),
  ]);
  for (const r of list) {
    const target = seats.find((s) => s.id === r.user);
    const binding = target?.bindings
      ?.filter((b) => b.joinId === r.joinId)
      .at(-1);
    const actions = elem("div");
    const title =
      (networks[r.condition] || r.condition) +
      " · " +
      r.durationMs / 1000 +
      " s" +
      (r.shared ? tx(" · Shared") : "");
    const room = binding
      ? observerLink(
          binding.room,
          r.started - 10000,
          Math.min(Date.now(), (r.end || Date.now()) + 30000),
          r.room + " ↗",
        )
      : r.room;
    const stamp = elem("span", time(r.started));
    stamp.append(
      elem("small", (target?.name || r.user) + " · " + r.joinId.slice(-6)),
    );
    actions.append(
      button(tx("Download"), async () =>
        download(await api("trial?id=" + r.id), r.id + ".json"),
      ),
    );
    if (r.reason !== "active") {
      actions.append(
        button(tx("Retest"), async () => {
          const joinId = sel.value;
          if (!joinId) throw Error(tx("Select a target session first"));
          const user = verified.find((c) => c.joinId === joinId);
          if (!user || (r.shared && user.mode !== "group"))
            throw Error(tx("Choose a session on the matching shared gateway"));
          if (
            !confirm(
              tx("Apply “") +
                title +
                tx("” to ") +
                sel.selectedOptions[0].text +
                (r.shared
                  ? tx(" and all users of the same shared room gateway")
                  : "") +
                tx(". Continue?"),
            )
          )
            return;
          await api("control", { repeat: r.id, joinId });
          say(tx("Retest started with original settings"));
          await refresh();
        }),
      );
    }
    add([
      stamp,
      room,
      title,
      reasons[r.reason] || r.reason,
      r.end ? [r.blocked, r.lost, r.overflow].join(" / ") : "—",
      actions,
    ]);
  }
}
async function refresh() {
  if (busy) return;
  busy = true;
  try {
    const info = await api("overview");
    login(false);
    overview = info;
    renderOverview(info);
    if (!catalog.length) {
      const res = await api("/lab/api/catalog");
      catalog = res.presets;
      $("scenarios").replaceChildren(
        ...catalog.map((s, i) => new Option(tx(s.name), String(i))),
      );
    }
  } finally {
    busy = false;
  }
}
let overview;
function renderOverview(info) {
  $("deviceNetwork").disabled = !info.deviceNetwork;
  const sessions = info.calls || [],
    seats = info.seats || [];
  $("online").textContent =
    sessions.filter((c) => c.signaling).length + tx(" online");
  $("people").replaceChildren();
  $("expired").replaceChildren();
  for (const s of seats) {
    const exp = s.revoked || s.expires * 1000 < Date.now();
    $(exp ? "expired" : "people").append(
      seatRow(
        s,
        sessions.find((c) => c.user === s.id),
        exp,
      ),
    );
  }
  if (!$("people").children.length) {
    const row = elem("tr");
    cell(row, tx("No active invites")).colSpan = 4;
    $("people").append(row);
  }
  pick(sessions.find((c) => c.joinId === chosen));
  jobs(info.jobs || []);
  trials(info.trials || [], sessions, seats);
  $("kernelState").textContent = info.kernel
    ? tx("Isolated runner configured")
    : tx("No isolated runner. You can still check the topology.");
  $("history").replaceChildren(
    ...(info.events || [])
      .slice(-150)
      .reverse()
      .map((e) => {
        const tr = elem("tr");
        for (const v of [time(e.at), e.actor, e.event, e.target, e.detail])
          cell(tr, v || "—");
        return tr;
      }),
  );
}
form("signin", async () => {
  await api("login", { admin: true, code: $("key").value });
  $("key").value = "";
  await refresh();
});
action($("logout"), async () => {
  await api("logout", {});
  location.reload();
});
bindLanguage(() => {
  for (const el of document.querySelectorAll("[data-caption]")) {
    el.textContent = tx(el.dataset.caption);
  }
  const note = $("codes").querySelector("small");
  if (note)
    note.textContent = tx("Save these invites. They disappear on refresh.");
  for (const b of $("codes").querySelectorAll("button"))
    b.textContent = tx("Copy link");
  for (const [i, option] of [...$("scenarios").options].entries()) {
    if (catalog[i]) option.textContent = tx(catalog[i].name);
  }
  estimate();
  if (!$("dashboard").hidden) {
    if (overview) renderOverview(overview);
    if (openedJob) renderDetails(openedJob);
    renderTopology?.();
  }
});
refresh().catch(() => login(true));
setInterval(() => {
  if (!$("dashboard").hidden)
    refresh().catch(() => {
      $("online").textContent = tx("Waiting to reconnect");
    });
}, 2500);
