import { $, esc, seconds, roles, actions, profile } from "./format.js";

// Keep the source of each direction separate. Changing the uplink can leave
// the downlink from an earlier step in effect, including an explicit reset.
export function networkAt(plan, at, beforeStep = plan.timeline.length) {
  const nodes = new Map(
    [...plan.peers, ...plan.links].map((n) => [n.id, { ...n, appliedBy: {} }]),
  );
  for (const [index, change] of plan.timeline.entries()) {
    if (change.atMs > at || (change.atMs === at && index >= beforeStep)) break;
    if (index === beforeStep) continue;
    const target = nodes.get(change.link || change.peer);
    for (const key of ["path", "up", "down", "signalBlocked"]) {
      if (change[key] === undefined) continue;
      target[key] = change[key];
      target.appliedBy[key] = index;
    }
  }
  return nodes;
}

function severity(node) {
  if (
    node.signalBlocked ||
    node.up?.blocked ||
    node.down?.blocked ||
    node.up?.lossPct === 100 ||
    node.down?.lossPct === 100
  )
    return "off";
  if ([node.up, node.down].some((p) => p && Object.values(p).some(Boolean)))
    return "weak";
  return "";
}

// Arrange hops in columns. An alternate path can contain the same link at
// different depths. Each shared link is still drawn once, with all its edges.
function layout(plan, nodes) {
  const depth = new Map(),
    paths = new Map(),
    edges = new Map();
  let last = 1;
  for (const p of plan.peers) {
    const path = nodes.get(p.id).path;
    let prev = p.id;
    for (const [i, id] of path.entries()) {
      depth.set(id, Math.max(i + 1, depth.get(id) || 0));
      last = Math.max(last, i + 1);
      if (!paths.has(id)) paths.set(id, []);
      paths.get(id).push(p.id);
      edges.set(prev + "/" + id, [prev, id]);
      prev = id;
    }
    edges.set(prev + "/sfu", [prev, "sfu"]);
  }
  const columns = Array.from({ length: last + 2 }, () => []);
  columns[0] = plan.peers.map((p) => p.id);
  for (const l of plan.links) {
    if (depth.has(l.id)) columns[depth.get(l.id)].push(l.id);
  }
  columns[last + 1] = ["sfu"];
  const order = (id) =>
    paths.get(id).reduce((sum, p) => sum + columns[0].indexOf(p), 0) /
    paths.get(id).length;
  for (let i = 1; i <= last; i++)
    columns[i].sort((a, b) => order(a) - order(b));
  const lanes = Math.max(...columns.map((c) => c.length));
  const vertical = matchMedia("(max-width: 660px)").matches;
  const width = vertical ? lanes * 168 : Math.max(740, columns.length * 198);
  const height = vertical
    ? columns.length * 106
    : Math.max(226, Math.max(...columns.map((c) => c.length)) * 93 + 42);
  const pos = new Map();
  for (const [col, ids] of columns.entries()) {
    for (const [i, id] of ids.entries()) {
      pos.set(
        id,
        vertical
          ? {
              x: ((i + 0.5) * width) / ids.length,
              y: ((col + 0.5) * height) / columns.length,
            }
          : {
              x: 104 + (col * (width - 208)) / (columns.length - 1),
              y: 17 + ((i + 0.5) * (height - 34)) / ids.length,
            },
      );
    }
  }
  return { pos, width, height, vertical, lanes, edges: [...edges.values()] };
}

function tag(n) {
  if (n.role) return roles[n.role] + "端";
  const p = [];
  if (n.signalBlocked) p.push("信令断开");
  for (const d of ["up", "down"]) {
    const dir = d === "up" ? "↑" : "↓",
      v = n[d] || {};
    const text = v.blocked
      ? "隔离"
      : v.lossPct
        ? v.lossPct + "%"
        : v.kbps
          ? v.kbps + "k"
          : v.delayMs
            ? v.delayMs + "ms"
            : v.jitterMs
              ? "±" + v.jitterMs + "ms"
              : v.reorderPct
                ? "乱序"
                : v.duplicatePct
                  ? "重复"
                  : "";
    if (text) p.push(dir + text);
  }
  return p.join(" ") || "双向畅通";
}

