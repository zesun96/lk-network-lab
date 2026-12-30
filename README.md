# LiveKit Network Lab

Reproduce network incidents in isolated LiveKit calls. Edit shared paths, replay measured conditions and compare reconnects, frame gaps and retransmissions across builds.

![English scenario editor with the publisher, impaired Wi-Fi downlink, test SFU and three timed changes](docs/images/burst-loss.png)

In **Burst loss and recovery**, the viewer's downlink deteriorates at 4 and 10 seconds, then clears at 17 seconds.

With the [observer and browser prerequisites](docs/guide.md#build) in place, run the following from this repository.

```sh
node scripts/build-session.mjs
go run ./cmd/lab serve
```

Open [the local lab](http://127.0.0.1:18791/). The optional [LAN portal](docs/qa.md) adds tester access, multi-room load tests and Linux network isolation.

[PVE virtual network](docs/pve.md) · [Devices, topology and Wi-Fi lab](docs/physical.md) · [Setup and replay](docs/guide.md) · [Chinese guide](docs/guide.zh-CN.md) · [Architecture and validation](docs/architecture.zh-CN.md) · [Cluster trace](docs/mesh-trace.md) · [SFU cascading](docs/cascade.zh-CN.md)
