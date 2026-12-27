import { $, api, esc, title, seconds, date, notify } from "./format.js";

const actions = {
  new: "新增场景",
  copy: "拷贝场景",
  save: "保存场景",
  delete: "删除场景",
};

function summary({ id, revision, updated, scenario }) {
  return {
    id,
    revision,
    updated,
    name: scenario.name,
    durationMs: scenario.durationMs,
  };
}

export class SceneLibrary {
  entries = [];
  current = null;
  dirty = false;
  generation = 0;
  listing = 0;

  constructor(load, reset) {
    this.load = load;
    this.reset = reset;
    window.addEventListener("beforeunload", (event) => {
      if (this.dirty) event.preventDefault();
    });
  }

  canReplace() {
    return !this.dirty || confirm("当前草稿尚未保存。要放弃修改并切换场景吗？");
  }

  select(record, dirty, preset) {
    this.generation++;
    this.current = record;
    this.dirty = dirty;
    $("scene-state").textContent = dirty
      ? "有未保存的修改"
      : record
        ? "已保存 · " + date(record.updated)
        : preset
          ? "内置预设"
          : "临时场景";
    $("scene-state").classList.toggle("unsaved", dirty);
    $("save-scene").hidden = !dirty && (preset || !!record);
    $("delete-scene").hidden = !record;
    this.renderList();
  }

  renderList() {
    $("scene-count").textContent = this.entries.length;
    $("scenarios").innerHTML = this.entries.length
      ? this.entries
          .map(
            (item) =>
              `<button data-scene="${esc(item.id)}" title="${esc(item.name)} · ${date(item.updated)}" class="${this.current?.id === item.id ? "active" : ""}">
            <span>${esc(item.name)}</span><small>${seconds(item.durationMs)}</small>
           </button>`,
          )
          .join("")
      : '<p class="sub">可新增空白场景或拷贝预设</p>';
  }

  async refresh() {
    const seq = ++this.listing;
    const entries = await api("scenarios");
    if (seq === this.listing) {
      this.entries = entries;
      this.renderList();
    }
  }

  async open(id) {
    if (!this.canReplace()) return;
    const token = ++this.generation;
    const record = await api("scenarios/" + encodeURIComponent(id));
    if (token !== this.generation) return;
    this.remember(record);
    this.load(record);
  }

  remember(record) {
    this.listing++;
    const next = summary(record);
    this.entries = [next, ...this.entries.filter((s) => s.id !== next.id)];
    this.entries.sort((a, b) => b.updated - a.updated);
  }

  async write(plan, target) {
    const path = target ? "scenarios/" + target.id : "scenarios";
    const record = await api(path, {
      scenario: plan,
      revision: target?.revision,
    });
    this.remember(record);
    return record;
  }

  suggest(name) {
    const taken = new Set(this.entries.map((s) => s.name.toLowerCase()));
    for (let i = 1; ; i++) {
      const suffix = i === 1 ? "" : " " + i;
      let candidate = Array.from(name);
      while (new TextEncoder().encode(candidate.join("") + suffix).length > 160)
        candidate.pop();
      const full = candidate.join("") + suffix;
      if (!taken.has(full.toLowerCase())) return full;
    }
  }

  manage(action, plan, blank) {
    const fresh = action === "new";
    const removing = action === "delete";
    const target = this.current;
    if ((fresh && !this.canReplace()) || (removing && !target)) return;
    const base = fresh ? blank : plan;
    const dialog = $("scene-dialog");
    const name = $("scene-name");
    const submit = $("scene-confirm");
    const cancel = $("scene-cancel");
    const replacing = action === "save" && target;
    const label = target && !fresh ? base.name : title(base.name);
    $("scene-heading").textContent = actions[action];
    $("scene-hint").textContent = {
      new: "从一位发布者和一位订阅者开始。初始链路畅通，故障时间线为空。",
      copy: `复制「${label}」当前的拓扑、时间线和随机种子，原场景保持不变。`,
      save: replacing
        ? "更新当前场景。"
        : "把当前配置保存到「我的场景」，可以随时重新打开。",
      delete: `确定删除「${target?.scenario.name}」？删除后无法恢复。其他场景和已有实验报告会保留。`,
    }[action];
    $("scene-error").hidden = true;
    $("scene-sharing").hidden = removing;
    $("name-label").hidden = name.disabled = removing;
    $("scene-options").hidden = !fresh;
    $("scene-duration").disabled = $("scene-seed").disabled = !fresh;
    $("scene-duration").value = base.durationMs;
    $("scene-seed").value = base.seed;
    name.value = replacing
      ? base.name
      : this.suggest(label + (action === "copy" ? " 副本" : ""));
    submit.textContent = removing ? "确认删除" : actions[action];
    submit.className = removing ? "danger" : "primary";
    cancel.onclick = () => dialog.close();
    dialog.oncancel = (e) => {
      if (submit.disabled) e.preventDefault();
    };
    $("scene-form").onsubmit = async (e) => {
      e.preventDefault();
      if (submit.disabled) return;
      cancel.disabled = submit.disabled = true;
      try {
        if (removing) {
          await api("scenarios/" + target.id + "/delete", {
            revision: target.revision,
          });
          this.listing++;
          this.entries = this.entries.filter((s) => s.id !== target.id);
          this.reset();
        } else {
          const next = { ...base, name: name.value.trim() };
          if (!next.name || new TextEncoder().encode(next.name).length > 160)
            throw Error("请输入场景名称，最多 160 字节。");
          if (fresh) {
            next.durationMs = +$("scene-duration").value;
            next.seed = +$("scene-seed").value;
          }
          const record = await this.write(next, replacing ? target : null);
          this.load(record, fresh ? 0 : +$("seek").value);
          $("scenarios").scrollTop = 0;
        }
        dialog.close();
        notify();
      } catch (err) {
        $("scene-error").hidden = false;
        $("scene-error").textContent = err.message;
      } finally {
        cancel.disabled = submit.disabled = false;
      }
    };
    dialog.showModal();
    if (removing) cancel.focus();
    else name.select();
  }
}
