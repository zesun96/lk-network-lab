import {
  $,
  api,
  date,
  download,
  esc,
  guard,
  notify,
  seconds,
  title,
} from "./format.js";
import { t } from "./ui/lab.js";

const metrics = {
  gapMs: ["Max frame gap (ms)", 1000],
  reconnects: ["Reconnect attempts", 1],
  recoveryMs: ["Recovery time (ms)", 2000],
  notFlowing: ["Video stopped at end", 1],
  nacks: ["NACK count", 1],
  rttMs: ["Peak RTT (ms)", 300],
};
const verdict = {
  running: "Running",
  clear: "Not reproduced",
  reproduced: "Reproduced",
  insufficient: "Insufficient evidence",
  failed: "Execution failed",
  cancelled: "Cancelled",
};
const reasons = {
  interrupted: "Interrupted by restart",
  mismatch: "Scenario or build mismatch",
  incomplete: "Partial recording",
  injection: "Missing or late network change",
  missingMedia: "Missing media or client statistics",
  unrecovered: "Not recovered",
  missingRtt: "No RTT samples",
};
function table(labels, rows) {
  return (
    '<div class="case-scroll"><table><thead><tr>' +
    labels.map((v) => "<th>" + t(v) + "</th>").join("") +
    "</tr></thead><tbody>" +
    rows
      .map(
        (row) =>
          "<tr>" + row.map((v) => "<td>" + v + "</td>").join("") + "</tr>",
      )
      .join("") +
    "</tbody></table></div>"
  );
}
function environment(g) {
  return [g.build, g.revision?.slice(0, 12), g.sdk, g.browser]
    .filter(Boolean)
    .map(esc)
    .join(" · ");
}

