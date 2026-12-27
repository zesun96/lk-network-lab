"""Decode one live subscription per direction without keeping any media."""

from hashlib import sha256
import threading
import time

from stack import REGIONS, run

FRAME_BYTES = 320 * 180 * 3 // 2


class Decoders:
    def __init__(self, stack):
        self.frames = {}
        self.workers = []
        ports = set()
        for i, src in enumerate(REGIONS):
            for j, dst in enumerate(REGIONS):
                name = src + ">" + dst
                port = str(26000 + 3*i + j)
                ports.add("127.0.0.1:" + port)
                self.frames[name] = []
                proc = stack.spawn(
                    "decode-" + src + "-" + dst, "/usr/bin/gst-launch-1.0", "-q",
                    "udpsrc", "address=127.0.0.1", "port=" + port,
                    "caps=application/x-rtp,media=video,encoding-name=VP8,clock-rate=90000,payload=96",
                    "!", "rtpjitterbuffer", "latency=120", "!", "rtpvp8depay",
                    "!", "vp8dec", "!", "video/x-raw,format=I420,width=320,height=180",
                    "!", "fdsink", "fd=1", "sync=false", stream="frames")
                self.workers.append(proc)
                threading.Thread(target=self.drain, args=(proc.stdout, self.frames[name]),
                                 daemon=True).start()
        for _ in range(60):
            if any(p.poll() is not None for p in self.workers):
                raise RuntimeError("VP8 decoder failed to start")
            if ports.issubset(run("ss", "-Hlun").split()):
                return
            time.sleep(.1)
        raise TimeoutError("decoder sockets not ready")

    @staticmethod
    def drain(pipe, frames):
        while True:
            frame = pipe.read(FRAME_BYTES)
            if len(frame) != FRAME_BYTES:
                return
            frames.append((time.time_ns() // 1_000_000, sha256(frame).digest()))

    def report(self, start, end, recovery=False, resume_after=None):
        # Compare each decoded frame to the same source's clean local output.
        # The eight-second fixture repeats with a keyframe every second.
        rows = {}
        for name, stream in self.frames.items():
            src = name.split(">")[0]
            local = {h for t, h in self.frames[src + ">" + src][:] if t <= end}
            frames = [(t, h) for t, h in stream[:] if start <= t <= end]
            at = [start] + [t for t, _ in frames] + [end]
            matching = [t for t, h in frames if h in local]
            row = {"frames": len(frames), "matching": len(matching),
                   "distinct": len({h for _, h in frames}),
                   "maxGapMs": max(b-a for a, b in zip(at, at[1:]))}
            if recovery:
                # A frame buffered just before SIGKILL may still be delivered
                # after the trigger. It cannot represent restored forwarding.
                boundary = (resume_after or {}).get(name, start)
                first = next((t for t in matching if t >= boundary), None)
                before = [t for t, h in stream[:] if t < boundary and h in local]
                row["matchingByMs"] = first - start if first is not None else None
                row["matchingGapMs"] = first - before[-1] if before and first is not None else None
            rows[name] = row
        return rows


def decode_ok(rows):
    return len(rows) == 9 and all(r["frames"] >= 65 and r["matching"] >= 65
                                  and r["distinct"] >= 60 for r in rows.values())
