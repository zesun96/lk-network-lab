// This page is only served on an ephemeral, loopback-only test origin.
import { Room, RoomEvent, Track, version } from "livekit-client";
import { observeRoom } from "observer/index.js";
import { rtcStats } from "observer/rtcstats.js";
import { observeRTC } from "observer/observertc.js";

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const screens = [];
const rooms = new Map();
let secret,
  start = 0;
function frame(c, n) {
  const now = Date.now();
  if (start) c.gap = Math.max(c.gap, now - Math.max(start, c.lastFrame));
  c.received += n;
  c.lastFrame = now;
}
async function request(path, value) {
  const response = await fetch("/" + path, {
    method: value ? "POST" : "GET",
    headers: {
      "X-Lab-Session": secret || "bootstrap",
      "Content-Type": "application/json",
    },
    body: value ? JSON.stringify(value) : undefined,
    cache: "no-store",
  });
  if (!response.ok) throw Error("Control request failed");
  if (response.status !== 204) return response.json();
}
function videoSource(index) {
  const canvas = document.createElement("canvas");
  canvas.width = 640;
  canvas.height = 360;
  document.body.append(canvas);
  const pen = canvas.getContext("2d", { alpha: false });
  let frame = 0;
  function draw() {
    const t = frame++;
    pen.fillStyle = "#102239";
    pen.fillRect(0, 0, 640, 360);
    for (let i = 0; i < 128; i++) {
      pen.fillStyle = "hsl(" + ((i * 53 + index * 60) % 360) + " 65% 55%)";
      pen.fillRect(
        ((i * 141 + t * ((i % 7) + 1)) % 680) - 40,
        ((i * 79 + t * ((i % 4) + 1)) % 400) - 40,
        36,
        32,
      );
    }
    pen.fillStyle = "#0f1d30";
    pen.fillRect(16, 16, 250, 42);
    pen.font = "bold 24px monospace";
    pen.fillStyle = "#ffffff";
    pen.fillText("LAB " + index + "  " + t, 28, 45);
  }
  draw();
  const timer = setInterval(draw, 66);
  const stream = canvas.captureStream(15);
  const track = stream.getVideoTracks()[0];
  screens.push(() => {
    clearInterval(timer);
    track.stop();
  });
  return track;
}

async function join(c, i) {
  const room = new Room({ adaptiveStream: false, dynacast: false });
  const client = {
    room,
    id: c.id,
    role: c.role,
    received: 0,
    lastFrame: 0,
    gap: 0,
    source: new Map(),
  };
  rooms.set(c.id, client);
  client.observer = observeRoom(room, {
    endpoint: location.origin,
    joinId: c.id,
    platform: "lab-web",
    intervalMs: 1000,
    recorder: { intervalMs: 500 },
    diagnostics: observeRTC,
    trace: rtcStats,
    token: async () => secret,
  });
  room.on(RoomEvent.TrackSubscribed, (track, pub) => {
    if (track.kind !== Track.Kind.Video) return;
    const video = document.createElement("video");
    video.muted = true;
    video.autoplay = true;
    video.playsInline = true;
    document.body.append(video);
    track.attach(video);
    const v = { track, video, frameCount: 0 };
    client.source.set(pub.trackSid, v);
    if (video.requestVideoFrameCallback) {
      const onFrame = () => {
        if (client.source.get(pub.trackSid) !== v) return;
        frame(client, 1);
        video.requestVideoFrameCallback(onFrame);
      };
      video.requestVideoFrameCallback(onFrame);
    }
  });
  room.on(RoomEvent.TrackUnsubscribed, (track, pub) => {
    const v = client.source.get(pub.trackSid);
    if (v) {
      track.detach(v.video);
      v.video.remove();
      client.source.delete(pub.trackSid);
    }
  });
  await room.connect(c.signal, c.token, {
    autoSubscribe: c.role !== "publisher",
    rtcConfig: { iceServers: [c.ice], iceTransportPolicy: "relay" },
  });
  if (c.role !== "subscriber")
    await room.localParticipant.publishTrack(videoSource(i), {
      source: Track.Source.Camera,
      simulcast: false,
      videoCodec: "vp8",
      videoEncoding: { maxBitrate: 900000, maxFramerate: 15 },
    });
  return client;
}

async function probe(c) {
  for (const v of c.source.values()) {
    if (v.video.requestVideoFrameCallback) continue;
    const stats = await v.track.getRTCStatsReport().catch(() => null);
    stats?.forEach((x) => {
      if (x.type === "inbound-rtp" && x.framesDecoded > v.frameCount) {
        frame(c, x.framesDecoded - v.frameCount);
        v.frameCount = x.framesDecoded;
      }
    });
  }
  return {
    id: c.id,
    sid: c.room.localParticipant.sid,
    frames: c.received,
    lastFrame: c.lastFrame,
    state: c.room.state,
    gapMs: c.gap,
  };
}

let phase = "bootstrap";
async function run() {
  const config = await request("config");
  secret = config.secret;
  phase = "join";
  const clients = await Promise.all(config.clients.map(join));
  phase = "first-frame";
  let ready = false,
    after = 0;
  while (true) {
    const peers = await Promise.all(clients.map(probe));
    if (
      !ready &&
      clients.every((c) => c.role === "publisher" || c.received >= 2)
    ) {
      ready = true;
      phase = "run";
    }
    const state = await request("pulse", {
      peers,
      ready,
      after,
      version,
      at: Date.now(),
    });
    if (state.stop) break;
    if (state.start) start = state.start;
    for (const action of state.actions || []) {
      after = action.seq;
      const target = rooms.get(action.peer);
      target.room
        .simulateScenario(action.action)
        .catch(() => request("error", { phase: "action" }));
    }
    await sleep(200);
  }
  phase = "drain";
  screens.forEach((stop) => stop());
  await Promise.all(
    clients.map(async (c) => {
      c.observer.capture();
      await c.observer.sample();
      await c.observer.flush();
      await c.room.disconnect();
      await c.observer.stop();
    }),
  );
  await request("done", { ok: true });
}
run().catch(async (e) => {
  const safe = [
    "TypeError",
    "NotAllowedError",
    "ConnectionError",
    "ReferenceError",
    "InvalidStateError",
  ].includes(e.name)
    ? e.name
    : "Error";
  await request("error", { phase: phase + " " + safe }).catch(() => {});
});
