import {
  $,
  esc,
  date,
  number,
  seconds,
  size,
  title,
  roles,
  msg,
  api,
} from "./format.js";
import { effects } from "./diagram.js";

const table = (columns, rows) =>
  `<div class="scroll"><table><thead><tr>${columns.map((c) => "<th>" + c + "</th>").join("")}</tr></thead><tbody>${rows.map((row) => "<tr>" + row.map((v) => "<td>" + v + "</td>").join("") + "</tr>").join("")}</tbody></table></div>`;
const panel = (label, body, note = "") =>
  `<div class="panel"><div class="panel-head"><h2>${label}</h2>${note}</div>${body}</div>`;
const pill = (ok, good, bad) =>
  `<span class="badge ${ok ? "ok" : "bad"}">${ok ? good : bad}</span>`;
const stat = (k, v) =>
  `<div class="stat"><div class="sub">${k}</div><strong>${v}</strong></div>`;
const ms = (x) => number(x) + " ms";
const gap = (q, role) => (role === "publisher" ? "—" : ms(q.maxFrameGapMs));
const build = (r) => esc(r.build) + " · " + esc(r.revision?.slice(0, 8) || "—");
const missing = (text) => `<div class="panel empty">${esc(text)}</div>`;
export const networkDrops = (c) => c.lost + c.blocked + c.overflow;

export function reference(r, q) {
  const marks = (r.marks || [])
    .map(
      (m) =>
        `<span><time>${seconds(m.atMs)}</time> ${esc(msg(m.event))}</span>`,
    )
    .join("");
  return `<div class="reference">
 <div class="row"><h2>现场证据</h2><span class="badge">${seconds(r.durationMs)}</span><span class="sub">前置 ${seconds(r.leadMs)} · 分窗 ${r.stepMs || 1000} ms · ${r.points} 条采样，其中高频 ${r.highRate} 条</span></div>
 <div class="stats">
 ${stat("峰值 RTT", ms(r.peakRtt))}${stat("峰值抖动", ms(r.peakJitter))}${stat("峰值丢包率", number(r.peakLoss, 2) + "%")}
 ${stat("重连 / 最长恢复", r.reconnects + " 次 / " + (r.recoveryMs ? seconds(r.recoveryMs) : "—"))}
 </div>
 <p>缺少媒体采样约 <b>${seconds(r.missingMs)}</b>，缺口按无附加损伤处理。离线记录 ${r.explicitOutages} 段，假设中断 ${r.inferred} 段，路径切换 ${r.handoffs || 0} 次。${r.estimatedRate ? "已将 WebRTC 估计带宽用作限速。" : ""}
 ${r.uncertaintyMs ? "观测服务器与设备的时钟偏差估计为 " + r.clockMs + " ± " + r.uncertaintyMs + " ms，保留原时间。" : ""}</p>
 ${q ? `<p>本次 viewer 重连 ${q.reconnects} 次，最长恢复 ${q.recovered ? seconds(q.recoveryMs) : "—"}，峰值 RTT ${ms(q.rtt)}。现场单个采样窗口最长累计冻结 ${r.maxFreezeMs ? ms(r.maxFreezeMs) : "未记录"}，与实测帧间隔口径不同。</p>` : ""}
 ${marks ? `<details><summary>现场事件 · 相对实验起点</summary><div class="marks">${marks}</div></details>` : ""}
 </div>`;
}

