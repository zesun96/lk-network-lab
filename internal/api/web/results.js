import { t as tr } from "./ui/lab.js";
import {
  $,
  esc,
  date,
  number,
  seconds,
  size,
  title,
  roles,
  msg,
  api,
} from "./format.js";
import { effects } from "./diagram.js";

const table = (columns, rows) =>
  `<div class="scroll"><table><thead><tr>${columns.map((c) => "<th>" + c + "</th>").join("")}</tr></thead><tbody>${rows.map((row) => "<tr>" + row.map((v) => "<td>" + v + "</td>").join("") + "</tr>").join("")}</tbody></table></div>`;
const panel = (label, body, note = "") =>
  `<div class="panel"><div class="panel-head"><h2>${label}</h2>${note}</div>${body}</div>`;
const pill = (ok, good, bad) =>
  `<span class="badge ${ok ? "ok" : "bad"}">${ok ? good : bad}</span>`;
const stat = (k, v) =>
  `<div class="stat"><div class="sub">${k}</div><strong>${v}</strong></div>`;
const ms = (x) => number(x) + " ms";
const gap = (q, role) => (role === "publisher" ? "—" : ms(q.maxFrameGapMs));
const build = (r) => esc(r.build) + " · " + esc(r.revision?.slice(0, 8) || "—");
const missing = (text) => `<div class="panel empty">${esc(text)}</div>`;
export const networkDrops = (c) => c.lost + c.blocked + c.overflow;

export function reference(r, q) {
  const marks = (r.marks || [])
    .map(
      (m) =>
        `<span><time>${seconds(m.atMs)}</time> ${esc(msg(m.event))}</span>`,
    )
    .join("");
  return `<div class="reference">
 ${r.groupSize ? `<p>${tr("{n} bidirectional clients in selection order. Reference metrics below are for u1.", { n: Number(r.groupSize) })} ${!r.alignment?.length ? tr("Original timestamps retained.") : ""}</p>` : ""}
 ${r.alignment?.length ? `<div data-testid="clock-alignment"><strong>${tr("Applied client clock corrections")}</strong><ul>${r.alignment.map((a,i) => `<li>${r.groupSize ? "u"+(i+1)+" · " : ""}${tr("{shift} ± {error} ms from {count} measurements", {shift:Number(a.shiftMs), error:Number(a.uncertaintyMs), count:Number(a.samples)})}</li>`).join("")}</ul><p>${tr("SFU timestamps and the uploaded capture are unchanged.")}</p></div>` : ""}
 <div class="row"><h2>${tr("Trace details")}</h2><span class="badge">${seconds(r.durationMs)}</span><span class="sub">${tr("Lead-in ")}${seconds(r.leadMs)}${tr(" · Interval ")}${r.stepMs || 1000} ms · ${r.points}${tr(" samples · High-rate samples ")}${r.highRate}${tr(" total")}</span></div>
 <div class="stats">
 ${stat(tr("Peak RTT"), ms(r.peakRtt))}${stat(tr("Peak jitter"), ms(r.peakJitter))}${stat(tr("Peak packet loss"), number(r.peakLoss, 2) + "%")}
 ${stat(tr("Reconnects / longest recovery"), r.reconnects + tr(" / ") + (r.recoveryMs ? seconds(r.recoveryMs) : "—"))}
 </div>
 <p>${tr("Missing media samples for about ")}<b>${seconds(r.missingMs)}</b>${tr(". Gaps use no added impairment. Recorded outages ")}${r.explicitOutages}${tr(", inferred outages ")}${r.inferred}${tr(", route changes ")}${r.handoffs || 0}${tr(". ")}${r.estimatedRate ? tr("Bandwidth is capped at the WebRTC estimate.") : ""}
 ${r.uncertaintyMs ? tr("Estimated clock difference between collector and device ") + r.clockMs + " ± " + r.uncertaintyMs + tr(" ms. Original timestamps retained.") : ""}</p>
 ${q ? `<p>${tr("Viewer reconnects ")}${q.reconnects}${tr(", longest recovery ")}${q.recovered ? seconds(q.recoveryMs) : "—"}${tr(", peak RTT ")}${ms(q.rtt)}${tr(". Longest cumulative freeze in one original sample ")}${r.maxFreezeMs ? ms(r.maxFreezeMs) : tr("Unavailable")}${tr(". This measures a different interval from the frame gap.")}</p>` : ""}
 ${marks ? `<details><summary>${tr("Trace events · Relative to test start")}</summary><div class="marks">${marks}</div></details>` : ""}
 </div>`;
}