export class CaseLibrary {
  constructor(actions) {
    this.nonce = 0;
    this.reports = new Set();
    this.actions = actions;
    $("case-create").addEventListener(
      "submit",
      guard(async (e) => {
        e.preventDefault();
        if (this.saving) return;
        this.saving = true;
        try {
          const saved = await api("cases", {
            title: $("case-title").value,
            scenario: this.plan,
            focus: $("case-peer").value,
            metric: $("case-metric").value,
            threshold: Number($("case-limit").value),
          });
          await this.refresh(saved.id);
        } finally {
          this.saving = false;
        }
      }),
    );
    $("case-metric").onchange = () => this.threshold();
    $("case-refresh").onclick = guard(() => this.refresh(this.item?.id));
    $("case-id").onchange = guard(() => this.select($("case-id").value));
    $("case-load").onclick = () =>
      this.actions.edit(structuredClone(this.item.scenario));
    $("case-export").onclick = () =>
      download("case-" + this.item.id + ".json", this.item);
    $("case-delete").onclick = guard(async () => {
      const item = this.item;
      if (
        !item ||
        !confirm(
          t("Delete {name} and its verdicts? Run reports will remain.", {
            name: item.title,
          }),
        )
      )
        return;
      await api("cases/" + item.id + "/delete", {
        fingerprint: item.fingerprint,
      });
      await this.refresh();
    });
    $("case-run").onclick = guard(async () => {
      const item = this.item;
      if (
        !item ||
        !$("case-repeat").reportValidity() ||
        !$("case-repeat").value
      )
        return;
      $("case-run").disabled = true;
      try {
        const job = await api("cases/" + item.id + "/run", {
          repeat: Number($("case-repeat").value),
          compare: $("case-ab").checked,
          fingerprint: item.fingerprint,
        });
        this.job = job;
        this.actions.started(job);
      } finally {
        this.buttons();
      }
    });
  }
  async show(plan, builds, job, reports, linked) {
    if (!plan) return;
    const changed = plan !== this.plan;
    this.plan = plan;
    this.reports = new Set(reports.map((r) => r.id));
    this.job = job;
    this.builds = builds;
    this.last = "";
    if (changed) {
      $("case-title").value = title(plan.name).slice(0, 80);
      $("case-peer").innerHTML = plan.peers
        .filter((p) => p.role !== "publisher")
        .map((p) => "<option>" + esc(p.id) + "</option>")
        .join("");
    }
    $("case-ab-label").hidden = builds.length < 2;
    if (builds.length < 2) $("case-ab").checked = false;
    this.translate();
    if (changed) this.threshold();
    const id = location.hash.match(/^#case-([a-f0-9]{16})$/)?.[1];
    await this.refresh(
      id || (location.hash.startsWith("#run-") && linked) || this.item?.id,
    );
  }
  translate() {
    const selected = $("case-metric").value;
    $("case-metric").innerHTML = Object.entries(metrics)
      .map(
        ([key, [label]]) =>
          '<option value="' + key + '">' + t(label) + "</option>",
      )
      .join("");
    if (selected) $("case-metric").value = selected;
    $("case-source").textContent = [
      title(this.plan.name),
      seconds(this.plan.durationMs),
      t(
        this.plan.reference
          ? "Estimated from observation"
          : "Configured conditions",
      ),
      t("A case keeps its own snapshot. Editor changes will not affect it."),
    ].join(" · ");
    this.render();
  }
  threshold() {
    const key = $("case-metric").value;
    const limit = $("case-limit");
    limit.readOnly = key === "notFlowing";
    limit.max = String(
      { reconnects: 1000, notFlowing: 1, nacks: 1e9, rttMs: 60000 }[key] ||
        this.plan.durationMs,
    );
    limit.value = String(Math.min(Number(limit.max), metrics[key][1]));
  }
  async refresh(id) {
    const seq = ++this.nonce;
    const list = await api("cases");
    if (seq !== this.nonce) return;
    $("case-id").innerHTML = list
      .map(
        (c) =>
          '<option value="' +
          esc(c.id) +
          '">' +
          esc(c.title) +
          " · " +
          esc(c.id.slice(0, 6)) +
          "</option>",
      )
      .join("");
    if (id && !list.some((c) => c.id === id)) {
      await this.select(null);
      throw Error(t("no such case"));
    }
    await this.select(id || list[0]?.id);
  }
  async select(id) {
    const seq = ++this.nonce;
    this.item = null;
    this.buttons();
    $("case-results").textContent = "";
    const item = id ? await api("cases/" + id) : null;
    if (seq !== this.nonce) return;
    this.item = item;
    $("case-id").value = id || "";
    if (!$("cases").hidden)
      history.replaceState(
        null,
        "",
        location.pathname + location.search + (id ? "#case-" + id : ""),
      );
    this.render();
  }
  update(job, reports) {
    this.job = job;
    this.reports = new Set(reports.map((r) => r.id));
    this.buttons();
    const marker = [
      job.id,
      job.index,
      job.active,
      job.runs?.length,
      reports[0]?.id,
    ].join("/");
    if (this.last === marker) return;
    this.last = marker;
    if (this.item && job.caseId === this.item.id)
      this.select(this.item.id).catch(notify);
    else this.render();
  }
  buttons() {
    for (const action of ["run", "load", "delete", "export"])
      $("case-" + action).disabled = !this.item;
    if (this.job?.active) {
      $("case-run").disabled = true;
      if (this.item?.id === this.job.caseId) $("case-delete").disabled = true;
    }
  }
  render() {
    this.buttons();
    const el = $("case-results"),
      c = this.item;
    if (!c) {
      el.textContent = t("No case selected");
      return;
    }
    const info = [
      c.focus,
      t(metrics[c.metric][0]) + " ≥ " + c.threshold,
      seconds(c.scenario.durationMs),
      c.fingerprint,
    ].map(esc);
    el.innerHTML =
      "<h2>" +
      esc(c.title) +
      "</h2><p>" +
      info.join(" · ") +
      "</p>" +
      '<p class="sub">' +
      t("Installed builds") +
      " · " +
      this.builds.map(environment).join(" / ") +
      "</p>";
    if (!c.trials.length) {
      el.innerHTML += '<p class="sub">' + t("No completed runs yet") + "</p>";
      return;
    }
    el.innerHTML +=
      table(
        [
          "Build / SDK / browser",
          "Running",
          "Reproduced",
          "Not reproduced",
          "Insufficient evidence",
          "Execution failed",
          "Cancelled",
        ],
        c.groups.map((g) => [
          environment(g),
          g.running,
          g.reproduced,
          g.clear,
          g.insufficient,
          g.failed,
          g.cancelled,
        ]),
      ) +
      table(
        [
          "Time",
          "Build / SDK / browser",
          "Observed value",
          "Verdict",
          "Run report",
        ],
        c.trials.map((a) => [
          date(a.at),
          environment(a),
          ["reproduced", "clear"].includes(a.verdict) ? esc(a.value) : "—",
          '<strong class="case-' +
            esc(a.verdict) +
            '">' +
            esc(t(verdict[a.verdict] || "Insufficient evidence")) +
            "</strong>" +
            (a.reason
              ? " · " + esc(t(reasons[a.reason] || "Insufficient evidence"))
              : ""),
          a.run && this.reports.has(a.run)
            ? '<button data-run="' +
              esc(a.run) +
              '">' +
              t("View report") +
              "</button>"
            : esc(a.run || "—"),
        ]),
      ) +
      '<p class="sub">' +
      t(
        "The latest 200 attempts are retained per case. Full reports expire separately.",
      ) +
      "</p>";
  }
}
