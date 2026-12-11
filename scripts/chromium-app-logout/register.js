(() => {
  "use strict";
  if (location.hash !== "#onebase-launcher-window") return;

  chrome.runtime.sendMessage({ type: "registerOneBaseWindow" }, (registered) => {
    if (chrome.runtime.lastError || !registered) return;
    if (location.hash === "#onebase-launcher-window") {
      history.replaceState(history.state, "", location.pathname + location.search);
    }
  });
})();
