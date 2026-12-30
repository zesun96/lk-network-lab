import { t } from "./ui/lab.js";
import { $, api, download } from "./format.js";

let exportRequest;

// Export numeric link profiles only. No operation is sent to a gateway.
export function interconnect(plan) {
  const dialog = $("mesh-dialog"),
    form = $("mesh-form");
  const primary = $("mesh-primary"),
    backup = $("mesh-backup");
  const error = $("mesh-error"),
    confirm = $("mesh-download");
  const ids = plan.links.map((l) => l.id);
  const changed = plan.timeline.find((c) => c.up || c.down)?.link;
  const active = (p) => Object.values(p || {}).some(Boolean);
  const preferred =
    changed ||
    plan.links.find((l) => active(l.up) || active(l.down))?.id ||
    ids[0];
  primary.replaceChildren(...ids.map((id) => new Option(id, id)));
  primary.value = preferred;
  backup.replaceChildren(
    new Option(t("Clean link"), ""),
    ...ids.map((id) => new Option(id, id)),
  );
  const update = () => {
    if (backup.value === primary.value) backup.value = "";
    for (const item of backup.options)
      item.disabled = item.value === primary.value;
    const selected = new Set([primary.value, backup.value].filter(Boolean));
    const total = plan.timeline.filter(
      (c) => selected.has(c.link) && (c.up || c.down),
    ).length;
    $("mesh-summary").textContent = t("{seconds} s · {changes} media changes", {
      seconds: plan.durationMs / 1000,
      changes: total,
    });
    error.hidden = true;
  };
  form.onchange = update;
  update();
  confirm.disabled = false;
  exportRequest?.abort();
  const stop = new AbortController();
  exportRequest = stop;
  dialog.onclose = () => {
    if (!dialog.open) stop.abort();
  };
  $("mesh-cancel").onclick = () => dialog.close();
  form.onsubmit = async (event) => {
    event.preventDefault();
    if (confirm.disabled) return;
    error.hidden = true;
    confirm.disabled = true;
    const request = {
      scenario: plan,
      primary: primary.value,
      backup: backup.value,
    };
    try {
      const trace = await api("mesh-trace", request, stop.signal);
      if (
        stop.signal.aborted ||
        !dialog.open ||
        request.primary !== primary.value ||
        request.backup !== backup.value
      )
        return;
      download("mesh-trace.json", trace);
      dialog.close();
    } catch (e) {
      if (stop.signal.aborted) return;
      error.textContent = e.message;
      error.hidden = false;
    } finally {
      if (!stop.signal.aborted) confirm.disabled = false;
    }
  };
  dialog.showModal();
}
