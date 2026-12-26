# LiveKit Network Lab

Reproduce network incidents in isolated LiveKit calls. Edit shared paths, replay measured conditions and compare reconnects, frame gaps and retransmissions across builds.

With the [observer and browser prerequisites](docs/guide.md#build) in place, run the following from this repository.

```sh
node scripts/build-session.mjs
go run ./cmd/lab serve
```

Open [the lab](http://127.0.0.1:18791/). All test media stays on loopback.

[Setup and replay](docs/guide.md) · [简体中文](docs/guide.zh-CN.md)