// A point is the change in received frames over one observation interval,
// including stalled intervals. A separate bar track counts injected drops.
function chart(run) {
  const receivers = run.scenario.peers.filter((p) => p.role !== "publisher");
  const windows = run.windows || [];
  if (!windows.length) return "";
  const colors = [
    "#087e79",
    "#4a65c8",
    "#b27406",
    "#8656c8",
    "#ce5572",
    "#218abe",
    "#455054",
  ];
  const duration = Math.max(1, run.end - run.start);
  const x = (t) => Math.round(52 + (848 * t) / duration);
  const series = receivers.map((p) => {
    let prev = 0,
      last = 0;
    const points = windows
      .map((w) => {
        const count = w.clients.find((c) => c.id === p.id)?.frames ?? prev;
        const dt = w.atMs - last;
        const rate = dt >= 300 ? (Math.max(0, count - prev) * 1000) / dt : null;
        prev = count;
        last = w.atMs;
        return { at: w.atMs, rate };
      })
      .filter((d) => d.rate !== null);
    return { id: p.id, points };
  });
  const maxRate =
    Math.ceil(
      Math.max(15, ...series.flatMap((s) => s.points.map((p) => p.rate))) / 5,
    ) * 5;
  const y = (v) => 157 - Math.round((131 * v) / maxRate);
  const drops = windows.map((w) =>
    Object.values(w.traffic.links).reduce((n, c) => n + networkDrops(c), 0),
  );
  const peak = Math.max(1, ...drops);
  const grid = [0, 0.5, 1]
    .map(
      (f) =>
        `<path d="M52 ${y(f * maxRate)}H900"/><text x="40" y="${y(f * maxRate) + 4}" text-anchor="end">${number(f * maxRate)}</text>`,
    )
    .join("");
  const lines = series
    .map(
      ({ id, points }, i) =>
        `<polyline fill="none" stroke="${colors[i]}" stroke-width="2.5" points="${points.map((p) => x(p.at) + "," + y(p.rate)).join(" ")}"/>${points.map((p) => `<circle fill="${colors[i]}" cx="${x(p.at)}" cy="${y(p.rate)}" r="3"><title>${esc(id)} · ${seconds(p.at)} · ${number(p.rate)} fps</title></circle>`).join("")}`,
    )
    .join("");
  const bars = windows
    .map((w, i) => {
      const from = x(i ? windows[i - 1].atMs : 0);
      const h = Math.round((48 * drops[i]) / peak);
      return `<rect fill="#e5a04d" x="${from + 1}" y="${225 - h}" width="${Math.max(1, x(w.atMs) - from - 2)}" height="${h}"><title>${seconds(w.atMs)}${tr(" · Dropped ")}${drops[i]}${tr(" packets")}</title></rect>`;
    })
    .join("");
  const ticks = Array.from(
    { length: 6 },
    (_, i) =>
      `<text x="${x((duration * i) / 5)}" y="249" text-anchor="middle">${number((duration * i) / 5000)}s</text>`,
  ).join("");
  const marks =
    (run.applied || []).length <= 25
      ? (run.applied || [])
          .map(
            (a) =>
              `<line x1="${x(a.appliedMs)}" x2="${x(a.appliedMs)}" y1="20" y2="225" stroke="#9caab9" stroke-dasharray="4 5"/>`,
          )
          .join("")
      : "";
  return panel(
    tr("Received frame rates and link drops"),
    `<div class="plots"><div class="row">${series.map(({ id }, i) => `<span><svg width="10" height="10" aria-hidden="true"><circle cx="5" cy="5" r="5" fill="${colors[i]}"/></svg> ${esc(id)} fps</span>`).join("")}<span>${tr("▥ Dropped packets · Peak per interval ")}${Math.max(...drops)}</span></div><div class="graphic"><svg viewBox="0 0 946 265" class="chart" role="img" aria-label="${tr("Frames received per second by client and packet drops by link")}"><g class="grid-lines">${grid}<path d="M52 225H900"/></g>${ticks}${marks}${bars}${lines}</svg></div></div>`,
  );
}

