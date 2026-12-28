import { t } from "./ui/lab.js";
import { esc } from "./format.js";

export const kinds = {
  client: "Client device",
  ap: "Access point",
  router: "Router",
  switch: "Switch",
  gateway: "Gateway",
  sfu: "QA SFU",
};
export const scopes = {
  monitor: "Monitor only",
  clients: "Registered clients",
  all: "Entire link",
};
export const modes = {
  vlan: "VLAN switch",
  direct: "Direct cabling",
  routers: "Separate routers",
  roam: "Wi-Fi roaming",
};
// Templates are editable drafts. No preset grants traffic control rights.
export const templates = {
  bridge: [
    "Two APs on a Linux bridge",
    "Three NICs. Connect one uplink and two isolated AP ports. Supports temporary VLAN changes.",
  ],
  vlan: [
    "Two APs and a managed switch",
    "Two NICs. Preconfigure the switch with a trunk and access VLANs 110 and 120.",
  ],
  direct: [
    "Two directly connected APs",
    "Three NICs. Use a different untagged test interface and subnet for each AP.",
  ],
  routers: [
    "Two NAT routers",
    "Connect each WAN to a separate test interface. Control the router address seen by the gateway.",
  ],
  roam: [
    "Shared Wi-Fi network",
    "Two APs with one SSID and VLAN. Both APs share a single traffic control point.",
  ],
  blank: ["Empty inventory", "Start without devices or connections."],
};
export function template(key) {
  const network = { devices: [], connections: [] };
  const add = (id, kind, name, ssid) =>
    network.devices.push({ id, kind, name, ssid });
  const wire = (from, to, port, rule) =>
    network.connections.push({ from, to, port, ...rule });
  const rule = (link, vlan) => ({
    link,
    vlan,
    scope: "monitor",
    maxSeconds: 60,
  });
  if (key === "blank") return { mode: "vlan", network };
  const routers = key === "routers",
    separate = key === "direct" || routers,
    shared = key === "roam";
  add("gateway", "gateway", "QA gateway");
  add("sfu", "sfu", "QA SFU");
  network.connections.push({ from: "gateway", to: "sfu", outlet: "WAN" });
  if (!separate) {
    add("switch", "switch", key === "bridge" ? "Linux bridge" : "Lab switch");
    wire("switch", "gateway", "", shared ? rule("a", 110) : null);
  }
  for (const [index, letter] of ["A", "B"].entries()) {
    const kind = routers ? "router" : "ap",
      id = kind + "-" + (index + 1);
    add(
      id,
      kind,
      (routers ? "Router " : "AP ") + letter,
      shared ? "QA-Roam" : "QA-" + letter,
    );
    wire(
      id,
      separate ? "gateway" : "switch",
      "P" + (index + 1),
      shared
        ? null
        : rule(letter.toLowerCase(), separate ? 0 : 110 + index * 10),
    );
  }
  return { mode: key === "bridge" ? "vlan" : key, network };
}

export const choices = {
  client: ["ap", "router", "switch", "gateway"],
  ap: ["router", "switch", "gateway"],
  router: ["switch", "gateway"],
  switch: ["switch", "gateway"],
  gateway: ["sfu"],
  sfu: [],
};
export const vlan = (v) => (v ? "VLAN " + v : t("Untagged"));
export function route(network, id) {
  const byID = new Map(network.devices.map((d) => [d.id, d]));
  const cables = new Map(network.connections.map((c) => [c.from, c]));
  const devices = [];
  let binding = null;
  // Unsaved designs are edited locally. Keep this bounded even when
  // inspecting an imported draft before it has passed server validation.
  const seen = new Set();
  while (byID.has(id) && !seen.has(id)) {
    seen.add(id);
    devices.push(byID.get(id));
    const cable = cables.get(id);
    if (cable?.link) binding = cable;
    id = cable?.to;
  }
  return { devices, binding, ready: devices.at(-1)?.kind === "sfu" };
}

export function linkInfo(network, id) {
  const edge = network.connections.find((c) => c.link === id);
  if (!edge) return null;
  const downstream = new Map();
  for (const cable of network.connections) {
    if (!downstream.has(cable.to)) downstream.set(cable.to, []);
    downstream.get(cable.to).push(cable.from);
  }
  const attached = new Set([edge.from]);
  for (const key of attached)
    for (const child of downstream.get(key) || []) attached.add(child);
  const clients = network.devices.filter(
    (d) => d.kind === "client" && attached.has(d.id),
  );
  return { ...route(network, edge.from), clients };
}

