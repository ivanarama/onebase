(function installEnterpriseLogout(origin, proof) {
  "use strict";
  if (window !== window.top || location.origin !== new URL(origin).origin) return;

  const closeWindow = window.obNativeEnterpriseLogout;
  if (typeof closeWindow !== "function") return;

  // Each native view has its own key. Record only a user-initiated submission
  // of the normal OneBase logout form. Let the browser and server log out normally.
  const key = "onebase.enterprise.logout." + proof;
  try {
    const requestedAt = Number(sessionStorage.getItem(key));
    sessionStorage.removeItem(key);
    const navigation = performance.getEntriesByType("navigation")[0];
    const elapsed = Date.now() - requestedAt;
    if (location.pathname === "/login" && requestedAt && elapsed >= 0 && elapsed < 60000 &&
        navigation && navigation.type === "navigate" && navigation.redirectCount > 0) {
      void closeWindow(proof);
    }
  } catch (_) {
    // When storage is unavailable, the ordinary logout still works.
  }

  window.addEventListener("submit", (event) => {
    const form = event.target;
    if (!event.isTrusted || event.defaultPrevented ||
        !(form instanceof HTMLFormElement) || !form.matches("form.sys-logout") ||
        form.method !== "post" || (form.target && form.target !== "_self") ||
        event.submitter?.hasAttribute("formaction") || event.submitter?.hasAttribute("formtarget") ||
        event.submitter?.hasAttribute("formmethod")) return;

    const action = new URL(form.action);
    if (action.origin !== location.origin || action.pathname !== "/logout") return;

    try {
      sessionStorage.setItem(key, String(Date.now()));
    } catch (_) {
      // Preserve the form submission when the browser denies storage.
    }
  });
})