import { $, esc, roles, actions, api } from "./format.js";

const limits = [
  ["delayMs", "延迟 ms", 3000],
  ["jitterMs", "抖动 ms", 1000],
  ["lossPct", "丢包 %", 100],
  ["burstPackets", "连丢包数", 200],
  ["kbps", "带宽 kbps", 1000000],
  ["queueMs", "队列 ms", 3000],
  ["reorderPct", "乱序 %", 100],
  ["duplicatePct", "重复 %", 50],
];
const input = (label, name, value, attrs = "") =>
  `<label>${label}<input name="${name}" value="${esc(value)}" ${attrs}></label>`;
const checkbox = (label, name, value) =>
  `<label class="check"><input type="checkbox" name="${name}" ${value ? "checked" : ""}> ${label}</label>`;
const select = (label, name, value, items) =>
  `<label>${label}<select name="${name}">${Object.entries(items)
    .map(
      ([key, text]) =>
        `<option value="${esc(key)}" ${key === value ? "selected" : ""}>${esc(text)}</option>`,
    )
    .join("")}</select></label>`;
const numeric = (min, max, step = 1) =>
  `type="number" required min="${min}" max="${max}" step="${step}"`;

function direction(dir, name, p, initial) {
  const active = initial || !!p;
  const keys = limits
    .map(([key, label, max]) =>
      input(
        label,
        dir + key,
        p?.[key] || 0,
        numeric(0, max, key.endsWith("Pct") ? "any" : 1),
      ),
    )
    .join("");
  return `<fieldset><legend>${initial ? name : checkbox("更新" + name, dir, active)}</legend>
 <div id="group-${dir}" ${active ? "" : "hidden"}><div class="grid four">${keys}</div>${checkbox("隔离这一路媒体", dir + "blocked", p?.blocked)}
 <details><summary>发送机会轨迹</summary>
 <p class="sub">每行一个毫秒时间戳，每次可发送 1500 字节。使用轨迹时请将带宽填 0，队列时延仍生效。清空可移除轨迹。</p>
 ${input("重复周期 ms，0 表示只播放一次", dir + "period", p?.opportunities?.periodMs || 0, numeric(0, 300000))}
 <label>发送时间（毫秒）<textarea name="${dir}slots" spellcheck="false" rows="4">${esc(p?.opportunities?.timesMs?.join("\n") || "")}</textarea></label>
 </details></div></fieldset>`;
}
function parseProfile(form, d) {
  const p = {};
  for (const [k] of limits) {
    const n = Number(form.get(d + k));
    if (n) p[k] = n;
  }
  if (form.has(d + "blocked")) p.blocked = true;
  const slots = form.get(d + "slots")?.trim();
  if (slots) {
    if (p.kbps) throw Error("发送机会轨迹与固定带宽只能选择一种");
    const timesMs = slots.split(/\s+/).map(Number);
    if (
      timesMs.length > 240000 ||
      timesMs.some(
        (x, i) =>
          !Number.isSafeInteger(x) ||
          x < 0 ||
          x > 300000 ||
          (i > 0 && x < timesMs[i - 1]),
      )
    )
      throw Error("请填写递增的毫秒时间戳");
    p.opportunities = { timesMs, periodMs: +form.get(d + "period") };
  }
  return p;
}
const pairs = (list) => Object.fromEntries(list.map((x) => [x.id, x.id]));
function route(plan) {
  return `<div class="route"><strong>客户端 → SFU 路径</strong><div id="path" class="row"></div>
 <div class="row">${plan.links.map((l) => `<button type="button" data-hop="${esc(l.id)}">＋ ${esc(l.id)}</button>`).join("")}</div>
 <p class="sub">按经过顺序添加。点击已选链路可移除，再次添加可调整顺序。</p></div>`;
}
function rename(p, old, id) {
  if (old === id) return;
  for (const c of [...p.peers, ...p.timeline]) {
    if (c.link === old) c.link = id;
    if (c.peer === old) c.peer = id;
    if (c.path) c.path = c.path.map((k) => (k === old ? id : k));
  }
}
function showError(e) {
  $("form-error").hidden = false;
  $("form-error").textContent = e.message || "无法保存";
}
export function editor(source, kind, index, onSave) {
  let plan = structuredClone(source);
  const isStep = kind === "linkStep" || kind === "peerStep";
  const isLink = kind === "link" || kind === "linkStep";
  const isPeer = kind === "peer" || kind === "peerStep";
  const list = isStep ? plan.timeline : isLink ? plan.links : plan.peers;
  const existing = index !== undefined;
  const item = existing ? list[index] : {};
  let path = [...(item.path || [])];
  const names = {
    link: "链路",
    peer: "客户端",
    linkStep: "链路变化",
    peerStep: "切换路径 / 重连",
    settings: "场景设置",
    json: "编辑场景 JSON",
  };
  const heading = names[kind];
  $("dialog-title").textContent =
    (isPeer || isLink ? (existing ? "编辑" : "新增") : "") + heading;
  $("form-error").hidden = true;
  $("delete").hidden = !existing;
  $("delete").textContent = "删除";
  let fields = "";
  if (kind === "json")
    fields = `<label>版本 1 · 保存时校验客户端、路径和时间顺序<textarea name="json" spellcheck="false" rows="18" required>${esc(JSON.stringify(plan, null, 2))}</textarea></label>`;
  if (kind === "settings")
    fields =
      input("场景名称", "name", plan.name, "required maxlength=100") +
      '<div class="grid">' +
      input("实验时长 ms", "duration", plan.durationMs, numeric(3000, 300000)) +
      input(
        "随机种子",
        "seed",
        plan.seed,
        numeric(0, Number.MAX_SAFE_INTEGER),
      ) +
      "</div>";
  if (isPeer || isLink) {
    if (isStep) {
      const chosen = isLink
        ? item.link || plan.links.at(-1).id
        : item.peer || plan.peers.at(-1).id;
      const time = Number($("seek").value);
      fields +=
        '<div class="grid">' +
        input(
          "发生时间 ms",
          "at",
          item.atMs ?? Math.min(time || 4000, plan.durationMs - 1),
          numeric(0, plan.durationMs - 1),
        ) +
        select(
          isLink ? "作用链路" : "目标客户端",
          "id",
          chosen,
          pairs(isLink ? plan.links : plan.peers),
        ) +
        "</div>";
    } else {
      fields += input(
        "标识 · 小写字母开头，可用数字、下划线和短横线",
        "id",
        item.id || "",
        'required pattern="[a-z][a-z0-9_\\-]{0,31}" maxlength="32"',
      );
    }
    if (isLink) {
      fields +=
        direction("up", "上行", item.up, !isStep) +
        direction(
          "down",
          "下行",
          item.down || (!existing ? {} : undefined),
          !isStep,
        );
      fields += select(
        "信令状态",
        "signal",
        item.signalBlocked === undefined
          ? isStep
            ? ""
            : "allow"
          : item.signalBlocked
            ? "block"
            : "allow",
        isStep
          ? { "": "保持不变", allow: "恢复信令", block: "隔离信令" }
          : { allow: "正常", block: "隔离" },
      );
      fields +=
        '<p class="sub">每次更新会替换所选方向的所有参数。填 0 关闭对应效果，带宽为 0 时不限速，启用限速时队列填 0 使用 250 ms。上行和下行共用路径，分别排队。</p>';
    } else {
      if (!isStep)
        fields += select("角色", "role", item.role || "subscriber", roles);
      else
        fields +=
          select("额外 SDK 操作", "action", item.action || "", {
            "": "无",
            ...actions,
          }) + checkbox("更换 SFU 所见的 UDP 源端口", "rebind", item.rebind);
      fields += route(plan);
      if (isStep)
        fields +=
          '<p class="sub">不选链路则保留当前路径。显式 SDK 操作会主动要求 SDK 重连。</p>';
    }
  }
  $("fields").innerHTML = fields;
  for (const d of ["up", "down"]) {
    const enabled = $("form").elements.namedItem(d);
    if (enabled)
      enabled.onchange = () => ($("group-" + d).hidden = !enabled.checked);
  }
  function renderPath() {
    $("path").innerHTML =
      path
        .map(
          (k, i) =>
            `<button type="button" data-remove="${i}">${i + 1} · ${esc(k)} ×</button>`,
        )
        .join(" → ") || (isStep ? "保留当前路径" : "请选择经过的链路");
    for (const b of $("fields").querySelectorAll("[data-hop]"))
      b.disabled = path.includes(b.dataset.hop) || path.length >= 8;
  }
  if (isPeer) renderPath();
  $("fields").onclick = (e) => {
    const b = e.target.closest("button");
    if (b?.dataset.hop) {
      path.push(b.dataset.hop);
      renderPath();
    }
    if (b?.dataset.remove !== undefined) {
      path.splice(+b.dataset.remove, 1);
      renderPath();
    }
  };
  async function apply(deleting) {
    $("save").disabled = $("delete").disabled = true;
    try {
      const form = new FormData($("form"));
      const draft = structuredClone(plan);
      let focus = 0;
      if (kind === "settings") {
        draft.name = form.get("name").trim();
        draft.durationMs = +form.get("duration");
        draft.seed = +form.get("seed");
      } else if (kind === "json") {
        const parsed = JSON.parse(form.get("json"));
        if (!parsed || parsed.version !== 1) throw Error("请提供版本 1 的场景");
        const checked = await api("validate", parsed);
        onSave(checked, 0);
        $("dialog").close();
        return;
      } else {
        const target = isStep
          ? draft.timeline
          : isLink
            ? draft.links
            : draft.peers;
        const id = form.get("id");
        if (deleting) {
          if (
            !isStep &&
            isLink &&
            [...draft.timeline, ...draft.peers].some(
              (x) => x.link === item.id || x.path?.includes(item.id),
            )
          )
            throw Error("这条链路仍被路径或时间线引用，请先移除引用。");
          if (
            !isStep &&
            isPeer &&
            draft.timeline.some((x) => x.peer === item.id)
          )
            throw Error("该客户端仍被时间线引用，请先移除相关变化。");
          target.splice(index, 1);
        } else {
          const next = isStep
            ? { atMs: +form.get("at"), [isLink ? "link" : "peer"]: id }
            : { id };
          if (isLink) {
            for (const d of ["up", "down"])
              if (!isStep || form.has(d)) next[d] = parseProfile(form, d);
            if (form.get("signal"))
              next.signalBlocked = form.get("signal") === "block";
            if (
              isStep &&
              !next.up &&
              !next.down &&
              next.signalBlocked === undefined
            )
              throw Error("请选择需要更新的方向或信令状态。");
          } else {
            if (path.length) next.path = path;
            if (!isStep) {
              if (!path.length) throw Error("请选择至少一条经过的链路。");
              next.role = form.get("role");
            } else {
              if (form.has("rebind")) next.rebind = true;
              if (form.get("action")) next.action = form.get("action");
              if (!next.path && !next.action && !next.rebind)
                throw Error("请选择路径、端口切换或 SDK 操作。");
            }
          }
          if (existing) {
            if (!isStep) rename(draft, item.id, id);
            target[index] = next;
          } else target.push(next);
          if (isStep) {
            focus = next.atMs;
            target.sort((a, b) => a.atMs - b.atMs);
          }
        }
      }
      const checked = await api("validate", draft);
      onSave(checked, focus);
      $("dialog").close();
    } catch (e) {
      showError(e);
    } finally {
      $("save").disabled = $("delete").disabled = false;
    }
  }
  $("form").onsubmit = (e) => {
    e.preventDefault();
    apply(false);
  };
  $("delete").onclick = () => {
    if ($("delete").textContent === "确认删除") apply(true);
    else $("delete").textContent = "确认删除";
  };
  $("dismiss").onclick = $("cancel").onclick = () => $("dialog").close();
  $("dialog").showModal();
}
