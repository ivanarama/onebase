"use strict";

const origin = new URL(chrome.runtime.getManifest().host_permissions[0]).origin;
const entryHash = "#onebase-launcher-window";
const key = (tabId) => "onebase.launcher.tab." + tabId;

chrome.runtime.onMessage.addListener((message, sender, respond) => {
  if (message?.type !== "registerOneBaseWindow" || sender.id !== chrome.runtime.id ||
      sender.frameId !== 0 || !sender.tab || sender.origin !== origin || !sender.url ||
      new URL(sender.url).hash !== entryHash) return;
  chrome.storage.session.set({ [key(sender.tab.id)]: true })
    .then(() => respond(true), () => respond(false));
  return true;
});

chrome.tabs.onRemoved.addListener((tabId) => {
  void chrome.storage.session.remove(key(tabId));
});

chrome.webRequest.onBeforeRedirect.addListener((request) => {
  if (request.type !== "main_frame" || request.frameId !== 0 || request.tabId < 0 ||
      request.method !== "POST" || request.initiator !== origin ||
      (request.statusCode !== 302 && request.statusCode !== 303)) return;
  const from = new URL(request.url);
  const to = new URL(request.redirectUrl);
  if (from.origin !== origin || from.pathname !== "/logout" || to.origin !== origin ||
      to.pathname !== "/login") return;

  chrome.storage.session.get(key(request.tabId)).then((state) => {
    if (state[key(request.tabId)]) {
      void chrome.tabs.remove(request.tabId).catch(() => undefined);
    }
  });
}, { urls: [origin + "/logout*"], types: ["main_frame"] });