export function diagram(plan, at) {
  const nodes = networkAt(plan, at);
  const { pos, width, height, vertical, lanes, edges } = layout(plan, nodes);
  const strokes = edges
    .map(([a, b]) => {
      const s = pos.get(a),
        e = pos.get(b);
      const style = severity(nodes.get(a)) || severity(nodes.get(b) || {});
      if (vertical) {
        const mid = (s.y + e.y) / 2;
        const dir = s.y < e.y ? 1 : -1;
        return `<path class="edge ${style}" d="M${s.x} ${s.y + dir * 30} C${s.x} ${mid},${e.x} ${mid},${e.x} ${e.y - dir * 30}"/>`;
      }
      const mid = (s.x + e.x) / 2;
      if (s.x === e.x)
        return `<path class="edge ${style}" d="M${s.x + 73} ${s.y} Q${s.x + 131} ${(s.y + e.y) / 2} ${e.x + 73} ${e.y}"/>`;
      const dir = s.x < e.x ? 1 : -1;
      return `<path class="edge ${style}" d="M${s.x + dir * 72} ${s.y} C${mid} ${s.y},${mid} ${e.y},${e.x - dir * 72} ${e.y}"/>`;
    })
    .join("");
  const shapes = [...pos]
    .map(([id, { x, y }]) => {
      const n = nodes.get(id);
      const label = id === "sfu" ? "LiveKit SFU" : id;
      const sub = n ? tag(n) : "独立测试房间";
      const desc = !n
        ? label
        : n.role
          ? id + " → " + n.path.join(" → ") + " → SFU"
          : id +
            " · 上行 " +
            profile(n.up) +
            " · 下行 " +
            profile(n.down) +
            (n.signalBlocked ? " · 信令隔离" : "");
      const cls = !n ? "sfu" : n.role ? "client" : "link " + severity(n);
      const attr = n
        ? `data-node="${esc(id)}" tabindex="0" role="button" aria-label="编辑 ${esc(id)}"`
        : "";
      const shared =
        plan.peers.filter((p) => nodes.get(p.id).path.includes(id)).length > 1;
      return `<g transform="translate(${x},${y})" class="node ${cls}" ${attr}>
   <title>${esc(desc)}</title>
   <rect x="-73" y="-30" width="146" height="60" rx="11"/>
   <circle cx="-55" cy="-8" r="4"/>
   <text x="-43" y="-3" class="label">${esc(label.length > 13 ? label.slice(0, 12) + "…" : label)}</text>
   <text x="-54" y="16" class="caption">${esc(sub.slice(0, 20))}</text>
   ${shared ? '<text x="47" y="-18" class="shared">共享</text>' : ""}
  </g>`;
    })
    .join("");
  const standby = plan.links
    .filter((l) => !pos.has(l.id))
    .map((l) => `<button data-node="${esc(l.id)}">${esc(l.id)}</button>`)
    .join("");
  return `<div class="graphic"><svg class="network ${vertical ? (lanes <= 2 ? "compact-map" : "large-map") : ""}" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" aria-label="客户端到 LiveKit 的网络拓扑">${strokes}${shapes}</svg></div>${standby ? '<div class="row standby">备用链路 ' + standby + "</div>" : ""}`;
}
export function effects(c) {
  const parts = [];
  if (c.link) {
    if (c.up) parts.push("↑ " + profile(c.up));
    if (c.down) parts.push("↓ " + profile(c.down));
    if (c.signalBlocked !== undefined)
      parts.push(c.signalBlocked ? "信令隔离" : "信令恢复");
  } else {
    if (c.path) parts.push("路径 → " + c.path.join(" → "));
    if (c.rebind) parts.push("更换 UDP 端口");
    if (c.action) parts.push(actions[c.action]);
  }
  return parts.map((x) => `<div>${esc(x)}</div>`).join("");
}
export function preview(plan, t) {
  $("map").innerHTML = diagram(plan, t);
  $("time").textContent = seconds(t);
  $("seek").value = String(t);
  const selected = plan.timeline.findLastIndex((c) => c.atMs <= t);
  for (const row of $("timeline").querySelectorAll("[data-index]")) {
    row.classList.toggle("selected", Number(row.dataset.index) === selected);
  }
}
export function timeline(plan) {
  $("dimensions").textContent =
    plan.peers.length + " 客户端 · " + plan.links.length + " 链路";
  $("steps").textContent = plan.timeline.length + " 次变化";
  $("seek").max = String(plan.durationMs);
  $("duration").textContent = seconds(plan.durationMs);
  $("timeline").innerHTML = plan.timeline.length
    ? `<div class="scroll"><table><thead><tr><th>相对时间</th><th>对象</th><th>变更内容</th><th></th></tr></thead>
 <tbody>${plan.timeline.map((c, i) => `<tr data-index="${i}"><td><button class="text" data-at="${c.atMs}">${seconds(c.atMs)}</button></td><td><code>${esc(c.link || c.peer)}</code></td><td>${effects(c)}</td><td><button data-step="${i}">编辑</button></td></tr>`).join("")}</tbody></table></div>`
    : '<p class="empty">保持初始链路参数。添加变化可以在实验中隔离网络或切换路径。</p>';
}