// A point is the change in received frames over one observation interval,
// including stalled intervals. A separate bar track counts injected drops.
function chart(run) {
  const receivers = run.scenario.peers.filter((p) => p.role !== "publisher");
  const windows = run.windows || [];
  if (!windows.length) return "";
  const colors = [
    "#087e79",
    "#4a65c8",
    "#b27406",
    "#8656c8",
    "#ce5572",
    "#218abe",
    "#455054",
  ];
  const duration = Math.max(1, run.end - run.start);
  const x = (t) => Math.round(52 + (848 * t) / duration);
  const series = receivers.map((p) => {
    let prev = 0,
      last = 0;
    const points = windows
      .map((w) => {
        const count = w.clients.find((c) => c.id === p.id)?.frames ?? prev;
        const dt = w.atMs - last;
        const rate = dt >= 300 ? (Math.max(0, count - prev) * 1000) / dt : null;
        prev = count;
        last = w.atMs;
        return { at: w.atMs, rate };
      })
      .filter((d) => d.rate !== null);
    return { id: p.id, points };
  });
  const maxRate =
    Math.ceil(
      Math.max(15, ...series.flatMap((s) => s.points.map((p) => p.rate))) / 5,
    ) * 5;
  const y = (v) => 157 - Math.round((131 * v) / maxRate);
  const drops = windows.map((w) =>
    Object.values(w.traffic.links).reduce((n, c) => n + networkDrops(c), 0),
  );
  const peak = Math.max(1, ...drops);
  const grid = [0, 0.5, 1]
    .map(
      (f) =>
        `<path d="M52 ${y(f * maxRate)}H900"/><text x="40" y="${y(f * maxRate) + 4}" text-anchor="end">${number(f * maxRate)}</text>`,
    )
    .join("");
  const lines = series
    .map(
      ({ id, points }, i) =>
        `<polyline fill="none" stroke="${colors[i]}" stroke-width="2.5" points="${points.map((p) => x(p.at) + "," + y(p.rate)).join(" ")}"/>${points.map((p) => `<circle fill="${colors[i]}" cx="${x(p.at)}" cy="${y(p.rate)}" r="3"><title>${esc(id)} · ${seconds(p.at)} · ${number(p.rate)} fps</title></circle>`).join("")}`,
    )
    .join("");
  const bars = windows
    .map((w, i) => {
      const from = x(i ? windows[i - 1].atMs : 0);
      const h = Math.round((48 * drops[i]) / peak);
      return `<rect fill="#e5a04d" x="${from + 1}" y="${225 - h}" width="${Math.max(1, x(w.atMs) - from - 2)}" height="${h}"><title>${seconds(w.atMs)} · 丢弃 ${drops[i]} 包</title></rect>`;
    })
    .join("");
  const ticks = Array.from(
    { length: 6 },
    (_, i) =>
      `<text x="${x((duration * i) / 5)}" y="249" text-anchor="middle">${number((duration * i) / 5000)}s</text>`,
  ).join("");
  const marks =
    (run.applied || []).length <= 25
      ? (run.applied || [])
          .map(
            (a) =>
              `<line x1="${x(a.appliedMs)}" x2="${x(a.appliedMs)}" y1="20" y2="225" stroke="#9caab9" stroke-dasharray="4 5"/>`,
          )
          .join("")
      : "";
  return panel(
    "视频接收帧率与链路丢弃",
    `<div class="plots"><div class="row">${series.map(({ id }, i) => `<span><svg width="10" height="10" aria-hidden="true"><circle cx="5" cy="5" r="5" fill="${colors[i]}"/></svg> ${esc(id)} fps</span>`).join("")}<span>▥ 丢弃包数 · 单窗最高 ${Math.max(...drops)}</span></div><div class="graphic"><svg viewBox="0 0 946 265" class="chart" role="img" aria-label="各客户端每秒接收帧率和实验链路丢包数"><g class="grid-lines">${grid}<path d="M52 225H900"/></g>${ticks}${marks}${bars}${lines}</svg></div></div>`,
  );
}

