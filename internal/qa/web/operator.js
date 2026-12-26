const $ = (id) => document.getElementById(id);
const modes = { relay: "独立", group: "共享", direct: "直连", vpn: "专网" };
const states = {
  starting: "准备",
  ramp: "入会",
  warming: "等待收流",
  holding: "稳态",
  draining: "收尾",
  reconciling: "对账",
  isolating: "隔离实验中",
  passed: "通过",
  interrupted: "中断",
  failed: "失败",
  canceled: "已停止",
  incomplete: "观测不完整",
};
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
  return new Date(t).toLocaleString("zh-CN", { hour12: false });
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
    throw Error(data.error || "服务暂时不可用");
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
  $("codes").replaceChildren(elem("small", "请保存邀请，刷新后不再显示"));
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
      button("复制链接", async () => {
        await navigator.clipboard.writeText(link);
        say("邀请链接已复制");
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
  say("已生成测试批次 " + data.runId);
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
        elem("small", "上次入会失败 · " + last.failure + " · " + time(last.at)),
      );
    who.append(
      button("批次清单", async () =>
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
      "会议观测 ↗",
    );
    who.append(link);
  }
  cell(tr, modes[s.mode]);
  cell(
    tr,
    expired
      ? "已失效"
      : calls
        ? calls.signaling
          ? "在线"
          : "待连接"
        : s.redeemed
          ? "已兑换"
          : "待兑换",
  );
  const tools = cell(tr);
  if (calls && calls.mode !== "direct") {
    tools.append(
      button("控制", () => {
        chosen = calls.joinId;
        pick(calls);
        $("control").scrollIntoView({ behavior: "smooth", block: "nearest" });
      }),
    );
  }
  for (const [text, renew] of [
    ["续发", true],
    ["撤销", false],
  ]) {
    if (!renew && expired) continue;
    tools.append(
      button(text, async () => {
        if (!confirm(text + "后，此用户当前的测试连接会断开。是否继续？"))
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
    "上行 " +
    c.up.packets +
    " 包 · 下行 " +
    c.down.packets +
    " 包 · " +
    c.network +
    " · " +
    (c.verified ? "双向流量已确认" : "未确认受控路径") +
    (c.ends
      ? " · 剩余 " +
        Math.max(0, Math.ceil((c.ends - Date.now()) / 1000)) +
        " 秒"
      : "");
}
const factors = [
  ["delayMs", "延迟 ms", 3000],
  ["jitterMs", "抖动 ms", 1000],
  ["lossPct", "丢包 %", 100],
  ["burstPackets", "突发包数", 200],
  ["kbps", "限速 kbps", 1000000],
  ["queueMs", "队列 ms", 3000],
  ["reorderPct", "乱序 %", 100],
  ["duplicatePct", "复制 %", 50],
];
function number(parent, title, key, value, min, max) {
  const label = elem("label", title);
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
  el.append(elem("strong", d === "up" ? "上行" : "下行"));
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
    throw Error("请选择不超过 4 MiB 的 JSON 文件");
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
      if (file.size > 2 << 20) throw Error("每个轨迹文件最多 2 MiB");
      const raw = (await file.text()).trim();
      if (!raw || !/^\d+(?:\s+\d+)*$/.test(raw))
        throw Error("请提供每行一个整数时间戳的文本文件");
      const timesMs = raw.split(/\s+/).map(Number);
      count += timesMs.length;
      v[dir] = {
        opportunities: { timesMs, periodMs: Number($("period").value) },
        queueMs: Number($("queue").value),
      };
    }
    if (count === 0 || count > 240000)
      throw Error("请上传 1 到 240000 个发送机会");
  }
  await api("control", v);
  say("已施加网络条件");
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
  ["rooms", "房间数", 1, 300],
  ["peers", "每房人数", 2, 300],
  ["publishers", "每房发布人数", 1, 300],
  ["subscriptions", "每人最多订阅", 1, 16],
  ["rate", "每秒入会人数", 1, 30],
  ["seconds", "稳态秒数", 5, 3600],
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
  $("estimate").textContent = n + " 名用户 · " + edges + " 路订阅";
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
      "这将向专用测试 SFU 加入 " + q.peers * q.rooms + " 名用户，是否启动？",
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
  if (!p) throw Error("请选择一个场景");
  return {
    scenario: p,
    tcp: $("transport").value !== "udp",
    fallback: $("transport").value === "fallback",
    probeKbps: +$("probe").value,
    nat: $("nat").checked,
    approximate: $("approx").checked,
  };
}
async function compile() {
  const k = await scenario();
  const t = await api("task", { kind: "preflight", kernel: k });
  $("topology").replaceChildren(
    elem(
      "h3",
      t.namespaces +
        " 个网络空间 · " +
        t.vethPairs +
        " 对 veth · " +
        t.bridges +
        " 个网桥",
    ),
  );
  for (const p of k.scenario.peers)
    $("topology").append(elem("p", [p.id, ...p.path, "SFU"].join("  →  ")));
  for (const w of t.warnings || []) $("topology").append(elem("strong", w));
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
  pos.setAttribute("aria-label", title + " · 时间");
  const key = elem("div");
  key.className = "actions";
  function draw() {
    const i = Number(pos.value),
      v = data[i];
    cursor.setAttribute("x1", x(i));
    cursor.setAttribute("x2", x(i));
    key.replaceChildren(elem("strong", (v.atMs / 1000).toFixed(1) + " s"));
    for (const [j, [label, get]] of series.entries()) {
      const name = elem("span", label + " " + get(v).toLocaleString("zh-CN"));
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
    ["SDK 在线", x.active + " / " + p.rooms * p.peers],
    ["SFU 在线", x.serverActive < 0 ? "未核对" : x.serverActive],
    ["收流 / 订阅", x.recentEdges + " / " + x.edges],
    ["入会 P95", x.joinP95Ms + " ms"],
    ["首包 P95", x.firstRtpP95Ms + " ms"],
    ["观测房间", x.observerRooms + " / " + p.rooms],
  ]);
  d.append(
    elem(
      "p",
      "观测参与者 " +
        x.observerPeers +
        " 个 SID · " +
        (x.observerPartial ? "采集不完整" : "查询未截断") +
        " · " +
        x.reconnects +
        " 次重连 · " +
        x.failed +
        " 次失败",
    ),
  );
  if (j.pressure) {
    const b = j.pressure;
    const summary = elem(
      "p",
      [
        "QA 采集器 · 已写入 " + b.rows + " 行",
        "写入中峰值 " +
          b.peakPendingRows +
          " / " +
          b.limits.maxPendingRows +
          " 行",
        "拒绝 " + b.rejected,
        "写入失败 " + b.storageErrors + " / " + b.limits.maxStorageErrors,
        "采样 " + b.samples + " 次",
        "采样失败 " + b.metricsFailures,
        ...(b.counterResets ? ["计数重置 " + b.counterResets + " 次"] : []),
        ...(b.minFreeMiB
          ? [
              "最低可用 " +
                b.minFreeMiB +
                " MiB（下限 " +
                b.limits.minAvailableMiB +
                " MiB）",
            ]
          : []),
      ].join(" · "),
    );
    summary.title = "全机 QA 采集器在任务期间的计数，包含其他测试会话。";
    d.append(summary);
    if (b.stopReason) d.append(elem("p", "触发压测保护 · " + b.stopReason));
  }
  chart(d, "入会与订阅", h, [
    ["在线", (v) => v.active],
    ["近期收流", (v) => v.recentEdges],
    ["接收端", (v) => v.receivers],
  ]);
  chart(d, "接收端合计码率 · Mbps", h, [
    ["视频有效负载", (v) => Math.round(v.receivedKbps / 10) / 100],
  ]);
  const services = Object.keys(h.at(-1)?.services || {});
  if (services.length) {
    const names = {
      worker: "压测端",
      sfu: "测试 SFU",
      collector: "采集器",
      ch: "数据库",
      portal: "管理台",
      device: "专网 SFU",
    };
    chart(
      d,
      "本机 CPU · 核",
      h,
      services.map((k) => [
        names[k] || k,
        (v) => v.services?.[k]?.cpuCores || 0,
      ]),
    );
    chart(
      d,
      "本机内存 · MiB",
      h,
      services.map((k) => [
        names[k] || k,
        (v) => v.services?.[k]?.memoryMiB || 0,
      ]),
    );
  }
  if (!x.observed?.length) return;
  const list = elem("details");
  list.append(elem("summary", "逐房对账 · 点击房间查看当时的媒体流与重连记录"));
  const add = table(list, [
    "房间",
    "SID 数",
    "上行 MB",
    "下行 MB",
    "RTX MB",
    "NACK",
    "来源",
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
async function details(id) {
  const j = await api("job?id=" + id);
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
      chart(d, "各端最大 RTP 间隔 · ms", r.windows, colors);
      chart(
        d,
        "累计接收 RTP 包",
        r.windows,
        last.map((c, i) => [c.id, (v) => v.clients[i].packets]),
      );
      if (last.some((c) => c.probePackets))
        chart(
          d,
          "校准流 RTT · ms",
          r.windows,
          last.map((c, i) => [c.id, (v) => v.clients[i].probeRttMs || 0]),
        );
    }
    metrics.textContent = [
      "资源回收  " + (r.released ? "已确认" : "未确认"),
      "SFU 样本 " + r.sfuSamples + "   RTX " + r.rtx + " B   NACK " + r.nacks,
      ...last.map(
        (c) =>
          c.id +
          "   " +
          c.state +
          "   " +
          c.packets +
          " 包   最大间隔 " +
          c.maxGapMs +
          " ms",
      ),
      ...last
        .filter((c) => c.probePackets)
        .map(
          (c) =>
            c.id +
            "  校准流 " +
            c.probePackets +
            " 包 · 乱序 " +
            (c.probeReordered || 0) +
            " · 重复 " +
            (c.probeDuplicates || 0) +
            " · 序号缺口 " +
            (c.probeHoles || 0) +
            " · RTT " +
            (c.probeRttMs || 0) +
            " ms",
        ),
      ...Object.entries(r.links || {}).map(
        ([id, c]) =>
          id +
          "  发送 " +
          c.packets +
          " 包 · 队列丢弃 " +
          c.drops +
          " · 分区阻断 " +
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
          (m.ports || "直路由") +
          " · SFU 入口 " +
          m.packets +
          " 包",
      ),
      ...Object.entries(r.udpAttempts || {}).map(
        ([id, n]) => id + "   TCP 通路建立 · UDP 探测被拦截 " + n + " 包",
      ),
      ...Object.entries(r.signalDrops || {}).map(
        ([id, n]) => id + " 屏蔽信令 " + n + " 包",
      ),
      ...(r.warnings || []),
    ].join("\n");
  } else if (j.load) {
    capacity(d, j);
    metrics.hidden = true;
  }
  d.append(
    metrics,
    button("下载完整报告", () => download(j, j.id + ".json")),
    button("按原任务重测", async () => {
      if (confirm("确认以相同参数重测？")) {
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
      ["SDK 连接", x.active],
      ["SFU 活跃", x.serverActive < 0 ? "待核对" : x.serverActive],
      ["实际订阅", x.edges],
      ["近期收流", x.recentEdges],
      ["入会 P95", x.joinP95Ms + " ms"],
      ["观测房间", x.observerRooms],
    ]);
  $("tasks").replaceChildren(
    ...list.map((j) => {
      const tr = elem("tr");
      cell(tr, j.id).append(elem("small", time(j.start)));
      cell(tr, j.task.kind === "load" ? "批量入会" : "Linux 网络");
      cell(tr, states[j.stage] || j.stage);
      cell(
        tr,
        j.error ||
          (j.load
            ? j.load.joined + " 人入会 · " + j.load.recentEdges + " 路收流"
            : "独立拓扑"),
      );
      cell(tr).append(button("查看", () => details(j.id)));
      return tr;
    }),
  );
}
const reasons = {
  active: "执行中",
  expired: "到期恢复",
  left: "已离会",
  restored: "手动恢复",
  interrupted: "服务中断",
  failed: "施加失败",
  replaced: "条件切换",
};
const networks = {
  media: "下行隔离",
  signal: "信令隔离",
  switch: "重绑",
  offline: "离线",
  slots: "发送机会",
  delay: "延迟",
  loss: "突发丢包",
  limited: "限速",
  reorder: "乱序",
  custom: "自定义",
  replay: "现场拟合",
};
function trials(list, sessions, seats) {
  const sel = $("retryTarget"),
    current = sel.value;
  const verified = sessions.filter((c) => c.verified);
  const options = verified.map((c) => {
    const s = seats.find((s) => s.id === c.user);
    return new Option(
      [s?.room, s?.name || c.user, modes[c.mode], c.joinId.slice(-6)].join(
        " · ",
      ),
      c.joinId,
    );
  });
  if (
    verified
      .map((c) => c.joinId)
      .sort()
      .join() !== sel.dataset.key
  ) {
    sel.replaceChildren(
      new Option("选择已验证媒体路径的在线会话", ""),
      ...options,
    );
    if (options.some((o) => o.value === current)) sel.value = current;
    sel.dataset.key = verified
      .map((c) => c.joinId)
      .sort()
      .join();
  }
  const root = $("trials");
  root.replaceChildren();
  if (!list.length) {
    root.append(elem("p", "等待首次网络测试"));
    return;
  }
  const add = table(root, [
    "时间与会话",
    "房间",
    "条件",
    "恢复",
    "阻断 / 丢失 / 溢出",
    "操作",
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
      (r.shared ? " · 共享" : "");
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
      button("下载", async () =>
        download(await api("trial?id=" + r.id), r.id + ".json"),
      ),
    );
    if (r.reason !== "active") {
      actions.append(
        button("重测", async () => {
          const joinId = sel.value;
          if (!joinId) throw Error("请先选择目标会话");
          const user = verified.find((c) => c.joinId === joinId);
          if (!user || (r.shared && user.mode !== "group"))
            throw Error("请选择对应的共享出口会话");
          if (
            !confirm(
              "将「" +
                title +
                "」施加到 " +
                sel.selectedOptions[0].text +
                (r.shared ? " 所在房间的全部共享出口成员" : "") +
                "，是否继续？",
            )
          )
            return;
          await api("control", { repeat: r.id, joinId });
          say("已按原参数开始重测");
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
    $("deviceNetwork").disabled = !info.deviceNetwork;
    const sessions = info.calls || [],
      seats = info.seats || [];
    $("online").textContent =
      sessions.filter((c) => c.signaling).length + " 人在线";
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
      cell(row, "暂无有效邀请").colSpan = 4;
      $("people").append(row);
    }
    pick(sessions.find((c) => c.joinId === chosen));
    jobs(info.jobs || []);
    trials(info.trials || [], sessions, seats);
    $("kernelState").textContent = info.kernel
      ? "已配置隔离执行器"
      : "尚未配置隔离执行器，可检查拓扑";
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
    if (!catalog.length) {
      const res = await api("/lab/api/catalog");
      catalog = res.presets;
      $("scenarios").replaceChildren(
        ...catalog.map((s, i) => new Option(s.name, String(i))),
      );
    }
  } finally {
    busy = false;
  }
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
refresh().catch(() => login(true));
setInterval(() => {
  if (!$("dashboard").hidden)
    refresh().catch(() => {
      $("online").textContent = "等待重新连接";
    });
}, 2500);
