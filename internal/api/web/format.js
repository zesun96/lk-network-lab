import { t as tr, locale, labels, serverMessage } from "./ui/lab.js";
export const $ = (id) => document.getElementById(id);
export const esc = (v) =>
  String(v ?? "").replace(
    /[&<>"']/g,
    (x) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        x
      ],
  );
export const seconds = (v) => Number((v / 1000).toFixed(3)) + " s";
export const number = (v, n = 1) =>
  Number((v || 0).toFixed(n)).toLocaleString(locale());
export const size = (v) =>
  v > 1048576
    ? number(v / 1048576) + " MiB"
    : v > 1024
      ? number(v / 1024) + " KiB"
      : v + " B";
export const date = (ms) =>
  new Date(ms).toLocaleString(locale(), {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
  });
export const roles = labels({
  publisher: "Publisher",
  subscriber: "Subscriber",
  duplex: "Bidirectional",
});
export const actions = labels({
  "full-reconnect": "SDK full reconnect",
  "signal-reconnect": "SDK signaling reconnect",
});
export const titles = labels({
  Baseline: "Baseline",
  "Burst loss and recovery": "Burst loss and recovery",
  "One-way media partition": "One-way media partition",
  "Signaling partition": "Signaling partition",
  "Offline and reconnect": "Offline and reconnect",
  "Shared branch bottleneck": "Shared branch bottleneck",
  "Path change and UDP rebinding": "Path change and UDP rebinding",
  "SDK full reconnect": "SDK full reconnect",
  "Observed network": "Observed network",
  "Observed group": "Observed group",
});
export const title = (name) =>
  Object.hasOwn(titles, name) ? titles[name] : name;
export const events = labels({
  offline: "Offline",
  online: "Back online",
  wifi: "Wi-Fi",
  cellular: "Cellular",
  none: "No network",
  reconnecting: "Reconnecting",
  signalReconnecting: "Reconnecting signaling",
  reconnected: "Reconnected",
  connected: "Connected",
  disconnected: "Disconnected",
  participant_resumed: "Session resumed on SFU",
  resume_start: "Starting resume",
  full_reconnect: "Full reconnect",
  ws_reconnect: "Redialing signaling",
  resume_failed: "Resume failed",
  poor: "Poor quality",
  lost: "Quality lost",
  failed: "Connection failed",
  freeze: "Video freeze",
  background: "Background",
  active: "Foreground",
  inactive: "Inactive",
});
export const msg = (k) => (Object.hasOwn(events, k) ? events[k] : k);
export const profile = (p) => {
  if (p?.blocked) return tr("Isolated");
  const parts = [];
  if (p?.opportunities)
    parts.push(
      tr("Send opportunities {count}", {
        count: p.opportunities.timesMs.length,
      }) +
        (p.opportunities.periodMs
          ? tr(" · Period ") + p.opportunities.periodMs + " ms"
          : tr(" · Once")),
    );
  for (const [key, label, unit] of [
    ["delayMs", tr("Delay"), " ms"],
    ["jitterMs", tr("Jitter"), " ms"],
    ["lossPct", tr("Loss"), "%"],
    ["burstPackets", tr("Burst loss"), tr(" packets")],
    ["kbps", tr("Rate limit"), " kbps"],
    ["queueMs", tr("Queue"), " ms"],
    ["reorderPct", tr("Reordering"), "%"],
    ["duplicatePct", tr("Duplication"), "%"],
  ]) {
    if (p?.[key]) parts.push(label + " " + p[key] + unit);
  }
  return parts.join(" · ") || tr("Clear");
};
export function download(name, data) {
  const url = URL.createObjectURL(
    new Blob([JSON.stringify(data, null, 2)], { type: "application/json" }),
  );
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1500);
}
export async function api(path, data, signal) {
  const response = await fetch(
    "api/" + path,
    data === undefined
      ? { cache: "no-store" }
      : {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-Lab": "1" },
          body: JSON.stringify(data),
          signal,
        },
  );
  const body = await response.json().catch(() => null);
  if (!response.ok || !body)
    throw Error(
      body?.error
        ? serverMessage(body.error)
        : tr("Lab unavailable · HTTP ") + response.status,
    );
  return body;
}
export function notify(error) {
  $("notice").hidden = !error;
  $("notice").textContent = error?.message || String(error || "");
}
export const guard =
  (fn) =>
  async (...args) => {
    try {
      notify();
      await fn(...args);
    } catch (e) {
      notify(e);
    }
  };