function links(run) {
  const totals = {};
  for (const w of run.windows || []) {
    for (const [lane, c] of Object.entries(w.traffic.links)) {
      const sum = (totals[lane] ??= {});
      for (const [key, n] of Object.entries(c)) sum[key] = (sum[key] || 0) + n;
    }
  }
  return panel(
    "链路计数",
    table(
      [
        "链路 / 方向",
        "进入包数",
        "流量",
        "损失模型",
        "隔离丢弃",
        "队列溢出",
        "施加乱序",
        "复制",
      ],
      Object.entries(totals).map(([id, c]) => [
        esc(id),
        number(c.packets),
        size(c.bytes),
        number(c.lost),
        number(c.blocked),
        number(c.overflow),
        number(c.reordered),
        number(c.duplicated),
      ]),
    ),
  );
}
function observations(run) {
  const items = (run.applied || []).map((a) => {
    const c = run.scenario.timeline[a.index];
    return [
      a.appliedMs,
      "施加条件",
      esc(c.peer || c.link),
      effects(c) + (a.rebound ? " · " + a.rebound + " 个端口已切换" : ""),
      number(a.appliedMs - c.atMs) + " ms",
    ];
  });
  for (const e of run.rows || []) {
    if (
      e.at < run.start ||
      e.at > run.end ||
      ![
        "reconnecting",
        "signalReconnecting",
        "reconnected",
        "disconnected",
        "participant_resumed",
        "resume_failed",
        "full_reconnect",
      ].includes(e.kind)
    )
      continue;
    items.push([
      e.at - run.start,
      esc(e.origin),
      esc(e.peer),
      esc(msg(e.kind)) + (e.duration ? " · " + seconds(e.duration) : ""),
      "—",
    ]);
  }
  if (!items.length) return "";
  items.sort((a, b) => a[0] - b[0]);
  return panel(
    "实际事件顺序",
    table(
      ["实验时间", "来源", "对象", "变化 / 事件", "执行偏差"],
      items.map(([t, ...r]) => [seconds(t), ...r]),
    ),
  );
}