function links(run) {
  const totals = {};
  for (const w of run.windows || []) {
    for (const [lane, c] of Object.entries(w.traffic.links)) {
      const sum = (totals[lane] ??= {});
      for (const [key, n] of Object.entries(c)) sum[key] = (sum[key] || 0) + n;
    }
  }
  return panel(
    tr("Link counters"),
    table(
      [
        tr("Link / direction"),
        tr("Packets in"),
        tr("Traffic"),
        tr("Loss model"),
        tr("Isolation drops"),
        tr("Queue overflow"),
        tr("Reordered"),
        tr("Duplicated"),
      ],
      Object.entries(totals).map(([id, c]) => [
        esc(id),
        number(c.packets),
        size(c.bytes),
        number(c.lost),
        number(c.blocked),
        number(c.overflow),
        number(c.reordered),
        number(c.duplicated),
      ]),
    ),
  );
}
function observations(run) {
  const items = (run.applied || []).map((a) => {
    const c = run.scenario.timeline[a.index];
    return [
      a.appliedMs,
      tr("Applied conditions"),
      esc(c.peer || c.link),
      effects(c) +
        (a.rebound
          ? " · " + tr("Ports changed {count}", { count: a.rebound })
          : ""),
      number(a.appliedMs - c.atMs) + " ms",
    ];
  });
  for (const e of run.rows || []) {
    if (
      e.at < run.start ||
      e.at > run.end ||
      ![
        "reconnecting",
        "signalReconnecting",
        "reconnected",
        "disconnected",
        "participant_resumed",
        "resume_failed",
        "full_reconnect",
      ].includes(e.kind)
    )
      continue;
    items.push([
      e.at - run.start,
      esc(e.origin),
      esc(e.peer),
      esc(msg(e.kind)) + (e.duration ? " · " + seconds(e.duration) : ""),
      "—",
    ]);
  }
  if (!items.length) return "";
  items.sort((a, b) => a[0] - b[0]);
  return panel(
    tr("Event sequence"),
    table(
      [
        tr("Test time"),
        tr("Source"),
        tr("Target"),
        tr("Change / event"),
        tr("Timing error"),
      ],
      items.map(([t, ...r]) => [seconds(t), ...r]),
    ),
  );
}