const drawings = {
  ap: '<path d="M3 9q9-9 18 0M6 12q6-6 12 0m-9 3q3-3 6 0"/><circle cx="12" cy="18" r="1"/>',
  client:
    '<rect x="6" y="2" width="12" height="20" rx="2.5"/><path d="M10 18.8h4"/>',
  router:
    '<rect x="2" y="12" width="20" height="8" rx="2"/><path d="M5 12V4m14 8V4M6 16h.1m3.9 0h.1M14 16h4"/>',
  switch:
    '<rect x="2" y="8" width="20" height="9" rx="2"/><path d="M6 12v1m4-1v1m4-1v1m4-1v1M6 4h12M6 21h12"/>',
  gateway:
    '<rect x="4" y="2" width="16" height="20" rx="3"/><path d="M8 8h8l-3-3m3 11H8l3 3"/>',
  sfu: '<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><path d="M7 6.5h.1m4 0h5M7 17.5h.1m4 0h5"/>',
};
export const icon = (kind) =>
  `<svg viewBox="0 0 24 24" aria-hidden="true">${drawings[kind]}</svg>`;
const box = { w: 176, h: 90, pad: 26, dx: 224, dy: 122 };

function positions(n) {
  const children = new Map(n.devices.map((d) => [d.id, []]));
  const roots = new Set(children.keys());
  for (const c of n.connections) {
    children.get(c.to).push(c.from);
    roots.delete(c.from);
  }
  const coords = new Map();
  let next = 0,
    levels = 0;
  const visit = (id, depth) => {
    levels = Math.max(levels, depth);
    const below = children.get(id).map((child) => visit(child, depth + 1));
    const row = below.length ? (below[0] + below.at(-1)) / 2 : next++;
    coords.set(id, { row, depth });
    return row;
  };
  const types = new Map(n.devices.map((d) => [d.id, d.kind]));
  [...roots]
    .sort(
      (a, b) => Number(types.get(b) === "sfu") - Number(types.get(a) === "sfu"),
    )
    .forEach((id) => visit(id, 0));
  const xy = new Map();
  for (const d of n.devices) {
    const p = coords.get(d.id);
    xy.set(
      d.id,
      d.position || {
        x: box.pad + (levels - p.depth) * box.dx,
        y: box.pad + Math.round(p.row * box.dy),
      },
    );
  }
  return xy;
}

function short(value, limit) {
  let width = 0,
    out = "";
  for (const letter of String(value)) {
    width += letter.codePointAt(0) > 255 ? 1.9 : 1;
    if (width > limit) return esc(out) + "…";
    out += letter;
  }
  return esc(out);
}

