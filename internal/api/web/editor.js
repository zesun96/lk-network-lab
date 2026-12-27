import { t as tr, locale } from "./ui/lab.js";
import { $, esc, roles, actions, api, profile, seconds } from "./format.js";
import { networkAt } from "./diagram.js";

const limits = () => [
  ["delayMs", tr("Delay (ms)"), 3000],
  ["jitterMs", tr("Jitter (ms)"), 1000],
  ["lossPct", tr("Loss (%)"), 100],
  ["burstPackets", tr("Burst length (packets)"), 200],
  ["kbps", tr("Bandwidth (kbps)"), 1000000],
  ["queueMs", tr("Queue (ms)"), 3000],
  ["reorderPct", tr("Reorder (%)"), 100],
  ["duplicatePct", tr("Duplicate (%)"), 50],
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

const stageTime = (plan, index) =>
  index === undefined ? tr("Initial") : seconds(plan.timeline[index].atMs);

function linkStages(plan, id, selected) {
  const options = [
    `<option value="-1">${esc(tr("Initial settings · ") + id)}</option>`,
  ];
  for (const [i, step] of plan.timeline.entries()) {
    if (step.link !== id) continue;
    const names = [];
    if (step.up) names.push(tr("Upstream"));
    if (step.down) names.push(tr("Downstream"));
    if (step.signalBlocked !== undefined) names.push(tr("Signaling"));
    options.push(
      `<option value="${i}" ${i === selected ? "selected" : ""}>${seconds(step.atMs)} · ${esc(id)} · ${names.join("、")}</option>`,
    );
  }
  if (options.length === 1) return "";
  return `<label>${tr("Edit stage")}<select id="profile-stage">${options.join("")}</select></label>`;
}

function sourceRow(plan, link, key, label, value) {
  const step = link.appliedBy[key];
  const time = stageTime(plan, step);
  return `<div class="profile-row">
    <span>${esc(value)}</span>
    <button type="button" data-profile="${esc(link.id)}" data-source="${step ?? -1}" aria-label="${tr("Edit ")}${esc(link.id)} ${time} ${label}">${tr("Edit ")}${time} ${label}</button>
  </div>`;
}

function peerProfiles(plan, peer, at) {
  const nodes = networkAt(plan, at);
  const path = nodes.get(peer.id).path;
  const hops = path.map((id) => {
    const link = nodes.get(id);
    const shared = plan.peers.some(
      (other) => other.id !== peer.id && nodes.get(other.id).path.includes(id),
    );
    return `<div class="profile-hop"><b>${esc(id)}</b>
      ${shared ? `<span class="sub">${tr("Shared link. Edits also affect other clients on this link.")}</span>` : ""}
      ${sourceRow(plan, link, "up", tr("Upstream"), "↑ " + profile(link.up))}
      ${sourceRow(plan, link, "down", tr("Downstream"), "↓ " + profile(link.down))}
      ${
        link.signalBlocked || link.appliedBy.signalBlocked !== undefined
          ? sourceRow(
              plan,
              link,
              "signalBlocked",
              tr("Signaling"),
              link.signalBlocked
                ? tr("Signaling partition")
                : tr("Signaling available"),
            )
          : ""
      }
    </div>`;
  });
  return `<section class="profile-preview"><strong>${seconds(at)}${tr(" · Effective route and settings")}</strong>
    <div class="sub">${esc([peer.id, ...path, "SFU"].join(" → "))}</div>${hops.join("")}
  </section><strong>${tr("Initial client settings")}</strong>`;
}

function direction(dir, name, p, initial, inherited) {
  const active = initial || !!p;
  if (!active) p = inherited;
  const keys = limits()
    .map(([key, label, max]) =>
      input(
        label,
        dir + key,
        p?.[key] || 0,
        numeric(0, max, key.endsWith("Pct") ? "any" : 1),
      ),
    )
    .join("");
  return `<fieldset><legend>${initial ? name : checkbox(tr("Update") + name, dir, active)}</legend>
 ${initial ? "" : `<div class="sub" id="inherited-${dir}" ${active ? "hidden" : ""}></div>`}
 <div id="group-${dir}" ${active ? "" : "hidden"}><div class="grid four">${keys}</div>${checkbox(tr("Isolate this media direction"), dir + "blocked", p?.blocked)}
 <details><summary>${tr("Send opportunity trace")}</summary>
 <p class="sub">${tr("Enter one timestamp in milliseconds per line. Each permits 1,500 bytes. Set bandwidth to 0 to use the trace. Queue delay still applies. Clear the timestamps to remove the trace.")}</p>
 ${input(tr("Repeat period (ms), 0 for a single pass"), dir + "period", p?.opportunities?.periodMs || 0, numeric(0, 300000))}
 <label>${tr("Send times (ms)")}<textarea name="${dir}slots" spellcheck="false" rows="4">${esc(p?.opportunities?.timesMs?.join("\n") || "")}</textarea></label>
 </details></div></fieldset>`;
}
function parseProfile(form, d) {
  const p = {};
  for (const [k] of limits()) {
    const n = Number(form.get(d + k));
    if (n) p[k] = n;
  }
  if (form.has(d + "blocked")) p.blocked = true;
  const slots = form.get(d + "slots")?.trim();
  if (slots) {
    if (p.kbps)
      throw Error(tr("Choose a send opportunity trace or fixed bandwidth."));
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
      throw Error(tr("Enter increasing timestamps in milliseconds."));
    p.opportunities = { timesMs, periodMs: +form.get(d + "period") };
  }
  return p;
}
const pairs = (list) => Object.fromEntries(list.map((x) => [x.id, x.id]));
function route(plan) {
  return `<div class="route"><strong>${tr("Client → SFU route")}</strong><div id="path" class="row"></div>
 <div class="row">${plan.links.map((l) => `<button type="button" data-hop="${esc(l.id)}">＋ ${esc(l.id)}</button>`).join("")}</div>
 <p class="sub">${tr("Add links in traversal order. Remove a selected link and add it again to change the order.")}</p></div>`;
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
  $("form-error").textContent = e.message || tr("Could not save");
}
export function editor(source, kind, index, onSave, persist = false) {
  const plan = source;
  const previewTime = +$("seek").value;
  const isStep = kind === "linkStep" || kind === "peerStep";
  const isLink = kind === "link" || kind === "linkStep";
  const isPeer = kind === "peer" || kind === "peerStep";
  const list = isStep ? plan.timeline : isLink ? plan.links : plan.peers;
  const existing = index !== undefined;
  const item = existing ? list[index] : {};
  let path = [...(item.path || [])];
  const names = {
    link: tr("Link"),
    peer: tr("Client"),
    linkStep: tr("Link change"),
    peerStep: tr("Route change / reconnect"),
    settings: tr("Scenario settings"),
    json: tr("Edit scenario JSON"),
  };
  const heading = names[kind];
  $("dialog-title").textContent =
    isPeer || isLink
      ? [existing ? tr("Edit") : tr("Add"), heading].join(
          locale() === "en" ? " " : "",
        )
      : heading;
  $("save").textContent = persist ? tr("Save") : tr("Apply to draft");
  $("form-error").hidden = true;
  $("delete").hidden = !existing;
  $("delete").textContent = tr("Delete");
  let fields = "";
  if (kind === "json")
    fields = `<label>${tr("Version 1 · Saving checks clients, routes and timeline order")}<textarea name="json" spellcheck="false" rows="18" required>${esc(JSON.stringify(plan, null, 2))}</textarea></label>`;
  if (kind === "settings")
    fields =
      input(tr("Scenario name"), "name", plan.name, "required maxlength=100") +
      '<div class="grid">' +
      input(
        tr("Duration (ms)"),
        "duration",
        plan.durationMs,
        numeric(3000, 300000),
      ) +
      input(
        tr("Random seed"),
        "seed",
        plan.seed,
        numeric(0, Number.MAX_SAFE_INTEGER),
      ) +
      "</div>";
  if (isPeer || isLink) {
    if (existing && kind === "peer")
      fields += peerProfiles(plan, item, previewTime);
    if (existing && isLink)
      fields += linkStages(plan, item.link ?? item.id, isStep ? index : -1);
    if (isStep) {
      const chosen = isLink
        ? item.link || plan.links.at(-1).id
        : item.peer || plan.peers.at(-1).id;
      fields +=
        '<div class="grid">' +
        input(
          tr("Time (ms)"),
          "at",
          item.atMs ?? Math.min(previewTime || 4000, plan.durationMs - 1),
          numeric(0, plan.durationMs - 1),
        ) +
        select(
          isLink ? tr("Affected link") : tr("Target client"),
          "id",
          chosen,
          pairs(isLink ? plan.links : plan.peers),
        ) +
        "</div>";
    } else {
      fields += input(
        tr(
          "ID · Start with a lowercase letter. Digits, underscores and hyphens are allowed.",
        ),
        "id",
        item.id || "",
        'required pattern="[a-z][a-z0-9_\\-]{0,31}" maxlength="32"',
      );
    }
    if (isLink) {
      const effective =
        existing && isStep
          ? networkAt(plan, item.atMs, index).get(item.link)
          : null;
      fields +=
        direction("up", tr("Upstream"), item.up, !isStep, effective?.up) +
        direction(
          "down",
          tr("Downstream"),
          item.down || (!existing ? {} : undefined),
          !isStep,
          effective?.down,
        );
      fields += select(
        tr("Signaling state"),
        "signal",
        item.signalBlocked === undefined
          ? isStep
            ? ""
            : "allow"
          : item.signalBlocked
            ? "block"
            : "allow",
        isStep
          ? {
              "": tr("No change"),
              allow: tr("Restore signaling"),
              block: tr("Isolate signaling"),
            }
          : { allow: tr("Normal"), block: tr("Isolated") },
      );
      fields += `<p class="sub">${tr("Each update replaces all settings in the selected direction. Zero disables an effect or rate limit. A rate limit with a zero queue uses 250 ms. The two directions share the path and have separate queues.")}</p>`;
    } else {
      if (!isStep)
        fields += select(tr("Role"), "role", item.role || "subscriber", roles);
      else
        fields +=
          select(tr("Additional SDK action"), "action", item.action || "", {
            "": tr("None"),
            ...actions,
          }) +
          checkbox(
            tr("Change the UDP source port seen by the SFU"),
            "rebind",
            item.rebind,
          );
      fields += route(plan);
      if (isStep)
        fields += `<p class="sub">${tr("Leave the link selection empty to keep the current route. An explicit SDK action requests a reconnect.")}</p>`;
    }
  }
  $("fields").innerHTML = fields;
  for (const d of ["up", "down"]) {
    const enabled = $("form").elements.namedItem(d);
    if (enabled)
      enabled.onchange = () => {
        $("group-" + d).hidden = !enabled.checked;
        const inherited = $("inherited-" + d);
        if (inherited) inherited.hidden = enabled.checked;
      };
  }
  if (kind === "linkStep") {
    const at = $("form").elements.namedItem("at");
    const id = $("form").elements.namedItem("id");
    function showInherited() {
      const link = networkAt(plan, +at.value, index).get(id.value);
      for (const dir of ["up", "down"]) {
        const label = dir === "up" ? tr("Upstream") : tr("Downstream");
        const since = stageTime(plan, link.appliedBy[dir]);
        $("inherited-" + dir).textContent =
          tr("Inherit") + since + " " + label + " · " + profile(link[dir]);
      }
    }
    at.oninput = id.onchange = showInherited;
    showInherited();
  }
  function renderPath() {
    $("path").innerHTML =
      path
        .map(
          (k, i) =>
            `<button type="button" data-remove="${i}">${i + 1} · ${esc(k)} ×</button>`,
        )
        .join(" → ") ||
      (isStep ? tr("Keep current route") : tr("Select links for this route"));
    for (const b of $("fields").querySelectorAll("[data-hop]"))
      b.disabled = path.includes(b.dataset.hop) || path.length >= 8;
  }
  if (isPeer) renderPath();
  let dirty = false;
  const stage = $("profile-stage");
  $("fields").oninput = (e) => {
    if (e.target !== stage) dirty = true;
  };
  function switchStage(id, step) {
    if (
      $("save").disabled ||
      (dirty && !confirm(tr("Discard unsaved edits and switch items?")))
    ) {
      if (stage) stage.value = String(isStep ? index : -1);
      return;
    }
    if (step >= 0) editor(plan, "linkStep", step, onSave, persist);
    else
      editor(
        plan,
        "link",
        plan.links.findIndex((l) => l.id === id),
        onSave,
        persist,
      );
  }
  if (stage)
    stage.onchange = () => switchStage(item.link ?? item.id, +stage.value);
  $("fields").onclick = (e) => {
    const b = e.target.closest("button");
    if (b?.dataset.profile) {
      switchStage(b.dataset.profile, +b.dataset.source);
      return;
    }
    if (b?.dataset.hop) {
      dirty = true;
      path.push(b.dataset.hop);
      renderPath();
    }
    if (b?.dataset.remove !== undefined) {
      dirty = true;
      path.splice(+b.dataset.remove, 1);
      renderPath();
    }
  };
  async function apply(deleting) {
    $("save").disabled = $("delete").disabled = true;
    try {
      const form = new FormData($("form"));
      const draft = structuredClone(plan);
      let focus = kind === "link" ? 0 : previewTime;
      if (kind === "settings") {
        draft.name = form.get("name").trim();
        draft.durationMs = +form.get("duration");
        draft.seed = +form.get("seed");
      } else if (kind === "json") {
        const parsed = JSON.parse(form.get("json"));
        if (!parsed || parsed.version !== 1)
          throw Error(tr("Use a version 1 scenario."));
        const checked = await api("validate", parsed);
        await onSave(checked, 0);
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
            throw Error(
              tr(
                "Remove references to this link from the routes and timeline first.",
              ),
            );
          if (
            !isStep &&
            isPeer &&
            draft.timeline.some((x) => x.peer === item.id)
          )
            throw Error(tr("Remove timeline changes for this client first."));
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
              throw Error(
                tr("Choose a media direction or signaling state to update."),
              );
          } else {
            if (path.length) next.path = path;
            if (!isStep) {
              if (!path.length) throw Error(tr("Select at least one link."));
              next.role = form.get("role");
            } else {
              if (form.has("rebind")) next.rebind = true;
              if (form.get("action")) next.action = form.get("action");
              if (!next.path && !next.action && !next.rebind)
                throw Error(tr("Choose a route, port change or SDK action."));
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
      await onSave(checked, focus);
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
    if ($("delete").textContent === tr("Confirm deletion")) apply(true);
    else $("delete").textContent = tr("Confirm deletion");
  };
  $("dialog").oncancel = (e) => {
    if ($("save").disabled) e.preventDefault();
  };
  $("dismiss").onclick = $("cancel").onclick = () => {
    if (!$("save").disabled) $("dialog").close();
  };
  if (!$("dialog").open) $("dialog").showModal();
  else $("fields").querySelector("select,input,textarea")?.focus();
  $("dialog").scrollTop = 0;
}
