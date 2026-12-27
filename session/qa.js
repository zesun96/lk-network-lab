import {
  t as tx,
  labels,
  bindLanguage,
  locale,
} from "../internal/ui/portal.js";
import { Room, RoomEvent, Track } from "livekit-client";
import { observeRoom, replayPending } from "observer/index.js";
import { observeRTC } from "observer/observertc.js";
import { rtcStats } from "observer/rtcstats.js";
const $ = (id) => document.getElementById(id);
const modes = labels({
  relay: "Private relay",
  direct: "Direct path",
  group: "Shared gateway",
  vpn: "Device network",
});
const roles = labels({
  publisher: "Publisher",
  subscriber: "Subscriber",
  duplex: "Two-way call",
});
let seat,
  room,
  watcher,
  joinId,
  pattern,
  connection,
  notice,
  reconnects = 0,
  busy = false;
const shown = (id, yes) => {
  $(id).hidden = !yes;
};
function say(msg) {
  $("message").textContent = msg;
  shown("message", true);
  clearTimeout(notice);
  notice = setTimeout(() => shown("message", false), 6000);
}
function log(msg) {
  const li = document.createElement("li");
  li.textContent =
    new Date().toLocaleTimeString(locale(), { hourCycle: "h23" }) + "   " + msg;
  $("log").prepend(li);
  if ($("log").childElementCount > 60) $("log").lastChild.remove();
}
async function request(path, data) {
  const resp = await fetch("/qa/" + path, {
    method: data ? "POST" : "GET",
    headers: { "Content-Type": "application/json" },
    body: data ? JSON.stringify(data) : undefined,
    cache: "no-store",
  });
  if (!resp.ok) {
    const err = await resp.json().catch(() => ({}));
    throw Error(err.error || tx("Request failed ") + resp.status);
  }
  return resp.json();
}
function action(id, run) {
  $(id).onclick = async (e) => {
    e.preventDefault();
    $(id).disabled = true;
    try {
      await run();
    } catch (e) {
      say(e.message || tx("Operation failed"));
    } finally {
      $(id).disabled = false;
    }
  };
}
let stateLabel;
function status(label) {
  stateLabel = label;
  $("state").textContent = tx(label);
  log(tx(label));
}
function delivery() {
  return {
    endpoint: location.origin,
    offline: { namespace: "qa-" + seat.id },
    token: async (scope) => (await request("token", scope)).token,
  };
}
function outbox(q) {
  $("queued").textContent = q.pending;
  $("loss").textContent = q.dropped + " / " + q.storageErrors;
  $("queued").classList.toggle("warn", q.pending > 0);
}
async function flush() {
  if (!seat) return;
  if (watcher) {
    await watcher.flush();
    outbox(watcher.status());
  } else {
    outbox(await replayPending(delivery()));
  }
}
function events() {
  const started = !!room;
  shown("tunnel", !started && seat?.mode === "vpn");
  for (const id of ["source", "audioLabel"])
    shown(id, !started && seat.role !== "subscriber");
  shown("join", !started);
  shown("layoutLabel", seat.role !== "publisher");
  shown("adaptiveLabel", !started && seat.role !== "publisher");
  for (const id of ["mark", "leave"]) shown(id, started);
  shown(
    "video",
    started && seat.role !== "subscriber" && $("source").value !== "none",
  );
  shown("mic", started && seat.role !== "subscriber");
  shown("effects", started && seat.mode !== "direct");
  $("video").textContent = tx("Pause video");
  $("mic").textContent = $("audio").checked
    ? tx("Mute microphone")
    : tx("Enable microphone");
  if (!started) {
    shown("sound", false);
    $("tiles").replaceChildren();
    shown("empty", true);
    $("people").textContent = "0";
    $("profile").textContent =
      seat.mode === "direct"
        ? tx("Direct connection. Network controls are off.")
        : tx("Waiting to verify traffic in both directions");
  }
}
function update() {
  if (room) {
    $("people").textContent = room.remoteParticipants.size + 1;
    $("reconnects").textContent = reconnects;
  }
  if (watcher) outbox(watcher.status());
  const c = connection;
  if (!c || !room) return;
  const seconds = Math.ceil((c.ends - Date.now()) / 1000);
  const name =
    [...$("condition").options].find((o) => o.value === c.network)
      ?.textContent ||
    {
      clean: tx("Normal"),
      custom: tx("Custom conditions"),
      replay: tx("Trace replay"),
      slots: tx("Send opportunity replay"),
    }[c.network] ||
    c.network;
  $("profile").textContent =
    (c.mode === "direct"
      ? tx("Direct connection")
      : c.verified
        ? c.transport || tx("Relay verified")
        : tx("Verifying media path")) +
    " · " +
    name +
    (seconds > 0 ? " · " + seconds + tx(" s") : "");
  $("start").disabled = !c.verified;
}
async function refresh() {
  if (!seat || busy) return;
  busy = true;
  try {
    const data = await request("me");
    connection = (data.calls || []).find((c) => c.joinId === joinId);
    update();
  } catch (e) {
    if (e.message.includes("sign in")) {
      if (room) await leave();
      seat = null;
      shown("room", false);
      shown("logout", false);
      shown("login", true);
      say(tx("Access expired or revoked"));
    }
  } finally {
    busy = false;
  }
}
function show(a) {
  seat = a;
  shown("login", false);
  shown("room", true);
  shown("logout", true);
  seatLabels(a);
  events();
  void flush().catch(() => {});
  void refresh();
}
function seatLabels(a) {
  $("roomtitle").textContent = a.room;
  $("role").textContent = "QA ROOM   /   " + roles[a.role];
  $("identity").textContent =
    [a.name || a.id, a.runId, a.build].filter(Boolean).join(" · ") +
    tx(" · Access expires ") +
    new Date(a.expires * 1000).toLocaleString(locale(), { hourCycle: "h23" });
  $("mode").textContent = modes[a.mode];
}
action("deviceConfig", async () => {
  if (
    !confirm(
      tx(
        "Creating a new profile will immediately disable the previous one. Continue?",
      ),
    )
  )
    return;
  const res = await fetch("/qa/device", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: "{}",
    cache: "no-store",
  });
  if (!res.ok)
    throw Error(
      tx(
        "Could not generate a device profile. Try later or contact the operator.",
      ),
    );
  const a = document.createElement("a");
  const url = URL.createObjectURL(await res.blob());
  a.href = url;
  a.download = "lkqa.conf";
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 5000);
  say(tx("Import and enable lkqa in WireGuard"));
});
function source() {
  const cvs = document.createElement("canvas");
  cvs.width = 640;
  cvs.height = 360;
  const pen = cvs.getContext("2d");
  let n = 0;
  function draw() {
    n++;
    pen.fillStyle = "#10273d";
    pen.fillRect(0, 0, 640, 360);
    for (let i = 0; i < 46; i++) {
      pen.fillStyle = i % 7 ? "#199c9e" : "#f7bd54";
      const h = 32 + 100 * (0.5 + 0.5 * Math.sin(n / 7 + i / 3));
      pen.fillRect(43 + i * 12, 194 - h / 2, 7, h);
    }
    pen.fillStyle = "#ecf7fc";
    pen.font = "600 22px system-ui";
    pen.fillText("QA   /   " + seat.room, 42, 52);
    pen.font = "18px monospace";
    pen.fillText(
      new Date().toISOString().slice(11, 23) + "    frame " + n,
      42,
      316,
    );
  }
  draw();
  const timer = setInterval(draw, 66);
  const tr = cvs.captureStream(15).getVideoTracks()[0];
  pattern = () => {
    clearInterval(timer);
    tr.stop();
  };
  return tr;
}
// RemoteTrackPublication can detach all elements before TrackUnsubscribed.
// Retain our own element reference for removal during layout changes.
const tiles = new WeakMap();
function attach(track, p, local = false) {
  if (tiles.has(track)) detach(track);
  const el = track.attach();
  tiles.set(track, el);
  el.autoplay = true;
  el.playsInline = true;
  if (local || track.kind === Track.Kind.Video) el.muted = true;
  if (track.kind === Track.Kind.Audio) {
    $("tiles").append(el);
    return;
  }
  const tile = document.createElement("figure");
  const label = document.createElement("figcaption");
  label.textContent = p.name || p.identity;
  if (local) {
    const suffix = document.createElement("span");
    suffix.id = "local-label";
    suffix.textContent = tx(" · Local");
    label.append(suffix);
  }
  tile.append(el, label);
  $("tiles").append(tile);
  shown("empty", false);
}
function detach(tr) {
  const el = tiles.get(tr);
  if (el) {
    tiles.delete(tr);
    tr.detach(el);
    (el.closest("figure") || el).remove();
  }
  shown("empty", !$("tiles").querySelector("video"));
}
async function leave(failure) {
  const r = room,
    w = watcher,
    j = joinId;
  room = watcher = connection = joinId = null;
  pattern?.();
  pattern = null;
  events();
  if (w) {
    w.capture();
    await w.persist().catch(() => {});
  }
  if (r) await r.disconnect().catch(() => {});
  if (w) {
    await w.stop().catch(() => {});
    outbox(w.status());
  }
  if (j)
    await request("leave", { joinId: j, failure }).catch(() => {
      log(tx("Leave result could not be delivered · ") + j);
    });
  status("Left meeting");
}
// Make the subscribed set independent of scroll position in controlled tests.
// Keep people ahead of generated tracks, including when they join during a run.
function layout(r) {
  if (!r || room !== r || seat.role === "publisher") return;
  let remaining = Number($("layout").value);
  const users = [...r.remoteParticipants.values()];
  users.sort(
    (a, b) =>
      Number(a.identity.startsWith("bot-")) -
      Number(b.identity.startsWith("bot-")),
  );
  for (const participant of users) {
    for (const pub of participant.trackPublications.values()) {
      const wanted = pub.kind === Track.Kind.Audio || remaining-- > 0;
      if (wanted !== pub.isDesired) pub.setSubscribed(wanted);
    }
  }
}
$("layout").onchange = () => layout(room);
async function join() {
  if (room) return;
  const data = await request("join", {});
  joinId = data.joinId;
  reconnects = 0;
  let failure = "setup";
  try {
    const r = (room = new Room({
      adaptiveStream: $("adaptive").checked,
      dynacast: true,
    }));
    status("Connecting");
    watcher = observeRoom(r, {
      ...delivery(),
      joinId,
      platform: "qa-web",
      intervalMs: 2000,
      recorder: { intervalMs: 500, beforeMs: 60000, afterMs: 30000 },
      trace: rtcStats,
      diagnostics: observeRTC,
    });
    let ready = false;
    const refreshTracks = () => {
      if (ready) queueMicrotask(() => layout(r));
    };
    for (const ev of [
      RoomEvent.TrackPublished,
      RoomEvent.TrackUnpublished,
      RoomEvent.ParticipantDisconnected,
      RoomEvent.Reconnected,
    ])
      r.on(ev, refreshTracks);
    r.on(RoomEvent.TrackSubscribed, (t, _p, u) => attach(t, u));
    r.on(RoomEvent.TrackUnsubscribed, detach);
    r.on(RoomEvent.LocalTrackPublished, (p) => {
      if (p.track?.kind === Track.Kind.Video)
        attach(p.track, r.localParticipant, true);
    });
    r.on(RoomEvent.LocalTrackUnpublished, (p) => {
      if (p.track) detach(p.track);
    });
    r.on(RoomEvent.Reconnecting, () => {
      reconnects++;
      status("Reconnecting");
    });
    r.on(RoomEvent.SignalReconnecting, () => {
      reconnects++;
      status("Reconnecting signaling");
    });
    r.on(RoomEvent.Reconnected, () => {
      status("Recovered");
      void flush();
    });
    r.on(RoomEvent.AudioPlaybackStatusChanged, () =>
      shown("sound", !r.canPlaybackAudio),
    );
    r.on(RoomEvent.Disconnected, () => {
      if (room === r) void leave(ready ? undefined : "connect").catch(() => {});
    });
    failure = "connect";
    await r.connect(data.url, data.token, {
      autoSubscribe: false,
      rtcConfig: data.ice
        ? { iceServers: [data.ice], iceTransportPolicy: "relay" }
        : { iceServers: [] },
    });
    if (room !== r) return;
    ready = true;
    failure = "publish";
    layout(r);
    if (seat.role !== "subscriber") {
      if ($("source").value === "pattern")
        await r.localParticipant.publishTrack(source(), {
          source: Track.Source.Camera,
          simulcast: false,
          videoCodec: "vp8",
          videoEncoding: { maxBitrate: 650000, maxFramerate: 15 },
        });
      if ($("source").value === "camera")
        await r.localParticipant.setCameraEnabled(true);
      if ($("audio").checked)
        await r.localParticipant.setMicrophoneEnabled(true);
    }
    failure = "observer";
    events();
    status("Connected");
    log(tx("Session ") + joinId);
    await watcher.flush();
    await refresh();
  } catch (e) {
    if (joinId === data.joinId) await leave(failure);
    throw Error(
      tx(
        "Could not join. Check certificates, device permissions and connectivity · ",
      ) + e.name,
    );
  }
}
async function apply(name) {
  const seconds = Number($("duration").value);
  if (!Number.isInteger(seconds) || seconds < 1 || seconds > 60)
    throw Error(tx("Enter 1 to 60 seconds"));
  await request("profile", { joinId, name, seconds });
  log(
    name === "clean"
      ? tx("Network recovery requested")
      : tx("Network test started · ") + name,
  );
  await refresh();
  if (name === "clean") await flush();
}
$("signin").onsubmit = async (e) => {
  e.preventDefault();
  const btn = e.target.querySelector("button");
  btn.disabled = true;
  try {
    const a = await request("login", {
      name: $("name").value.trim(),
      code: $("code").value.trim(),
    });
    $("code").value = "";
    show(a.seat);
  } catch {
    say(
      tx(
        "Invalid, redeemed or expired invitation. Request a new one from the operator.",
      ),
    );
  } finally {
    btn.disabled = false;
  }
};
action("join", join);
action("leave", leave);
action("mic", async () => {
  const p = room.localParticipant;
  await p.setMicrophoneEnabled(!p.isMicrophoneEnabled);
  $("mic").textContent = p.isMicrophoneEnabled
    ? tx("Mute microphone")
    : tx("Enable microphone");
});
action("sound", () => room.startAudio());
action("video", async () => {
  const tr = room.localParticipant.getTrackPublication(
    Track.Source.Camera,
  )?.track;
  if (!tr) return;
  if (tr.isMuted) await tr.unmute();
  else await tr.mute();
  $("video").textContent = tr.isMuted ? tx("Resume video") : tx("Pause video");
});
action("start", () => apply($("condition").value));
action("reset", () => apply("clean"));
action("mark", async () => {
  watcher.capture();
  await watcher.sample();
  await watcher.persist();
  log(tx("Issue window saved · ") + joinId);
  await request("mark", { joinId });
  void flush();
  say(
    tx(
      "Issue marked. Samples following the incident will continue to be saved.",
    ),
  );
});
action("flush", async () => {
  await flush();
  say(tx("Upload retried. Check the pending count."));
});
action("logout", async () => {
  if (room) await leave();
  await request("logout", {});
  location.replace("/");
});
window.addEventListener("online", () => void flush().catch(() => {}));
document.addEventListener("visibilitychange", () => {
  if (document.hidden) void watcher?.persist();
});
async function init() {
  const code = new URLSearchParams(location.hash.slice(1)).get("invite");
  if (code) {
    $("code").value = code;
    history.replaceState(null, "", "/");
  }
  const info = await fetch("/healthz").then((r) => r.json());
  shown("manage", info.operator);
  try {
    const a = await request("me");
    show(a.seat);
  } catch {
    shown("login", true);
  }
  setInterval(refresh, 2000);
  setInterval(update, 500);
}
bindLanguage(() => {
  if (stateLabel) $("state").textContent = tx(stateLabel);
  if (!seat) return;
  seatLabels(seat);
  if (!room) {
    events();
    return;
  }
  const local = room.localParticipant;
  if ($("local-label")) $("local-label").textContent = tx(" · Local");
  $("video").textContent = local.getTrackPublication(Track.Source.Camera)?.track
    ?.isMuted
    ? tx("Resume video")
    : tx("Pause video");
  $("mic").textContent = local.isMicrophoneEnabled
    ? tx("Mute microphone")
    : tx("Enable microphone");
  update();
});
init().catch(() => say(tx("Could not load the test service")));