export class Diagram {
  constructor({ select, place, wire }) {
    const get = (id) => document.getElementById(id);
    this.svg = get("diagram");
    this.viewport = get("viewport");
    this.nodes = get("nodes");
    this.cables = get("cables");
    this.select = select;
    this.zoom = 1;
    this.auto = true;
    this.network = null;
    const pointer = (e) =>
      new DOMPoint(e.clientX, e.clientY).matrixTransform(
        this.svg.getScreenCTM().inverse(),
      );
    this.svg.addEventListener("pointerdown", (e) => {
      const g = e.target.closest("[data-node]");
      if (!g || e.button !== 0 || !e.isPrimary) return;
      const id = g.dataset.node;
      this.drag = { id, point: pointer(e), before: this.xy.get(id), g };
      this.svg.setPointerCapture(e.pointerId);
    });
    this.svg.addEventListener("pointermove", (e) => {
      const d = this.drag;
      if (!d || !this.svg.hasPointerCapture(e.pointerId)) return;
      const p = pointer(e),
        dx = p.x - d.point.x,
        dy = p.y - d.point.y;
      if (!d.moved && Math.hypot(dx, dy) < 5) return;
      d.moved = true;
      const snap = (v) => Math.max(8, Math.min(150000, Math.round(v / 4) * 4));
      const pos = { x: snap(d.before.x + dx), y: snap(d.before.y + dy) };
      this.xy.set(d.id, pos);
      d.g.setAttribute("transform", `translate(${pos.x} ${pos.y})`);
      this.drawCables();
    });
    this.svg.addEventListener("pointerup", (e) => {
      const d = this.drag;
      if (!d || !this.svg.hasPointerCapture(e.pointerId)) return;
      this.drag = null;
      this.svg.releasePointerCapture(e.pointerId);
      if (d.moved) place(d.id, this.xy.get(d.id));
      else select(d.id);
    });
    this.svg.addEventListener("lostpointercapture", () => {
      if (this.drag) {
        this.drag = null;
        this.render(this.network, this.selected, this.states);
      }
    });
    this.svg.addEventListener("keydown", (e) => {
      if ((e.key === "Enter" || e.key === " ") && e.target.dataset.node) {
        e.preventDefault();
        select(e.target.dataset.node);
      }
    });
    this.cables.addEventListener("click", (e) => {
      const id = e.target.closest("[data-cable]")?.dataset.cable;
      if (id) wire(id);
    });
    new ResizeObserver(() => {
      if (this.auto && !this.drag) this.resize();
    }).observe(this.viewport);
  }
  resize() {
    if (!this.network) return;
    if (this.auto) {
      this.zoom = Math.min(
        1.15,
        Math.max(0.68, (this.viewport.clientWidth - 6) / this.width),
      );
    }
    this.svg.setAttribute("width", Math.round(this.width * this.zoom));
    this.svg.setAttribute("height", Math.round(this.height * this.zoom));
  }
  scale(factor) {
    this.auto = !factor;
    if (factor) this.zoom = Math.min(1.8, Math.max(0.4, this.zoom * factor));
    this.resize();
    if (!factor) {
      this.viewport.scrollTo(0, 0);
    }
  }
  focus(id) {
    const node = this.nodes.querySelector(`[data-node="${id}"]`);
    if (node) node.scrollIntoView({ block: "nearest", inline: "nearest" });
  }
  drawCables() {
    this.cables.innerHTML = this.network.connections
      .map((c) => {
        const a = this.xy.get(c.from),
          b = this.xy.get(c.to);
        const reverse = b.x < a.x;
        const x1 = a.x + (reverse ? 0 : box.w),
          x2 = b.x + (reverse ? box.w : 0);
        const y1 = a.y + box.h / 2,
          y2 = b.y + box.h / 2;
        const mid = (x1 + x2) / 2;
        const d = `M${x1},${y1} C${mid},${y1} ${mid},${y2} ${x2},${y2}`;
        const cls =
          (this.highlight.has(c.from) ? " on" : "") +
          (this.byID.get(c.from).kind === "client" && !c.port ? " wifi" : "");
        const title = esc(
          [
            this.byID.get(c.from).name,
            c.outlet,
            "→",
            this.byID.get(c.to).name,
            c.port,
            c.link && vlan(c.vlan),
          ]
            .filter(Boolean)
            .join(" "),
        );
        return `<g data-cable="${c.from}"><title>${title}</title><path class="wire${cls}" d="${d}"/><path class="wire-hit" d="${d}"/><circle cx="${x1}" cy="${y1}" r="3.5"/><circle cx="${x2}" cy="${y2}" r="3.5"/></g>`;
      })
      .join("");
  }
  render(network, selected, states) {
    this.network = network;
    this.byID = new Map(network.devices.map((d) => [d.id, d]));
    this.selected = selected;
    this.states = states;
    this.xy = positions(network);
    this.highlight = new Set(route(network, selected).devices.map((d) => d.id));
    const pts = [...this.xy.values()];
    this.width = Math.max(0, ...pts.map((p) => p.x)) + box.w + box.pad;
    this.height = Math.max(0, ...pts.map((p) => p.y)) + box.h + box.pad;
    this.svg.setAttribute("viewBox", `0 0 ${this.width} ${this.height}`);
    this.resize();
    this.drawCables();
    const focus = document.activeElement?.dataset.node;
    const parents = new Map(network.connections.map((c) => [c.from, c]));
    this.nodes.innerHTML =
      network.devices
        .map((d) => {
          const p = this.xy.get(d.id),
            edge = parents.get(d.id);
          const info = edge?.link
            ? [edge.port, vlan(edge.vlan), edge.link]
                .filter(Boolean)
                .join(" · ")
            : d.ip ||
              d.model ||
              (edge
                ? edge.outlet || t("Connected cable")
                : d.kind === "sfu"
                  ? t("Media endpoint")
                  : t("No upstream"));
          const tooltip = esc(
            [d.name, d.id, d.ssid, d.ip, info, states.get(d.id).text]
              .filter(Boolean)
              .join(" · "),
          );
          return `<g class="${d.kind}" transform="translate(${p.x} ${p.y})" tabindex="0" role="button" aria-label="${tooltip}" aria-pressed="${selected === d.id}" data-node="${d.id}">
        <title>${tooltip}</title>
        <rect class="card" x="0" y="0" width="${box.w}" height="${box.h}" rx="11"/>
        <rect class="back" x="12" y="12" width="31" height="31" rx="8"/>
        <g transform="translate(17 17) scale(.87)" class="icon">${drawings[d.kind]}</g>
        <circle class="dot-${states.get(d.id).color}" cx="160" cy="16" r="4.3"/>
        <text class="name" x="51" y="26">${short(d.name, 13)}</text>
        <text class="small" x="51" y="43">${short(d.ssid || t(kinds[d.kind]), 17)}</text>
        <path d="M12 54 H164" stroke="#9eb7bf" opacity=".38"/>
        <text class="info" x="12" y="76">${short(info, 23)}</text>
      </g>`;
        })
        .join("") ||
      `<text class="small" x="20" y="72">${t("Add your first device")}</text>`;
    if (focus)
      this.nodes
        .querySelector(`[data-node="${focus}"]`)
        ?.focus({ preventScroll: true });
  }
}
