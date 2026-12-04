const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const script = fs.readFileSync(path.join(__dirname, "enterprise_logout.js"), "utf8");
const origin = "https://example.test";

function setup({ url = origin + "/ui", embedded = false, redirects = 0, storage = new Map() } = {}) {
  let submit;
  let closed = 0;
  class Form {
    method = "post";
    target = "";
    action = origin + "/logout";
    matches(selector) { return selector === "form.sys-logout"; }
  }
  const window = {
    addEventListener(type, handler) {
      assert.equal(type, "submit");
      submit = handler;
    },
    obNativeEnterpriseLogout(proof) {
      assert.equal(proof, "window-secret");
      closed++;
    },
  };
  window.top = embedded ? {} : window;
  vm.runInNewContext(script + '("' + origin + '", "window-secret");', {
    Date, URL, window, location: new URL(url), HTMLFormElement: Form,
    performance: { getEntriesByType: () => [{ type: "navigate", redirectCount: redirects }] },
    sessionStorage: {
      getItem: (key) => storage.get(key),
      removeItem: (key) => storage.delete(key),
      setItem: (key, value) => storage.set(key, value),
    },
  });
  return { submit, closed, form: new Form(), storage };
}

test("a native logout closes its own window after the login redirect", () => {
  const view = setup();
  view.submit({ target: view.form, isTrusted: true });
  assert.equal(view.storage.size, 1);
  const reopened = setup({ url: origin + "/login", redirects: 1, storage: view.storage });
  assert.equal(reopened.closed, 1);
  assert.equal(view.storage.size, 0);
});

test("foreign pages, frames and failed submissions keep the window open", () => {
  assert.equal(setup({ url: origin + ":8443/ui" }).submit, undefined);
  assert.equal(setup({ embedded: true }).submit, undefined);
  const view = setup();
  view.submit({ target: view.form, isTrusted: false });
  view.submit({ target: view.form, isTrusted: true, defaultPrevented: true });
  assert.equal(view.storage.size, 0);
  view.submit({ target: view.form, isTrusted: true });
  const denied = setup({ url: origin + "/logout", storage: view.storage });
  assert.equal(denied.closed, 0);
  assert.equal(view.storage.size, 0);
});
