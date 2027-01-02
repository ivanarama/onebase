const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "worker.js"), "utf8");
const origin = "https://example.test:8443";
const listeners = {};
const registered = {};
const closed = [];
const event = (name) => ({ addListener(handler) { listeners[name] = handler; } });

vm.runInNewContext(source, {
  URL,
  chrome: {
    runtime: { id: "extension", onMessage: event("message"), getManifest: () => ({ host_permissions: [origin + "/*"] }) },
    storage: { session: {
      set: async (entries) => Object.assign(registered, entries),
      get: async (key) => ({ [key]: registered[key] }),
      remove: async (key) => delete registered[key],
    } },
    tabs: { onRemoved: event("removed"), remove: async (id) => closed.push(id) },
    webRequest: { onBeforeRedirect: event("redirect") },
  },
});

test("only an eligible redirect in a registered app tab closes that tab", async () => {
  const sender = { id: "extension", frameId: 0, tab: { id: 17 }, origin, url: origin + "/login#onebase-launcher-window" };
  const message = { type: "registerOneBaseWindow" };
  for (const badSender of [
    { ...sender, frameId: 1 },
    { ...sender, origin: "https://example.test:9443" },
    { ...sender, url: origin + "/login" },
  ]) assert.equal(listeners.message(message, badSender, () => undefined), undefined);

  assert.equal(await new Promise((resolve) => listeners.message(message, sender, resolve)), true);
  const request = {
    type: "main_frame", frameId: 0, method: "POST", statusCode: 302,
    tabId: 17, initiator: origin, url: origin + "/logout", redirectUrl: origin + "/login",
  };
  for (const badRequest of [
    { ...request, tabId: 22 },
    { ...request, method: "GET" },
    { ...request, frameId: 1 },
    { ...request, initiator: "https://example.test:9443" },
    { ...request, redirectUrl: "https://example.test:9443/login" },
  ]) listeners.redirect(badRequest);
  await Promise.resolve();
  assert.deepEqual(closed, []);

  listeners.redirect(request);
  await Promise.resolve();
  assert.deepEqual(closed, [17]);
  listeners.removed(17);
  listeners.redirect(request);
  await Promise.resolve();
  assert.deepEqual(closed, [17]);
});
