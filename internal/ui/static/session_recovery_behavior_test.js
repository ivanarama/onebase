const assert = require('node:assert/strict');
const fs = require('node:fs');
const test = require('node:test');
const vm = require('node:vm');

const source = fs.readFileSync('static/ui.js', 'utf8');
const sessionStart = source.indexOf('var obMessagesRequest = null;');
const sessionEnd = source.indexOf('\n(function () {', sessionStart);
const streamStart = source.indexOf('  var sseOpened = false;');
const streamEnd = source.indexOf('  // Вкладочная оболочка', streamStart);
assert.ok(sessionStart >= 0 && sessionEnd > sessionStart && streamStart >= 0);
assert.ok(streamEnd > streamStart);
const recovery = source.slice(sessionStart, sessionEnd) +
  source.slice(streamStart, streamEnd);

function fixture(fetchResponse, pathname = '/ui') {
  const calls = [];
  const navigations = [];
  const streams = [];
  const timers = [];
  class EventSource {
    static CLOSED = 2;
    static CONNECTING = 0;
    constructor(url) {
      this.url = url;
      this.readyState = EventSource.CONNECTING;
      this.closeCalls = 0;
      streams.push(this);
    }
    close() {
      this.closeCalls++;
      this.readyState = EventSource.CLOSED;
    }
  }
  const context = vm.createContext({
    EventSource,
    window: { location: { pathname, replace: url => navigations.push(url) } },
    fetch(url, options) {
      calls.push({url, options});
      return fetchResponse();
    },
    setTimeout(callback, delay) {
      timers.push({callback, delay});
      return timers.length;
    }
  });
  vm.runInContext(recovery, context);
  return {context, calls, navigations, streams, timers};
}

function response(status, data = {messages: []}) {
  return {status, ok: status >= 200 && status < 300, json: async () => data};
}

test('message poll redirects once on 401, closes the stream and stops requests', async () => {
  const f = fixture(() => Promise.resolve(response(401)));
  f.context.connect();
  const first = f.context.obFetchMessages();
  assert.equal(first, f.context.obFetchMessages());
  assert.equal(await first, null);
  assert.deepEqual(f.navigations, ['/login']);
  assert.equal(f.streams[0].closeCalls, 1);
  assert.equal(await f.context.obFetchMessages(), null);
  assert.equal(f.calls.length, 1);
  assert.equal(f.calls[0].url, '/ui/messages');
  assert.equal(f.calls[0].options.cache, 'no-store');
});

test('terminal SSE error confirms 401 even between message polls', async () => {
  const f = fixture(() => Promise.resolve(response(401)));
  f.context.connect();
  const stream = f.streams[0];
  stream.readyState = 2;
  await stream.onerror();
  assert.deepEqual(f.navigations, ['/login']);
  assert.equal(f.calls.length, 1);
  assert.equal(f.timers.length, 0);
});

test('terminal SSE response has one delayed reconnect while a session is valid', async () => {
  const f = fixture(() => Promise.resolve(response(200)));
  f.context.connect();
  const stream = f.streams[0];
  assert.equal(stream.url, '/ui/events');
  stream.readyState = 2;
  await Promise.all([stream.onerror(), stream.onerror()]);
  assert.equal(f.calls.length, 1);
  assert.deepEqual(f.navigations, []);
  assert.equal(f.timers.length, 1);
  assert.equal(f.timers[0].delay, 3000);
  f.timers[0].callback();
  assert.equal(f.streams.length, 2);
});

test('a document outside /ui stays in place on an unauthorized message poll', async () => {
  const f = fixture(() => Promise.resolve(response(401)), '/standalone');
  f.context.connect();
  const stream = f.streams[0];
  stream.readyState = 2;
  await stream.onerror();
  assert.equal(f.calls.length, 0);
  assert.equal(await f.context.obFetchMessages(), null);
  assert.deepEqual(f.navigations, []);
  assert.equal(stream.closeCalls, 0);
});

test('network failure respects native SSE reconnect and does not open login', async () => {
  const f = fixture(() => Promise.reject(new Error('offline')));
  f.context.connect();
  await f.streams[0].onerror();
  assert.deepEqual(f.navigations, []);
  assert.equal(f.timers.length, 0);
  assert.equal(f.streams.length, 1);
});

test('503 and malformed JSON leave polling active without redirecting', async () => {
  const replies = [response(503), {...response(200), json: async () => { throw new Error('bad JSON'); }}, response(200)];
  const f = fixture(() => Promise.resolve(replies.shift()));
  assert.equal(await f.context.obFetchMessages(), null);
  assert.equal(await f.context.obFetchMessages(), null);
  assert.deepEqual(await f.context.obFetchMessages(), {messages: []});
  assert.equal(f.calls.length, 3);
  assert.deepEqual(f.navigations, []);
});
const offline = fs.readFileSync('pwa/offline.html', 'utf8');
const offlineScript = offline.match(/<script>([\s\S]+?)<\/script>/)[1];

function offlineFixture(fetchResponse, pathname = '/offline.html') {
  const calls = [];
  const navigations = [];
  const timers = new Map();
  const button = {addEventListener(name, callback) { this[name] = callback; }};
  const document = {hidden: false, getElementById: () => button, addEventListener() {}};
  const location = {pathname, href: 'https://onebase.test' + pathname, replace: url => navigations.push(url)};
  let nextTimer = 0;
  vm.runInNewContext(offlineScript, {
    document, location, AbortController,
    window: {addEventListener() {}},
    fetch(url, options) {
      calls.push({url, options});
      return fetchResponse(options.signal);
    },
    setTimeout(callback, delay) {
      timers.set(++nextTimer, {callback, delay});
      return nextTimer;
    },
    clearTimeout(id) { timers.delete(id); }
  });
  return {button, calls, navigations, timers};
}

test('offline Retry checks the network once and sends an expired session to login', async () => {
  const f = offlineFixture(() => Promise.resolve(response(401)));
  const attempt = f.button.click();
  f.button.click();
  await attempt;
  assert.equal(f.calls.length, 1);
  assert.equal(f.calls[0].url, '/ui/messages');
  assert.equal(f.calls[0].options.cache, 'no-store');
  assert.deepEqual(f.navigations, ['/login']);
  assert.equal(f.timers.size, 0);
});

test('visible offline page retries automatically and returns to a working page', async () => {
  const f = offlineFixture(() => Promise.resolve(response(200)), '/ui/form');
  const [wake] = f.timers.values();
  assert.equal(wake.delay, 3000);
  await wake.callback();
  assert.deepEqual(f.navigations, ['https://onebase.test/ui/form']);
});

test('offline request times out and makes Retry available again', async () => {
  const f = offlineFixture(signal => new Promise((resolve, reject) => {
    signal.addEventListener('abort', () => reject(new Error('timeout')));
  }));
  const attempt = f.button.click();
  const [timeout] = f.timers.values();
  assert.equal(timeout.delay, 8000);
  timeout.callback();
  await attempt;
  assert.equal(f.button.disabled, false);
  assert.deepEqual(f.navigations, []);
  assert.equal([...f.timers.values()].at(-1).delay, 10000);
});