import assert from 'node:assert/strict';
import { chromium } from 'playwright-core';

const base = process.env.AIRTAK_TEST_URL || 'http://localhost:3030';
const chrome = await chromium.launch({
  executablePath: process.env.CHROME_EXECUTABLE_PATH,
  headless: true,
  args: [
    '--use-fake-device-for-media-stream',
    '--use-fake-ui-for-media-stream',
    '--auto-select-tab-capture-source-by-title=AirTalk media test fixture',
    '--autoplay-policy=no-user-gesture-required',
    '--disable-background-timer-throttling',
  ],
});
const browserErrors = [];
const appPages = [];
async function participant() {
  const context = await chrome.newContext({ permissions: ['microphone'] });
  await context.addInitScript(() => {
    window.airtalkProbe = { pcs: [], captures: [] };
    window.RTCPeerConnection = new Proxy(window.RTCPeerConnection, {
      construct(target, args, newTarget) {
        const pc = Reflect.construct(target, args, newTarget);
        window.airtalkProbe.pcs.push(pc);
        return pc;
      },
    });
    const original = navigator.mediaDevices.getDisplayMedia.bind(navigator.mediaDevices);
    navigator.mediaDevices.getDisplayMedia = async (...args) => {
      try {
        const stream = await original(...args);
        const track = stream.getVideoTracks()[0];
        window.airtalkProbe.captures.push({ settings: track.getSettings() });
        return stream;
      } catch (error) {
        window.airtalkProbe.captures.push({ error: error.name, message: error.message });
        throw error;
      }
    };
  });
  await context.route('**/airtalk-media-fixture', (route) => route.fulfill({
    contentType: 'text/html',
    body: '<title>AirTalk media test fixture</title><style>body{margin:0;background:#123}strong{display:block;width:70%;color:white;font:72px sans-serif;padding:8%;background:#365;animation:pulse 1s infinite alternate}@keyframes pulse{to{transform:translateX(20%);background:#d45}}</style><strong>AirTalk screen sharing test</strong>',
  }));
  const fixture = await context.newPage();
  await fixture.goto(base + '/airtalk-media-fixture');
  const page = await context.newPage();
  appPages.push(page);
  page.on('pageerror', (error) => browserErrors.push(error.message));
  page.on('console', (message) => {
    if (message.type() === 'error' || message.type() === 'warning') {
      const redacted = message.text().replace(/eyJ[A-Za-z0-9_.-]{15,}/g, '[redacted]');
      if (!redacted.includes('Failed to load resource: net::ERR_ABORTED')) browserErrors.push(redacted.slice(0, 400));
    }
  });
  return page;
}
async function stats(page) {
  return page.evaluate(async () => {
    const summary = { audioRx: 0, audioEnergy: 0, videoRx: 0, videoFrames: 0, audioTx: 0,
      videoTx: 0, connected: 0, captures: window.airtalkProbe.captures,
      videoElements: [...document.querySelectorAll('video')].map(v => ({ width: v.videoWidth, height: v.videoHeight })),
      messages: [...document.querySelectorAll('[role=status]')].map(e => e.textContent) };
    for (const pc of window.airtalkProbe.pcs) {
      if (pc.connectionState === 'connected') summary.connected++;
      for (const s of (await pc.getStats()).values()) {
        if (s.type === 'inbound-rtp' && s.kind === 'audio') {
          summary.audioRx += s.packetsReceived || 0;
          summary.audioEnergy += s.totalAudioEnergy || 0;
        }
        if (s.type === 'inbound-rtp' && s.kind === 'video') {
          summary.videoRx += s.packetsReceived || 0;
          summary.videoFrames += s.framesDecoded || 0;
        }
        if (s.type === 'outbound-rtp' && s.kind === 'audio') summary.audioTx += s.packetsSent || 0;
        if (s.type === 'outbound-rtp' && s.kind === 'video') summary.videoTx += s.packetsSent || 0;
      }
    }
    return summary;
  });
}
async function until(pred, waitMs = 18000) {
  const deadline = Date.now() + waitMs;
  let item;
  do {
    item = await pred();
    if (item) return item;
    await new Promise(r => setTimeout(r, 250));
  } while (Date.now() < deadline);
  throw new Error('Media condition did not complete');
}
try {
  const [a, b] = await Promise.all([participant(), participant()]);
  await a.goto(base + '/match?mode=voice', { waitUntil: 'networkidle' });
  await b.goto(base + '/match?mode=voice', { waitUntil: 'networkidle' });
  await Promise.all(appPages.map(page => page.getByTitle('Share Screen', { exact: true }).waitFor({ timeout: 20000 })));
  const voice = await until(async () => {
    const current = await Promise.all(appPages.map(stats));
    return current.every(s => s.audioRx >= 30 && s.audioTx >= 30 && s.audioEnergy > 0) && current;
  });
  console.log('Bidirectional microphone audio:', JSON.stringify(voice));
  await a.bringToFront();
  await a.getByTitle('Share Screen', { exact: true }).click();
  const video = await until(async () => {
    const current = await stats(b);
    return current.videoFrames >= 5 && current.videoElements.some(v => v.width > 0) && current;
  });
  console.log('Display capture decoded and displayed by peer:', JSON.stringify({ publisher: await stats(a), subscriber: video }));
  if (process.env.AIRTAK_CAPTURE_FIXTURE) {
    const cdp = await b.context().newCDPSession(b);
    await cdp.send('Page.bringToFront');
    await b.locator('video').screenshot({ path: process.env.AIRTAK_CAPTURE_FIXTURE });
    await cdp.detach();
  }

  await b.bringToFront();
  await b.getByTitle('Share Screen', { exact: true }).click();
  await until(async () => (await stats(a)).videoFrames >= 5);
  await a.bringToFront();
  await a.getByTitle('Stop Screen Sharing', { exact: true }).first().click();
  await a.getByTitle('Share Screen', { exact: true }).waitFor();
  const afterStop = await stats(a);
  await until(async () => {
    const current = await stats(a);
    return current.videoFrames > afterStop.videoFrames + 2 && current.videoElements.some(v => v.width > 0);
  });
  assert.ok((await stats(b)).audioRx >= voice[1].audioRx);
  console.log('Both peers shared concurrently; stopping A left B’s video and both audio paths active.');
  await b.getByTitle('Stop Screen Sharing', { exact: true }).first().click();
  await b.getByTitle('Share Screen', { exact: true }).waitFor();
  await until(async () => await a.locator('video').count() === 0 && await b.locator('video').count() === 0);
  await a.getByTitle('End Conversation', { exact: true }).click();
  await a.waitForURL(base + '/');
  console.log('Stopping both shares and ending the call passed.');
} catch (error) {
  for (const page of appPages) console.log('Browser probe state:', JSON.stringify(await stats(page).catch(() => null)));
  console.log('Browser messages:', JSON.stringify(browserErrors));
  throw error;
} finally {
  await chrome.close();
}
