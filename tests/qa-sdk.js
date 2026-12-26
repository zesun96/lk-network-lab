// Minimal consumer of the published SDK adapter for the opt-in browser test.
// Use the same-origin test page and a subscriber seat without hardware devices.
import { Room, RoomEvent, Track } from "livekit-client";
import { createQAClient } from "observer/qa.js";

const config = { endpoint: location.origin };
let client, call, session;
window.adapterTest = {
  async connect(code) {
    client = createQAClient(config);
    const login = await client.signIn(code, "SDK QA");
    session = login.session;
    // Exercise the adapter's pre-SID failure path without dropping host traffic.
    const interrupted = new Room();
    const synthetic = new Error("synthetic early join failure");
    interrupted.connect = async () => {
      throw synthetic;
    };
    let failed = false;
    try {
      await client.connect(interrupted);
    } catch (e) {
      if (e !== synthetic) throw e;
      failed = true;
    }
    if (!failed) throw Error("early failure was not propagated");
    const room = new Room({ adaptiveStream: false });
    room.on(RoomEvent.TrackSubscribed, (t) => {
      if (t.kind !== Track.Kind.Video) return;
      const el = t.attach();
      el.playsInline = true;
      el.muted = true;
      el.autoplay = true;
      document.body.append(el);
    });
    call = await client.connect(room, {
      platform: "qa-sdk",
      intervalMs: 1500,
      recorder: { intervalMs: 500, beforeMs: 5000, afterMs: 3000 },
    });
    return { join: call.joinId, user: login.seat.id };
  },
  async condition() {
    const before = await call.status();
    if (!before?.verified) return false;
    await call.mark();
    await call.apply("delay", 3);
    return (await call.status())?.network === "delay";
  },
  async leave() {
    await call.apply("clean");
    await call.observer.flush();
    await call.leave();
    const resumed = createQAClient(config);
    const seat = await resumed.resume(session);
    const result = await resumed.replay();
    await resumed.signOut();
    return {
      user: seat.id,
      pending: result.pending,
      storageErrors: result.storageErrors,
      dropped: result.dropped,
    };
  },
};