export function renderReport(r) {
  const out = $("report");
  if (!r) {
    out.innerHTML = missing(tr("Select a recent run or start a test."));
    return;
  }
  const p = r.scenario;
  const recv = p.peers
    .filter((c) => c.role !== "publisher")
    .map((c) => r.quality[c.id]);
  const flowing = recv.filter((q) => q.flowingAtEnd).length;
  const gaps = recv.map((q) => q.maxFrameGapMs);
  const warnings = (r.warnings || []).map((x) => esc(x)).join(" · ");
  out.innerHTML = `<div class="hero"><div><div class="kicker">EXPERIMENT · ${esc(r.id)}</div><h1>${esc(title(p.name))}</h1>
 <div class="sub">${date(r.start)} · ${build(r)} · ${esc(r.browser)} · JS ${esc(r.jsVersion)}</div></div>
 <div class="row"><button id="save-run">${tr("Download report")}</button><button id="load-run" class="primary">${tr("Reload original scenario")}</button></div></div>
 ${warnings ? '<div class="warning">' + warnings + "</div>" : ""}
 <div class="stats panel">${stat(tr("Video at end"), flowing + " / " + recv.length)}${stat(tr("Longest frame gap"), ms(Math.max(...gaps)))}${stat(tr("Injected drops"), number(r.dropped) + tr(" packets"))}${stat(tr("Changes applied"), r.applied.length + " / " + p.timeline.length)}</div>
 ${p.reference ? reference(p.reference, p.reference.groupSize ? r.quality.u1 : r.quality.viewer) : ""}
 ${chart(r)}
 ${panel(
   tr("Participant experience"),
   table(
     [
       tr("Client"),
       tr("Final state"),
       tr("Video frames"),
       tr("Longest frame gap"),
       tr("Recoveries / reconnects"),
       tr("Longest recovery"),
       tr("Peak RTT"),
       "NACK",
       "PLI",
       tr("SFU retransmits"),
     ],
     p.peers.map((c) => {
       const q = r.quality[c.id];
       return [
         esc(c.id) + " · " + roles[c.role],
         c.role === "publisher"
           ? "—"
           : pill(q.flowingAtEnd, tr("Receiving video"), tr("No video")),
         c.role === "publisher" ? "—" : number(q.frames),
         gap(q, c.role),
         q.recovered + " / " + q.reconnects,
         q.recovered ? ms(q.recoveryMs) : "—",
         q.samples ? ms(q.rtt) : "—",
         number(q.nacks),
         number(q.pli),
         size(q.rtx),
       ];
     }),
   ),
 )}
 <p class="sub note">${tr("Video totals include all subscribed streams per client. The longest frame gap includes an unresolved stall at the end. NACK counts come from the client. RTX measures downstream bytes sent by the SFU during the test. The two figures are not interchangeable.")}</p>
 <div class="panel"><div class="panel-head">
  <h2>${tr("Create a scenario from measurements")}</h2>
  <label class="compact push">${tr("Sample client ")}<select id="observed-peer">${p.peers.map((c) => `<option ${c.id === "viewer" ? "selected" : ""} value="${esc(c.id)}">${esc(c.id)}</option>`).join("")}</select></label>
  <button id="observed">${tr("Fit observations")}</button>
 </div><p class="sub block-note">${tr("Estimate network conditions from this client. To retain the original fault settings, select “Reload original scenario” above.")}</p></div>
 ${observations(r)}${links(r)}
 <p class="sub">${tr("Scenario fingerprint ")}${esc(r.fingerprint)}${tr(" · Random seed ")}${p.seed}</p>`;
}
export async function renderComparison(run, history, previous) {
  const out = $("compare");
  if (!run) {
    out.innerHTML = missing(tr("Choose a report from Recent runs first."));
    return;
  }
  const matching = history.filter((h) => h.fingerprint === run.fingerprint);
  if (!matching.length) {
    out.innerHTML = missing(tr("These runs have expired from history."));
    return;
  }
  const selected = matching
    .map((h) => h.id)
    .filter((id) => !previous || previous.has(id));
  out.innerHTML = `<div class="hero"><div><div class="kicker">REGRESSION · ${esc(run.fingerprint)}</div><h1>${esc(title(run.scenario.name))}</h1><p class="sub">${tr("Runs must have the same topology, timeline and seed. Results are grouped by build and participant.")}</p></div></div>
 <div id="groups"></div>
 ${panel(
   tr("Runs to compare"),
   table(
     [tr("Select"), tr("Time"), tr("Build"), tr("Link drops"), tr("Report")],
     matching.map((h) => [
       `<input type="checkbox" aria-label="${tr("Run ID ")}${esc(h.id)}" value="${esc(h.id)}" checked>`,
       date(h.start),
       build(h),
       number(h.dropped) + tr(" packets"),
       `<button data-run="${esc(h.id)}">${tr("View report")}</button>`,
     ]),
   ),
 )}`;
  if (previous) {
    for (const input of out.querySelectorAll("input[type=checkbox]"))
      input.checked = previous.has(input.value);
  }
  const target = $("groups");
  let serial = 0;
  async function refresh(ids) {
    const id = ++serial;
    if (!ids.length) {
      target.innerHTML = missing(tr("Select at least one run."));
      return;
    }
    const groups = await api("compare", { ids });
    if (serial !== id) return;
    target.innerHTML =
      panel(
        tr("Regression summary"),
        table(
          [
            tr("Client"),
            tr("Build"),
            tr("Video / runs"),
            tr("Frame gap P50"),
            tr("Frame gap P95"),
            tr("Recoveries / reconnects"),
            tr("Recovery P95"),
            tr("Mean NACK"),
            tr("Mean RTX"),
          ],
          groups.map((g) => {
            const receiver =
              run.scenario.peers.find((c) => c.id === g.peer)?.role !==
              "publisher";
            return [
              esc(g.peer),
              build(g),
              receiver ? g.flowing + " / " + g.runs : "— / " + g.runs,
              receiver ? ms(g.gapP50) : "—",
              receiver ? ms(g.gapP95) : "—",
              g.recovered + " / " + g.reconnects,
              g.recovered ? ms(g.recoveryP95) : "—",
              number(g.meanNacks),
              size(Math.round(g.meanRTX)),
            ];
          }),
        ),
      ) +
      `<p class="sub note">${tr("Percentiles use nearest rank across each run’s longest event. Recovery P95 includes only runs with successful recovery. Check recovery counts alongside it. Small samples describe individual cases only.")}</p>`;
  }
  out.onchange = () =>
    refresh(
      [...out.querySelectorAll("input:checked")].map((n) => n.value),
    ).catch((e) => (target.textContent = e.message));
  await refresh(selected);
}
