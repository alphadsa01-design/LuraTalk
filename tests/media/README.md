# Local media integration tests

Start the self-hosted stack on a dedicated test machine and database. Use a high `RATE_LIMIT_PER_MIN` in that test deployment, because synthetic clients share one source IP. These commands create anonymous accounts and calls in the database.

## Browser media smoke test

Install a Chromium browser using Playwright or set `CHROME_EXECUTABLE_PATH` to an existing Chrome installation. Run from the repository root:

```sh
npm --prefix tests/media/browser ci
AIRTAK_TEST_URL=http://localhost:3000 node tests/media/browser/smoke.mjs
```

This opens two isolated browser contexts with Chromium's virtual device inputs. It checks live bidirectional audio packets and nonzero decoded audio energy, captures a test display, checks decoded video in the other browser, starts a second share, stops each share, and ends the call.

## 1,500 WebRTC participants

Create a short deterministic video-only test pattern with FFmpeg. The probe uses standard Opus silence packets for continuous audio transport and independently counts the received audio packets and screen frames for each participant.

```sh
ffmpeg -f lavfi -i 'testsrc2=size=640x360:rate=10' -t 2 -an \
  -c:v libvpx -threads 1 -b:v 500k -deadline realtime -g 10 -f ivf /tmp/airtalk-screen.ivf
go -C tests/media run . -base http://localhost:3000 -count 1500 -ramp 48 \
  -hold 25s -fixture /tmp/airtalk-screen.ivf
```

At full scale the harness opens 1,500 authenticated AirTalk WebSockets and joins 750 LiveKit rooms. Each participant publishes audio and receives its peer's audio. One participant per room publishes a 640×360 screen stream at 10 fps. The probe validates each receiving stream and reports minimum and median packet or frame counts. This workload does not model 1,500 simultaneous browsers rendering 1080p screen shares. For a production capacity test, run the Go probe and services on separate hosts.