export function renderReport(r) {
  const out = $("report");
  if (!r) {
    out.innerHTML = missing("从最近实验中选择一轮，或先运行一个场景。");
    return;
  }
  const p = r.scenario;
  const recv = p.peers
    .filter((c) => c.role !== "publisher")
    .map((c) => r.quality[c.id]);
  const flowing = recv.filter((q) => q.flowingAtEnd).length;
  const gaps = recv.map((q) => q.maxFrameGapMs);
  const warnings = (r.warnings || []).map((x) => esc(x)).join(" · ");
  out.innerHTML = `<div class="hero"><div><div class="kicker">EXPERIMENT · ${esc(r.id)}</div><h1>${esc(title(p.name))}</h1>
 <div class="sub">${date(r.start)} · ${build(r)} · ${esc(r.browser)} · JS ${esc(r.jsVersion)}</div></div>
 <div class="row"><button id="save-run">下载报告</button><button id="load-run" class="primary">载入原场景重测</button></div></div>
 ${warnings ? '<div class="warning">' + warnings + "</div>" : ""}
 <div class="stats panel">${stat("结束时有画面", flowing + " / " + recv.length)}${stat("最长帧间隔", ms(Math.max(...gaps)))}${stat("注入丢弃", number(r.dropped) + " 包")}${stat("执行变化", r.applied.length + " / " + p.timeline.length)}</div>
 ${p.reference ? reference(p.reference, r.quality.viewer) : ""}
 ${chart(r)}
 ${panel(
   "参与者体验",
   table(
     [
       "客户端",
       "末态",
       "视频帧数",
       "最长帧间隔",
       "恢复 / 重连",
       "最长恢复",
       "峰值 RTT",
       "NACK",
       "PLI",
       "SFU 重传",
     ],
     p.peers.map((c) => {
       const q = r.quality[c.id];
       return [
         esc(c.id) + " · " + roles[c.role],
         c.role === "publisher"
           ? "—"
           : pill(q.flowingAtEnd, "有画面", "无画面"),
         c.role === "publisher" ? "—" : number(q.frames),
         gap(q, c.role),
         q.recovered + " / " + q.reconnects,
         q.recovered ? ms(q.recoveryMs) : "—",
         q.samples ? ms(q.rtt) : "—",
         number(q.nacks),
         number(q.pli),
         size(q.rtx),
       ];
     }),
   ),
 )}
 <p class="sub note">视频按客户端所有订阅流合计。最长帧间隔包含实验末尾尚未恢复的时段。NACK 为客户端统计，重传量为实验窗口内 SFU 上报的下行 RTX 字节，两个指标无法直接换算。</p>
 <div class="panel"><div class="panel-head">
  <h2>用实测数据生成新场景</h2>
  <label class="compact push">采样端 <select id="observed-peer">${p.peers.map((c) => `<option ${c.id === "viewer" ? "selected" : ""} value="${esc(c.id)}">${esc(c.id)}</option>`).join("")}</select></label>
  <button id="observed">从观测值拟合</button>
 </div><p class="sub block-note">使用该端的实际测量值估算网络条件。如需保留原来的故障设置，请使用顶部的“载入原场景重测”。</p></div>
 ${observations(r)}${links(r)}
 <p class="sub">场景指纹 ${esc(r.fingerprint)} · 随机种子 ${p.seed}</p>`;
}
export async function renderComparison(run, history) {
  const out = $("compare");
  if (!run) {
    out.innerHTML = missing("请先从最近实验选择一份报告。");
    return;
  }
  const matching = history.filter((h) => h.fingerprint === run.fingerprint);
  if (!matching.length) {
    out.innerHTML = missing("该组实验已超出历史保留范围。");
    return;
  }
  const selected = matching.map((h) => h.id);
  out.innerHTML = `<div class="hero"><div><div class="kicker">REGRESSION · ${esc(run.fingerprint)}</div><h1>${esc(title(run.scenario.name))}</h1><p class="sub">仅对比拓扑、时间线和种子完全一致的实验，按构建和参与者分组。</p></div></div>
 <div id="groups"></div>
 ${panel(
   "选入对比的实验",
   table(
     ["选择", "时间", "构建", "链路丢弃", "报告"],
     matching.map((h) => [
       `<input type="checkbox" aria-label="实验 ${esc(h.id)}" value="${esc(h.id)}" checked>`,
       date(h.start),
       build(h),
       number(h.dropped) + " 包",
       `<button data-run="${esc(h.id)}">查看报告</button>`,
     ]),
   ),
 )}`;
  const target = $("groups");
  let serial = 0;
  async function refresh(ids) {
    const id = ++serial;
    if (!ids.length) {
      target.innerHTML = missing("至少选择一轮实验。");
      return;
    }
    const groups = await api("compare", { ids });
    if (serial !== id) return;
    target.innerHTML =
      panel(
        "回归统计",
        table(
          [
            "客户端",
            "构建",
            "有画面 / 轮数",
            "帧间隔 P50",
            "帧间隔 P95",
            "恢复 / 重连",
            "恢复 P95",
            "平均 NACK",
            "平均重传",
          ],
          groups.map((g) => {
            const receiver =
              run.scenario.peers.find((c) => c.id === g.peer)?.role !==
              "publisher";
            return [
              esc(g.peer),
              build(g),
              receiver ? g.flowing + " / " + g.runs : "— / " + g.runs,
              receiver ? ms(g.gapP50) : "—",
              receiver ? ms(g.gapP95) : "—",
              g.recovered + " / " + g.reconnects,
              g.recovered ? ms(g.recoveryP95) : "—",
              number(g.meanNacks),
              size(Math.round(g.meanRTX)),
            ];
          }),
        ),
      ) +
      '<p class="sub note">分位数取每轮最长事件的最近秩。恢复 P95 仅统计有成功恢复的轮次，请同时查看恢复次数。少量实验只能作为个例参考。</p>';
  }
  out.onchange = () =>
    refresh(
      [...out.querySelectorAll("input:checked")].map((n) => n.value),
    ).catch((e) => (target.textContent = e.message));
  await refresh(selected);
}
