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
  Number((v || 0).toFixed(n)).toLocaleString("zh-CN");
export const size = (v) =>
  v > 1048576
    ? number(v / 1048576) + " MiB"
    : v > 1024
      ? number(v / 1024) + " KiB"
      : v + " B";
export const date = (ms) =>
  new Date(ms).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
export const roles = { publisher: "发布", subscriber: "订阅", duplex: "双向" };
export const actions = {
  "full-reconnect": "SDK 完整重连",
  "signal-reconnect": "SDK 信令重连",
};
export const titles = {
  Baseline: "干净链路",
  "Burst loss and recovery": "突发丢包与恢复",
  "One-way media partition": "下行媒体隔离",
  "Signaling partition": "信令隔离",
  "Offline and reconnect": "断网与重连",
  "Shared branch bottleneck": "共享出口拥塞",
  "Path change and UDP rebinding": "切换网络与端口",
  "SDK full reconnect": "SDK 完整重连",
  "Observed network": "现场网络回放",
};
export const title = (name) =>
  Object.hasOwn(titles, name) ? titles[name] : name;
export const events = {
  offline: "离线",
  online: "上线",
  wifi: "Wi-Fi",
  cellular: "蜂窝",
  none: "无网络",
  reconnecting: "正在重连",
  signalReconnecting: "信令重连",
  reconnected: "重连成功",
  connected: "建立连接",
  disconnected: "断开连接",
  participant_resumed: "服务端恢复",
  resume_start: "开始恢复",
  full_reconnect: "完整重连",
  ws_reconnect: "信令重拨",
  resume_failed: "恢复失败",
  poor: "质量差",
  lost: "质量丢失",
  failed: "连接失败",
  freeze: "画面冻结",
  background: "后台",
  active: "前台",
  inactive: "非活动",
};
export const msg = (k) => (Object.hasOwn(events, k) ? events[k] : k);
export const profile = (p) => {
  if (p?.blocked) return "隔离";
  const parts = [];
  if (p?.opportunities)
    parts.push(
      p.opportunities.timesMs.length +
        " 个发送机会" +
        (p.opportunities.periodMs
          ? " · 周期 " + p.opportunities.periodMs + " ms"
          : " · 单次"),
    );
  for (const [key, label, unit] of [
    ["delayMs", "延迟", " ms"],
    ["jitterMs", "抖动", " ms"],
    ["lossPct", "丢包", "%"],
    ["burstPackets", "连丢", " 包"],
    ["kbps", "限速", " kbps"],
    ["queueMs", "队列", " ms"],
    ["reorderPct", "乱序", "%"],
    ["duplicatePct", "重复", "%"],
  ]) {
    if (p?.[key]) parts.push(label + " " + p[key] + unit);
  }
  return parts.join(" · ") || "畅通";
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
export async function api(path, data) {
  const response = await fetch(
    "api/" + path,
    data === undefined
      ? { cache: "no-store" }
      : {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-Lab": "1" },
          body: JSON.stringify(data),
        },
  );
  const body = await response.json().catch(() => null);
  if (!response.ok || !body)
    throw Error(body?.error || "实验服务不可用 · HTTP " + response.status);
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
