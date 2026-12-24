import { test } from 'node:test';
import assert from 'node:assert/strict';

test('socket reconnects, authenticates without a URL token, and honors disconnect', async () => {
  const sockets = [];
  const timers = new Map();
  let timerId = 0;
  const originalTimeout = globalThis.setTimeout;
  const originalClearTimeout = globalThis.clearTimeout;
  globalThis.window = {
    location: { hostname: 'localhost', protocol: 'http:', origin: 'http://localhost:3000' },
    addEventListener() {},
  };
  const originalSocket = globalThis.WebSocket;
  globalThis.WebSocket = class {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 3;

    constructor(url, protocols) {
      Object.assign(this, { url, protocols, readyState: WebSocket.CONNECTING, messages: [] });
      sockets.push(this);
    }
    send(message) { this.messages.push(JSON.parse(message)); }
    open() { this.readyState = WebSocket.OPEN; this.onopen(); }
    close() { this.readyState = WebSocket.CLOSED; this.onclose(); }
  };
  globalThis.setTimeout = (callback) => {
    timers.set(++timerId, callback);
    return timerId;
  };
  globalThis.clearTimeout = (id) => timers.delete(id);

  try {
    const { socketClient } = await import('../apps/web/src/lib/socket.ts');
    socketClient.connect('test-session');
    assert.equal(sockets[0].url.search, '');
    assert.deepEqual(sockets[0].protocols, ['aura-auth', 'test-session']);
    socketClient.joinQueue('text', {});
    sockets[0].open();
    assert.equal(sockets[0].messages[0].type, 'queue:join');
    sockets[0].close();

    const [entry] = timers.entries();
    assert.ok(entry, 'first connection schedules a reconnect');
    timers.delete(entry[0]);
    entry[1]();
    assert.equal(sockets.length, 2);
    sockets[1].open();
    assert.equal(sockets[1].messages.length, 0, 'old messages are not replayed');

    socketClient.connect('another-session');
    assert.equal(sockets.length, 3);
    assert.equal(sockets[2].protocols[1], 'another-session');
    socketClient.disconnect();
    assert.equal(timers.size, 0);
  } finally {
    delete globalThis.window;
    globalThis.WebSocket = originalSocket;
    globalThis.setTimeout = originalTimeout;
    globalThis.clearTimeout = originalClearTimeout;
  }
});
