import { t as tr, labels } from "./ui/lab.js";
import { $, api, esc, title, seconds, date, notify } from "./format.js";

const actions = labels({
  new: "New scenario",
  copy: "Duplicate",
  save: "Save scenario",
  delete: "Delete scenario",
});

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
    return (
      !this.dirty ||
      confirm(tr("Discard unsaved changes and switch scenarios?"))
    );
  }

  select(record, dirty, preset) {
    this.generation++;
    this.current = record;
    this.dirty = dirty;
    this.preset = preset;
    this.render();
  }

  render() {
    const { current: record, dirty, preset } = this;
    $("scene-state").textContent = dirty
      ? tr("Unsaved changes")
      : record
        ? tr("Saved · ") + date(record.updated)
        : preset
          ? tr("Built-in preset")
          : tr("Temporary scenario");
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
      : `<p class="sub">${tr("Create a blank scenario or duplicate a preset")}</p>`;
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
    const label = fresh
      ? tr("New scenario draft")
      : target
        ? base.name
        : title(base.name);
    $("scene-heading").textContent = actions[action];
    $("scene-hint").textContent = {
      new: tr(
        "Start with one publisher and one subscriber, clear links and an empty timeline.",
      ),
      copy: tr(
        "Copy the topology, timeline and seed from “{name}”. The original stays unchanged.",
        { name: label },
      ),
      save: replacing
        ? tr("Update the current scenario.")
        : tr("Save a copy in My scenarios to reopen later."),
      delete: tr(
        "Delete “{name}”? This cannot be undone. Other scenarios and existing reports will be kept.",
        { name: target?.scenario.name },
      ),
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
      : this.suggest(label + (action === "copy" ? tr(" copy") : ""));
    submit.textContent = removing ? tr("Confirm deletion") : actions[action];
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
            throw Error(tr("Enter a scenario name of up to 160 bytes."));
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
