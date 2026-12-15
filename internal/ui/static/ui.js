// Схлопнутая панель объектов на широком экране (#1122). Класс восстанавливаем
// здесь, до первой отрисовки, а не по DOMContentLoaded: режим открытия форм по
// умолчанию — «Страницы» (FormModePages), то есть каждый переход это полная
// перезагрузка, и запоздалый класс давал бы мигание панелью на каждой странице.
// Отсюда же и documentElement вместо body — в <head> body ещё null.
// Во фрейме оболочки класс безвреден: там #ob-nav и так скрыт .ob-embedded.
window.OB_NAV_COLLAPSED_KEY = 'obNavCollapsed';
try {
  if (localStorage.getItem(window.OB_NAV_COLLAPSED_KEY) === '1') {
    document.documentElement.className += ' nav-collapsed';
  }
} catch (e) {}

// Вкладочная оболочка (issue #129/#130): когда страница открыта во фрейме
// оболочки /ui/app, прячем хром (топбар/подсистемы) — навигация идёт из оболочки.
window.__obEmbedded = window.self !== window.top;

window.obUIMessage = function (name, fallback) {
  try {
    var node = document.getElementById('ob-ui-messages');
    var messages = node ? JSON.parse(node.textContent || '{}') : {};
    var value = messages && messages[name];
    if (value != null && value !== '') return String(value);
  } catch (_) {}
  return String(fallback || '');
};

// Подсказки браузера в полях форм — это ПДн (замечание 26.10). Chrome ведёт
// историю ввода по имени поля: телефон или адрес, введённый в одной заявке,
// всплывал подсказкой в любом поле с тем же именем — в поиске заявок, в
// задаче, у другого клиента. Историю он не ведёт и подсказок из неё не
// показывает только при autocomplete="off" (на "one-time-code", без атрибута и
// у type="search" — ведёт; проверено на Chromium 109). Поэтому каждое
// текстовое поле получает "off", в том числе созданное позже: редакторы ячеек
// SlickGrid, окна подбора, поля, дорисованные скриптом. ui.js подключён в
// <head>, и наблюдатель видит поля ещё при разборе страницы, до первого
// фокуса. Поля паролей и входа не трогаем, у них свои значения. Яндекс Браузер
// на "off" не смотрит и предлагает телефоны из своего профиля (#1871): ему
// поле с маской ввода отдаётся как "one-time-code".
(function () {
  var TEXT = /^(|text|search|tel|email|url|number)$/;
  var KEEP = {'new-password': 1, 'current-password': 1, 'username': 1};
  var yandex = /YaBrowser\//.test((window.navigator && navigator.userAgent) || '');
  function guard(el) {
    if (el.tagName === 'INPUT') {
      if (!TEXT.test((el.getAttribute('type') || '').toLowerCase())) return;
    } else if (el.tagName !== 'TEXTAREA') return;
    var cur = (el.getAttribute('autocomplete') || '').toLowerCase();
    if (KEEP[cur]) return;
    var want = yandex && el.hasAttribute('data-ob-input-mask') ? 'one-time-code' : 'off';
    if (cur !== want) el.setAttribute('autocomplete', want);
  }
  function scan(node) {
    if (!node || node.nodeType !== 1) return;
    if (node.tagName === 'INPUT' || node.tagName === 'TEXTAREA') { guard(node); return; }
    if (!node.getElementsByTagName) return;
    var lists = [node.getElementsByTagName('input'), node.getElementsByTagName('textarea')];
    for (var l = 0; l < lists.length; l++) {
      for (var i = 0; i < lists[l].length; i++) guard(lists[l][i]);
    }
  }
  window.obGuardAutocomplete = scan;
  try {
    new MutationObserver(function (records) {
      for (var r = 0; r < records.length; r++) {
        var rec = records[r];
        if (rec.type === 'attributes') { scan(rec.target); continue; }
        for (var n = 0; n < rec.addedNodes.length; n++) scan(rec.addedNodes[n]);
      }
    }).observe(document.documentElement, {childList: true, subtree: true, attributes: true, attributeFilter: ['autocomplete', 'type']});
  } catch (_) {}
  scan(document.documentElement);
})();

// A viewer belongs to one Document and one authorized form projection. It never
// reads hidden backing inputs or fetches extra fields to build its gallery.
(function () {
  var current = null;
  var sequence = 0;
  var uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
  function validRef(ref) { return typeof ref === 'string' && uuidPattern.test(ref); }
  function message(name) { return window.obUIMessage(name, ''); }
  function consume(ev) {
    ev.preventDefault();
    ev.stopImmediatePropagation();
  }
  function sourceURL(ref) { return '/ui/_image/' + encodeURIComponent(ref); }
  // Inactive tabs are part of the same presentation; hidden_when containers
  // are not. Inspect ancestors without treating a tab's display:none as a
  // hidden field. No values are recovered from hidden inputs.
  function pageAvailable(content) {
    var tabs = content.closest('.managed-tabs');
    if (!tabs) return false;
    var buttons = tabs.querySelectorAll('.managed-tab-btn');
    for (var i = 0; i < buttons.length; i++) {
      var button = buttons[i];
      if (button.closest('.managed-tabs') !== tabs ||
          button.getAttribute('data-tab-idx') !== content.getAttribute('data-tab-content')) continue;
      // hidden_when hides the button, leaving the inactive content in the
      // DOM. Match within its own set: nested/sibling sets reuse indices.
      for (var node = button; node && node !== tabs; node = node.parentElement) {
        if (node.hidden || node.getAttribute('aria-hidden') === 'true') return false;
        var style = window.getComputedStyle(node);
        if (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') return false;
      }
      return true;
    }
    return false;
  }
  function projected(field, owner) {
    for (var node = field; node && node !== owner; node = node.parentElement) {
      if (node.hidden || node.getAttribute('aria-hidden') === 'true') return false;
      var style = window.getComputedStyle(node);
      if (style.visibility === 'hidden' || style.visibility === 'collapse') return false;
      if (node.classList.contains('managed-tab-content')) {
        if (!pageAvailable(node)) return false;
      } else if (style.display === 'none') return false;
    }
    return !!owner && owner.isConnected;
  }
  function formGallery(owner, trigger) {
    var items = [], seen = Object.create(null), index = -1;
    var clicked = trigger.closest('.img-field');
    owner.querySelectorAll('.img-field[data-ob-image-field]').forEach(function (field) {
      if (!projected(field, owner)) return;
      var button = field.querySelector('[data-ob-image-view]');
      var ref = button && button.getAttribute('data-ob-image-ref');
      var key = field.getAttribute('data-ob-image-field');
      if (!key || !validRef(ref)) return;
      if (Object.prototype.hasOwnProperty.call(seen, key)) {
        if (field === clicked) {
          index = seen[key];
          items[index].label = field.getAttribute('data-ob-image-label') || key;
          items[index].ref = ref;
        }
        return;
      }
      seen[key] = items.length;
      if (field === clicked) index = items.length;
      items.push({field: key, ref: ref, label: field.getAttribute('data-ob-image-label') || key});
    });
    return {items: items, index: index};
  }
  function releasePointer(state) {
    if (state.drag) {
      try { state.viewport.releasePointerCapture(state.drag.id); } catch (_) {}
      state.drag = null;
    }
    state.viewport.removeAttribute('data-dragging');
  }
  function close() {
    var state = current;
    if (!state) return;
    current = null;
    sequence++;
    releasePointer(state);
    state.observer.disconnect();
    if (state.removalObserver) state.removalObserver.disconnect();
    window.removeEventListener('resize', state.resize);
    if (state.image) {
      state.image.onload = state.image.onerror = null;
      state.image.removeAttribute('src');
    }
    state.dialog.close();
    state.dialog.remove();
    document.documentElement.style.overflow = state.overflow;
    if (state.trigger && state.trigger.isConnected && obElementVisible(state.trigger)) state.trigger.focus();
    else if (state.owner && state.owner.isConnected) {
      var oldTabindex = state.owner.getAttribute('tabindex');
      state.owner.setAttribute('tabindex', '-1');
      state.owner.focus({preventScroll: true});
      if (oldTabindex === null) state.owner.removeAttribute('tabindex');
      else state.owner.setAttribute('tabindex', oldTabindex);
    }
  }
  window.obImageViewerClose = close;
  window.obImageViewerIsOpen = function () { return !!current; };

  function dimensions(state) {
    state.image.style.width = state.width * state.scale + 'px';
    state.image.style.height = state.height * state.scale + 'px';
    state.canvas.style.width = Math.max(state.viewport.clientWidth, state.width * state.scale) + 'px';
    state.canvas.style.height = Math.max(state.viewport.clientHeight, state.height * state.scale) + 'px';
    state.zoomOut.disabled = state.scale <= state.fit + 0.0001;
    state.zoomIn.disabled = state.scale >= 8;
    state.percent.textContent = Math.round(state.scale * 100) + ' %';
  }
  function setScale(state, scale, x, y) {
    if (!state.width || current !== state) return;
    releasePointer(state);
    x = x == null ? state.viewport.clientWidth / 2 : x;
    y = y == null ? state.viewport.clientHeight / 2 : y;
    var oldX = Math.max(0, (state.canvas.clientWidth - state.width * state.scale) / 2);
    var oldY = Math.max(0, (state.canvas.clientHeight - state.height * state.scale) / 2);
    var imageX = (state.viewport.scrollLeft + x - oldX) / state.scale;
    var imageY = (state.viewport.scrollTop + y - oldY) / state.scale;
    state.scale = Math.max(state.fit, Math.min(8, scale));
    dimensions(state);
    var newX = Math.max(0, (state.canvas.clientWidth - state.width * state.scale) / 2);
    var newY = Math.max(0, (state.canvas.clientHeight - state.height * state.scale) / 2);
    state.viewport.scrollLeft = newX + imageX * state.scale - x;
    state.viewport.scrollTop = newY + imageY * state.scale - y;
  }
  function fit(state) {
    if (!state.width) return;
    // Remove the old oversized canvas first: scrollbar size must not reduce
    // the fit every time the dialog is resized or reopened.
    state.image.style.width = '0px';
    state.image.style.height = '0px';
    state.canvas.style.width = state.canvas.style.height = '100%';
    state.fit = Math.min(1, state.viewport.clientWidth / state.width, state.viewport.clientHeight / state.height);
    state.fitted = true;
    setScale(state, state.fit);
    state.viewport.scrollLeft = state.viewport.scrollTop = 0;
  }
  function navigate(state, index) {
    if (current !== state || index < 0 || index >= state.items.length) return;
    sequence++;
    var generation = sequence;
    releasePointer(state);
    state.index = index;
    state.width = state.height = 0;
    state.fitted = true;
    state.prev.disabled = index === 0;
    state.next.disabled = index === state.items.length - 1;
    state.zoomIn.disabled = state.zoomOut.disabled = state.original.disabled = state.fitButton.disabled = true;
    state.percent.textContent = '';
    state.viewport.removeAttribute('data-loaded');
    var item = state.items[index];
    state.title.textContent = item.label;
    state.status.textContent = message('imageLoading');
    state.newTab.href = sourceURL(item.ref);
    state.download.href = sourceURL(item.ref) + '?download=1';
    if (state.image) {
      state.image.onload = state.image.onerror = null;
      state.image.removeAttribute('src');
    }
    state.canvas.replaceChildren();
    state.canvas.style.width = state.canvas.style.height = '100%';
    var image = document.createElement('img');
    state.image = image;
    image.alt = item.label;
    image.draggable = false;
    image.hidden = true;
    image.onload = function () {
      if (current !== state || sequence !== generation || !state.owner.isConnected) return;
      if (!image.naturalWidth || !image.naturalHeight) { image.onerror(); return; }
      state.width = image.naturalWidth;
      state.height = image.naturalHeight;
      state.scale = 1;
      image.hidden = false;
      fit(state);
      state.fitButton.disabled = state.original.disabled = false;
      state.viewport.setAttribute('data-loaded', '1');
      state.status.textContent = '';
    };
    image.onerror = function () {
      if (current !== state || sequence !== generation) return;
      image.hidden = true;
      state.status.textContent = message('imageError');
    };
    state.canvas.appendChild(image);
    image.src = sourceURL(item.ref);
  }
  window.obImageViewerOpen = function (options) {
    if (!options || !options.owner || options.owner.ownerDocument !== document || !options.owner.isConnected ||
        !Array.isArray(options.items) || !Number.isInteger(options.index) || document.getElementById('ob-managed-close-confirm')) return false;
    var items = options.items.filter(function (item) { return item && validRef(item.ref) && typeof item.field === 'string' && item.field; })
      .map(function (item) { return {field: item.field, ref: item.ref, label: String(item.label || item.field)}; });
    if (!items.length || items.length !== (options.items || []).length || options.index < 0 || options.index >= items.length) return false;
    close();
    var state = {owner: options.owner, trigger: options.trigger, items: items, index: options.index, scale: 1, fit: 1};
    var dialog = document.createElement('dialog');
    state.dialog = dialog;
    dialog.className = 'ob-image-viewer';
    dialog.id = 'ob-image-viewer';
    dialog.setAttribute('aria-labelledby', 'ob-image-viewer-title');
    var header = document.createElement('header');
    state.title = document.createElement('h2');
    state.title.id = 'ob-image-viewer-title';
    header.appendChild(state.title);
    var nav = document.createElement('nav');
    function button(key, text, parent, action) {
      var node = document.createElement('button');
      node.type = 'button';
      node.setAttribute('data-ob-viewer-action', key);
      node.setAttribute('aria-label', message(key));
      node.title = message(key);
      node.textContent = text || message(key);
      node.addEventListener('click', action);
      (parent || nav).appendChild(node);
      return node;
    }
    state.closeButton = button('imageClose', '×', header, close);
    state.prev = button('imagePrevious', '←', null, function () { navigate(state, state.index - 1); });
    state.next = button('imageNext', '→', null, function () { navigate(state, state.index + 1); });
    function zoom(factor, x, y) { state.fitted = false; setScale(state, state.scale * factor, x, y); }
    state.zoomOut = button('imageZoomOut', '−', null, function () { zoom(1 / 1.25); });
    state.zoomIn = button('imageZoomIn', '+', null, function () { zoom(1.25); });
    state.original = button('imageOriginal', '100 %', null, function () { state.fitted = false; setScale(state, 1); });
    state.fitButton = button('imageFit', '', null, function () { fit(state); });
    state.percent = document.createElement('output');
    nav.appendChild(state.percent);
    function link(key) {
      var node = document.createElement('a');
      node.textContent = message(key);
      node.setAttribute('data-ob-viewer-action', key);
      nav.appendChild(node);
      return node;
    }
    state.newTab = link('imageNewTab');
    state.newTab.target = '_blank';
    state.newTab.rel = 'noopener noreferrer';
    state.download = link('imageDownload');
    state.download.setAttribute('download', '');
    var viewport = document.createElement('div');
    state.viewport = viewport;
    viewport.className = 'ob-image-viewport';
    viewport.tabIndex = 0;
    viewport.setAttribute('role', 'region');
    viewport.setAttribute('aria-label', message('imageArea'));
    state.canvas = document.createElement('div');
    state.canvas.className = 'ob-image-canvas';
    viewport.appendChild(state.canvas);
    state.status = document.createElement('p');
    state.status.className = 'ob-image-status';
    state.status.setAttribute('role', 'status');
    state.status.setAttribute('aria-live', 'polite');
    dialog.append(header, nav, viewport, state.status);
    dialog.addEventListener('cancel', function (ev) { ev.preventDefault(); close(); });
    viewport.addEventListener('wheel', function (ev) {
      if (ev.ctrlKey || ev.metaKey || !state.width || !ev.deltaY) return;
      ev.preventDefault();
      var rect = viewport.getBoundingClientRect();
      zoom(ev.deltaY < 0 ? 1.25 : 1 / 1.25, ev.clientX - rect.left, ev.clientY - rect.top);
    }, {passive: false});
    viewport.addEventListener('pointerdown', function (ev) {
      if (!state.width || !ev.isPrimary || ev.button !== 0) return;
      state.drag = {id: ev.pointerId, x: ev.clientX, y: ev.clientY, left: viewport.scrollLeft, top: viewport.scrollTop};
      viewport.setPointerCapture(ev.pointerId);
      viewport.setAttribute('data-dragging', '1');
      ev.preventDefault();
    });
    viewport.addEventListener('pointermove', function (ev) {
      if (!state.drag || state.drag.id !== ev.pointerId) return;
      viewport.scrollLeft = state.drag.left + state.drag.x - ev.clientX;
      viewport.scrollTop = state.drag.top + state.drag.y - ev.clientY;
    });
    viewport.addEventListener('pointerup', function () { releasePointer(state); });
    viewport.addEventListener('pointercancel', function () { state.background = null; releasePointer(state); });
    // Pointer capture retargets pointerup to the viewport. Coordinates and the
    // original down target distinguish an intentional background click from a
    // drag that ends outside the image.
    dialog.addEventListener('pointerdown', function (ev) {
      state.background = (ev.target === dialog || ev.target === viewport || ev.target === state.canvas)
        ? {x: ev.clientX, y: ev.clientY} : null;
    });
    dialog.addEventListener('pointerup', function (ev) {
      var start = state.background;
      state.background = null;
      if (!start || Math.hypot(start.x - ev.clientX, start.y - ev.clientY) > 3) return;
      var rect = state.image && state.image.getBoundingClientRect();
      if (rect && !state.image.hidden && ev.clientX >= rect.left && ev.clientX <= rect.right && ev.clientY >= rect.top && ev.clientY <= rect.bottom) return;
      if (ev.target === dialog || ev.target === viewport || ev.target === state.canvas) close();
    });
    state.resize = function () {
      if (current !== state || !state.width) return;
      if (state.fitted) fit(state);
      else {
        state.fit = Math.min(1, viewport.clientWidth / state.width, viewport.clientHeight / state.height);
        setScale(state, state.scale);
      }
    };
    state.observer = new MutationObserver(function () {
      if (current === state) close();
    });
    document.body.appendChild(dialog);
    state.overflow = document.documentElement.style.overflow;
    document.documentElement.style.overflow = 'hidden';
    current = state;
    dialog.showModal();
    navigate(state, state.index);
    state.closeButton.focus();
    window.addEventListener('resize', state.resize);
    // A changed form projection invalidates the gallery, including live
    // upload/clear, hidden_when and managed event responses. DOM removal of
    // the owner is watched separately without reacting to the viewer itself.
    state.observer.observe(state.owner, {childList: true, subtree: true, attributes: true});
    state.removalObserver = new MutationObserver(function () {
      if (current === state && !state.owner.isConnected) close();
    });
    state.removalObserver.observe(document.body, {childList: true, subtree: true});
    return true;
  };
  document.addEventListener('click', function (ev) {
    var trigger = ev.target.closest && ev.target.closest('[data-ob-image-view]');
    if (!trigger) return;
    var owner = trigger.closest('form');
    if (!owner) return;
    consume(ev);
    var gallery = formGallery(owner, trigger);
    window.obImageViewerOpen({owner: owner, items: gallery.items, index: gallery.index, trigger: trigger});
  }, true);
  document.addEventListener('dblclick', function (ev) {
    if (ev.target.closest && ev.target.closest('[data-ob-image-view]')) consume(ev);
  }, true);
  document.addEventListener('keydown', function (ev) {
    if (!current) return;
    if (ev.key === 'Escape' || ev.keyCode === 27) { consume(ev); close(); return; }
    if (ev.key === 'Tab') {
      var controls = Array.prototype.slice.call(current.dialog.querySelectorAll('button:not(:disabled),a[href],[tabindex="0"]'));
      var index = controls.indexOf(document.activeElement);
      var next = (index + (ev.shiftKey ? -1 : 1) + controls.length) % controls.length;
      consume(ev);
      if (controls[next]) controls[next].focus();
      return;
    }
    if (ev.key === 'ArrowLeft' || ev.key === 'ArrowRight') {
      consume(ev);
      navigate(current, current.index + (ev.key === 'ArrowLeft' ? -1 : 1));
      return;
    }
    // Native dialog keeps focus in its top layer. Stop document/grid/form
    // shortcuts while preserving native Tab, scrolling and browser controls.
    ev.stopImmediatePropagation();
    if ((ev.ctrlKey || ev.metaKey) && /^(s|enter)$/i.test(ev.key)) ev.preventDefault();
  }, true);
})();

// Same-origin request/decision protocol shared by shell tabs and reference
// popups. The parent owns the final DOM removal; the child owns the server
// close-intent. Correlation plus exact source/origin/document generation prevent
// a late response from one iframe document from closing another.
(function () {
  var pending = Object.create(null);
  var seq = 0;
  var earlyCloseLink = null;

  // ui.js is loaded from <head>, while the managed controller and its config
  // are rendered near the end of <body>. A close link can therefore become
  // clickable before its lifecycle controller exists. Hold that click until
  // parsing has completed, then replay it through the normal managed/shell
  // delegate. If parsing never completes, navigation remains fail-closed.
  document.addEventListener('click', function (ev) {
    if (!ev.target || !ev.target.closest) return;
    var link = ev.target.closest('[data-ob-close-tab]');
    if (!link) return;
    if (document.readyState === 'loading') {
      ev.preventDefault();
      if (typeof ev.stopImmediatePropagation === 'function') ev.stopImmediatePropagation();
      else if (typeof ev.stopPropagation === 'function') ev.stopPropagation();
      if (earlyCloseLink) return;
      earlyCloseLink = link;
      document.addEventListener('DOMContentLoaded', function () {
        var replay = earlyCloseLink;
        earlyCloseLink = null;
        if (!replay || replay.isConnected === false || typeof replay.click !== 'function') return;
        replay.click();
      }, {once: true});
      return;
    }
    // A managed document whose bottom runtime failed to load must not fall
    // through to ordinary anchor navigation after parsing has completed.
    if (document.getElementById('ob-managed-config') && typeof window.obRequestFormClose !== 'function') {
      ev.preventDefault();
      if (typeof ev.stopImmediatePropagation === 'function') ev.stopImmediatePropagation();
      else if (typeof ev.stopPropagation === 'function') ev.stopPropagation();
      if (window.alert) window.alert(window.obUIMessage
        ? window.obUIMessage('closeNotConfirmed', 'Форма не закрыта: сервер не подтвердил закрытие.')
        : 'Форма не закрыта: сервер не подтвердил закрытие.');
    }
  }, true);

  function correlationID() {
    try { if (window.crypto && typeof window.crypto.randomUUID === 'function') return 'close:' + window.crypto.randomUUID(); } catch (_) {}
    seq++;
    return 'close:' + Date.now().toString(36) + ':' + seq.toString(36) + ':' + Math.random().toString(36).slice(2);
  }
  // Captured by managed.js once per Document. Unlike WindowProxy, this value
  // changes on navigation and lets an unsolicited popup decision prove which
  // document produced it.
  window.obFrameCloseDocumentToken = correlationID();
  function frameDocument(frame) {
    try {
      if (!frame || !frame.contentWindow) return null;
      return frame.contentDocument || frame.contentWindow.document || null;
    } catch (_) {
      return null;
    }
  }
  function settlePending(correlation, decision) {
    var slot = pending[correlation];
    if (!slot) return false;
    clearTimeout(slot.timer);
    delete pending[correlation];
    slot.resolve(decision);
    return true;
  }
  function invalidateFrame(frame) {
    Object.keys(pending).forEach(function (correlation) {
      var slot = pending[correlation];
      if (slot && slot.frame === frame) {
        settlePending(correlation, {allowed: false, error: 'frame-navigated'});
      }
    });
  }
  function ensureFrameTracker(frame) {
    var currentDocument = frameDocument(frame);
    var tracker = frame._obCloseTracker;
    if (!tracker) {
      tracker = {generation: 0, document: currentDocument};
      frame._obCloseTracker = tracker;
      if (typeof frame.addEventListener === 'function') {
        frame.addEventListener('load', function () {
          var loadedDocument = frameDocument(frame);
          // The initial load of the already captured document is not a
          // navigation. A real navigation replaces Document while retaining
          // the same WindowProxy, which advances the generation and makes all
          // decisions from the old document unusable.
          if (loadedDocument === tracker.document) return;
          tracker.generation++;
          tracker.document = loadedDocument;
          invalidateFrame(frame);
        });
      }
    } else if (currentDocument !== tracker.document) {
      // Navigation can replace Document before its load event. Detect that
      // interval too, so an old response cannot win the race with `load`.
      tracker.generation++;
      tracker.document = currentDocument;
      invalidateFrame(frame);
    }
    return tracker;
  }
  function frameBindingMatches(binding) {
    if (!binding || !binding.frame || binding.frame.contentWindow !== binding.source) return false;
    var tracker = ensureFrameTracker(binding.frame);
    return tracker === binding.tracker &&
      tracker.generation === binding.generation &&
      tracker.document === binding.document &&
      frameDocument(binding.frame) === binding.document;
  }
  function bindDecision(decision, binding) {
    try {
      Object.defineProperty(decision, '_obFrameCloseBinding', {
        value: binding, enumerable: false, configurable: false, writable: false
      });
    } catch (_) {
      // If metadata cannot be attached, the decision must remain fail-closed.
      decision.allowed = false;
      decision.error = 'frame-binding';
    }
    return decision;
  }
  window.obBindFrameCloseDecision = function (frame, decision, documentToken) {
    if (!frame || !decision || !documentToken) return null;
    var tracker = ensureFrameTracker(frame);
    var currentToken = '';
    try { currentToken = String(frame.contentWindow.obFrameCloseDocumentToken || ''); } catch (_) { return null; }
    if (!tracker.document || String(documentToken) !== currentToken) return null;
    return bindDecision(decision, {
      frame: frame,
      source: frame.contentWindow,
      tracker: tracker,
      generation: tracker.generation,
      document: tracker.document
    });
  };
  window.obRequestFrameClose = function (frame, reason, mode, closeSource) {
    if (!frame || !frame.contentWindow) return Promise.resolve({allowed: false, error: 'frame-missing'});
    if (frame._obClosePromise) return frame._obClosePromise;
    var tracker = ensureFrameTracker(frame);
    if (!tracker.document) return Promise.resolve({allowed: false, error: 'frame-document-unavailable'});
    var binding = {
      frame: frame,
      source: frame.contentWindow,
      tracker: tracker,
      generation: tracker.generation,
      document: tracker.document
    };
    var correlation = correlationID();
    var promise = new Promise(function (resolve) {
      var timer = setTimeout(function () {
        settlePending(correlation, {allowed: false, error: 'timeout'});
      }, 135000);
      pending[correlation] = {
        frame: frame, source: binding.source, tracker: tracker,
        generation: binding.generation, document: binding.document,
        resolve: resolve, timer: timer
      };
      try {
        binding.source.postMessage({
          source: 'obRequestFormClose', correlation: correlation,
          reason: reason || 'close', mode: mode || '', closeSource: closeSource || ''
        }, window.location.origin);
      } catch (_) {
        settlePending(correlation, {allowed: false, error: 'post-message'});
      }
    });
    frame._obClosePromise = promise.finally(function () { frame._obClosePromise = null; });
    return frame._obClosePromise;
  };
  window.obFinalizeFrameClose = function (frame, decision) {
    if (!decision || decision.allowed !== true) return false;
    var binding = decision._obFrameCloseBinding;
    if (!binding || binding.frame !== frame || !frameBindingMatches(binding)) return false;
    // A managed answer is not consumable unless its exact child can clear dirty
    // state immediately before destruction. Autogenerated pages also clear
    // their local dirty reporter after the accepted child-owned confirmation,
    // avoiding a second browser beforeunload prompt during iframe removal.
    try {
      var child = frame && frame.contentWindow;
      var doc = child && child.document;
      var managed = !doc || doc.readyState === 'loading' ||
        typeof child.obRequestFormClose === 'function' ||
        !!(doc.getElementById && doc.getElementById('ob-managed-config'));
      if (!decision.intentId) {
        if (managed) return false;
        if (typeof child.obSetAutoFormDirty === 'function') child.obSetAutoFormDirty(false);
        else child._obFormDirty = false;
        return true;
      }
      var finalize = child && child.obFinalizeFormClose;
      return typeof finalize === 'function' && finalize.call(frame.contentWindow) !== false;
    } catch (_) {
      return false;
    }
  };
  function answerCloseRequest(requester, requesterOrigin, data) {
    var fn = window.obRequestFormClose;
    var result;
    if (typeof fn === 'function') result = fn({
      reason: String(data.reason || 'close'),
      mode: data.mode ? String(data.mode) : undefined,
      closeSource: data.closeSource ? String(data.closeSource) : undefined
    });
    else if (document.getElementById('ob-managed-config')) result = {allowed: false, error: 'controller-not-ready'};
    // Autogenerated forms do not load managed.js, but still own their dirty
    // decision. Keeping this fallback in the exact child avoids both data loss
    // and a second shell-level confirmation.
    else if (window._obFormDirty && typeof window.confirm === 'function' &&
        !window.confirm(window.obUIMessage('unsavedClose', 'Данные были изменены и не записаны. Закрыть форму?'))) {
      result = {allowed: false, intentId: '', error: 'user-cancelled'};
    } else result = {allowed: true, intentId: ''};
    Promise.resolve(result).catch(function (err) {
      return {allowed: false, error: err && err.message ? err.message : String(err)};
    }).then(function (decision) {
      try {
        requester.postMessage({
          source: 'obFormCloseDecision', correlation: String(data.correlation),
          allowed: !!(decision && decision.allowed),
          intentId: decision && decision.intentId ? String(decision.intentId) : '',
		  mode: decision && decision.mode ? String(decision.mode) : '',
		  terminal: !!(decision && decision.terminal),
          error: decision && decision.error ? String(decision.error) : ''
        }, requesterOrigin);
      } catch (_) {}
    });
  }
  window.addEventListener('message', function (ev) {
    if (ev.origin !== window.location.origin) return;
    var data = ev.data;
    if (!data || typeof data !== 'object') return;
    if (data.source === 'obFormCloseDecision') {
      var responseCorrelation = String(data.correlation || '');
      var slot = pending[responseCorrelation];
      if (!slot || ev.source !== slot.source) return;
      if (!frameBindingMatches(slot)) {
        settlePending(responseCorrelation, {allowed: false, error: 'frame-navigated'});
        return;
      }
      settlePending(responseCorrelation, bindDecision({
        allowed: data.allowed === true,
        intentId: String(data.intentId || ''),
		mode: String(data.mode || ''),
		terminal: data.terminal === true,
        error: data.error || ''
      }, {
        frame: slot.frame,
        source: slot.source,
        tracker: slot.tracker,
        generation: slot.generation,
        document: slot.document
      }));
      return;
    }
    if (data.source !== 'obRequestFormClose' || !data.correlation || !ev.source) return;
    var requester = ev.source;
    var requesterOrigin = ev.origin;
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', function () {
        answerCloseRequest(requester, requesterOrigin, data);
      }, {once: true});
      return;
    }
    answerCloseRequest(requester, requesterOrigin, data);
  });
  // Эта страница отвечает на obRequestFormClose. Оболочка вкладок (tabs.go)
  // по этому признаку отличает страницу приложения от той, что в протоколе
  // закрытия не участвует (текстовая ошибка 404 и т. п.): такую ждать
  // бесполезно, и вкладка с ней иначе не закрывалась (#1684).
  window.obAnswersFrameClose = true;
})();

if (window.__obEmbedded) {
  document.documentElement.className += ' ob-embedded';
  // #481: заголовок вкладки = представление записи. Сервер рендерит на карточке
  // существующей записи <meta name="ob-tab-title">; сообщаем его оболочке
  // (приёмник obSetTitle в tabs.go). ui.js подключён в <head>, поэтому читаем
  // мету после готовности DOM.
  (function () {
    function sendTabTitle() {
      try {
        var mt = document.querySelector('meta[name="ob-tab-title"]');
        var tt = mt && mt.getAttribute('content');
        if (tt && window.parent && window.parent !== window) {
          window.parent.postMessage({ source: 'obSetTitle', title: tt }, window.location.origin);
        }
      } catch (_) {}
    }
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', sendTabTitle);
    else sendTabTitle();
  })();
  // Фаза 2: открытие записи/новой формы/отчёта внутри вкладки — это новая
  // вкладка рядом, а не замена текущей (пагинация/сортировка/фильтры остаются
  // в той же вкладке — у них тот же путь списка, без id-сегмента).
  var obOpenableForm = function (href) {
    if (!/^\/ui\//.test(href)) return false;
    if (/^\/ui\/(admin|about|logout|login|logo|debug|app|_(?!ref-open|ref-create))/.test(href)) return false;
    if (href.indexOf('_popup=1') >= 0) return false;
    if (/^\/ui\/(report|processor)\/[^\/?#]+/.test(href)) return true;
    if (/^\/ui\/[^\/?#]+\/[^\/?#]+\/[^\/?#]+/.test(href)) return true;
    return false;
  };
  window.obOpenInShell = function (href, title, allowDup) {
    if (!obOpenableForm(href)) return false;
    var shell = null;
    try {
      if (window.parent && window.parent.obOpenTab) shell = window.parent;
    } catch (_) {}
    if (!shell) return false;
    try {
      shell.postMessage({ source: 'obOpenTab', url: href, title: title || 'Форма', allowDup: !!allowDup }, '*');
    } catch (_) {}
    return true;
  };
  window.obCloseInShell = function (reason) {
    var shell = null;
    try {
      if (window.parent && window.parent.obOpenTab) shell = window.parent;
    } catch (_) {}
    if (!shell) return false;
    var beganManagedHandoff = false;
    if (typeof window.obBeginManagedCloseHandoff === 'function') {
      window.obBeginManagedCloseHandoff();
      beganManagedHandoff = true;
    }
    try {
      shell.postMessage({ source: 'obCloseTab', reason: reason || 'cross' }, window.location.origin);
    } catch (_) {
      if (beganManagedHandoff && typeof window.obCancelManagedCloseHandoff === 'function') {
        window.obCancelManagedCloseHandoff();
      }
      return false;
    }
    return true;
  };
  // BEGIN onebase-link-tab-title
  // Заголовок новой вкладки по ссылке: её title, если это не подсказка горячей
  // клавиши. У кнопки «Создать» title="Insert" aria-keyshortcuts="Insert" —
  // вкладка называлась «Insert»; тогда берём текст ссылки, а точный заголовок
  // («Звонок (создание)») форма пришлёт сама (ob-tab-title → obSetTitle).
  function obLinkTabTitle(a) {
    var t = a.getAttribute('title') || '';
    if (t && t === a.getAttribute('aria-keyshortcuts')) t = '';
    return (t || a.textContent || '').replace(/\s+/g, ' ').trim() || 'Форма';
  }
  // END onebase-link-tab-title
  document.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var a = e.target.closest ? e.target.closest('a[href]') : null;
    if (!a || a.target === '_blank') return;
    if (a.hasAttribute('data-ob-close-tab') && window.obCloseInShell((a.dataset && a.dataset.obCloseReason) || 'cross')) {
      e.preventDefault();
      return;
    }
    var href = a.getAttribute('href') || '';
    var title = obLinkTabTitle(a);
    if (!window.obOpenInShell(href, title)) return;
    e.preventDefault();
  });
  // Фаза 3: сообщаем оболочке о несохранённых правках, чтобы она предупредила при
  // закрытии вкладки/окна (защита от потери ввода).
  (function () {
    var dirty = false;
    function report(d) {
	  d = !!d;
      if (d === dirty) return;
      dirty = d;
      try {
        if (window.parent && window.parent.obOpenTab) window.parent.postMessage({ source: 'obDirty', dirty: d }, '*');
      } catch (_) {}
    }
    function onEdit(e) {
      var t = e.target;
      if (t && t.matches && t.matches('input,textarea,select')) report(true);
    }
    document.addEventListener('input', onEdit, true);
    document.addEventListener('change', onEdit, true);
    document.addEventListener('submit', function (e) {
      // Managed forms own validation and synchronously report clean only in
      // their final accepted-submit handler. Autogenerated forms have no
      // later managed veto and can report before native navigation.
      if (typeof window.obSetManagedFormDirty === 'function') return;
      Promise.resolve().then(function () {
        if (!e.defaultPrevented) report(false);
      });
    }, true);
	// Managed close-intent saves do not submit/navigate the document. Expose
	// the same stateful reporter so clearing dirty also resets this closure;
	// the next edit must be able to publish true again to the shell.
	window.obSetEmbeddedDirty = report;
  })();
}

function obReady(fn) {
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', fn);
  else fn();
}


function obReadJSONScript(id, fallback) {
  var el = document.getElementById(id);
  if (!el) return fallback;
  var raw = el.textContent || '';
  if (!raw.trim()) return fallback;
  try {
    return JSON.parse(raw);
  } catch (e) {
    return fallback;
  }
}

(function () {
  if (window.__obNavInit) return;
  // Раскрытие разделов бокового меню — из localStorage, со слежением за
  // переключением. Общая функция: вкладочная оболочка подменяет меню при смене
  // раздела без перезагрузки и зовёт её для нового #ob-nav.
  window.obInitNavSections = function (scope) {
    try {
      (scope || document).querySelectorAll('aside details.navsec').forEach(function (d) {
        var key = 'navsec:' + d.getAttribute('data-navsec');
        var saved = localStorage.getItem(key);
        var legacy = d.getAttribute('data-navsec-legacy');
        if (saved === null && legacy) {
          saved = localStorage.getItem('navsec:' + legacy);
          if (saved === '1' || saved === '0') localStorage.setItem(key, saved);
        }
        if (saved === '1') d.open = true;
        else if (saved === '0') d.open = false;
        d.addEventListener('toggle', function () { localStorage.setItem(key, d.open ? '1' : '0'); });
      });
    } catch (e) {}
  };
  window.__obNavInit = true;
  // Гамбургер значит разное по сторонам брейкпоинта: на узком экране он
  // выдвигает шторку (класс `nav-open` на body, живёт только до перехода), на
  // широком — схлопывает панель (`nav-collapsed` на <html>, помнится в
  // localStorage). CSS обоих режимов разведён по @media, так что классы могут
  // сосуществовать: после ресайза через границу каждый читается своим экраном.
  var NAV_NARROW = '(max-width:820px)';
  function navNarrow() {
    try {
      return window.matchMedia(NAV_NARROW).matches;
    } catch (e) {
      return false;
    }
  }
  function navCollapsed() {
    return document.documentElement.classList.contains('nav-collapsed');
  }
  // aria-expanded отвечает про панель, видимую на текущей ширине, поэтому
  // пересчитывается и при переключении, и при переходе через брейкпоинт.
  function syncNavExpanded() {
    var btn = document.querySelector('.nav-toggle');
    if (!btn) return;
    var shown = navNarrow() ? document.body.classList.contains('nav-open') : !navCollapsed();
    btn.setAttribute('aria-expanded', shown ? 'true' : 'false');
  }
  function setNav(open) {
    document.body.classList.toggle('nav-open', open);
    syncNavExpanded();
  }
  function setNavCollapsed(collapsed) {
    document.documentElement.classList.toggle('nav-collapsed', collapsed);
    try {
      localStorage.setItem(window.OB_NAV_COLLAPSED_KEY, collapsed ? '1' : '0');
    } catch (e) {}
    syncNavExpanded();
  }
  window.obNavToggle = function () {
    if (navNarrow()) setNav(!document.body.classList.contains('nav-open'));
    else setNavCollapsed(!navCollapsed());
  };
  obReady(function () {
    // В разметке у кнопки aria-expanded="false", а на широком экране панель по
    // умолчанию раскрыта — приводим атрибут к факту и следим за брейкпоинтом.
    syncNavExpanded();
    try {
      var mq = window.matchMedia(NAV_NARROW);
      if (mq.addEventListener) mq.addEventListener('change', syncNavExpanded);
      else if (mq.addListener) mq.addListener(syncNavExpanded);
    } catch (e) {}
    document.addEventListener('click', function (e) {
      if (!e.target.closest) return;
      var navToggle = e.target.closest('[data-ob-nav-toggle]');
      if (navToggle) {
        e.preventDefault();
        window.obNavToggle();
        return;
      }
      var toggle = e.target.closest('[data-ob-toggle-target]');
      if (toggle) {
        e.preventDefault();
        var target = document.getElementById(toggle.getAttribute('data-ob-toggle-target') || '');
        if (target) target.classList.toggle('open');
        return;
      }
      var prevent = e.target.closest('[data-ob-prevent]');
      if (prevent) e.preventDefault();
    });
    document.addEventListener('click', function (e) {
      if (!document.body.classList.contains('nav-open')) return;
      if (e.target.closest && e.target.closest('.nav-toggle')) return;
      var as = document.getElementById('ob-nav');
      if (as && as.contains(e.target)) return;
      setNav(false);
    }, true);
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && document.body.classList.contains('nav-open')) setNav(false);
    });
    window.obInitNavSections(document);
  });
})();

function obApplyValueAxisFormatter(opt) {
  if (opt && opt.yAxis && opt.yAxis.type === 'value') {
    opt.yAxis.axisLabel = {
      formatter: function (v) {
        if (Math.abs(v) >= 1e6) return (v / 1e6).toFixed(1) + 'M';
        if (Math.abs(v) >= 1e3) return (v / 1e3).toFixed(1) + 'k';
        return v % 1 === 0 ? v : v.toFixed(2);
      }
    };
  }
}

function obInitMappedCharts(jsonID, selector, attrName, errorText, formatValueAxis) {
  if (!window.echarts) return;
  var charts = obReadJSONScript(jsonID, {});
  var nodes = document.querySelectorAll(selector);
  for (var i = 0; i < nodes.length; i++) {
    var node = nodes[i];
    if (node.getAttribute('data-ob-init')) continue;
    var opt = charts[node.getAttribute(attrName)];
    if (!opt) continue;
    node.setAttribute('data-ob-init', '1');
    try {
      var c = echarts.init(node);
      opt.animation = false;
      if (formatValueAxis) obApplyValueAxisFormatter(opt);
      c.setOption(opt);
      (function (chart) { window.addEventListener('resize', function () { chart.resize(); }); })(c);
    } catch (e) {
      console.error(errorText, e);
    }
  }
}

// BEGIN onebase-widget-refresh
function obDisposeWidgetChart(card) {
  if (!card || !window.echarts || !window.echarts.getInstanceByDom) return;
  var node = card.querySelector('.w-chart-canvas[data-widget]');
  if (!node) return;
  var previous = window.echarts.getInstanceByDom(node);
  if (previous && previous.dispose) previous.dispose();
}

function obInitWidgetChart(card, option) {
  if (!card || !option || !window.echarts) return;
  var node = card.querySelector('.w-chart-canvas[data-widget]');
  if (!node) return;
  try {
    var previous = window.echarts.getInstanceByDom ? window.echarts.getInstanceByDom(node) : null;
    if (previous && previous.dispose) previous.dispose();
    var chart = window.echarts.init(node);
    option.animation = false;
    obApplyValueAxisFormatter(option);
    chart.setOption(option);
    node.setAttribute('data-ob-init', '1');
    window.addEventListener('resize', function () {
      if (!chart.isDisposed || !chart.isDisposed()) chart.resize();
    });
  } catch (e) {
    console.error('chart init failed', e);
  }
}

function obWidgetController(card) {
  if (!card || card._obWidgetController) return card && card._obWidgetController;
  var body = card.querySelector('[data-ob-widget-body]');
  var button = card.querySelector('[data-ob-widget-refresh]');
  var status = card.querySelector('[data-ob-widget-status]');
  if (!body || !button) return null;

  var state = { sequence: 0, abort: null, fingerprint: '' };
  var controller = {
    refresh: function () {
      var endpoint = card.getAttribute('data-widget-url') || '';
      if (!endpoint) return Promise.resolve(false);
      state.sequence += 1;
      var sequence = state.sequence;
      state.fingerprint = endpoint;
      if (state.abort) state.abort.abort();
      state.abort = window.AbortController ? new AbortController() : null;
      var options = { credentials: 'same-origin', headers: { Accept: 'application/json' } };
      if (state.abort) options.signal = state.abort.signal;
      button.disabled = true;
      button.setAttribute('aria-busy', 'true');
      card.classList.add('ob-widget-loading');
      if (status) status.textContent = '';

      return fetch(endpoint, options).then(function (response) {
        var contentType = response.headers && response.headers.get ? response.headers.get('Content-Type') || '' : '';
        if (!response.ok || contentType.toLowerCase().indexOf('application/json') !== 0) {
          throw new Error('widget refresh failed');
        }
        return response.json();
      }).then(function (payload) {
        if (sequence !== state.sequence || endpoint !== state.fingerprint) return false;
        if (!payload || typeof payload.html !== 'string') throw new Error('invalid widget response');
        obDisposeWidgetChart(card);
        body.innerHTML = payload.html;
        if (payload.chart) obInitWidgetChart(card, payload.chart);
        return true;
      }).catch(function (error) {
        if (error && error.name === 'AbortError') return false;
        if (sequence === state.sequence && status) {
          status.textContent = card.getAttribute('data-refresh-error') || 'Не удалось обновить виджет';
        }
        return false;
      }).finally(function () {
        if (sequence !== state.sequence) return;
        button.disabled = false;
        button.removeAttribute('aria-busy');
        card.classList.remove('ob-widget-loading');
        state.abort = null;
      });
    },
    state: state
  };
  button.addEventListener('click', function () { controller.refresh(); });
  card._obWidgetController = controller;
  return controller;
}

function obInitWidgetControllers() {
  var cards = document.querySelectorAll('[data-ob-widget-card]');
  for (var i = 0; i < cards.length; i++) obWidgetController(cards[i]);
}

window.obRefreshWidgetCard = function (card) {
  var controller = obWidgetController(card);
  return controller ? controller.refresh() : Promise.resolve(false);
};
// END onebase-widget-refresh

// BEGIN onebase-widget-row-nav
/* План 182C (#1617): строка list-виджета с data-ob-row-url открывает карточку
   записи. Клик и Enter. Клик не срабатывает при выделении текста и на
   ссылках/кнопках внутри ячеек; Enter работает, только когда фокус на самой
   строке. Делегирование на document: partial-refresh подменяет тело карточки,
   обработчик его переживает.
   В режиме вкладок карточка открывается новой вкладкой оболочки: Главная с
   виджетами — верхний документ /ui/app, и переход в том же окне уводил из
   оболочки вместе со всеми открытыми вкладками. */
(function () {
  if (window.__obWidgetRowNavInit) return;
  window.__obWidgetRowNavInit = true;
  function rowOf(target) {
    return target && target.closest ? target.closest('[data-ob-row-url]') : null;
  }
  // Подпись вкладки до загрузки карточки — первая ячейка строки; карточка
  // затем сама сообщает оболочке своё представление (obSetTitle).
  function rowTitle(el) {
    var cell = el.querySelector ? el.querySelector('td') : null;
    var text = cell ? String(cell.textContent || '').trim() : '';
    return text || 'Форма';
  }
  function go(el) {
    var url = el.getAttribute('data-ob-row-url');
    if (!url) return;
    try {
      // Виджет в самой оболочке (Главная /ui/app).
      if (typeof window.obOpenTab === 'function') { window.obOpenTab(url, rowTitle(el)); return; }
      // Виджет на странице внутри вкладки оболочки.
      if (typeof window.obOpenInShell === 'function' && window.obOpenInShell(url, rowTitle(el))) return;
    } catch (e) {}
    // Без оболочки (режим страниц) — переход в том же окне, как раньше.
    window.location.assign(url);
  }
  document.addEventListener('click', function (ev) {
    var el = rowOf(ev.target);
    if (!el) return;
    if (ev.target.closest('a, button, select, input, textarea, label')) return;
    try {
      var sel = window.getSelection && window.getSelection();
      if (sel && String(sel).length > 0) return;
    } catch (e) {}
    go(el);
  });
  document.addEventListener('keydown', function (ev) {
    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    var el = rowOf(ev.target);
    if (!el || ev.target !== el) return;
    ev.preventDefault();
    go(el);
  });
})();
// END onebase-widget-row-nav

// BEGIN onebase-widget-filters
/* План 182D (#1620): интерактивные фильтры list-виджета. Изменение контрола
   пересобирает адрес карточки из её именаосванных ключей w.<виджет>.<фильтр>
   (чужие ключи в адрес карточки не попадают — сервер отвергает их с 400),
   синхронизирует адрес строки (pushState — F5 и Back/Forward восстанавливают
   отбор; ключи других карточек в адресе сохраняются) и перечитывает карточку
   существующим контроллером: abort/sequence защищают от поздних ответов,
   свежий запрос идёт мимо кеша. Сброс очищает контролы карточки; popstate
   восстанавливает значения контролов из адреса и перечитывает карточки,
   чей адрес изменился. */
(function () {
  if (window.__obWidgetFiltersInit) return;
  window.__obWidgetFiltersInit = true;

  function filterCard(el) {
    return el && el.closest ? el.closest('[data-ob-widget-card]') : null;
  }

  function filterNodes(card) {
    return card.querySelectorAll('[data-ob-filter]');
  }

  // Пар ключ→значение контролов карточки.
  function collectFilters(card) {
    var out = [];
    var nodes = filterNodes(card);
    for (var i = 0; i < nodes.length; i++) {
      out.push({ key: nodes[i].getAttribute('data-ob-filter'), value: nodes[i].value || '' });
    }
    return out;
  }

  // Адрес карточки: subsystem + только её собственные непустые ключи.
  function rebuildEndpoint(card, filters) {
    var base = (card.getAttribute('data-widget-url') || '').split('?')[0];
    var params = new URLSearchParams(window.location.search);
    var sub = params.get('subsystem');
    if (sub) params.set('subsystem', sub); else params.delete('subsystem');
    var own = new URLSearchParams();
    if (sub) own.set('subsystem', sub);
    for (var i = 0; i < filters.length; i++) {
      if (filters[i].value !== '') own.set(filters[i].key, filters[i].value);
    }
    var qs = own.toString();
    return qs ? base + '?' + qs : base;
  }

  // Адрес строки: текущий поиск с заменой ключей ЭТОЙ карточки — ключи
  // остальных карточек и subsystem сохраняются.
  function mergedSearch(filters) {
    var params = new URLSearchParams(window.location.search);
    for (var i = 0; i < filters.length; i++) {
      if (filters[i].value !== '') params.set(filters[i].key, filters[i].value);
      else params.delete(filters[i].key);
    }
    return params.toString();
  }

  function applyEndpoint(card, endpoint, search) {
    var previous = card.getAttribute('data-widget-url') || '';
    if (previous !== endpoint) {
      card.setAttribute('data-widget-url', endpoint);
      if (window.obRefreshWidgetCard) window.obRefreshWidgetCard(card);
    }
    if (search !== null && window.history && window.history.pushState &&
        (window.location.search || '') !== '?' + search) {
      window.history.pushState({}, '', search ? '?' + search : window.location.pathname);
    }
  }

  document.addEventListener('change', function (ev) {
    var el = ev.target;
    if (!el || !el.hasAttribute || !el.hasAttribute('data-ob-filter')) return;
    var card = filterCard(el);
    if (!card) return;
    var filters = collectFilters(card);
    applyEndpoint(card, rebuildEndpoint(card, filters), mergedSearch(filters));
  });

  // Enter в текстовом поле применяет отбор сразу, не дожидаясь blur.
  document.addEventListener('keydown', function (ev) {
    if (ev.key !== 'Enter') return;
    var el = ev.target;
    if (!el || !el.hasAttribute || !el.hasAttribute('data-ob-filter')) return;
    ev.preventDefault();
    var card = filterCard(el);
    if (!card) return;
    var filters = collectFilters(card);
    applyEndpoint(card, rebuildEndpoint(card, filters), mergedSearch(filters));
  });

  document.addEventListener('click', function (ev) {
    var el = ev.target;
    if (!el || !el.closest || !el.closest('[data-ob-filter-reset]')) return;
    var card = filterCard(el);
    if (!card) return;
    var nodes = filterNodes(card);
    for (var i = 0; i < nodes.length; i++) nodes[i].value = '';
    var filters = collectFilters(card);
    applyEndpoint(card, rebuildEndpoint(card, filters), mergedSearch(filters));
  });

  // Back/Forward: значения контролов восстанавливаются из адреса, карточки
  // перечитываются. Сервер отрисовывает полную страницу по адресу сам.
  window.addEventListener('popstate', function () {
    var params = new URLSearchParams(window.location.search);
    var cards = document.querySelectorAll('[data-ob-widget-card]');
    for (var i = 0; i < cards.length; i++) {
      var card = cards[i];
      if (!filterNodes(card).length) continue;
      var nodes = filterNodes(card);
      for (var j = 0; j < nodes.length; j++) {
        nodes[j].value = params.get(nodes[j].getAttribute('data-ob-filter')) || '';
      }
      var endpoint = rebuildEndpoint(card, collectFilters(card));
      if ((card.getAttribute('data-widget-url') || '') !== endpoint) {
        card.setAttribute('data-widget-url', endpoint);
        if (window.obRefreshWidgetCard) window.obRefreshWidgetCard(card);
      }
    }
  });
})();
// END onebase-widget-filters

function obInitReportChart() {
  if (!window.echarts) return;
  var node = document.getElementById('ob-chart');
  if (!node || node.getAttribute('data-ob-init')) return;
  var opt = obReadJSONScript('ob-report-chart', null);
  if (!opt) return;
  node.setAttribute('data-ob-init', '1');
  try {
    var c = echarts.init(node);
    opt.animation = false;
    obApplyValueAxisFormatter(opt);
    c.setOption(opt);
    window.addEventListener('resize', function () { c.resize(); });
  } catch (e) {
    console.error('report chart init failed', e);
  }
}

// Виджеты рабочего стола: диаграммы и контроллеры обновления. Оболочка зовёт
// повторно после смены раздела без перезагрузки — уже инициализированные
// узлы пропускаются (data-ob-init, card._obWidgetController).
window.obInitDashboard = function () {
  obInitMappedCharts('ob-widget-charts', '.w-chart-canvas[data-widget]', 'data-widget', 'chart init failed', true);
  obInitWidgetControllers();
  if (window.obInitLiveList) window.obInitLiveList();
};

obReady(function () {
  window.obInitDashboard();
  obInitMappedCharts('ob-page-charts', '.w-chart-canvas[data-pagechart]', 'data-pagechart', 'page chart init failed', false);
  obInitReportChart();
});

function obInitFormDirty() {
  var f = document.querySelector('#main-form[data-ob-dirty-watch="1"]');
  if (!f) return;
  window._obFormDirty = false;
  var base = document.title;
	function setDirty(dirty) {
	  dirty = !!dirty;
	  window._obFormDirty = dirty;
	  document.title = dirty ? ('● ' + base) : base;
	  if (typeof window.obSetEmbeddedDirty === 'function') window.obSetEmbeddedDirty(dirty);
  }
	function mark() { setDirty(true); }
	window.obSetAutoFormDirty = setDirty;
  f.addEventListener('input', mark, true);
  f.addEventListener('change', mark, true);
	f.addEventListener('submit', function (e) {
	  if (typeof window.obSetManagedFormDirty === 'function') return;
	  Promise.resolve().then(function () {
		if (!e.defaultPrevented) setDirty(false);
	  });
	});
  window.addEventListener('beforeunload', function (e) {
    if (window._obFormDirty) {
      e.preventDefault();
      e.returnValue = '';
      return '';
    }
  });
  // Auto-generated entity forms do not load managed.js, so their documented
  // Escape shortcut has to live here. Let an open picker consume Escape first.
  document.addEventListener('keydown', function (e) {
    if (e.defaultPrevented || (e.key !== 'Escape' && e.keyCode !== 27) || obHasBlockingModal()) return;
    var cancel = document.querySelector('[data-ob-popup-cancel], [data-ob-close-tab], a.btn-cancel');
    if (!cancel) return;
    if (!window.__obEmbedded && window._obFormDirty && !confirm(window.obUIMessage('unsavedClose', 'Данные были изменены и не записаны. Закрыть форму?'))) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    if (cancel.dataset) cancel.dataset.obCloseReason = 'escape';
    cancel.click();
    if (cancel.dataset) delete cancel.dataset.obCloseReason;
  }, true);
}
obReady(obInitFormDirty);

function obInitAttachments() {
  var panel = document.querySelector('[data-ob-attachments]');
  if (!panel) return;
  var url = panel.getAttribute('data-attachments-url') || '';
  if (!url) return;
  function fmtSize(b) {
    if (b < 1024) return b + ' Б';
    if (b < 1024 * 1024) return (b / 1024).toFixed(1) + ' КБ';
    return (b / 1024 / 1024).toFixed(1) + ' МБ';
  }
  function loadAtts() {
    fetch(url)
      .then(function (r) { return r.json(); })
      .then(function (atts) {
        var cnt = document.getElementById('att-count');
        var list = document.getElementById('att-list');
        if (!cnt || !list) return;
        cnt.textContent = atts.length ? atts.length + ' файл(ов)' : '';
        if (!atts.length) {
          list.innerHTML = '<p style="color:#94a3b8;font-size:13px;margin:0">Нет вложений</p>';
          return;
        }
        list.innerHTML = '';
        atts.forEach(function (a) {
          var row = document.createElement('div');
          row.style.cssText = 'display:flex;align-items:center;gap:8px;padding:6px 0;border-bottom:1px solid #f1f5f9';
          var nameEl = document.createElement('span');
          nameEl.style.cssText = 'flex:1;font-size:13px;word-break:break-all';
          nameEl.textContent = String(a.filename == null ? '' : a.filename);
          var sizeEl = document.createElement('span');
          sizeEl.style.cssText = 'color:#94a3b8;font-size:12px;white-space:nowrap';
          sizeEl.textContent = fmtSize(a.size_bytes);
          var aid = encodeURIComponent(String(a.id));
          var dl = document.createElement('a');
          dl.href = '/ui/attachments/' + aid + '/download';
          dl.className = 'btn btn-sm btn-secondary';
          dl.style.cssText = 'padding:3px 10px;font-size:12px';
          dl.textContent = '↓';
          var delForm = document.createElement('form');
          delForm.method = 'POST';
          delForm.action = '/ui/attachments/' + aid + '/delete';
          delForm.style.margin = '0';
          delForm.addEventListener('submit', function (e) {
            if (!confirm('Удалить вложение?')) e.preventDefault();
          });
          var delBtn = document.createElement('button');
          delBtn.type = 'submit';
          delBtn.className = 'btn btn-sm btn-danger';
          delBtn.style.cssText = 'padding:3px 8px;font-size:12px';
          delBtn.textContent = '×';
          delForm.appendChild(delBtn);
          row.appendChild(nameEl);
          row.appendChild(sizeEl);
          row.appendChild(dl);
          row.appendChild(delForm);
          list.appendChild(row);
          // Аудио (запись разговора) — встроенный проигрыватель под строкой.
          // Источник — тот же адрес скачивания, с той же проверкой прав;
          // preload="none" — запись не качается, пока её не запустили, и сама
          // не играет.
          if (a.audio) {
            var player = document.createElement('audio');
            player.controls = true;
            player.preload = 'none';
            player.src = dl.href;
            player.setAttribute('data-ob-attachment-audio', String(a.id));
            player.style.cssText = 'display:block;width:100%;margin:4px 0 8px';
            list.appendChild(player);
          }
        });
      }).catch(function () {});
  }
  loadAtts();
}
obReady(obInitAttachments);

function rsNorm(v) { return String(v || '').toLowerCase(); }

function rsFieldMap(values) {
  var out = {};
  (values || []).forEach(function (v) { if (v) out[rsNorm(v)] = v; });
  return out;
}

window.rsBeforeSubmit = function (ev) {
  var form = ev && ev.target;
  if (form && form.dataset && form.dataset.skipCollect === '1') {
    form.dataset.skipCollect = '';
    return true;
  }
  window.rsCollect();
  return true;
};

window.rsChoosePreset = function (sel) {
  if (!sel || !sel.form) return;
  var h = sel.form.querySelector('input[name="__settings"]');
  if (h) h.remove();
  sel.form.dataset.skipCollect = '1';
  sel.form.submit();
};

function obPresetReportSettings() {
  var hidden = document.getElementById('rs-json');
  if (!hidden) return;
  var raw = hidden.value || hidden.dataset.base || '';
  if (!raw) return;
  if (!hidden.value) hidden.value = raw;
  try {
    var s = JSON.parse(raw);
    var comp = (s && s.composition) || {};
    var groups = comp.Groupings || comp.groupings || [];
    var meas = comp.Measures || comp.measures || [];
    var mf = meas.map(function (m) { return m.Field || m.field; });
    var groupMap = rsFieldMap(groups);
    var measureMap = rsFieldMap(mf);
    document.querySelectorAll('.rs-group,.rs-measure').forEach(function (el) { el.checked = false; });
    document.querySelectorAll('.rs-group').forEach(function (el) { if (groupMap[rsNorm(el.value)]) el.checked = true; });
    document.querySelectorAll('.rs-measure').forEach(function (el) { if (measureMap[rsNorm(el.value)]) el.checked = true; });
    var ap = comp.Appearance || comp.appearance || {};
    var lines = ap.lines || ap.Lines || '';
    if (lines === 'horizontal') lines = '';
    var le = document.getElementById('rs-lines');
    if (le) le.value = lines;
    var ze = document.getElementById('rs-zebra');
    if (ze) ze.checked = !!(ap.zebra || ap.Zebra);
    // Начальное сворачивание групп: пустое поле = ключа нет = всё развёрнуто.
    // Ноль — значимое значение, поэтому проверяем именно на null/undefined.
    var ce = document.getElementById('rs-collapse-to');
    if (ce) {
      var ct = ap.collapse_to;
      if (ct === null || ct === undefined) ct = ap.CollapseTo;
      ce.value = (ct === null || ct === undefined) ? '' : ct;
    }
  } catch (e) {}
}

window.rsCollect = function () {
  var hidden = document.getElementById('rs-json');
  var prev = {};
  var raw = hidden ? (hidden.value || hidden.dataset.base || '') : '';
  if (hidden && !hidden.value && raw) hidden.value = raw;
  if (raw) {
    try {
      prev = JSON.parse(raw) || {};
    } catch (e) {
      prev = {};
    }
  }
  var prevComp = (prev && prev.composition) || {};
  var prevGroups = prevComp.Groupings || prevComp.groupings || [];
  var prevGroupByField = rsFieldMap(prevGroups);
  var prevMeasures = prevComp.Measures || prevComp.measures || [];
  var prevByField = {};
  var prevMeasureField = {};
  prevMeasures.forEach(function (m) {
    var f = m && (m.Field || m.field);
    if (f) {
      prevByField[rsNorm(f)] = m;
      prevMeasureField[rsNorm(f)] = f;
    }
  });
  var groupings = [];
  document.querySelectorAll('.rs-group:checked').forEach(function (c) {
    groupings.push(prevGroupByField[rsNorm(c.value)] || c.value);
  });
  var measures = [];
  document.querySelectorAll('.rs-measure:checked').forEach(function (c) {
    var key = rsNorm(c.value);
    var src = prevByField[key] || {};
    var m = { Field: prevMeasureField[key] || c.value, Agg: src.Agg || src.agg || 'sum' };
    var title = src.Title || src.title;
    if (title) m.Title = title;
    var align = src.Align || src.align;
    if (align) m.Align = align;
    var format = src.Format || src.format;
    if (format) m.Format = format;
    measures.push(m);
  });
  var filters = [];
  document.querySelectorAll('.rs-filter-row').forEach(function (row) {
    var f = row.querySelector('.rs-f-field');
    var op = row.querySelector('.rs-f-op');
    var v = row.querySelector('.rs-f-value');
    if (f && op && f.value) filters.push({ field: f.value, op: op.value, value: v ? v.value : '' });
  });
  var variantEl = document.querySelector('input[name="__variant"]');
  var lines = (document.getElementById('rs-lines') || {}).value || '';
  var zebra = !!(document.getElementById('rs-zebra') || {}).checked;
  var columns = prevComp.Columns || prevComp.columns || [];
  var sort = prevComp.Sort || prevComp.sort || [];
  var totals = prevComp.Totals || prevComp.totals;
  var detail = (typeof prevComp.Detail !== 'undefined') ? prevComp.Detail : prevComp.detail;
  var appearance = { lines: lines, zebra: zebra };
  var collapseTo = parseInt(((document.getElementById('rs-collapse-to') || {}).value || '').trim(), 10);
  if (!isNaN(collapseTo) && collapseTo >= 0) appearance.collapse_to = collapseTo;
  var nextComp = { Groupings: groupings, Measures: measures, Appearance: appearance };
  if (columns && columns.length) nextComp.Columns = columns;
  if (sort && sort.length) nextComp.Sort = sort;
  if (totals) nextComp.Totals = totals;
  if (typeof detail !== 'undefined') nextComp.Detail = !!detail;
  var s = { variant: variantEl ? variantEl.value : '', composition: nextComp, filters: filters };
  if (hidden) hidden.value = JSON.stringify(s);
};

window.rsAddFilter = function () {
  var tpl = document.getElementById('rs-filter-tpl');
  var rows = document.getElementById('rs-filter-rows');
  if (!tpl || !tpl.content || !rows) return;
  rows.appendChild(tpl.content.cloneNode(true));
};

function obReportRemoveSettingsInput(form) {
  if (!form) return;
  var hidden = form.querySelector('input[name="__settings"]');
  if (hidden) hidden.remove();
}

function obReportSubmitSelect(sel, resetPreset) {
  if (!sel || !sel.form) return;
  obReportRemoveSettingsInput(sel.form);
  if (resetPreset) {
    var preset = sel.form.querySelector('select[name="__preset"]');
    if (preset) preset.value = '__standard';
  }
  sel.form.submit();
}

function obInitReportDelegates() {
  if (window.__obReportDelegates) return;
  window.__obReportDelegates = true;
  document.addEventListener('change', function (e) {
    if (!e.target.closest) return;
    var preset = e.target.closest('[data-ob-report-preset-submit]');
    if (preset) {
      obReportSubmitSelect(preset, false);
      return;
    }
    var variant = e.target.closest('[data-ob-report-variant-submit]');
    if (variant) {
      obReportSubmitSelect(variant, true);
      return;
    }
    var rsPreset = e.target.closest('[data-ob-rs-choose-preset]');
    if (rsPreset) window.rsChoosePreset(rsPreset);
  });
  document.addEventListener('click', function (e) {
    if (!e.target.closest) return;
    var addFilter = e.target.closest('[data-ob-rs-add-filter]');
    if (addFilter) {
      e.preventDefault();
      window.rsAddFilter();
    }
  });
  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form || !form.matches || !form.matches('[data-ob-rs-before-submit]')) return;
    if (window.rsBeforeSubmit(e) === false) e.preventDefault();
  }, true);
}

// rcBuildView — состояние сворачивания одной скомпонованной таблицы отчёта.
// Каждая группа помнит, раскрыта ли она; видимость строки пересчитывается по
// цепочке предков. Прежний код прятал/показывал поддерево целиком по префиксу
// пути, из-за чего клик по свёрнутой группе вываливал сразу все уровни до
// деталей — с начальным сворачиванием (issue #575) это делало его бесполезным.
function rcBuildView(table) {
  var tbody = table.tBodies[0] || table;
  var groups = [];
  var byPath = {};
  tbody.querySelectorAll('tr.grp').forEach(function (tr) {
    var cell = tr.querySelector('td');
    var g = {
      tr: tr,
      cell: cell,
      path: tr.getAttribute('data-group') || '',
      // Начальное состояние рисует сервер (appearance.collapse_to): «▶» —
      // группа свёрнута. Без ключа все группы приходят развёрнутыми.
      open: !cell || cell.textContent.trim().charAt(0) !== '▶'
    };
    groups.push(g);
    byPath[g.path] = g;
  });

  // Путь родителя — путь без последнего сегмента. Разделитель внутри значения
  // группировки сервер экранирует (%2F), поэтому резать по «/» безопасно.
  function parentOf(path) {
    var i = path.lastIndexOf('/');
    return i <= 0 ? '' : path.slice(0, i);
  }
  function ancestorsOpen(path) {
    for (var p = parentOf(path); p !== ''; p = parentOf(p)) {
      var g = byPath[p];
      if (g && !g.open) return false;
    }
    return true;
  }
  function apply() {
    groups.forEach(function (g) {
      g.tr.style.display = ancestorsOpen(g.path) ? '' : 'none';
      if (!g.cell) return;
      var mark = g.open ? '▼' : '▶';
      var text = g.cell.textContent;
      if (text.charAt(0) !== mark) g.cell.textContent = mark + text.slice(1);
    });
    tbody.querySelectorAll('tr.det,tr.subtotal').forEach(function (tr) {
      var g = byPath[tr.getAttribute('data-parent') || ''];
      var show = !g || (g.open && ancestorsOpen(g.path));
      tr.style.display = show ? '' : 'none';
    });
  }

  groups.forEach(function (g) {
    g.tr.style.cursor = 'pointer';
    g.tr.addEventListener('click', function () {
      g.open = !g.open;
      apply();
    });
  });

  return {
    setAll: function (open) {
      groups.forEach(function (g) { g.open = open; });
      apply();
    }
  };
}

function obInitReportCompositionControls() {
  var views = [];
  document.querySelectorAll('table.report-composed').forEach(function (table) {
    views.push(rcBuildView(table));
  });
  if (!views.length) return;
  function setAll(open) {
    return function () { views.forEach(function (v) { v.setAll(open); }); };
  }
  var expandBtn = document.getElementById('rc-expand');
  if (expandBtn) expandBtn.addEventListener('click', setAll(true));
  var collapseBtn = document.getElementById('rc-collapse');
  if (collapseBtn) collapseBtn.addEventListener('click', setAll(false));
}

function obInitReportBlocks() {
  try {
    document.querySelectorAll('details.report-block').forEach(function (el) {
      var key = 'rb-' + location.pathname + '-' + el.dataset.block;
      var saved = localStorage.getItem(key);
      if (saved === '1') el.open = true;
      else if (saved === '0') el.open = false;
      el.addEventListener('toggle', function () { localStorage.setItem(key, el.open ? '1' : '0'); });
    });
  } catch (e) {}
}

function jlMove(btn, dir) {
  var tr = btn && btn.closest ? btn.closest('tr') : null;
  if (!tr || !tr.parentNode) return;
  if (dir < 0 && tr.previousElementSibling) tr.parentNode.insertBefore(tr, tr.previousElementSibling);
  if (dir > 0 && tr.nextElementSibling) tr.parentNode.insertBefore(tr.nextElementSibling, tr);
}

function jlCollect() {
  var rows = document.querySelectorAll('#jl-columns .jl-col-row');
  var cols = [];
  rows.forEach(function (row) {
    var cb = row.querySelector('.jl-visible');
    cols.push({ field: row.getAttribute('data-field') || '', visible: !!(cb && cb.checked) });
  });
  var hidden = document.getElementById('jl-settings-json');
  if (hidden) hidden.value = JSON.stringify({ columns: cols });
}

function jlBeforeSubmit() {
  jlCollect();
  return true;
}

window.jlMove = jlMove;
window.jlCollect = jlCollect;
window.jlBeforeSubmit = jlBeforeSubmit;

function obInitJournalDelegates() {
  if (window.__obJournalDelegates) return;
  window.__obJournalDelegates = true;
  document.addEventListener('click', function (e) {
    if (!e.target.closest) return;
    var move = e.target.closest('[data-ob-jl-move]');
    if (move) {
      e.preventDefault();
      jlMove(move, parseInt(move.getAttribute('data-ob-jl-move') || '0', 10));
      return;
    }
  });
  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form || !form.matches || !form.matches('[data-ob-jl-before-submit]')) return;
    if (jlBeforeSubmit() === false) e.preventDefault();
  }, true);
}

obReady(function () {
  obInitReportDelegates();
  obInitJournalDelegates();
  obPresetReportSettings();
  obInitReportCompositionControls();
  obInitReportBlocks();
});

// Выделенная строка списка — ссылка на DOM-узел, а не id: команды меню читают
// с неё data-*-url. Читать переменную напрямую нельзя, только через listSel():
// узел мог быть отцеплен от документа живым обновлением списка (план 87
// заменяет innerHTML контейнера целиком). Тогда подсветки на экране уже нет, а
// переменная всё ещё указывает на строку — команда сработала бы по записи,
// которую пользователь не выбирал и не видит.
var _listSel = null;

function listSel() {
  if (_listSel && (!document.contains(_listSel) || !obElementVisible(_listSel))) {
    var stale = _listSel;
    _listSel = null;
    listSelPaint(stale, false);
    stale.setAttribute('aria-selected', 'false');
    stale.setAttribute('tabindex', '-1');
  }
  return _listSel;
}

function obListConfig() {
  return obReadJSONScript('ob-list-config', { labels: {} }) || { labels: {} };
}

// BEGIN onebase-row-url (executed directly by the Node regression test)
// Ссылки строк списка собираются из опорных адресов, объявленных один раз на
// контейнере (data-ob-row-base, -subsystem, -list-url, -copy-url, -can-copy,
// -activity-enabled), а не повторяются в каждой строке: на списке из 100 строк
// это экономит около 1,5 КБ на строку. Строки, приходящие из JSON при подгрузке,
// по-прежнему могут нести готовые ссылки — они имеют приоритет.
var OB_ROW_OWN = {
  open: 'openUrl', folder: 'folderUrl', mark: 'markUrl', unmark: 'unmarkUrl',
  del: 'delUrl', unpost: 'unpostUrl', activityShow: 'activityShowUrl',
  activityHide: 'activityHideUrl', detail: 'obDetailUrl', copy: 'copyUrl'
};
// Ссылка действия строки собирается из опорных адресов контейнера и
// идентификатора строки: раньше каждая строка несла десять готовых URL, и на
// списке из 100 строк это давало больше половины веса страницы. Параметр
// добавляется штатным URLSearchParams, а не подстановкой в строку, — иначе
// пользовательский ввод, сохранённый в query списка, мог бы подменить слот.
function obRowParamURL(base, name, value) {
  // Через new URL() нельзя: он percent-кодирует кириллицу в пути, и адрес
  // перестаёт совпадать с тем, что отдаёт сервер. Трогаем только строку запроса.
  var hash = '';
  var h = base.indexOf('#');
  if (h >= 0) { hash = base.slice(h); base = base.slice(0, h); }
  var q = base.indexOf('?');
  var path = q >= 0 ? base.slice(0, q) : base;
  var params = new URLSearchParams(q >= 0 ? base.slice(q + 1) : '');
  params.set(name, value);
  var query = params.toString();
  return path + (query ? '?' + query : '') + hash;
}
function obRowUrl(row, kind) {
  if (!row) return '';
  var own = row.dataset[OB_ROW_OWN[kind]];
  if (own) return own;                     // строка из JSON-подгрузки несёт свои ссылки
  var box = row.closest('[data-ob-row-base]');
  if (!box) return '';
  var id = row.dataset.obEntityId || '';
  if (!id) return '';
  var base = box.dataset.obRowBase || '';
  var sub = box.dataset.obRowSubsystem || '';
  var item = base + '/' + encodeURIComponent(id);
  switch (kind) {
    case 'open': return item + (sub ? '?subsystem=' + encodeURIComponent(sub) : '');
    case 'mark': return item + '/delete?mark=1';
    case 'unmark': return item + '/delete?mark=0';
    case 'del': return item + '/delete';
    case 'unpost': return item + '/unpost';
    case 'activityShow': return item + '/activity?active=1';
    case 'activityHide': return item + '/activity?active=0';
    case 'detail': return item + '/detail-panel';
    case 'folder': return obRowParamURL(box.dataset.obRowListUrl || base, 'parent', id);
    case 'copy':
      if (box.dataset.obRowCanCopy !== '1') return '';
      return obRowParamURL(box.dataset.obRowCopyUrl || (base + '/new'), 'copy', id);
  }
  return '';
}
function obRowActivityEnabled(row) {
  if (!row) return false;
  var own = row.dataset.activityEnabled;
  if (own) return own === '1';
  var box = row.closest('[data-ob-row-base]');
  return !!box && box.dataset.obRowActivityEnabled === '1';
}
// Ключ выделенной строки: идентификатор устойчив к перерисовке списка, тогда как
// прежний data-open-url на строках больше не выводится.
function obRowKey(row) {
  if (!row) return '';
  return row.dataset.obEntityId || row.getAttribute('data-open-url') || '';
}
// END onebase-row-url
function obListLabel(key, fallback) {
  var labels = obListConfig().labels || {};
  return labels[key] || fallback;
}

function listTitle() {
  var h = document.querySelector('h2');
  return h ? h.textContent.replace(/\s+/g, ' ').trim() : 'Форма';
}

function listOpen(url, title) {
  if (!url) return;
  try {
    if (window.obOpenInShell && window.obOpenInShell(url, title || listTitle())) return;
  } catch (e) {}
  window.location.href = url;
}

function listSelPaint(el, on) {
  el.querySelectorAll('td').forEach(function (td) { td.style.background = on ? '#dbeafe' : ''; });
  el.classList.toggle('tile-selected', on);
}

// Единственное место, где меняется выделение: снимает подсветку с прежней
// строки, ставит на новую (null — снять выделение) и приводит кнопку
// «Действия» в соответствие новому состоянию.
function listSetSel(tr, options) {
  var prev = listSel();
  if (prev && prev !== tr) {
    listSelPaint(prev, false);
    prev.setAttribute('aria-selected', 'false');
    prev.setAttribute('tabindex', '-1');
  }
  document.querySelectorAll('[data-ob-list-row]').forEach(function (row) {
    if (row === tr) return;
    row.setAttribute('aria-selected', 'false');
    row.setAttribute('tabindex', '-1');
  });
  _listSel = tr || null;
  if (_listSel) {
    listSelPaint(_listSel, true);
    _listSel.setAttribute('aria-selected', 'true');
    _listSel.setAttribute('tabindex', '0');
    if (options && options.focus && _listSel.focus) {
      try { _listSel.focus({ preventScroll: true }); } catch (_) { _listSel.focus(); }
    }
  } else {
    var first = options && options.root
      ? obListRowsIn(options.root)[0]
      : obListRows()[0];
    if (first) {
      first.setAttribute('tabindex', '0');
      if (options && options.focus && first.focus) {
        try { first.focus({ preventScroll: true }); } catch (_) { first.focus(); }
      }
    }
  }
  listSyncActionsBtn();
  // Панель следует за курсором: стрелки ↑↓ двигают выбор. Для списков сущностей
  // карточка при открытой панели лениво перечитывается отдельным защищённым GET.
  if (typeof obDetailRender === 'function') obDetailRender();
}

function obListRowsIn(root) {
  if (!root || !root.querySelectorAll) return [];
  return Array.prototype.slice.call(root.querySelectorAll('[data-ob-list-row]')).filter(obElementVisible);
}

// A live refresh replaces every row node. Even without a selected row, each
// refreshed list must keep one Tab entry point (the first visible row).
function obEnsureListRovingTabindex(root) {
  var rows = obListRowsIn(root);
  var selected = listSel();
  var current = selected && root.contains && root.contains(selected) ? selected : null;
  for (var i = 0; i < rows.length; i++) {
    rows[i].setAttribute('tabindex', rows[i] === (current || rows[0]) ? '0' : '-1');
  }
}

// Пока строка не выбрана, кнопка «Действия» приглушена, но остаётся на месте и
// остаётся кликабельной. Прятать её нельзя: на свежеоткрытом списке не выбрано
// ничего, и кнопка исчезала бы при каждом открытии — пользователь просто не
// узнал бы, что она есть. Атрибут disabled тоже не годится: браузер гасит на
// нём клик, и объяснить причину было бы негде.
function listSyncActionsBtn() {
  var on = !!listSel();
  document.querySelectorAll('[data-ob-list-actions]').forEach(function (b) {
    b.setAttribute('aria-disabled', on ? 'false' : 'true');
    b.title = on
      ? obListLabel('actionsReady', 'Команды для выбранной строки')
      : obListLabel('selectRowFirst', 'Сначала выберите строку списка');
  });
}

// Возврат выделения после перерисовки списка: та же запись опознаётся по
// obRowKey() — то есть по data-ob-entity-id, который несут все три вида строк
// (таблица, плитка, дерево); строки из JSON-подгрузки откатываются на свой
// data-open-url.
// Записи не стало в выдаче — выделение снимается, а не остаётся на призраке.
function listRestoreSel(key, root, options) {
  var next = null;
  if (key) {
    var rows = (root || document).querySelectorAll('[data-ob-list-row]');
    for (var i = 0; i < rows.length; i++) {
      if (obRowKey(rows[i]) === key) { next = rows[i]; break; }
    }
  }
  listSetSel(next, { focus: !!(options && options.focus), root: root || document });
  obEnsureListRovingTabindex(root || document);
}

function obReplaceLiveListContents(cur, fresh) {
  if (!cur || !fresh) return;
  var selected = listSel();
  var selMine = !!(selected && cur.contains(selected));
  var restoreFocus = !!(selMine && document.activeElement && cur.contains(document.activeElement));
  var selKey = selMine ? listSelKey() : '';
  // Даже если выбранной строки сейчас нет, кэш мог остаться от прежнего выбора.
  // После live refresh такой ответ уже не описывает новую версию списка.
  if (typeof obDetailInvalidate === 'function') obDetailInvalidate();
  var oldFeed = cur.querySelector('#feed-more');
  if (oldFeed && oldFeed.__obFeedDispose) oldFeed.__obFeedDispose();
  cur.innerHTML = fresh.innerHTML;
  obInitFeed(cur);
  if (selMine) listRestoreSel(selKey, cur, { focus: restoreFocus });
  else obEnsureListRovingTabindex(cur);
}

function listSelKey() {
  var sel = listSel();
  return obRowKey(sel);
}

function listRowClick(e, tr) {
  if (obIsInteractiveTarget(e.target)) return;
  listSetSel(tr, { focus: true });
}

function listRowDblClick(e, tr) {
  if (obIsInteractiveTarget(e.target)) return;
  listActivateRow(tr);
}

function listActivateRow(tr) {
  if (!tr) return;
  if (tr.dataset.isFolder === '1') window.location.href = obRowUrl(tr, 'folder');
  else listOpen(obRowUrl(tr, 'open'));
}

// Встроенные горячие клавиши — привычные по 1С. Живут в ui.js, потому что нужны
// и на списках, и на формах — как автогенерируемых, так и управляемых
// (managed.js грузится только на вторых).
//
//   Форма:  Ctrl+Enter — «Провести и закрыть» (нет такой кнопки — «Записать»),
//           Ctrl+S — «Записать».
//   Список: Ins — создать, ↑/↓ — курсор по строкам, Enter/F2 — открыть,
//           Ctrl+F — строка поиска. Delete (пометить на удаление) — отдельно.
//
// Буквенные сочетания разбираем по e.code, а не по e.key: при русской раскладке
// Ctrl+S приходит как «ы», и проверка по e.key просто не сработала бы.
function obFormActionButton(values) {
  for (var i = 0; i < values.length; i++) {
    if (values[i] === 'post_and_close') {
      var closeBtn = document.querySelector('button[data-ob-form-close="post"]');
      if (closeBtn && !closeBtn.disabled) return closeBtn;
    }
	if (values[i] === '') {
	  var popupSave = document.querySelector('button[data-ob-form-close="save_and_select"]');
	  if (popupSave && !popupSave.disabled) return popupSave;
	}
    var btn = document.querySelector('button[name="_action"][value="' + values[i] + '"]');
    if (btn && !btn.disabled) return btn;
  }
  return null;
}

function obIsTypingTarget(el) {
  if (!el) return false;
  if (el.isContentEditable || (el.closest && el.closest('[contenteditable]:not([contenteditable="false"])'))) return true;
  if (!el.tagName) return false;
  return /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName);
}

function obIsInteractiveTarget(el) {
  if (!el || !el.closest) return false;
  return !!el.closest('a[href],button,input,textarea,select,option,summary,[contenteditable]:not([contenteditable="false"]),[role="button"],[role="link"],[role="menuitem"]');
}

function obHasBlockingModal() {
  return !!((window.obImageViewerIsOpen && window.obImageViewerIsOpen()) ||
    document.getElementById('ob-managed-close-confirm') ||
    document.getElementById('_ref-picker-modal') ||
    document.getElementById('_item-picker-modal') ||
    document.getElementById('_ref-create-modal'));
}
window.obHasBlockingModal = obHasBlockingModal;

function obElementVisible(el) {
  if (!el) return false;
  for (var cur = el; cur && cur.nodeType === 1; cur = cur.parentElement) {
    if (cur.hidden || cur.getAttribute('aria-hidden') === 'true' || cur.style.display === 'none' || cur.style.visibility === 'hidden') return false;
    if (window.getComputedStyle) {
      var style = window.getComputedStyle(cur);
      if (style && (style.display === 'none' || style.visibility === 'hidden')) return false;
    }
  }
  return true;
}
window.obElementVisible = obElementVisible;

function obNormalizeFormHotkey(value) {
  var key = String(value || '').trim().toUpperCase();
  if (key === 'F2' || key === 'F4' || key === 'F7' || key === 'F8' || key === 'F9' || key === 'F10') return key;
  return '';
}
window.obNormalizeFormHotkey = obNormalizeFormHotkey;

function obFormHotkeyCandidateEnabled(candidate, root) {
  if (!candidate || typeof candidate.click !== 'function') return false;
  for (var cur = candidate; cur && cur.nodeType === 1; cur = cur.parentElement) {
    if (cur.disabled === true || cur.inert === true) return false;
    if (cur.getAttribute) {
      if (String(cur.getAttribute('aria-disabled') || '').trim().toLowerCase() === 'true') return false;
      if (cur.hasAttribute && cur.hasAttribute('inert')) return false;
      // matches(':disabled') follows the browser's fieldset rules, including
      // controls disabled by an ancestor rather than by their own property.
      if (cur.matches) {
        try { if (cur.matches(':disabled')) return false; } catch (_) {}
      }
      // Minimal DOM implementations may not support :disabled. Fail closed for
      // an explicitly disabled fieldset there as well.
      if (String(cur.tagName || '').toUpperCase() === 'FIELDSET' &&
          (cur.disabled === true || cur.hasAttribute('disabled'))) return false;
    }
    if (cur === root) break;
  }
  return true;
}

// obResolveActionableFormHotkey is the single authority for both dispatching
// a form hotkey and deciding whether that hotkey suppresses a built-in table
// action. It deliberately ignores the rest of the document: a stale, hidden,
// detached or background-form button must never steal F9 from the active form.
function obResolveActionableFormHotkey(key) {
  var wanted = obNormalizeFormHotkey(key);
  if (!wanted) return null;
  var form = document.getElementById('main-form');
  if (!form || !document.contains(form)) return null;
  var candidates = form.querySelectorAll('[data-ob-hotkey]');
  for (var i = 0; i < candidates.length; i++) {
    var candidate = candidates[i];
    if (obNormalizeFormHotkey(candidate.getAttribute('data-ob-hotkey')) !== wanted) continue;
    if (!document.contains(candidate) || !form.contains(candidate)) continue;
    // Managed buttons without an official click action are visual decoration:
    // clicking them is a no-op and must not suppress F9's table-row copy.
    if (!candidate.getAttribute || !String(candidate.getAttribute('data-ob-fire-click') || '').trim()) continue;
    if (!obElementVisible(candidate) || !obFormHotkeyCandidateEnabled(candidate, form)) continue;
    return candidate;
  }
  return null;
}
window.obResolveActionableFormHotkey = obResolveActionableFormHotkey;

function obListRows() {
  return Array.prototype.slice.call(document.querySelectorAll('[data-ob-list-row]')).filter(obElementVisible);
}

function obListFocusedRow() {
  var active = document.activeElement;
  var row = active && active.closest ? active.closest('[data-ob-list-row]') : null;
  return row && document.contains(row) && obElementVisible(row) ? row : null;
}

function obListCurrentRow() {
  return obListFocusedRow() || listSel();
}

function obListCanMarkDelete(row) {
  var cfg = obListConfig();
  return !!(row && row.dataset && cfg.canDelete === true &&
    row.dataset.predefined !== '1' && String(obRowUrl(row, 'mark') || '').trim());
}

function obHandleListDeleteShortcut(e) {
  if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || obIsInteractiveTarget(e.target)) return;
  if (obHasBlockingModal() || e.key !== 'Delete') return;
  var sel = obListCurrentRow();
  // Fail closed до preventDefault/confirm/network: предопределённая строка,
  // отсутствующее право или пустой endpoint не должны даже открыть confirm.
  if (!obListCanMarkDelete(sel)) return;
  e.preventDefault();
  if (listSel() !== sel) listSetSel(sel);
  listSubmit(obRowUrl(sel, 'mark'), obListLabel('markDeleteConfirm', 'Пометить на удаление?'));
}

function obInitListFocusSelection() {
  if (window.__obListFocusSelection) return;
  window.__obListFocusSelection = true;
  // Строка сама является focusable option. Когда пользователь попал на неё
  // клавишей Tab, фокус сразу становится тем же текущим элементом, что и клик:
  // Enter/F2 работают без предварительной стрелки, а ArrowDown идёт ко второй
  // строке, а не повторно выбирает первую.
  document.addEventListener('focusin', function (e) {
    if (!e.target || !e.target.closest) return;
    var row = e.target.closest('[data-ob-list-row]');
    if (row && document.contains(row) && obElementVisible(row) && listSel() !== row) listSetSel(row);
  });
}

function obListMoveCursor(delta) {
  var rows = obListRows();
  if (!rows.length) return false;
  // Читаем через listSel(), пишем через listSetSel(): после живого обновления
  // списка узел прежней строки мог быть отцеплен от документа, а сама смена
  // выделения обязана пройти через единственную точку (она же гасит/включает
  // кнопку «Действия»).
  var cur = obListCurrentRow();
  var idx = cur ? rows.indexOf(cur) : -1;
  var next = idx < 0 ? (delta > 0 ? 0 : rows.length - 1) : idx + delta;
  if (next < 0 || next >= rows.length) return true; // упёрлись в край — клавишу всё равно съедаем
  listSetSel(rows[next], { focus: true });
  if (rows[next].scrollIntoView) rows[next].scrollIntoView({ block: 'nearest' });
  return true;
}

function obHasActionableHotkey(key) {
  return !!obResolveActionableFormHotkey(key);
}

function obDOMTableFromTarget(el) {
  return el && el.closest ? el.closest('table[data-ob-dom-table]') : null;
}

function obSlickGridFromTarget(el) {
  return el && el.closest ? el.closest('.ob-grid[data-sg-tp]') : null;
}

function obDOMTableReadOnly(table) {
  // Fail closed: a DOM table is writable only when the server rendered an
  // explicit marker. This also covers a missing CanWrite value safely.
  return !table || table.getAttribute('data-ob-readonly') !== '0';
}

function obDOMSetCurrentRow(table, row, focus) {
  if (!table) return;
  var body = table.tBodies && table.tBodies[0];
  if (!body) return;
  if (row && row.parentElement !== body) row = null;
  var tabRow = row || (body.rows.length ? body.rows[0] : null);
  Array.prototype.forEach.call(body.rows, function (item) {
    item.setAttribute('aria-selected', item === row ? 'true' : 'false');
    item.setAttribute('tabindex', item === tabRow ? '0' : '-1');
  });
  table._obCurrentRow = row || null;
  window._obActiveDOMTable = table;
  window._obActiveGridName = '';
  if (row && focus && row.focus) {
    try { row.focus({ preventScroll: true }); } catch (_) { row.focus(); }
  }
}
window.obDOMSetCurrentRow = obDOMSetCurrentRow;

function obDOMPrepareRow(table, row) {
  if (!table || !row) return;
  if (!row.hasAttribute('tabindex')) row.setAttribute('tabindex', '-1');
  if (!row.hasAttribute('aria-selected')) row.setAttribute('aria-selected', 'false');
  if (obDOMTableReadOnly(table)) {
    row.querySelectorAll('input,select,textarea,button').forEach(function (control) {
      if (control.hasAttribute && (control.hasAttribute('data-ob-ref-current') || control.hasAttribute('data-ob-ref-current-self'))) return;
      control.disabled = true;
    });
  }
}
window.obDOMPrepareRow = obDOMPrepareRow;

function obDOMActiveTable(target) {
  var source = target || document.activeElement;
  var direct = obDOMTableFromTarget(source);
  if (direct) {
    // A concrete DOM-table context supersedes every previously active
    // SlickGrid, even when this table is currently hidden or detached.
    window._obActiveGridName = '';
    if (!document.contains(direct) || !obElementVisible(direct)) {
      if (window._obActiveDOMTable === direct) window._obActiveDOMTable = null;
      return null;
    }
    window._obActiveDOMTable = direct;
    return direct;
  }
  // A concrete SlickGrid target is authoritative. Never apply a shortcut to
  // an unrelated DOM table merely because it was active earlier.
  if (obSlickGridFromTarget(source)) {
    window._obActiveDOMTable = null;
    return null;
  }
  var remembered = window._obActiveDOMTable;
  if (remembered && document.contains(remembered) && obElementVisible(remembered)) return remembered;
  window._obActiveDOMTable = null;
  return null;
}

function obDOMCurrentRow(table) {
  if (!table || !table.tBodies || !table.tBodies[0]) return null;
  var body = table.tBodies[0];
  var active = document.activeElement;
  var direct = active && active.closest ? active.closest('tr') : null;
  if (direct && direct.parentElement === body) return direct;
  if (table._obCurrentRow && table._obCurrentRow.parentElement === body) return table._obCurrentRow;
  var selected = table.querySelector('tbody ._tp-sel:checked');
  var selectedRow = selected && selected.closest ? selected.closest('tr') : null;
  return selectedRow && selectedRow.parentElement === body ? selectedRow : null;
}

function obDOMCommit(table) {
  var active = document.activeElement;
  if (!active || !table.contains(active) || !/^(INPUT|SELECT|TEXTAREA)$/.test(active.tagName || '')) return true;
  if (active.disabled) return true;
  if (active.checkValidity && !active.checkValidity()) {
    if (active.reportValidity) active.reportValidity();
    return false;
  }
  if (active.blur) active.blur();
  return true;
}

function obDOMReindex(table) {
  if (!table || !table.tBodies || !table.tBodies[0]) return;
  var tpName = table.getAttribute('data-ob-dom-table') || '';
  var prefix = 'tp.' + tpName + '.';
  Array.prototype.forEach.call(table.tBodies[0].rows, function (row, index) {
    row.querySelectorAll('[name]').forEach(function (control) {
      var name = control.getAttribute('name') || '';
      if (name.indexOf(prefix) !== 0) return;
      var suffix = name.slice(prefix.length);
      var dot = suffix.indexOf('.');
      if (dot >= 0) control.setAttribute('name', prefix + index + suffix.slice(dot));
    });
  });
}
window.obDOMReindex = obDOMReindex;

function obDOMRefreshTotals(table) {
  if (typeof recalcTpTotals !== 'function') return;
  var number = table.querySelector('tbody [data-tp-num]');
  if (number) recalcTpTotals(number);
}

function obDOMNotifyMutation(table, kind) {
  if (!table || window._obDOMDeferRowEvent) return;
  var attr = kind === 'add' ? 'data-ob-rowadd' : 'data-ob-rowdel';
  if (table.getAttribute(attr) !== '1' || typeof window.obFire !== 'function') return;
  var element = table.getAttribute('data-ob-element') || table.getAttribute('data-ob-dom-table') || '';
  var tpName = table.getAttribute('data-ob-dom-table') || '';
  window.obFire(element, kind === 'add' ? 'ПриДобавленииСтроки' : 'ПриУдаленииСтроки', { _tp: tpName });
}
window.obDOMNotifyMutation = obDOMNotifyMutation;

function obDOMAddButton(table) {
  var tpName = table.getAttribute('data-ob-dom-table') || '';
  var buttons = document.querySelectorAll('[data-ob-add-tp-row],[data-ob-add-tp]');
  for (var i = 0; i < buttons.length; i++) {
    var owner = buttons[i].getAttribute('data-tp-name') || buttons[i].getAttribute('data-ob-add-tp') || '';
    // Duplicate readonly/writable placements share the same logical table
    // name. The readonly add button is disabled and must not shadow the sole
    // writable control merely because it appears first in DOM order.
    if (owner === tpName && !buttons[i].disabled) return buttons[i];
  }
  return null;
}

function obDOMFinishMutation(table, row, focusControl) {
  obDOMReindex(table);
  obDOMRefreshTotals(table);
	if (typeof window.obSetAutoFormDirty === 'function') window.obSetAutoFormDirty(true);
	else if (typeof window.obSetManagedFormDirty === 'function') window.obSetManagedFormDirty(true);
	else window._obFormDirty = true;
  var body = table && table.tBodies && table.tBodies[0];
  if (!row || !body || row.parentElement !== body) {
    obDOMSetCurrentRow(table, null, false);
    return;
  }
  obDOMPrepareRow(table, row);
  obDOMSetCurrentRow(table, row, !focusControl);
  if (focusControl) {
    var control = row.querySelector('input:not([type="hidden"]):not(:disabled),select:not(:disabled),textarea:not(:disabled)');
    if (control && control.focus) control.focus();
    else obDOMSetCurrentRow(table, row, true);
  }
}
window.obDOMFinishMutation = obDOMFinishMutation;

function obDOMAddRow(table) {
  if (!obDOMCommit(table)) return;
  var button = obDOMAddButton(table);
  var body = table.tBodies && table.tBodies[0];
  if (!button || button.disabled || !body) return;
  var count = body.rows.length;
  button.click();
  if (body.rows.length <= count) return;
  obDOMFinishMutation(table, body.rows[body.rows.length - 1], true);
}

function obDOMCopyControlValue(source, target) {
  if (source.type === 'checkbox' || source.type === 'radio') target.checked = source.checked;
  else target.value = source.value;
}

function obDOMCopyRow(table) {
  if (!obDOMCommit(table)) return;
  var source = obDOMCurrentRow(table);
  var body = table.tBodies && table.tBodies[0];
  var button = obDOMAddButton(table);
  if (!source || !body || !button || button.disabled) return;
  var count = body.rows.length;
  var wasDeferred = window._obDOMDeferRowEvent;
  window._obDOMDeferRowEvent = true;
  try { button.click(); } finally { window._obDOMDeferRowEvent = wasDeferred; }
  if (body.rows.length <= count) return;
  var copy = body.rows[body.rows.length - 1];
  var from = source.querySelectorAll('input[name],select[name],textarea[name]');
  var to = copy.querySelectorAll('input[name],select[name],textarea[name]');
  for (var i = 0; i < from.length && i < to.length; i++) obDOMCopyControlValue(from[i], to[i]);
  copy.className = source.className;
  if (source.cells && copy.cells) {
    for (var cell = 0; cell < source.cells.length && cell < copy.cells.length; cell++) copy.cells[cell].className = source.cells[cell].className;
  }
  if (source.nextSibling) body.insertBefore(copy, source.nextSibling);
  obDOMFinishMutation(table, copy, true);
  obDOMNotifyMutation(table, 'add');
}

function obDOMMoveRow(table, delta) {
  if (!obDOMCommit(table)) return;
  var row = obDOMCurrentRow(table);
  var body = table.tBodies && table.tBodies[0];
  if (!row || !body) return;
  var rows = Array.prototype.slice.call(body.rows);
  var index = rows.indexOf(row);
  var next = index + delta;
  if (index < 0 || next < 0 || next >= rows.length) return;
  if (delta < 0) body.insertBefore(row, rows[next]);
  else body.insertBefore(row, rows[next].nextSibling);
  obDOMFinishMutation(table, row, false);
}

function obDOMDeleteRows(table) {
  if (!obDOMCommit(table)) return;
  var body = table.tBodies && table.tBodies[0];
  if (!body) return;
  var rows = Array.prototype.slice.call(body.rows);
  var checked = Array.prototype.slice.call(body.querySelectorAll('._tp-sel:checked')).map(function (item) { return item.closest('tr'); }).filter(function (row) {
    return row && row.parentElement === body;
  });
  var current = obDOMCurrentRow(table);
  var remove = checked.length ? checked : (current ? [current] : []);
  if (!remove.length) return;
  var currentIndex = current ? rows.indexOf(current) : rows.indexOf(remove[0]);
  var wasDeferred = window._obDOMDeferRowEvent;
  window._obDOMDeferRowEvent = true;
  try {
    remove.forEach(function (row) {
      var button = row.querySelector('[data-ob-remove-row],.del-btn');
      if (button && button.click) button.click();
      else row.remove();
    });
  } finally { window._obDOMDeferRowEvent = wasDeferred; }
  var nextRows = Array.prototype.slice.call(body.rows);
  var next = nextRows.length ? nextRows[Math.min(Math.max(currentIndex, 0), nextRows.length - 1)] : null;
  obDOMFinishMutation(table, next, false);
  obDOMNotifyMutation(table, 'delete');
}

function obHandleDOMTableShortcut(e) {
  var direct = obDOMTableFromTarget(e.target);
  // Remembered table shortcuts are convenient after its focus sink, but never
  // steal keys from an unrelated interactive control.
  if (!direct && (obSlickGridFromTarget(e.target) || obIsInteractiveTarget(e.target))) return false;
  if (direct && e.target && e.target.closest && e.target.closest('a[href],button,summary,[contenteditable]:not([contenteditable="false"])')) return false;
  var table = obDOMActiveTable(e.target);
  if (!table || obDOMTableReadOnly(table)) return false;
  var action = null;
  if (!e.ctrlKey && e.key === 'Insert') action = function () { obDOMAddRow(table); };
  else if (!e.ctrlKey && e.key === 'F9' && !obHasActionableHotkey('F9')) action = function () { obDOMCopyRow(table); };
  else if (e.ctrlKey && e.key === 'ArrowUp') action = function () { obDOMMoveRow(table, -1); };
  else if (e.ctrlKey && e.key === 'ArrowDown') action = function () { obDOMMoveRow(table, 1); };
  else if (!e.ctrlKey && e.key === 'Delete' && (!obIsTypingTarget(e.target) || (e.target.matches && e.target.matches('._tp-sel')))) action = function () { obDOMDeleteRows(table); };
  if (!action) return false;
  e.preventDefault();
  e.stopPropagation();
  action();
  return true;
}

function obInitDOMTables() {
  document.querySelectorAll('table[data-ob-dom-table]').forEach(function (table) {
    var body = table.tBodies && table.tBodies[0];
    if (!body) return;
    Array.prototype.forEach.call(body.rows, function (row) { obDOMPrepareRow(table, row); });
    if (body.rows.length) body.rows[0].setAttribute('tabindex', '0');
  });
  function remember(e) {
    var table = obDOMTableFromTarget(e.target);
    if (!table) return;
    var row = e.target.closest && e.target.closest('tr');
    if (row && row.parentElement === (table.tBodies && table.tBodies[0])) obDOMSetCurrentRow(table, row, false);
    else obDOMSetCurrentRow(table, null, false);
  }
  document.addEventListener('mousedown', remember, true);
  document.addEventListener('focusin', remember);
}

function obInitKeyboardShortcuts() {
  if (window.__obKeyShortcuts) return;
  window.__obKeyShortcuts = true;
  obInitListFocusSelection();
  document.addEventListener('keydown', function (e) {
    if (e.defaultPrevented || e.altKey || e.metaKey || e.shiftKey) return;
    // Модальный подбор забирает клавиатуру себе.
    if (obHasBlockingModal()) return;

    if (obHandleDOMTableShortcut(e)) return;

    if (e.ctrlKey) {
      if (e.key === 'Enter') {
        var go = obFormActionButton(['post_and_close', '']);
        if (go) { e.preventDefault(); go.click(); }
        return;
      }
      if (e.code === 'KeyS') {
        var write = obFormActionButton(['']);
        if (write) { e.preventDefault(); write.click(); }
        return;
      }
      if (e.code === 'KeyF') {
        var q = document.getElementById('ob-list-config') && document.getElementById('ob-list-search');
        if (q) { e.preventDefault(); q.focus(); q.select(); }
      }
      return;
    }

    // Ввод текста важнее списковых клавиш, включая Insert: выбранная ранее
    // строка списка не должна превращать Insert в действие над данными,
    // пока пользователь редактирует поиск или другое поле.
    if (obIsInteractiveTarget(e.target)) return;
    if (e.key === 'Insert') {
      var create = document.querySelector('[data-ob-list-create]');
      if (create) { e.preventDefault(); create.click(); }
      return;
    }
    if (!obListRows().length) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      if (obListMoveCursor(e.key === 'ArrowDown' ? 1 : -1)) e.preventDefault();
      return;
    }
    var sel = obListCurrentRow();
    if ((e.key === 'Enter' || e.key === 'F2') && sel) {
      e.preventDefault();
      if (listSel() !== sel) listSetSel(sel);
      if (e.key === 'F2') listOpen(obRowUrl(sel, 'open'));
      else listActivateRow(sel);
      return;
    }
    // F9 в списке — «Создать копированием», как в 1С. В форме та же клавиша
    // копирует строку ТЧ, но туда обработчик не доходит: obHandleDOMTableShortcut
    // выше забирает F9 себе, когда активна таблица ТЧ.
    if (e.key === 'F9' && sel && obRowUrl(sel, 'copy')) {
      e.preventDefault();
      if (listSel() !== sel) listSetSel(sel);
      listOpen(obRowUrl(sel, 'copy'));
    }
  });
  document.addEventListener('keydown', obHandleListDeleteShortcut);
}

function initTreeToggle(btn) {
  btn.addEventListener('click', function (e) {
    e.stopPropagation();
    toggleTreeNode(btn);
  });
}

function toggleTreeNode(btn) {
  var tr = btn.closest('tr');
  var fid = btn.dataset.folderId;
  var expanded = btn.getAttribute('data-expanded') === '1';
  if (expanded) {
    var selected = listSel();
    treeSetVisible(fid, false);
    btn.setAttribute('data-expanded', '0');
    btn.textContent = '▶';
    if (selected && !obElementVisible(selected)) listSetSel(tr, { focus: true });
    return;
  }
  if (btn.getAttribute('data-loaded') === '1') {
    treeSetVisible(fid, true);
    btn.setAttribute('data-expanded', '1');
    btn.textContent = '▼';
    return;
  }
  btn.disabled = true;
  btn.textContent = '…';
  var cfg = obListConfig();
  var depth = (tr && tr.dataset.treeDepth) || '0';
  var url = '/ui/_tree-children/' + encodeURIComponent(cfg.treeEntity || '') + '?parent=' + encodeURIComponent(fid) + '&depth=' + encodeURIComponent(depth);
  if (cfg.subsystem) url += '&subsystem=' + encodeURIComponent(cfg.subsystem);
  if (cfg.listFormOff) url += '&lf_off=' + encodeURIComponent(cfg.listFormOff);
  fetch(url, { credentials: 'same-origin', headers: { Accept: 'application/json' } })
    .then(function (resp) {
      if (!resp.ok) throw new Error('HTTP ' + resp.status);
      return resp.json();
    })
    .then(function (data) {
      var rows = (data && data.rows) || [];
      insertTreeRows(tr, rows);
      btn.setAttribute('data-loaded', '1');
      btn.setAttribute('data-expanded', '1');
      btn.textContent = rows.length ? '▼' : '•';
    })
    .catch(function () {
      btn.textContent = '▶';
    })
    .finally(function () { btn.disabled = false; });
}

function treeSetVisible(parentId, visible) {
  document.querySelectorAll('[data-tree-parent="' + parentId + '"]').forEach(function (row) {
    row.style.display = visible ? '' : 'none';
    var childId = row.dataset.treeId;
    if (childId) {
      var expanded = row.querySelector('.tree-toggle[data-expanded="1"]') !== null;
      treeSetVisible(childId, visible && (row.dataset.isFolder !== '1' || expanded));
    }
  });
}

function insertTreeRows(parentTr, rows) {
  if (!parentTr || !rows.length) return;
  var tbody = parentTr.parentNode;
  var parentDepth = parseInt(parentTr.dataset.treeDepth || '0', 10);
  var before = parentTr.nextElementSibling;
  while (before && parseInt(before.dataset.treeDepth || '0', 10) > parentDepth) before = before.nextElementSibling;
  rows.forEach(function (row) {
    var tr = makeTreeRow(row);
    tbody.insertBefore(tr, before);
  });
}

function makeTreeRow(row) {
  var tr = document.createElement('tr');
  tr.style.cursor = 'pointer';
  if (row.marked) {
    tr.style.opacity = '0.45';
    tr.style.textDecoration = 'line-through';
  }
  tr.dataset.treeId = row.id || '';
  tr.dataset.obEntityId = row.id || '';
  tr.dataset.treeDepth = String(row.depth || 0);
  tr.dataset.treeParent = row.parent_id || '';
  tr.dataset.predefined = row.predefined ? '1' : '';
  tr.dataset.isFolder = row.is_folder ? '1' : '';
  tr.dataset.folderUrl = row.folder_url || '';
  tr.dataset.markUrl = row.mark_url || '';
  tr.dataset.delUrl = row.delete_url || '';
  tr.dataset.posted = row.posted ? '1' : '';
  tr.dataset.marked = row.marked ? '1' : '';
  tr.dataset.unpostUrl = row.unpost_url || '';
  tr.dataset.unmarkUrl = row.unmark_url || '';
  tr.dataset.activityEnabled = row.activity_enabled ? '1' : '';
  tr.dataset.activityInactive = row.activity_inactive ? '1' : '';
  tr.dataset.activityHideUrl = row.activity_hide_url || '';
  tr.dataset.activityShowUrl = row.activity_show_url || '';
  tr.dataset.openUrl = row.open_url || '';
  tr.dataset.copyUrl = row.copy_url || '';
  tr.dataset.obDetailUrl = row.detail_url || '';
  tr.setAttribute('data-ob-list-row', '');
  tr.setAttribute('tabindex', '-1');
  tr.setAttribute('aria-selected', 'false');
  var rowShortcuts = 'ArrowUp ArrowDown Enter F2';
  if (row.copy_url) rowShortcuts += ' F9';
  if (obListConfig().canDelete === true && !row.predefined && row.mark_url) rowShortcuts += ' Delete';
  tr.setAttribute('aria-keyshortcuts', rowShortcuts);
  var cells = row.cells || [];
  var treeCell = row.tree_cell || 0;
  for (var i = 0; i < cells.length; i++) {
    var td = document.createElement('td');
    if (i === treeCell) {
      var indent = document.createElement('span');
      indent.style.display = 'inline-block';
      indent.style.width = ((row.depth || 0) * 20) + 'px';
      td.appendChild(indent);
      if (row.is_folder) {
        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'tree-toggle';
        btn.setAttribute('data-folder-id', row.id || '');
        btn.setAttribute('data-expanded', '0');
        btn.setAttribute('data-loaded', '0');
        btn.title = obListLabel('collapseExpand', 'Свернуть/Развернуть');
        btn.style.cssText = 'background:none;border:none;cursor:pointer;padding:0 2px;font-size:13px';
        btn.textContent = '▶';
        initTreeToggle(btn);
        td.appendChild(btn);
        td.appendChild(document.createTextNode(' 📁 '));
      } else {
        td.appendChild(document.createTextNode('📄 '));
      }
      td.appendChild(document.createTextNode(cells[i] || ''));
      if (row.predefined) {
        var star = document.createElement('span');
        star.title = obListLabel('predefined', 'Предопределённый');
        star.style.cssText = 'color:#f59e0b;font-size:11px';
        star.textContent = ' ★';
        td.appendChild(star);
      }
    } else {
      td.textContent = cells[i] || '';
    }
    tr.appendChild(td);
  }
  var action = document.createElement('td');
  var a = document.createElement('a');
  a.className = row.is_folder ? 'btn btn-sm btn-secondary' : 'btn btn-sm btn-primary';
  a.href = row.is_folder ? (row.folder_url || '#') : (row.open_url || '#');
  a.textContent = row.is_folder ? obListLabel('enter', '▶ Войти') : obListLabel('open', 'Открыть');
  action.appendChild(a);
  tr.appendChild(action);
  return tr;
}

function listBasedOnItems(tr, cfg) {
  var sourceID = tr && tr.dataset ? (tr.dataset.obEntityId || '') : '';
  var actions = cfg && Array.isArray(cfg.basedOn) ? cfg.basedOn : [];
  if (!sourceID || !actions.length) return [];
  return actions.reduce(function (items, action) {
    var label = action && typeof action.label === 'string' ? action.label : '';
    var baseURL = action && typeof action.url === 'string' ? action.url : '';
    // The server emits same-origin create URLs. Keep the client fail-closed if
    // malformed config somehow reaches the page.
    if (!label || !/^\/ui\/[^/?#]+\/[^/?#]+\/new\?/.test(baseURL)) return items;
    var url = baseURL + '&based_on_id=' + encodeURIComponent(sourceID);
    items.push({ label: label, fn: function () { listOpen(url, label); } });
    return items;
  }, []);
}

function listMenuItems(tr) {
  var cfg = obListConfig();
  var labels = cfg.labels || {};
  var isPredefined = tr.dataset.predefined === '1';
  var isFolder = tr.dataset.isFolder === '1';
  var items = [];
  if (isFolder) {
    items.push({ label: labels.enterGroup || '▶ Войти в группу', fn: function () { window.location.href = obRowUrl(tr, 'folder'); } });
    items.push({ label: labels.edit || 'Редактировать', fn: function () { listOpen(obRowUrl(tr, 'open')); } });
  } else {
    items.push({ label: labels.open || 'Открыть', fn: function () { listOpen(obRowUrl(tr, 'open')); } });
  }
  // «Скопировать» (F9): открывает форму создания, заполненную значениями строки.
  // Право записи объявлено один раз на контейнере (data-ob-row-can-copy);
  // без него obRowUrl вернёт пустую строку и пункт не показываем.
  if (obRowUrl(tr, 'copy')) {
    items.push({ label: labels.copy || 'Скопировать', fn: function () { listOpen(obRowUrl(tr, 'copy')); } });
  }
  var basedOnItems = listBasedOnItems(tr, cfg);
  if (basedOnItems.length) {
    items.push({ label: labels.basedOn || 'Ввести на основании', items: basedOnItems });
  }
  if (cfg.canWrite && obRowActivityEnabled(tr)) {
    if (tr.dataset.activityInactive === '1') {
      items.push({ label: labels.activityShow || 'Вернуть в выбор', fn: function () { listSubmit(obRowUrl(tr, 'activityShow'), labels.activityShowConfirm || 'Вернуть в выбор?'); } });
    } else {
      items.push({ label: labels.activityHide || 'Скрыть из выбора', fn: function () { listSubmit(obRowUrl(tr, 'activityHide'), labels.activityHideConfirm || 'Скрыть из выбора?'); } });
    }
  }
  if (cfg.canDelete) {
    if (!isPredefined) {
      items.push({ label: labels.markDelete || 'Пометить на удаление', danger: true, fn: function () { listSubmit(obRowUrl(tr, 'mark'), labels.markDeleteConfirm || 'Пометить на удаление?'); } });
    } else {
      items.push({ label: labels.predefinedNoDelete || 'Предопределённый — нельзя удалить', disabled: true });
    }
  }
  if (cfg.canUnpost && tr.dataset.posted === '1') {
    items.push({ label: labels.unpost || 'Отменить проведение', fn: function () { listSubmit(obRowUrl(tr, 'unpost'), labels.unpostConfirm || 'Отменить проведение?'); } });
  }
  if (cfg.canDelete && tr.dataset.marked === '1' && !isPredefined) {
    items.push({ label: labels.unmarkDelete || 'Снять пометку на удаление', fn: function () { listSubmit(obRowUrl(tr, 'unmark'), labels.unmarkDeleteConfirm || 'Снять пометку на удаление?'); } });
  }
  if (cfg.isAdmin && !isPredefined) {
    items.push({ label: labels.deleteForever || 'Удалить навсегда', danger: true, fn: function () { listSubmit(obRowUrl(tr, 'del'), labels.deleteForeverConfirm || 'Удалить запись навсегда?'); } });
  }
  return items;
}

function showListMenu(items, x, y) {
  var old = document.getElementById('_lctx');
  if (old) old.remove();
  var m = document.createElement('div');
  m.id = '_lctx';
  m.style.cssText = 'position:fixed;z-index:999;background:#fff;border:1px solid #c8d0de;border-radius:6px;box-shadow:0 4px 16px rgba(0,0,0,.18);padding:4px 0;min-width:190px;font-size:13px';
  m.style.left = x + 'px';
  m.style.top = y + 'px';
  items.forEach(function (item) {
    var mi = document.createElement('div');
    mi.textContent = item.label;
    if (item.hint) {
      mi.style.cssText = 'padding:7px 14px;margin-bottom:4px;border-bottom:1px solid #e2e8f0;color:#64748b;font-size:12px;cursor:default';
    } else if (item.disabled) {
      mi.style.cssText = 'padding:8px 14px;color:#94a3b8;cursor:default;font-style:italic';
    } else if (item.items && item.items.length) {
      mi.style.cssText = 'padding:8px 28px 8px 14px;cursor:pointer;position:relative;white-space:nowrap';
      mi.textContent = item.label + ' ▸';
      var sub = document.createElement('div');
      sub.style.cssText = 'display:none;position:absolute;left:100%;top:-4px;background:#fff;border:1px solid #c8d0de;border-radius:6px;box-shadow:0 4px 16px rgba(0,0,0,.18);padding:4px 0;min-width:190px';
      item.items.forEach(function (child) {
        var childEl = document.createElement('div');
        childEl.textContent = child.label;
        childEl.style.cssText = 'padding:8px 14px;cursor:pointer;white-space:nowrap';
        childEl.onmouseenter = function () { childEl.style.background = '#f8fafc'; };
        childEl.onmouseleave = function () { childEl.style.background = ''; };
        childEl.onclick = function (event) {
          event.preventDefault();
          m.remove();
          child.fn();
        };
        sub.appendChild(childEl);
      });
      mi.onmouseenter = function () { mi.style.background = '#f8fafc'; sub.style.display = 'block'; };
      mi.onmouseleave = function () { mi.style.background = ''; sub.style.display = 'none'; };
      mi.appendChild(sub);
    } else {
      mi.style.cssText = 'padding:8px 14px;cursor:pointer' + (item.danger ? ';color:#dc2626' : '');
      mi.onmouseenter = function () { mi.style.background = '#f8fafc'; };
      mi.onmouseleave = function () { mi.style.background = ''; };
      mi.onclick = function () { m.remove(); item.fn(); };
    }
    m.appendChild(mi);
  });
  document.body.appendChild(m);
  setTimeout(function () {
    document.addEventListener('click', function h() {
      m.remove();
      document.removeEventListener('click', h);
    }, { once: true });
  }, 0);
}

function listCtxMenu(e, tr) {
  if (e.target.closest('a,button')) return;
  e.preventDefault();
  listRowClick(e, tr);
  showListMenu(listMenuItems(tr), e.clientX, e.clientY);
}

// Меню для случая «строка не выбрана»: причина сверху, ниже — те же команды
// неактивными. Это дешевле модального alert() (не требует «ОК» на предсказуемое
// состояние) и заодно показывает, что кнопка вообще умеет.
function listMenuNoSel() {
  var cfg = obListConfig();
  var labels = cfg.labels || {};
  var items = [{ label: labels.selectRowFirst || 'Сначала выберите строку списка', hint: true }];
  items.push({ label: labels.open || 'Открыть', disabled: true });
  if (Array.isArray(cfg.basedOn) && cfg.basedOn.length) {
    items.push({ label: labels.basedOn || 'Ввести на основании', disabled: true });
  }
  if (cfg.canDelete) items.push({ label: labels.markDelete || 'Пометить на удаление', disabled: true });
  if (cfg.canUnpost) items.push({ label: labels.unpost || 'Отменить проведение', disabled: true });
  return items;
}

function listActionsBtnClick(e, btn) {
  e.preventDefault();
  var sel = listSel();
  var r = (btn || e.currentTarget).getBoundingClientRect();
  showListMenu(sel ? listMenuItems(sel) : listMenuNoSel(), r.left, r.bottom);
}

// BEGIN onebase-list-search-restore
// Отложенный автосабмит строки поиска — полная навигация: старый документ
// уничтожается вместе с фокусом и кареткой, поэтому на новой странице поиск
// ничем не выделен, и следующие набранные буквы уходят уже не в поле, а в
// горячие клавиши списка (Insert открывал форму создания). Перед самой
// отправкой запоминаем каретку для текущего адреса, а на загрузке той же
// страницы возвращаем её. Отметка одноразовая и привязана к pathname: обычный
// переход по ссылке и возврат назад не должны сами забирать фокус в поиск.
var OB_LIST_SEARCH_FOCUS = 'ob-list-search-focus';

// Ключ отметки привязан к вкладке оболочки. Вкладки — same-origin iframe с
// общим sessionStorage, и один общий ключ позволял вкладкам глотать отметку
// друг друга: A читал отметку B, расходовал её и отклонял по pathname, B
// оставался без ничего (#1599). Имя фрейма «ob-tab-<id>» ставит оболочка
// (tabs.go): оно переживает навигацию внутри iframe, восстанавливается вместе
// с вкладками после перезапуска оболочки и различает два экземпляра одного
// URL. Страница без оболочки (открыта напрямую) продолжает пользоваться общим
// ключом — в окне без вкладок глотать отметку некому.
function obListSearchKey() {
  var frame = null;
  try {
    frame = window.frameElement;
  } catch (e) {
    frame = null;
  }
  if (frame && typeof frame.name === 'string' && frame.name.indexOf('ob-tab-') === 0) {
    return OB_LIST_SEARCH_FOCUS + ':' + frame.name;
  }
  return OB_LIST_SEARCH_FOCUS;
}

function obListSearchStorage() {
  // В приватном режиме и при запрещённых сайту данных бросает сам доступ к
  // свойству — потерянный фокус не повод ронять поиск целиком.
  try {
    return window.sessionStorage || null;
  } catch (e) {
    return null;
  }
}

function obListSearchCaret(raw, max) {
  var n = Number(raw);
  if (!Number.isFinite(n) || n < 0) return max;
  return Math.min(Math.floor(n), max);
}

function obSaveListSearchFocus(input) {
  if (!input || input.id !== 'ob-list-search') return;
  var store = obListSearchStorage();
  if (!store) return;
  var value = typeof input.value === 'string' ? input.value : '';
  var start = obListSearchCaret(input.selectionStart, value.length);
  var end = obListSearchCaret(input.selectionEnd, value.length);
  try {
    store.setItem(obListSearchKey(), JSON.stringify({
      path: location.pathname,
      start: start,
      end: end < start ? start : end,
    }));
  } catch (e) {
    // Переполненное хранилище не должно мешать самому поиску.
  }
}

function obRestoreListSearchFocus() {
  var store = obListSearchStorage();
  if (!store) return null;
  var raw = null;
  try {
    raw = store.getItem(obListSearchKey());
    // Снимаем отметку сразу: она действует ровно на одну загрузку страницы.
    if (raw !== null) store.removeItem(obListSearchKey());
  } catch (e) {
    return null;
  }
  if (!raw) return null;
  var state = null;
  try {
    state = JSON.parse(raw);
  } catch (e) {
    return null;
  }
  if (!state || state.path !== location.pathname) return null;
  var input = document.getElementById('ob-list-search');
  if (!input) return null;
  // Скрытая вкладка (display:none в оболочке) не должна забирать активный
  // фокус оболочки: отметку расходуем, фокус не трогаем (#1599).
  var hidden = false;
  try {
    hidden = document.hidden === true;
  } catch (e) {
    hidden = false;
  }
  if (hidden) return null;
  var value = typeof input.value === 'string' ? input.value : '';
  var start = obListSearchCaret(state.start, value.length);
  var end = obListSearchCaret(state.end, value.length);
  if (typeof input.focus === 'function') input.focus();
  if (typeof input.setSelectionRange === 'function') {
    try {
      input.setSelectionRange(start, end < start ? start : end);
    } catch (e) {
      // Не всякий тип поля умеет каретку; фокус уже возвращён, и этого хватает.
    }
  }
  return input;
}
// END onebase-list-search-restore

function obInitListDelegates() {
  if (window.__obListDelegates) return;
  window.__obListDelegates = true;
  document.addEventListener('click', function (e) {
    if (!e.target.closest) return;
    var actions = e.target.closest('[data-ob-list-actions]');
    if (actions) {
      listActionsBtnClick(e, actions);
      return;
    }
    var picker = e.target.closest('[data-ob-ref-picker]');
    if (picker) {
      e.preventDefault();
      obOpenRefPickerOnce(e, picker.getAttribute('data-ob-ref-picker') || '');
      return;
    }
    var row = e.target.closest('[data-ob-list-row]');
    if (row) listRowClick(e, row);
  });
  document.addEventListener('dblclick', function (e) {
    if (!e.target.closest) return;
    var row = e.target.closest('[data-ob-list-row]');
    if (row) listRowDblClick(e, row);
  });
  document.addEventListener('contextmenu', function (e) {
    if (!e.target.closest) return;
    var row = e.target.closest('[data-ob-list-row]');
    if (row) listCtxMenu(e, row);
  });
  document.addEventListener('input', function (e) {
    if (!e.target.closest) return;
    var input = e.target.closest('[data-ob-auto-submit]');
    if (!input || !input.form) return;
    var delay = parseInt(input.getAttribute('data-ob-auto-submit') || '320', 10);
    if (!Number.isFinite(delay) || delay < 0) delay = 320;
    clearTimeout(input._obAutoSubmitTimer);
    input._obAutoSubmitTimer = setTimeout(function () {
      var form = input.form;
      if (!form) return;
      // Named controls can shadow form.submit (for example name="submit").
      // Call the native prototype method when available so query/form fields
      // cannot disable the debounced search submission.
      var proto = window.HTMLFormElement && window.HTMLFormElement.prototype;
      var nativeSubmit = proto && typeof proto.submit === 'function' ? proto.submit : null;
      // Строго до отправки: дальше страница уже уничтожается вместе с кареткой.
      obSaveListSearchFocus(input);
      if (nativeSubmit) nativeSubmit.call(form);
      else if (typeof form.submit === 'function') form.submit();
    }, delay);
  });
}

function listSubmit(url, msg) {
  if (!url) return;
  if (confirm(msg)) {
    var f = document.createElement('form');
    f.method = 'POST';
    f.action = url;
    document.body.appendChild(f);
    f.submit();
  }
}

function obInitFeed(root) {
  root = root || document;
  var more = root.querySelector('#feed-more');
  if (!more || more.__obFeedDispose) return;
  var loading = false;
  var done = false;
  var observer;
  more.__obFeedDispose = function () {
    done = true;
    if (observer) observer.disconnect();
  };
  function stop() {
    more.__obFeedDispose();
    if (more && more.parentNode) more.parentNode.removeChild(more);
  }
  function loadNext() {
    if (loading || done) return;
    var n = parseInt(more.getAttribute('data-next'), 10);
    var pages = parseInt(more.getAttribute('data-pages'), 10);
    if (!n || n > pages) {
      stop();
      return;
    }
    var sel = more.getAttribute('data-container');
    var c = root.querySelector(sel);
    if (!c) {
      stop();
      return;
    }
    loading = true;
    var sp = new URLSearchParams(window.location.search);
    sp.set('page', n);
    sp.set('lm', 'feed');
    fetch(window.location.pathname + '?' + sp.toString(), { credentials: 'same-origin' })
      .then(function (r) { return r.text(); })
      .then(function (html) {
        // A live refresh may have replaced this feed while the GET was in flight.
        if (done || !more.isConnected || !c.isConnected) return;
        var doc = new DOMParser().parseFromString(html, 'text/html');
        var items = doc.querySelectorAll(sel + ' > ' + more.getAttribute('data-item'));
        if (!items.length) {
          stop();
          return;
        }
        items.forEach(function (el) { c.appendChild(document.importNode(el, true)); });
        var loaded = root.querySelector('#feed-loaded');
        if (loaded) loaded.textContent = c.children.length;
        n++;
        more.setAttribute('data-next', n);
        loading = false;
        if (n > pages) {
          stop();
          return;
        }
        var rect = more.getBoundingClientRect();
        if (rect.top < (window.innerHeight || document.documentElement.clientHeight) + 300) loadNext();
      })
      .catch(function () { loading = false; });
  }
  more.addEventListener('click', function (e) {
    var a = e.target.closest('a');
    if (a) {
      e.preventDefault();
      loadNext();
    }
  });
  if ('IntersectionObserver' in window) {
    observer = new IntersectionObserver(function (ents) {
      ents.forEach(function (en) { if (en.isIntersecting) loadNext(); });
    }, { rootMargin: '300px' });
    observer.observe(more);
  }
}

obReady(function () {
  obInitListDelegates();
  obRestoreListSearchFocus();
  obInitDOMTables();
  obInitKeyboardShortcuts();
  var firstListRow = obListRows()[0];
  if (firstListRow) firstListRow.setAttribute('tabindex', '0');
  listSyncActionsBtn();
  document.querySelectorAll('.tree-toggle').forEach(initTreeToggle);
  obInitFeed();
  initDetailPanel();
});

// Стили плавающих виджетов — ИИ-помощника (план 51, F3) и панели сообщений
// («Окно сообщений» как в 1С). Разметку обоих строит сам ui.js, поэтому CSS
// живёт здесь же: страницы с собственным <head> без общего стиля приложения
// (админские «Система» → Пользователи/Обмен/…) иначе показывали голую
// разметку виджетов внизу страницы.
(function () {
  if (document.getElementById('ob-widget-style')) return;
  var st = document.createElement('style');
  st.id = 'ob-widget-style';
  st.textContent =
    '#ob-ai-btn{position:fixed;right:18px;bottom:44px;z-index:320;width:48px;height:48px;border-radius:50%;background:#2563eb;color:#fff;border:none;cursor:pointer;font-size:22px;box-shadow:0 4px 14px rgba(37,99,235,.4)}' +
    '#ob-ai-btn:hover{background:#1d4ed8}' +
    '#ob-ai-panel{position:fixed;right:18px;bottom:44px;z-index:321;width:440px;max-width:calc(100vw - 24px);height:540px;max-height:calc(100vh - 80px);background:#fff;border:1px solid #cbd5e1;border-radius:12px;box-shadow:0 8px 32px rgba(0,0,0,.22);display:none;flex-direction:column;overflow:hidden;font-family:system-ui,sans-serif}' +
    '#ob-ai-panel.open{display:flex}' +
    '#ob-ai-head{background:#2563eb;color:#fff;padding:10px 14px;display:flex;align-items:center;gap:8px;font-weight:600;font-size:14px}' +
    '#ob-ai-head .sp{flex:1}' +
    '#ob-ai-head button{background:none;border:none;color:#fff;cursor:pointer;font-size:18px;line-height:1}' +
    '#ob-ai-log{flex:1;overflow-y:auto;padding:12px;display:flex;flex-direction:column;gap:10px;background:#f8fafc}' +
    '#ob-ai-log .m{max-width:85%;padding:8px 11px;border-radius:12px;font-size:13px;line-height:1.4;white-space:pre-wrap;word-break:break-word}' +
    '#ob-ai-log .m.u{align-self:flex-end;background:#2563eb;color:#fff;border-bottom-right-radius:3px}' +
    '#ob-ai-log .m.a{align-self:flex-start;background:#fff;border:1px solid #e2e8f0;color:#1e293b;border-bottom-left-radius:3px;white-space:normal;max-width:92%;overflow-x:auto}' +
    '#ob-ai-log .m.a p{margin:0 0 6px}' +
    '#ob-ai-log .m.a p:last-child{margin-bottom:0}' +
    '#ob-ai-log .m.a h1,#ob-ai-log .m.a h2,#ob-ai-log .m.a h3,#ob-ai-log .m.a h4{font-size:13px;font-weight:700;margin:8px 0 4px}' +
    '#ob-ai-log .m.a ul,#ob-ai-log .m.a ol{margin:4px 0;padding-left:20px}' +
    '#ob-ai-log .m.a li{margin:2px 0}' +
    '#ob-ai-log .m.a a{color:#2563eb;text-decoration:underline}' +
    '#ob-ai-log .m.a code{background:#f1f5f9;border-radius:3px;padding:1px 4px;font-family:ui-monospace,Consolas,monospace;font-size:12px}' +
    '#ob-ai-log .m.a pre{background:#f1f5f9;border-radius:6px;padding:8px;overflow-x:auto;margin:6px 0}' +
    '#ob-ai-log .m.a pre code{background:none;padding:0}' +
    // Таблица живёт в собственной скролл-обёртке .tw и держит естественную
    // ширину; ячейкам возвращаем word-break:normal — иначе наследованный от .m
    // break-word даёт min-width колонки в один символ и текст жмётся посимвольно.
    '#ob-ai-log .m.a .tw{overflow-x:auto;margin:6px 0}' +
    '#ob-ai-log .m.a table{border-collapse:collapse;margin:0;font-size:12px;width:max-content}' +
    '#ob-ai-log .m.a th,#ob-ai-log .m.a td{border:1px solid #e2e8f0;padding:4px 7px;text-align:left;vertical-align:top;word-break:normal;max-width:240px}' +
    '#ob-ai-log .m.a th{background:#f1f5f9;font-weight:600;white-space:nowrap}' +
    '#ob-ai-log .m.a tbody tr:nth-child(even){background:#f8fafc}' +
    '#ob-ai-log .m.err{align-self:stretch;background:#fef2f2;border:1px solid #fecaca;color:#b91c1c}' +
    '#ob-ai-log .hint{color:#94a3b8;font-size:12px;text-align:center;margin:auto 0}' +
    '#ob-ai-foot{border-top:1px solid #e2e8f0;padding:8px;display:flex;gap:6px;background:#fff}' +
    '#ob-ai-input{flex:1;resize:none;border:1px solid #cbd5e1;border-radius:8px;padding:8px;font-size:13px;font-family:inherit;max-height:90px}' +
    '#ob-ai-send{background:#2563eb;color:#fff;border:none;border-radius:8px;padding:0 14px;cursor:pointer;font-size:14px}' +
    '#ob-ai-send:disabled{opacity:.5;cursor:default}' +
    '#ob-ai-rs{position:absolute;left:0;top:0;bottom:0;width:6px;cursor:ew-resize;touch-action:none;z-index:2}' +
    '#ob-ai-rs:hover,#ob-ai-rs.drag{background:rgba(37,99,235,.25)}' +
    '#ob-ai-log .m.act{align-self:stretch;max-width:100%;background:#eef2ff;border:1px solid #c7d2fe;color:#1e293b;white-space:normal}' +
    '#ob-ai-log .m.act .lbl{white-space:pre-wrap;margin-bottom:8px}' +
    '#ob-ai-log .m.act .btns{display:flex;gap:8px}' +
    '#ob-ai-log .m.act .btns button{background:#2563eb;color:#fff;border:none;border-radius:6px;padding:6px 12px;cursor:pointer;font-size:13px}' +
    '#ob-ai-log .m.act .btns button.sec{background:#e2e8f0;color:#334155}' +
    '#ob-ai-log .m.act .btns button:disabled{opacity:.6;cursor:default}' +
    '#ob-ai-log .m.act .res{font-size:13px}' +
    '#ob-ai-log .m.act .res a{color:#2563eb;text-decoration:underline;cursor:pointer}' +
    '#ob-msg-bar{position:fixed;left:0;right:0;bottom:0;z-index:300;background:#fff;border-top:1px solid #cbd5e1;box-shadow:0 -2px 8px rgba(0,0,0,.08);font-family:system-ui,sans-serif;font-size:13px;color:#1e293b;transform:translateY(calc(100% - 30px));transition:transform .18s ease}' +
    '#ob-msg-bar.open{transform:translateY(0)}' +
    '#ob-msg-bar.hidden{display:none}' +
    '#ob-msg-head{height:30px;display:flex;align-items:center;padding:0 10px;cursor:pointer;background:#f1f5f9;user-select:none;gap:10px}' +
    '#ob-msg-head .ttl{font-weight:600;color:#334155;flex:1;display:flex;align-items:center;gap:8px}' +
    '#ob-msg-head .cnt{background:#ef4444;color:#fff;border-radius:10px;padding:1px 8px;font-size:11px;font-weight:700;min-width:18px;text-align:center;display:none}' +
    '#ob-msg-head .cnt.show{display:inline-block}' +
    '#ob-msg-head .arr{color:#64748b;font-size:11px;width:14px;text-align:center}' +
    '#ob-msg-bar.open #ob-msg-head .arr{transform:rotate(180deg)}' +
    '#ob-msg-head button{background:none;border:none;color:#64748b;cursor:pointer;font-size:12px;padding:4px 8px;border-radius:5px}' +
    '#ob-msg-head button:hover{background:#e2e8f0;color:#1e293b}' +
    '#ob-msg-list{max-height:200px;overflow-y:auto;padding:6px 0;background:#fff}' +
    '#ob-msg-list .it{padding:5px 14px;border-bottom:1px solid #f1f5f9;display:flex;gap:10px;align-items:flex-start;font-family:Consolas,monospace;font-size:12px;white-space:pre-wrap;word-break:break-word}' +
    '#ob-msg-list .it:last-child{border-bottom:none}' +
    '#ob-msg-list .it .t{color:#94a3b8;flex-shrink:0;font-size:11px;padding-top:1px}' +
    '#ob-msg-list .empty{padding:10px 14px;color:#94a3b8;font-style:italic}';
  (document.head || document.documentElement).appendChild(st);
})();

(function () {
  if (window.__obAiInit) return;
  window.__obAiInit = true;
  // Во вкладочной оболочке ui.js загружается и в верхнем окне, и внутри
  // каждой вкладки-iframe. Помощник принадлежит оболочке: если строить его во
  // фрейме, поверх кнопки оболочки появляется второй робот.
  if (window.__obEmbedded) return;
  function init() {
    if (document.getElementById('ob-ai-btn')) return;
    fetch('/ui/ai/enabled').then(function (r) { return r.json(); }).then(function (d) {
      if (d && d.enabled) buildUI();
    }).catch(function () {});
  }
  function buildUI() {
    var btn = document.createElement('button');
    btn.id = 'ob-ai-btn';
    btn.title = 'ИИ-помощник';
    btn.textContent = '🤖';
    var panel = document.createElement('div');
    panel.id = 'ob-ai-panel';
    panel.innerHTML = '<div id="ob-ai-rs" title="Потяните, чтобы изменить ширину; двойной клик — сброс"></div>' +
      '<div id="ob-ai-head"><span>🤖 ИИ-помощник</span><span class="sp"></span><button type="button" id="ob-ai-close" title="Закрыть">×</button></div>' +
      '<div id="ob-ai-log"><div class="hint">Спросите про данные, отчёт или как что-то сделать.</div></div>' +
      '<div id="ob-ai-foot"><textarea id="ob-ai-input" rows="1" placeholder="Ваш вопрос…"></textarea><button id="ob-ai-send" type="button" title="Отправить">▶</button></div>';
    document.body.appendChild(btn);
    document.body.appendChild(panel);
    var log = document.getElementById('ob-ai-log');
    var input = document.getElementById('ob-ai-input');
    var send = document.getElementById('ob-ai-send');
    var history = [];
    var busy = false;
    // Служебные заметки для модели (подтверждение/отмена действий) — уходят
    // префиксом следующего сообщения пользователя, в журнале чата не видны.
    var pendingNote = '';
    // Изменяемая ширина панели: ручка на левой кромке (панель прижата к правому
    // краю, тянуть естественно влево). Ширина живёт в localStorage.
    (function () {
      var rs = document.getElementById('ob-ai-rs');
      var saved = parseInt(localStorage.getItem('obAiW'), 10);
      if (saved) panel.style.width = saved + 'px';
      function clampW(w) {
        var max = Math.min(Math.round(window.innerWidth * 0.9), window.innerWidth - 24);
        return Math.max(320, Math.min(max, w));
      }
      rs.addEventListener('pointerdown', function (e) {
        e.preventDefault();
        rs.setPointerCapture(e.pointerId);
        rs.classList.add('drag');
        function move(ev) {
          panel.style.width = clampW(window.innerWidth - 18 - ev.clientX) + 'px';
        }
        function up() {
          rs.removeEventListener('pointermove', move);
          rs.removeEventListener('pointerup', up);
          rs.removeEventListener('pointercancel', up);
          rs.classList.remove('drag');
          var w = parseInt(panel.style.width, 10);
          if (w) localStorage.setItem('obAiW', String(w));
        }
        rs.addEventListener('pointermove', move);
        rs.addEventListener('pointerup', up);
        rs.addEventListener('pointercancel', up);
      });
      rs.addEventListener('dblclick', function () {
        panel.style.width = '';
        localStorage.removeItem('obAiW');
      });
    })();
    function open() {
      panel.classList.add('open');
      btn.style.display = 'none';
      input.focus();
    }
    function close() {
      panel.classList.remove('open');
      btn.style.display = '';
    }
    btn.addEventListener('click', open);
    document.getElementById('ob-ai-close').addEventListener('click', close);
    // mdToHtml — безопасный мини-рендер Markdown для ответов ассистента. Сначала
    // экранируем HTML (ответ модели недоверенный → любой <тег> становится
    // текстом), затем разворачиваем ограниченный набор разметки: таблицы GFM,
    // заголовки, списки, код, ссылки (только http/https/относительные),
    // жирный/курсив. Сырой HTML из ответа наружу не попадает.
    function mdToHtml(src) {
      src = String(src == null ? '' : src);
      function esc(s) {
        return s.replace(/[&<>"]/g, function (c) {
          return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c];
        });
      }
      function inline(s) {
        var codes = [];
        s = s.replace(/`([^`]+)`/g, function (_, c) { codes.push(c); return '\u0000' + (codes.length - 1) + '\u0000'; });
        s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, function (_, t, u) {
          return /^(https?:\/\/|\/)/i.test(u) ? '<a href="' + u + '" target="_blank" rel="noopener">' + t + '</a>' : t;
        });
        s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>').replace(/__([^_]+)__/g, '<strong>$1</strong>');
        s = s.replace(/(^|[^*])\*([^*\n]+)\*/g, '$1<em>$2</em>');
        s = s.replace(/\u0000(\d+)\u0000/g, function (_, i) { return '<code>' + codes[+i] + '</code>'; });
        return s;
      }
      function cells(l) { return l.trim().replace(/^\|/, '').replace(/\|$/, '').split('|').map(function (c) { return c.trim(); }); }
      function isSep(l) { return /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$/.test(l || ''); }
      function tcell(tag, align, html) { return '<' + tag + (align ? ' style="text-align:' + align + '"' : '') + '>' + html + '</' + tag + '>'; }
      var lines = esc(src).replace(/\r\n?/g, '\n').split('\n');
      var out = [], i = 0;
      while (i < lines.length) {
        var line = lines[i];
        if (/^```/.test(line)) {
          var buf = []; i++;
          while (i < lines.length && !/^```/.test(lines[i])) { buf.push(lines[i]); i++; }
          i++;
          out.push('<pre><code>' + buf.join('\n') + '</code></pre>');
          continue;
        }
        if (line.indexOf('|') >= 0 && isSep(lines[i + 1])) {
          var head = cells(line);
          // Выравнивание из GFM-разделителя: `---:` → вправо, `:---:` → по центру.
          var aligns = cells(lines[i + 1]).map(function (c) {
            var a = /^(:)?-+(:)?$/.exec(c);
            return a && a[2] ? (a[1] ? 'center' : 'right') : '';
          });
          i += 2; var body = '';
          while (i < lines.length && lines[i].indexOf('|') >= 0 && lines[i].trim() !== '') {
            var r = cells(lines[i]), tds = '';
            for (var k = 0; k < head.length; k++) tds += tcell('td', aligns[k], inline(r[k] || ''));
            body += '<tr>' + tds + '</tr>'; i++;
          }
          var ths = ''; for (var h = 0; h < head.length; h++) ths += tcell('th', aligns[h], inline(head[h]));
          out.push('<div class="tw"><table><thead><tr>' + ths + '</tr></thead><tbody>' + body + '</tbody></table></div>');
          continue;
        }
        var hm = /^(#{1,6})\s+(.*)$/.exec(line);
        if (hm) { out.push('<h' + hm[1].length + '>' + inline(hm[2]) + '</h' + hm[1].length + '>'); i++; continue; }
        if (/^\s*([-*+]|\d+\.)\s+/.test(line)) {
          var ol = /^\s*\d+\.\s+/.test(line), lis = '';
          while (i < lines.length && /^\s*([-*+]|\d+\.)\s+/.test(lines[i])) {
            lis += '<li>' + inline(lines[i].replace(/^\s*([-*+]|\d+\.)\s+/, '')) + '</li>'; i++;
          }
          out.push(ol ? '<ol>' + lis + '</ol>' : '<ul>' + lis + '</ul>');
          continue;
        }
        if (line.trim() === '') { i++; continue; }
        var para = [];
        while (i < lines.length && lines[i].trim() !== '' && !/^(```|#{1,6}\s|\s*([-*+]|\d+\.)\s)/.test(lines[i]) && !(lines[i].indexOf('|') >= 0 && isSep(lines[i + 1]))) {
          para.push(lines[i]); i++;
        }
        out.push('<p>' + inline(para.join('<br>')) + '</p>');
      }
      return out.join('');
    }
    function addMsg(role, text) {
      var h = log.querySelector('.hint');
      if (h) h.remove();
      var d = document.createElement('div');
      d.className = 'm ' + (role === 'user' ? 'u' : role === 'error' ? 'err' : 'a');
      if (role === 'assistant') d.innerHTML = mdToHtml(text);
      else d.textContent = text;
      log.appendChild(d);
      log.scrollTop = log.scrollHeight;
      return d;
    }
    // Открытие формы из чата: во вкладочной оболочке — новой вкладкой, на
    // отдельной странице — новым окном (паттерн openRefCurrent).
    function aiOpenURL(url, title) {
      try {
        if (window.__obEmbedded && window.parent && window.parent.obOpenTab) {
          window.parent.postMessage({ source: 'obOpenTab', url: url, title: title || 'Форма' }, '*');
          return;
        }
      } catch (e) {}
      window.open(url, '_blank');
    }
    // URL собирается на клиенте из провалидированных сервером частей: «вид» —
    // белый список, сущность/id — через encodeURIComponent. Сырые URL от
    // сервера/модели не принимаются (нет open redirect / javascript:).
    function aiActionURL(a) {
      var v = a['вид'], ent = encodeURIComponent(a['сущность'] || '');
      if (!ent) return '';
      if (a.id && (v === 'document' || v === 'catalog')) return '/ui/_ref-open/' + ent + '/' + encodeURIComponent(a.id);
      if (v === 'document' || v === 'catalog' || v === 'report' || v === 'processor') return '/ui/' + v + '/' + ent;
      return '';
    }
    // Карточка отложенного действия (план 51): создание исполняется только по
    // кнопке «Создать» (POST /ui/ai/action), «открыть» — просто кнопка перехода.
    // Всё содержимое вставляется через textContent — HTML из данных не рендерится.
    function addAction(a) {
      if (!a || typeof a !== 'object') return;
      var isCreate = a['тип'] === 'создать';
      var openURL = a['тип'] === 'открыть' ? aiActionURL(a) : '';
      if (!isCreate && !openURL) return;
      var card = document.createElement('div');
      card.className = 'm act';
      var lbl = document.createElement('div');
      lbl.className = 'lbl';
      lbl.textContent = a['подпись'] || '';
      card.appendChild(lbl);
      var btns = document.createElement('div');
      btns.className = 'btns';
      function finish(text, link) {
        btns.remove();
        var res = document.createElement('div');
        res.className = 'res';
        res.textContent = text;
        if (link) res.appendChild(link);
        card.appendChild(res);
        log.scrollTop = log.scrollHeight;
      }
      if (isCreate) {
        var ok = document.createElement('button');
        ok.type = 'button';
        ok.textContent = 'Создать';
        var no = document.createElement('button');
        no.type = 'button';
        no.className = 'sec';
        no.textContent = 'Отмена';
        ok.addEventListener('click', function () {
          ok.disabled = no.disabled = true;
          ok.textContent = 'Создаю…';
          fetch('/ui/ai/action', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(a) })
            .then(function (r) { return r.json(); })
            .then(function (d) {
              if (d && d.ok) {
                var link = document.createElement('a');
                link.textContent = d['подпись'] || 'открыть';
                link.href = d.url || '#';
                link.addEventListener('click', function (ev) {
                  ev.preventDefault();
                  aiOpenURL(d.url, d['подпись']);
                });
                finish('✓ Создано: ', link);
                pendingNote += '[Служебно: пользователь подтвердил действие, создан объект «' + (d['подпись'] || '') + '», id ' + (d.id || '') + '.]\n';
              } else {
                finish('✗ ' + ((d && d.error) || 'Ошибка'));
                pendingNote += '[Служебно: действие не выполнено: ' + ((d && d.error) || 'ошибка') + ']\n';
              }
            })
            .catch(function () {
              ok.disabled = no.disabled = false;
              ok.textContent = 'Создать';
            });
        });
        no.addEventListener('click', function () {
          finish('Отменено');
          pendingNote += '[Служебно: пользователь отклонил предложенное действие «' + (a['подпись'] || '').split('\n')[0] + '».]\n';
        });
        btns.appendChild(ok);
        btns.appendChild(no);
      } else {
        var go = document.createElement('button');
        go.type = 'button';
        go.textContent = 'Открыть';
        go.addEventListener('click', function () { aiOpenURL(openURL, a['сущность']); });
        btns.appendChild(go);
      }
      card.appendChild(btns);
      log.appendChild(card);
      log.scrollTop = log.scrollHeight;
    }
    function doSend() {
      var t = input.value.trim();
      if (!t || busy) return;
      input.value = '';
      addMsg('user', t);
      // Служебные заметки (результаты подтверждений) — префиксом в историю,
      // чтобы модель знала итог; в журнале чата показан только текст пользователя.
      history.push({ role: 'user', content: (pendingNote ? pendingNote + '\n' : '') + t });
      pendingNote = '';
      busy = true;
      send.disabled = true;
      var pend = addMsg('assistant', '…');
      fetch('/ui/ai/chat', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ messages: history }) })
        .then(function (r) { return r.json(); })
        .then(function (d) {
          if (d && d.ok) {
            pend.innerHTML = mdToHtml(d.text);
            history.push({ role: 'assistant', content: d.text });
            if (d.actions && d.actions.length) {
              for (var i = 0; i < d.actions.length; i++) addAction(d.actions[i]);
            }
          } else {
            history.pop();
            pend.className = 'm err';
            pend.textContent = (d && d.error) || 'Ошибка';
          }
        })
        .catch(function () {
          history.pop();
          pend.className = 'm err';
          pend.textContent = 'Ошибка сети';
        })
        .finally(function () {
          busy = false;
          send.disabled = false;
          log.scrollTop = log.scrollHeight;
          input.focus();
        });
    }
    send.addEventListener('click', doSend);
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        doSend();
      }
    });
    btn.style.display = '';
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();

// BEGIN onebase-messages-popup
// Режим показа сообщений (config/home_page.yaml: messages, message_seconds).
// Метка ob-messages есть только у настроенной конфигурации; без неё — как
// раньше: плашки событий формы и нижняя панель «Сообщения».
function obMessagesConfig() {
  var m = document.querySelector ? document.querySelector('meta[name="ob-messages"]') : null;
  var secs = m ? parseInt(m.getAttribute('data-seconds'), 10) : 0;
  return { popup: !!m && m.getAttribute('content') === 'popup', seconds: secs > 0 ? secs : 5 };
}
// Only server timestamps define the initial history boundary. IDs identify
// messages across poll/form responses, including identical texts and reloads.
function obPickPopupMessages(messages, seenAt) {
  var show = [], last = seenAt;
  (messages || []).forEach(function (m) {
    var at = Date.parse(m.time);
    if (!(at >= seenAt)) return;
    if (at > last) last = at;
    show.push(m);
  });
  return { show: show, seenAt: last };
}
function obClaimMessage(id) {
  if (!id) return true; // A local warning has no store identity.
  var ids = window.__obMessageIDs;
  if (!ids) {
    try { ids = JSON.parse(sessionStorage.getItem('obMessageIDs') || '[]'); } catch (e) {}
    if (!Array.isArray(ids)) ids = [];
    window.__obMessageIDs = ids;
  }
  if (ids.indexOf(id) !== -1) return false;
  ids.push(id);
  // The store keeps 200 entries. Retain twice that many recent receipts.
  if (ids.length > 400) ids.splice(0, ids.length - 400);
  try { sessionStorage.setItem('obMessageIDs', JSON.stringify(ids)); } catch (e) {}
  return true;
}
window.obClaimMessage = obClaimMessage;
// obToast — всплывающая плашка вверху справа, общий контейнер с плашками
// событий формы. Не больше пяти: новая вытесняет самую старую. Ошибка висит до
// крестика, обычная — message_seconds секунд.
function obToast(text, kind) {
  var b = document.getElementById('ob-fmevt-banner');
  if (!b) {
    b = document.createElement('div');
    b.id = 'ob-fmevt-banner';
    b.style.cssText = 'position:fixed;top:14px;right:14px;max-width:380px;z-index:9999;display:flex;flex-direction:column;gap:6px;pointer-events:none';
    document.body.appendChild(b);
  }
  var d = document.createElement('div');
  d.style.cssText = (kind === 'err'
    ? 'background:#fee2e2;color:#991b1b;border:1px solid #fecaca'
    : 'background:#d1fae5;color:#065f46;border:1px solid #a7f3d0') +
    ';padding:8px 28px 8px 12px;border-radius:6px;font-size:12px;box-shadow:0 1px 3px rgba(0,0,0,.08);pointer-events:auto;position:relative;white-space:pre-wrap;word-break:break-word';
  var msg = document.createElement('span');
  msg.textContent = text;
  d.appendChild(msg);
  var x = document.createElement('span');
  x.textContent = '×';
  x.style.cssText = 'position:absolute;top:4px;right:8px;cursor:pointer;font-weight:700;opacity:.55;font-size:14px;line-height:1';
  x.onclick = function (ev) { ev.stopPropagation(); d.remove(); };
  d.appendChild(x);
  b.appendChild(d);
  while (b.children.length > 5) b.removeChild(b.firstChild);
  if (kind !== 'err') setTimeout(function () { d.remove(); }, obMessagesConfig().seconds * 1000);
}
window.obToast = obToast;
// END onebase-messages-popup

(function () {
  if (window.__obMsgInit) return;
  window.__obMsgInit = true;
  // messages: popup — нижней панели нет. Сообщения хранилища (фоновые задания,
  // другие окна, запись формы) показываются плашкой; идентичные записи из ответа
  // события формы не дублируются. Курсор и ID сохраняются в sessionStorage
  // — переход на другую страницу не повторяет уже показанное.
  function initPopup() {
    var seenAt = 0;
    try { seenAt = parseInt(sessionStorage.getItem('obMsgSeenAtV2'), 10) || 0; } catch (e) {}
    function load() {
      return fetch('/ui/messages').then(function (r) { return r.json(); }).then(function (d) {
        var serverNow = Date.parse(d.serverTime);
        if (!isFinite(serverNow)) return;
        // A fresh session shows the recent server history. Never compare the
        // browser clock with server timestamps, even after a redirect/reload.
        if (!seenAt || seenAt > serverNow) seenAt = serverNow - 30000;
        var picked = obPickPopupMessages(d.messages || [], seenAt);
        seenAt = picked.seenAt;
        try { sessionStorage.setItem('obMsgSeenAtV2', String(seenAt)); } catch (e) {}
        picked.show.forEach(function (m) {
          if (obClaimMessage(m.id)) obToast(m.text, m.kind);
        });
      }).catch(function () {});
    }
    window.obReloadMessages = load;
    load();
    setInterval(load, 3000);
    document.addEventListener('submit', function () { setTimeout(load, 400); }, true);
  }
  function init() {
    if (obMessagesConfig().popup) { initPopup(); return; }
    if (document.getElementById('ob-msg-bar')) return;
    var bar = document.createElement('div');
    bar.id = 'ob-msg-bar';
    bar.className = 'hidden';
    bar.innerHTML = '<div id="ob-msg-head"><span class="ttl">Сообщения <span class="cnt" id="ob-msg-cnt">0</span></span><button type="button" id="ob-msg-clear" title="Очистить">Очистить</button><span class="arr">▲</span></div><div id="ob-msg-list"><div class="empty">Сообщений нет</div></div>';
    document.body.appendChild(bar);
    var list = document.getElementById('ob-msg-list');
    var cnt = document.getElementById('ob-msg-cnt');
    var head = document.getElementById('ob-msg-head');
    var btnClear = document.getElementById('ob-msg-clear');
    var prevSig = sessionStorage.getItem('obMsgSig') || '';
    var prevOpen = sessionStorage.getItem('obMsgOpen') === '1';
    var lastHtml = '';
    function fmtTime(ts) {
      try {
        var d = new Date(ts);
        var h = String(d.getHours()).padStart(2, '0');
        var m = String(d.getMinutes()).padStart(2, '0');
        var s = String(d.getSeconds()).padStart(2, '0');
        return h + ':' + m + ':' + s;
      } catch (e) {
        return '';
      }
    }
    function escapeHtml(s) {
      return String(s).replace(/[&<>"']/g, function (c) {
        return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
      });
    }
    function render(msgs) {
      if (!msgs || !msgs.length) {
        bar.classList.add('hidden');
        bar.classList.remove('open');
        list.innerHTML = '<div class="empty">Сообщений нет</div>';
        lastHtml = '';
        cnt.classList.remove('show');
        prevSig = '';
        sessionStorage.removeItem('obMsgSig');
        return;
      }
      bar.classList.remove('hidden');
      var html = '';
      for (var i = 0; i < msgs.length; i++) {
        var m = msgs[i];
        html += '<div class="it"><span class="t">' + fmtTime(m.time) + '</span><span>' + escapeHtml(m.text) + '</span></div>';
      }
      if (html !== lastHtml) {
        // Не перерисовывать пока пользователь выделяет текст внутри панели —
        // иначе сбрасывается выделение.
        var sel = window.getSelection ? window.getSelection() : null;
        if (!(sel && !sel.isCollapsed && sel.anchorNode && list.contains(sel.anchorNode))) {
          list.innerHTML = html;
          lastHtml = html;
          list.scrollTop = list.scrollHeight;
        }
      }
      cnt.textContent = msgs.length;
      cnt.classList.add('show');
      var sig = msgs.length ? msgs[msgs.length - 1].time + '|' + msgs.length : '';
      if (sig !== prevSig) {
        bar.classList.add('open');
        prevOpen = true;
        sessionStorage.setItem('obMsgOpen', '1');
      } else if (prevOpen) {
        bar.classList.add('open');
      }
      prevSig = sig;
      sessionStorage.setItem('obMsgSig', sig);
    }
    head.addEventListener('click', function (e) {
      if (e.target === btnClear) return;
      bar.classList.toggle('open');
      prevOpen = bar.classList.contains('open');
      sessionStorage.setItem('obMsgOpen', prevOpen ? '1' : '0');
    });
    btnClear.addEventListener('click', function (e) {
      e.stopPropagation();
      fetch('/ui/messages/clear', { method: 'POST' }).then(function () { render([]); });
    });
    function load() {
      fetch('/ui/messages').then(function (r) { return r.json(); }).then(function (d) {
        render(d.messages || []);
      }).catch(function () {});
    }
    window.obReloadMessages = load;
    load();
    setInterval(load, 3000);
    document.addEventListener('submit', function () { setTimeout(load, 400); }, true);
  }
  // Во вкладочной оболочке (issue #322/#323) панель сообщений держит только
  // верхнее окно: каждый iframe со своим setInterval(/ui/messages) + SSE упирал
  // браузер в лимит ~6 соединений на хост, и переключение вкладок «зависало».
  // Во фрейме панель не строим и не поллим — после submit просим верхнее окно
  // обновиться, чтобы сообщение появилось сразу, а не через интервал.
  if (window.__obEmbedded) {
    document.addEventListener('submit', function () {
      setTimeout(function () {
        try { if (window.top && window.top.obReloadMessages) window.top.obReloadMessages(); } catch (e) {}
      }, 400);
    }, true);
    return;
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();

if ('serviceWorker' in navigator) {
  window.addEventListener('load', function () {
    navigator.serviceWorker.register('/sw.js').catch(function () {});
  });
}

function obInitRichText() {
  if (typeof Quill === 'undefined') return;
  var fields = document.querySelectorAll('textarea.richtext-field');
  fields.forEach(function (ta) {
    var holder = ta.nextElementSibling;
    if (!holder || !holder.classList || !holder.classList.contains('richtext-editor')) return;
    if (holder.getAttribute('data-ql-ready') === '1') return;
    holder.setAttribute('data-ql-ready', '1');
    var q = new Quill(holder, {
      theme: 'snow',
      modules: { toolbar: [
        [{ header: [1, 2, 3, false] }],
        ['bold', 'italic', 'underline', 'strike'],
        [{ list: 'ordered' }, { list: 'bullet' }],
        ['blockquote', 'link', 'image'],
        ['clean']
      ] }
    });
    q.setContents(q.clipboard.convert({ html: ta.value }), 'silent');
    ta.style.display = 'none';
    function normalizeLists(html) {
      var box = document.createElement('div');
      box.innerHTML = html;
      box.querySelectorAll('ol').forEach(function (ol) {
        var items = Array.prototype.slice.call(ol.children).filter(function (el) {
          return el.tagName === 'LI';
        });
        if (!items.length) return;
        var isBullet = items[0].getAttribute('data-list') === 'bullet';
        if (isBullet) {
          var ul = document.createElement('ul');
          while (ol.firstChild) ul.appendChild(ol.firstChild);
          ol.parentNode.replaceChild(ul, ol);
        }
      });
      box.querySelectorAll('li[data-list]').forEach(function (li) { li.removeAttribute('data-list'); });
      box.querySelectorAll('.ql-ui').forEach(function (n) { n.remove(); });
      return box.innerHTML;
    }
    function sync() { ta.value = normalizeLists(q.root.innerHTML); }
    q.on('text-change', sync);
    var form = ta.form;
    if (form) form.addEventListener('submit', sync);
  });
}
obReady(obInitRichText);

// Keep repeated managed elements of one field in sync after upload/clear.
// The caller supplies the new authorized value; gallery collection still reads
// only the visible projection, never hidden backing fields.
function obSetImageField(wrap, ref) {
  if (!wrap) return;
  var owner = wrap.closest('form');
  var field = wrap.getAttribute('data-ob-image-field');
  var wraps = owner && field ? owner.querySelectorAll('.img-field[data-ob-image-field]') : [wrap];
  Array.prototype.forEach.call(wraps, function (candidate) {
    if (candidate !== wrap && candidate.getAttribute('data-ob-image-field') !== field) return;
    var hidden = candidate.querySelector('input[type=hidden]');
    if (hidden) hidden.value = ref;
    var prev = candidate.querySelector('.img-preview');
    if (prev) {
      prev.style.display = ref ? '' : 'none';
      var img = prev.querySelector('img');
      if (img) {
        if (ref) img.src = '/ui/_image/' + encodeURIComponent(ref);
        else img.removeAttribute('src');
      }
      var trigger = prev.querySelector('[data-ob-image-view]');
      if (trigger) {
        trigger.setAttribute('data-ob-image-ref', ref);
        trigger.disabled = !/^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(ref);
      }
    }
    var clear = candidate.querySelector('.img-clear-btn');
    if (clear) clear.style.display = ref ? '' : 'none';
  });
}
window.obSetImageField = obSetImageField;

function obImageUpload(input, url) {
  var file = input.files && input.files[0];
  if (!file) return;
  var wrap = input.closest('.img-field');
  var fd = new FormData();
  fd.append('file', file);
  fetch(url, { method: 'POST', body: fd, credentials: 'same-origin' })
    .then(function (resp) {
      if (!resp.ok) {
        return resp.text().then(function (t) { throw new Error(t || ('HTTP ' + resp.status)); });
      }
      return resp.json();
    })
    .then(function (data) {
      if (!wrap || !data || !data.ref) return;
      obSetImageField(wrap, data.ref);
      if (typeof window.obSetManagedFormDirty === 'function') window.obSetManagedFormDirty(true);
      else if (typeof window.obSetAutoFormDirty === 'function') window.obSetAutoFormDirty(true);
    })
    .catch(function (e) { alert('Ошибка загрузки картинки: ' + e.message); })
    .finally(function () { input.value = ''; });
}

function obImageClear(btn) {
  var wrap = btn.closest('.img-field');
  if (!wrap) return;
  var hidden = wrap.querySelector('input[type=hidden]');
  var changed = !!(hidden && hidden.value !== '');
  obSetImageField(wrap, '');
  if (changed) {
    if (typeof window.obSetManagedFormDirty === 'function') window.obSetManagedFormDirty(true);
    else if (typeof window.obSetAutoFormDirty === 'function') window.obSetAutoFormDirty(true);
  }
}

function obSplitDataList(value) {
  return String(value || '').split(',').map(function (v) { return v.trim(); }).filter(Boolean);
}

function obClosestSelect(btn) {
  var parent = btn && btn.parentElement;
  return parent ? parent.querySelector('select') : null;
}

function obSendPopupCancel() {
  if (window._obFormDirty && typeof window.confirm === 'function' &&
      !window.confirm(window.obUIMessage('unsavedClose', 'Данные были изменены и не записаны. Закрыть форму?'))) {
    return false;
  }
  try {
    if (!window.parent) return false;
    window.parent.postMessage({ source: 'obRefCancel' }, '*');
    // The parent will now destroy this exact iframe. Clear only after the
    // message was accepted so beforeunload cannot show a second native prompt;
    // a failed post remains dirty and fail-closed.
    if (typeof window.obSetAutoFormDirty === 'function') window.obSetAutoFormDirty(false);
    else window._obFormDirty = false;
    return true;
  } catch (e) {
    return false;
  }
}

function obInitFormDelegates() {
  if (window.__obFormDelegates) return;
  window.__obFormDelegates = true;
  document.addEventListener('click', function (e) {
    if (!e.target.closest) return;
    var selectOnClick = e.target.closest('[data-ob-select-on-click]');
    if (selectOnClick && selectOnClick.select) {
      selectOnClick.select();
      return;
    }
    var popupCancel = e.target.closest('[data-ob-popup-cancel]');
    if (popupCancel) {
      e.preventDefault();
      obSendPopupCancel();
      return;
    }
    var toggleNext = e.target.closest('[data-ob-toggle-next]');
    if (toggleNext) {
      e.preventDefault();
      var next = toggleNext.nextElementSibling;
      if (next) next.style.display = next.style.display === 'none' ? 'block' : 'none';
      return;
    }
    var refCurrent = e.target.closest('[data-ob-ref-current]');
    if (refCurrent) {
      e.preventDefault();
      var targetId = refCurrent.getAttribute('data-ob-ref-current') || '';
      openRefCurrent(targetId === 'closest' ? obClosestSelect(refCurrent) : targetId);
      return;
    }
    var refPicker = e.target.closest('[data-ob-ref-picker]');
    if (refPicker) {
      e.preventDefault();
      var pickerTarget = refPicker.getAttribute('data-ob-ref-picker') || '';
      obOpenRefPickerOnce(e, pickerTarget === 'closest' ? obClosestSelect(refPicker) : pickerTarget);
      return;
    }
    var refPickerSelf = e.target.closest('[data-ob-ref-picker-self]');
    if (refPickerSelf) {
      e.preventDefault();
      obOpenRefPickerOnce(e, obClosestSelect(refPickerSelf));
      return;
    }
    var refCurrentSelf = e.target.closest('[data-ob-ref-current-self]');
    if (refCurrentSelf) {
      e.preventDefault();
      openRefCurrent(obClosestSelect(refCurrentSelf));
      return;
    }
    var imageClear = e.target.closest('[data-ob-image-clear]');
    if (imageClear) {
      e.preventDefault();
      obImageClear(imageClear);
      return;
    }
    var removeRow = e.target.closest('[data-ob-remove-row]');
    if (removeRow) {
      e.preventDefault();
      var row = removeRow.closest(removeRow.getAttribute('data-ob-remove-row') || 'tr');
      if (row) {
        var domTable = row.closest('table[data-ob-dom-table]');
        var body = row.parentElement;
        var index = row.sectionRowIndex;
        row.remove();
        if (domTable && body) {
          var next = body.rows && body.rows.length ? body.rows[Math.min(Math.max(index, 0), body.rows.length - 1)] : null;
          obDOMFinishMutation(domTable, next, false);
          obDOMNotifyMutation(domTable, 'delete');
        }
      }
      return;
    }
    var addTp = e.target.closest('[data-ob-add-tp-row]');
    if (addTp) {
      e.preventDefault();
      var tpName = addTp.getAttribute('data-tp-name') || '';
      var tbody = document.getElementById('tp-body-' + tpName);
      addTpRow(tpName, obSplitDataList(addTp.getAttribute('data-tp-fields')), obSplitDataList(addTp.getAttribute('data-tp-num-fields')), tbody ? tbody.rows.length : 0,
        null, null, obSplitDataList(addTp.getAttribute('data-tp-bool-fields')), obSplitDataList(addTp.getAttribute('data-tp-date-fields')));
      var table = tbody && tbody.closest ? tbody.closest('table[data-ob-dom-table]') : null;
      if (table) obDOMNotifyMutation(table, 'add');
      return;
    }
    var fileClick = e.target.closest('[data-ob-file-click]');
    if (fileClick) {
      e.preventDefault();
      var fileInput = document.getElementById(fileClick.getAttribute('data-ob-file-click') || '');
      if (fileInput) fileInput.click();
    }
  });
  document.addEventListener('input', function (e) {
    if (!e.target.closest) return;
    var tpInput = e.target.closest('[data-ob-tp-recalc]');
    if (tpInput) recalcTpRow(tpInput);
  });
  document.addEventListener('change', function (e) {
    if (!e.target.closest) return;
    var imageInput = e.target.closest('[data-ob-image-upload]');
    if (imageInput) {
      obImageUpload(imageInput, imageInput.getAttribute('data-ob-image-upload') || '');
      return;
    }
    var submitInput = e.target.closest('[data-ob-submit-form]');
    if (submitInput) {
      var form = document.getElementById(submitInput.getAttribute('data-ob-submit-form') || '');
      if (form) form.submit();
    }
    // Сменили владельца (контрагента, направление) — перестраиваем списки,
    // которые по нему отбираются.
    if (e.target.name) obRefreshDependentSelects(e.target);
  });
  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form || !form.getAttribute) return;
    var msg = form.getAttribute('data-ob-confirm');
    if (msg && !confirm(msg)) e.preventDefault();
  }, true);
}
obReady(obInitFormDelegates);

function obTPRefOpts() {
  if (!window._tpRefOpts) window._tpRefOpts = obReadJSONScript('ob-tp-ref-opts', {});
  return window._tpRefOpts || {};
}

function obTPRefMeta() {
  if (!window._tpRefMeta) window._tpRefMeta = obReadJSONScript('ob-tp-ref-meta', {});
  return window._tpRefMeta || {};
}

// Подписи и порядок значений перечислений колонок ТЧ (#1010). На managed-форме
// эти же глобалы уже наполнил managed.js из своих script-тегов, поэтому читаем
// ТОЛЬКО когда их нет: иначе автоформенный тег (пустой на managed-странице)
// затёр бы данные грида.
function obTPEnumLabels() {
  if (!window._tpEnumLabels) window._tpEnumLabels = obReadJSONScript('ob-tp-enum-labels', {});
  return window._tpEnumLabels || {};
}

function obTPEnumOrder() {
  if (!window._tpEnumOrder) window._tpEnumOrder = obReadJSONScript('ob-tp-enum-order', {});
  return window._tpEnumOrder || {};
}

// boolFields — список булевых колонок: тип колонки в разметке автоформы больше
// нигде не виден, а флажок вместо текстового поля нужен и в добавленной строке.
function addTpRow(tpName, fields, numFields, idx, tbodyOverride, virtualFields, boolFields, dateFields) {
  var tbody = tbodyOverride || document.getElementById('tp-body-' + tpName);
  var table = tbody && tbody.closest ? tbody.closest('table[data-ob-dom-table]') : null;
  var domWritable = !!(table && !obDOMTableReadOnly(table));
  var tr = document.createElement('tr');
  var refOpts = (obTPRefOpts()[tpName]) || {};
  var refMeta = (obTPRefMeta()[tpName]) || {};
  var enumLabels = (obTPEnumLabels()[tpName]) || {};
  var enumOrder = (obTPEnumOrder()[tpName]) || {};
  var bools = Array.isArray(boolFields) ? boolFields : [];
  var choiceContexts={};try{choiceContexts=JSON.parse(tbody.getAttribute("data-tp-choice")||"{}")||{};}catch(e){}
  var dates = Array.isArray(dateFields) ? dateFields : [];
  if (tbody && tbody.getAttribute('data-tp-cmd') === '1') {
    var tdSel = document.createElement('td');
    tdSel.style.textAlign = 'center';
    var cbSel = document.createElement('input');
    cbSel.type = 'checkbox';
    cbSel.className = '_tp-sel';
    tdSel.appendChild(cbSel);
    tr.appendChild(tdSel);
  }
  fields.forEach(function (fn) {
    var td = document.createElement('td');
    if (refOpts[fn] !== undefined) {
      var wrapper = document.createElement('div');
      wrapper.style.cssText = 'display:flex;gap:4px;align-items:center';
      var sel = document.createElement('select');
      sel.name = 'tp.' + tpName + '.' + idx + '.' + fn;
      if(choiceContexts[fn]) {sel.setAttribute('data-ref-choice-context',choiceContexts[fn]);sel.setAttribute('data-ref-row-id',String(idx));}
      sel.style.flex = '1';
      var meta = refMeta[fn];
      if (meta && meta.entity) {
        sel.setAttribute('data-ref-entity', meta.entity);
        if (meta.allowCreate) sel.setAttribute('data-ref-allow-create', '1');
        if (meta.filter) sel.setAttribute('data-ref-filter', meta.filter);
      }
      var defOpt = document.createElement('option');
      defOpt.value = '';
      defOpt.textContent = '— выбрать —';
      sel.appendChild(defOpt);
      (choiceContexts[fn] ? [] : (refOpts[fn] || [])).forEach(function (opt) {
        var o = document.createElement('option');
        o.value = opt.id;
        o.textContent = opt._label || opt.id;
        if (opt['\u0000ref_style']) o.setAttribute('style', opt['\u0000ref_style']);
        sel.appendChild(o);
      });
      var pickBtn = document.createElement('button');
      pickBtn.type = 'button';
      pickBtn.textContent = '...';
      pickBtn.title = 'Выбрать из списка';
      pickBtn.style.cssText = 'padding:4px 8px;border:1px solid #e2e8f0;border-radius:5px;background:#f8fafc;cursor:pointer;font-size:12px;flex-shrink:0';
      pickBtn.setAttribute('data-ob-ref-picker-self', '');
      wrapper.appendChild(sel);
      wrapper.appendChild(pickBtn);
      if (meta && meta.entity && tbody.getAttribute('data-tp-hide-ref-card') !== '1') {
        var openBtn = document.createElement('button');
        openBtn.type = 'button';
        openBtn.textContent = '🔍';
        openBtn.title = 'Открыть карточку';
        openBtn.style.cssText = 'padding:4px 7px;border:1px solid #e2e8f0;border-radius:5px;background:#f8fafc;cursor:pointer;font-size:12px;flex-shrink:0';
        openBtn.setAttribute('data-ob-ref-current-self', '');
        wrapper.appendChild(openBtn);
      }
      td.appendChild(wrapper);
    } else if (enumLabels[fn]) {
      // Перечисление — список значений в порядке объявления values:, первый
      // пункт пустой (значение «не выбрано» законно).
      var enumSel = document.createElement('select');
      enumSel.name = 'tp.' + tpName + '.' + idx + '.' + fn;
      var enumEmpty = document.createElement('option');
      enumEmpty.value = '';
      enumEmpty.textContent = '— выбрать —';
      enumSel.appendChild(enumEmpty);
      var enumVals = (enumOrder[fn] && enumOrder[fn].length) ? enumOrder[fn] : Object.keys(enumLabels[fn]);
      enumVals.forEach(function (val) {
        var o = document.createElement('option');
        o.value = val;
        o.textContent = (enumLabels[fn][val] !== undefined) ? enumLabels[fn][val] : val;
        enumSel.appendChild(o);
      });
      td.appendChild(enumSel);
    } else if (bools.indexOf(fn) !== -1) {
      // Флажок: снятый чекбокс не уезжает в запрос вовсе, и разбор строки ТЧ
      // читает отсутствие поля как «ложь» — ровно то, что нужно.
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.value = 'true';
      cb.name = 'tp.' + tpName + '.' + idx + '.' + fn;
      td.appendChild(cb);
    } else {
      var inp = document.createElement('input');
      inp.name = 'tp.' + tpName + '.' + idx + '.' + fn;
      if (numFields.indexOf(fn) !== -1) {
        inp.type = 'number';
        inp.setAttribute('data-tp-num', fn);
        inp.setAttribute('data-ob-tp-recalc', '');
      } else if (dates.indexOf(fn) !== -1) {
        // Новая строка простой таблицы — то же поле даты, что у записанных.
        inp.type = 'datetime-local';
        inp.step = '1';
      } else {
        inp.type = 'text';
      }
      td.appendChild(inp);
    }
    tr.appendChild(td);
  });
  (Array.isArray(virtualFields) ? virtualFields : []).forEach(function (name) {
    var td = document.createElement('td');
    td.setAttribute('data-ob-virtual-col', name);
    td.textContent = '';
    tr.appendChild(td);
  });
  var tdDel = document.createElement('td');
  var btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'del-btn';
  btn.textContent = '×';
  btn.setAttribute('data-ob-remove-row', 'tr');
  if (domWritable) {
    btn.title = 'Delete';
    btn.setAttribute('aria-keyshortcuts', 'Delete');
  }
  tdDel.appendChild(btn);
  tr.appendChild(tdDel);
  tbody.appendChild(tr);
  if (table) obDOMFinishMutation(table, tr, true);
  if(window.obAttachTPChoiceContexts)window.obAttachTPChoiceContexts(document);
  if(window.obRefreshChoiceFilters)window.obRefreshChoiceFilters();
}

function recalcTpRow(inp) {
  var tr = inp.closest('tr');
  var nums = tr.querySelectorAll('[data-tp-num]');
  if (nums.length === 3) {
    var a = parseFloat(nums[0].value) || 0;
    var b = parseFloat(nums[1].value) || 0;
    nums[2].value = (a * b).toFixed(2);
  }
  recalcTpTotals(inp);
}

function recalcTpTotals(inp) {
  var tbody = inp.closest('tbody');
  if (!tbody) return;
  var table = tbody.closest('table');
  if (!table) return;
  var tfoot = table.querySelector('tfoot');
  if (!tfoot) return;
  var totals = {};
  var numFields = [];
  tbody.querySelectorAll('[data-tp-num]').forEach(function (el) {
    var fn = el.getAttribute('data-tp-num');
    if (totals[fn] === undefined) {
      totals[fn] = 0;
      numFields.push(fn);
    }
    totals[fn] += parseFloat(el.value) || 0;
  });
  var hasData = false;
  numFields.forEach(function (fn) {
    tfoot.querySelectorAll('[data-tp-total]').forEach(function (cell) {
      var key = cell.getAttribute('data-tp-total');
      if (key && key.split('.').pop() === fn) {
        cell.textContent = totals[fn].toLocaleString('ru-RU', { minimumFractionDigits: 0, maximumFractionDigits: 2 });
      }
    });
    if (totals[fn] !== 0) hasData = true;
  });
  tfoot.style.display = hasData ? '' : 'none';
}

obReady(function () {
  document.querySelectorAll('.tp-table tfoot').forEach(function (tfoot) {
    var table = tfoot.closest('table');
    if (!table) return;
    var tbody = table.querySelector('tbody');
    if (!tbody || !tbody.rows.length) return;
    var firstNum = tbody.querySelector('[data-tp-num]');
    if (firstNum) recalcTpTotals(firstNum);
  });
});

// obPickerSearch — состояние диалога подбора при СЕРВЕРНОМ поиске. Диалог
// пересобирается на каждый ответ сервера (ответ приходит тем же pickerData, что
// и первое открытие), поэтому всё, что обязано пережить пересборку, живёт здесь,
// а не в замыкании openItemPicker: набранное, каретка, отмеченные строки и
// признак «запрос в пути».
var obPickerSearch = {
  generation: 0,  // отдельное открытие диалога, включая повтор той же кнопки
  element: '',     // элемент, чей диалог открыт; пусто — диалога нет
  context: null,   // контекст события, с которым диалог открыли
  query: '',       // что набрано в строке поиска
  appliedQuery: '', // запрос, которому соответствует показанная выдача
  timer: null,     // таймер debounce
  inFlight: null,  // конкретный запрос отправлен, ответ ещё не применён
  pending: null,   // запрос, набранный пока предыдущий в пути (строка) либо null
  picked: {},      // выбранные строки по id — переживают смену выдачи
  order: [],       // порядок выбора: «Перенести» отдаёт строки в нём
  filters: Object.create(null), // значения отборов (Конфиг.Отборы) — переживают смену выдачи
  fields: Object.create(null),  // значения полей шапки (Конфиг.ПоляШапки) — уходят на сервер
  appliedFields: null // поля шапки, которым соответствует показанная выдача
};

// obPickerFieldsParam — значения полей шапки строкой для _pick_fields; пусто —
// полей шапки у окна нет.
function obPickerFieldsParam() {
  var keys = Object.keys(obPickerSearch.fields);
  if (!keys.length) return '';
  var out = {};
  keys.forEach(function (k) { out[k] = obPickerSearch.fields[k]; });
  return JSON.stringify(out);
}

// obPickerForget — диалог закрыт. Гасим таймер, забываем набранное и выбор.
// Меняем поколение: ответы и завершение старых запросов больше не относятся
// к этому открытию, даже если новый подбор вызван той же кнопкой.
function obPickerForget() {
  if (obPickerSearch.timer) clearTimeout(obPickerSearch.timer);
  obPickerSearch.timer = null;
  obPickerSearch.pending = null;
  obPickerSearch.element = '';
  obPickerSearch.context = null;
  obPickerSearch.query = '';
  obPickerSearch.appliedQuery = '';
  obPickerSearch.picked = {};
  obPickerSearch.order = [];
  obPickerSearch.filters = Object.create(null);
  obPickerSearch.fields = Object.create(null);
  obPickerSearch.appliedFields = null;
  obPickerSearch.generation++;
  obPickerSearch.inFlight = null;
}
window.obPickerForget = obPickerForget;

// Контекст живёт только в браузере и не подмешивается в поля формы.
window.obPickerRequest = function () {
  return {generation: obPickerSearch.generation, search: false};
};

function obPickerRequestCurrent(request) {
  return !!request && request.generation === obPickerSearch.generation &&
    (!request.search || obPickerSearch.inFlight === request);
}
window.obPickerRequestCurrent = obPickerRequestCurrent;

// obPickerSendSearch — отправить запрос серверного поиска. В одном открытии
// диалога в полёте не больше одного: иначе старый ответ может затереть новый.
// Набранное позже ждёт своей очереди в pending.
function obPickerSendSearch(q) {
  if (!obPickerSearch.element) return;
  if (obPickerSearch.inFlight) { obPickerSearch.pending = q; return; }
  if (!document.getElementById('_item-picker-modal')) { obPickerForget(); return; }
  if (typeof obFire !== 'function') return;
  var fields = Object.create(null);
  Object.keys(obPickerSearch.fields).forEach(function (k) { fields[k] = obPickerSearch.fields[k]; });
  var request = {generation: obPickerSearch.generation, search: true, query: q, fields: fields};
  obPickerSearch.inFlight = request;
  var params = {};
  var ctx = obPickerSearch.context;
  if (ctx) Object.keys(ctx).forEach(function (key) { params[key] = ctx[key]; });
  params._pick_query = q;
  var fieldsParam = obPickerFieldsParam();
  // Контекст ответа содержит параметры прошлого Поиска, включая удалённые поля.
  delete params._pick_fields;
  if (fieldsParam) params._pick_fields = fieldsParam;
  obFire(obPickerSearch.element, 'Поиск', params, request);
}

// obPickerSearchApplied — ответ серверного поиска дошёл. Возвращает false, если
// применять его уже некуда: диалог закрыли, пока запрос был в пути.
function obPickerSearchApplied(request) {
  if (!obPickerRequestCurrent(request)) return false;
  if (request.search) obPickerSearch.inFlight = null;
  return true;
}

// finally в obFire закрывает также ошибку fetch/JSON и ранний выход до fetch.
// Завершение старого запроса не может освободить очередь нового открытия.
window.obPickerSearchFinished = function (request) {
  if (request && request.search && obPickerSearchApplied(request)) obPickerFirePending();
};

// obPickerFirePending — набранное, пока предыдущий запрос был в пути.
function obPickerFirePending() {
  if (obPickerSearch.pending === null) return;
  var q = obPickerSearch.pending;
  obPickerSearch.pending = null;
  obPickerSendSearch(q);
}

// obPickerSearchEmpty — серверный поиск не вернул диалога: обработчик ничего не
// показал (обычно Сообщить и возврат). Окно и набранное оставляем — человек
// правит запрос и ищет снова, — но строки чистим: прежняя выдача читается как
// ответ на новый запрос.
window.obPickerSearchEmpty = function (request) {
  if (!request || !request.search || !obPickerSearchApplied(request)) return;
  obPickerSearch.appliedQuery = null;
  obPickerSearch.appliedFields = null;
  var modal = document.getElementById('_item-picker-modal');
  var tb = modal ? modal.querySelector('tbody') : null;
  if (!tb) { obPickerFirePending(); return; }
  tb.innerHTML = '';
  var tr = document.createElement('tr');
  var td = document.createElement('td');
  td.colSpan = 99;
  td.style.cssText = 'padding:14px;text-align:center;color:#94a3b8;font-size:13px';
  // Словарь страницы (tplHead рендерит его на языке пользователя); без него —
  // ключ, то есть русский текст.
  var dict = (typeof window.OB_I18N === 'object' && window.OB_I18N) || {};
  td.textContent = dict['Ничего не найдено'] || 'Ничего не найдено';
  tr.appendChild(td);
  tb.appendChild(tr);
  obPickerFirePending();
};

function openItemPicker(payload, elementName, eventContext, request) {
  if (!payload) return;
  // Ответ серверного поиска может прийти уже после «Отмена»/«Перенести»/Esc.
  // Открывать окно заново нельзя: человек его закрыл.
  var searchResponse = !!(request && request.search);
  if (request && !obPickerSearchApplied(request)) return;
  if (!searchResponse) obPickerForget();
  var cols = payload.columns || [];
  var rows = payload.rows || [];
  var cfg = payload.config || {};
  var old = document.getElementById('_item-picker-modal');
  if (old) old.remove();
  var modal = document.createElement('div');
  modal.id = '_item-picker-modal';
  modal.style.cssText = 'position:fixed;top:0;left:0;right:0;bottom:0;background:rgba(0,0,0,.4);z-index:9999;display:flex;align-items:center;justify-content:center';
  var box = document.createElement('div');
  // Конфиг.Ширина — ширина окна в пикселях; на узком экране — не шире 96vw.
  var boxWidth = cfg.width > 0 ? Math.round(cfg.width) : 720;
  box.style.cssText = 'background:#fff;border-radius:10px;padding:20px;width:' + boxWidth + 'px;max-width:96vw;max-height:86vh;display:flex;flex-direction:column;box-shadow:0 8px 32px rgba(0,0,0,.18)';
  var head = document.createElement('div');
  head.style.cssText = 'display:flex;align-items:center;justify-content:space-between;margin-bottom:12px';
  var title = document.createElement('div');
  title.style.cssText = 'font-weight:600;font-size:15px;color:#1e293b';
  title.textContent = cfg.title || 'Подбор';
  var counter = document.createElement('div');
  counter.style.cssText = 'font-size:12px;color:#64748b';
  head.appendChild(title);
  head.appendChild(counter);
  box.appendChild(head);
  var search = document.createElement('input');
  search.type = 'text';
  search.placeholder = 'Поиск...';
  search.autocomplete = 'off';
  search.style.cssText = 'padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;font-size:14px;margin-bottom:10px;outline:none';
  // Серверный поиск (Конфиг.ПоискНаСервере): строка спрашивает обработчик
  // события Поиск, а не фильтрует уже приехавшие строки. Нужен там, где
  // фильтровать нечего: выдача обрезана пределом, а искомое за ним, либо
  // колонка показана маской ПДн и её текст искать бессмысленно.
  var serverSearch = !!cfg.serverSearch && typeof obFire === 'function';
  // Поля шапки (Конфиг.ПоляШапки) — как отборы «Списка номенклатуры» 1С: что
  // искать, решает сервер. Окно с ними живёт по правилам серверного поиска
  // (пересборка ответом, выбор переживает смену выдачи), даже если строка
  // поиска фильтрует приехавшие строки на клиенте.
  var headerFields = (typeof obFire === 'function' && cfg.headerFields) || [];
  // Ответ остаётся частью серверного диалога и после удаления последнего поля:
  // очередь запросов и накопленный выбор должны пережить пустую шапку.
  var serverMode = serverSearch || headerFields.length > 0 || searchResponse;
  // Конфиг.БезВыбора — окно только для просмотра: ни отметок, ни «Выбрать».
  var noSelect = !!cfg.noSelect;
  if (serverMode) {
    if (!searchResponse || obPickerSearch.element !== elementName) {
      // Новое открытие, а не ответ на поиск: прежний выбор не наследуется.
      obPickerSearch.query = '';
      obPickerSearch.picked = {};
      obPickerSearch.order = [];
      obPickerSearch.filters = Object.create(null);
      obPickerSearch.fields = Object.create(null);
    }
    // Сохраняем ввод только существующих полей. Удалённые имена не должны
    // уходить в следующий Поиск/Выбор или блокировать сверку с appliedFields.
    var currentFields = Object.create(null);
    headerFields.forEach(function (f) { currentFields[f.name] = true; });
    Object.keys(obPickerSearch.fields).forEach(function (name) {
      if (!Object.prototype.hasOwnProperty.call(currentFields, name)) delete obPickerSearch.fields[name];
    });
    obPickerSearch.appliedQuery = searchResponse ? request.query : '';
    obPickerSearch.appliedFields = Object.create(null);
    obPickerSearch.element = elementName;
    obPickerSearch.context = eventContext || null;
    search.value = obPickerSearch.query;
  }
  if (headerFields.length) {
    // Значение поля — набранное человеком (переживает пересборку окна ответом),
    // иначе присланное сервером. Значение списка, которого нет среди новых
    // вариантов (сменили филиал — у него свои направления), берётся с сервера.
    var hdrState = obPickerSearch.fields;
    var hdrBar = document.createElement('div');
    hdrBar.className = '_ip-head-fields';
    hdrBar.style.cssText = 'display:flex;flex-wrap:wrap;gap:8px 14px;align-items:flex-end;margin-bottom:10px;padding:8px 10px;background:#f8fafc;border:1px solid #e2e8f0;border-radius:7px';
    var hdrRefresh = function () { obPickerSendSearch(obPickerSearch.query); };
    headerFields.forEach(function (f) {
      // Ответ подтверждает отправленные значения, а не ввод, сделанный пока
      // запрос был в пути. Сервер может заменить недоступный вариант списка.
      var appliedKnown = searchResponse && request.fields &&
        Object.prototype.hasOwnProperty.call(request.fields, f.name);
      var applied = appliedKnown ? request.fields[f.name] :
        (f.type === 'bool' ? !!f.value : (f.value == null ? '' : String(f.value)));
      if (f.type === 'list' && applied !== '' &&
          !(f.options || []).some(function (o) { return o.value === applied; })) {
        applied = f.value == null ? '' : String(f.value);
      }
      obPickerSearch.appliedFields[f.name] = applied;
      var known = Object.prototype.hasOwnProperty.call(hdrState, f.name);
      if (f.type === 'list' && known && hdrState[f.name] !== '' &&
          !(f.options || []).some(function (o) { return o.value === hdrState[f.name]; })) known = false;
      if (!known) hdrState[f.name] = f.type === 'bool' ? !!f.value : (f.value == null ? '' : String(f.value));
      var label = document.createElement('label');
      label.style.cssText = 'display:flex;align-items:center;gap:6px;font-size:13px;color:#475569';
      var caption = document.createElement('span');
      caption.textContent = f.title || f.name;
      var ctl;
      if (f.type === 'bool') {
        ctl = document.createElement('input');
        ctl.type = 'checkbox';
        ctl.checked = !!hdrState[f.name];
        ctl.addEventListener('change', function () { hdrState[f.name] = !!ctl.checked; hdrRefresh(); });
        label.appendChild(ctl);
        label.appendChild(caption);
      } else {
        if (f.type === 'list') {
          ctl = document.createElement('select');
          var empty = document.createElement('option');
          empty.value = '';
          empty.textContent = '';
          ctl.appendChild(empty);
          (f.options || []).forEach(function (o) {
            var opt = document.createElement('option');
            opt.value = o.value;
            opt.textContent = o.title;
            ctl.appendChild(opt);
          });
          ctl.value = hdrState[f.name];
          ctl.addEventListener('change', function () { hdrState[f.name] = ctl.value; hdrRefresh(); });
        } else {
          ctl = document.createElement('input');
          ctl.type = 'text';
          ctl.autocomplete = 'off';
          ctl.value = hdrState[f.name];
          ctl.addEventListener('input', function () { hdrState[f.name] = ctl.value; });
          ctl.addEventListener('change', function () { hdrState[f.name] = ctl.value; hdrRefresh(); });
          ctl.addEventListener('keydown', function (e) {
            if (e.key !== 'Enter') return;
            if (e.preventDefault) e.preventDefault();
            hdrState[f.name] = ctl.value;
            hdrRefresh();
          });
        }
        ctl.className = '_ip-hf';
        ctl.setAttribute('data-col', f.name);
        ctl.style.cssText = 'padding:5px 8px;border:1px solid #e2e8f0;border-radius:6px;font-size:13px;width:' + (f.width > 0 ? Math.round(f.width) : 160) + 'px;max-width:100%';
        label.appendChild(caption);
        label.appendChild(ctl);
      }
      hdrBar.appendChild(label);
    });
    var btnRefresh = document.createElement('button');
    btnRefresh.type = 'button';
    btnRefresh.className = '_ip-refresh';
    btnRefresh.textContent = 'Обновить';
    btnRefresh.style.cssText = 'padding:5px 14px;border:1px solid #e2e8f0;border-radius:6px;background:#fff;cursor:pointer;font-size:13px';
    btnRefresh.addEventListener('click', hdrRefresh);
    hdrBar.appendChild(btnRefresh);
    box.appendChild(hdrBar);
  }
  // Отборы (Конфиг.Отборы): выпадающий список значений колонки над таблицей.
  // Строка поиска ищет подстроку во всех колонках и не отличает направление
  // «СМ» от мастера «Смирнов»; отбор сравнивает значение колонки целиком.
  // При серверном поиске значения отборов переживают смену выдачи.
  var filterCols = (cfg.filters || []).filter(function (name) {
    return cols.some(function (c) { return c.name === name && !c.editable; });
  });
  var fltState = serverMode ? obPickerSearch.filters : Object.create(null);
  var fltSelects = Object.create(null);
  if (filterCols.length) {
    var filterBar = document.createElement('div');
    filterBar.className = '_ip-filters';
    filterBar.style.cssText = 'display:flex;flex-wrap:wrap;gap:8px 14px;align-items:center;margin-bottom:10px';
    filterCols.forEach(function (name) {
      var col = cols.filter(function (c) { return c.name === name; })[0];
      var label = document.createElement('label');
      label.style.cssText = 'display:flex;align-items:center;gap:6px;font-size:13px;color:#475569';
      var caption = document.createElement('span');
      caption.textContent = col.title || col.name;
      var sel = document.createElement('select');
      sel.className = '_ip-flt';
      sel.setAttribute('data-col', name);
      sel.style.cssText = 'padding:5px 8px;border:1px solid #e2e8f0;border-radius:6px;font-size:13px;max-width:220px';
      sel.addEventListener('change', function () {
        fltState[name] = sel.value;
        rebuildFilters();
        applyVisibility();
      });
      label.appendChild(caption);
      label.appendChild(sel);
      filterBar.appendChild(label);
      fltSelects[name] = sel;
    });
    box.appendChild(filterBar);
  }
  box.appendChild(search);
  var scroll = document.createElement('div');
  scroll.style.cssText = 'overflow:auto;flex:1;min-height:120px;border:1px solid #e2e8f0;border-radius:7px';
  var table = document.createElement('table');
  table.className = 'tp-table';
  table.style.cssText = 'width:100%;font-size:13px;margin:0';
  var thead = document.createElement('thead');
  var htr = document.createElement('tr');
  var single = !!cfg.single;
  var thCb = document.createElement('th');
  thCb.style.width = '34px';
  var cbAll = document.createElement('input');
  cbAll.type = 'checkbox';
  // «Выбрать всё» в режиме одного выбора отмечать нечего.
  if (!single) thCb.appendChild(cbAll);
  if (!noSelect) htr.appendChild(thCb);
  cols.forEach(function (c) {
    var th = document.createElement('th');
    th.textContent = c.title || c.name;
    htr.appendChild(th);
  });
  thead.appendChild(htr);
  table.appendChild(thead);
  var tbody = document.createElement('tbody');
  function rowText(r) {
    return cols.map(function (c) {
      var v = (r.data || {})[c.name];
      return v == null ? '' : String(v);
    }).join(' ').toLowerCase();
  }
  rows.forEach(function (r) {
    var tr = document.createElement('tr');
    tr.setAttribute('data-id', r.id || '');
    tr.setAttribute('data-search', rowText(r));
    // Конфиг.ПолеВыделения: строка видна и выбирается, но выделена
    // светло-серым — как архивная номенклатура в подборе 1С.
    if (r.highlight) {
      tr.className = '_ip-row-highlight';
    }
    tr._obRow = r;
    var tdCb = document.createElement('td');
    tdCb.style.textAlign = 'center';
    var cb = document.createElement('input');
    cb.type = single ? 'radio' : 'checkbox';
    if (single) cb.name = '_ip-choice';
    cb.className = '_ip-cb';
    if (cfg.checkAll && !single) cb.checked = true;
    cb.onchange = function () {
      if (serverMode) rememberRow(tr);
      updateCounter();
    };
    tdCb.appendChild(cb);
    // В одиночном выборе строка целиком работает как переключатель: попадать
    // мышью в кружок диаметром 13 px посреди разговора с клиентом незачем.
    if (single && !noSelect) {
      tr.style.cursor = 'pointer';
      tr.addEventListener('click', function (e) {
        if (e.target === cb) return;
        cb.checked = true;
        if (serverMode) rememberRow(tr);
        updateCounter();
      });
      // Двойной щелчок выбирает строку и закрывает окно — как форма выбора 1С.
      tr.addEventListener('dblclick', function () {
        cb.checked = true;
        if (serverMode) rememberRow(tr);
        submitPick();
      });
    }
    if (!noSelect) tr.appendChild(tdCb);
    cols.forEach(function (c) {
      var td = document.createElement('td');
      var v = (r.data || {})[c.name];
      if (c.editable) {
        var inp = document.createElement('input');
        inp.type = (c.type === 'number') ? 'number' : 'text';
        if (c.type === 'number') inp.step = 'any';
        inp.value = (v == null ? '' : v);
        inp.className = '_ip-val';
        inp.setAttribute('data-col', c.name);
        inp.style.cssText = 'width:90px;padding:3px 6px';
        td.appendChild(inp);
      } else {
        td.textContent = (v == null ? '' : String(v));
        td.setAttribute('data-col', c.name);
      }
      tr.appendChild(td);
    });
    tbody.appendChild(tr);
  });
  if (serverMode) {
    // Выдача сменилась ответом сервера: вернуть отметки и правленые значения
    // строкам, выбранным по прежнему запросу. Без этого мультивыбор по
    // нескольким запросам невозможен, а «Перенести» отдаёт только последнюю
    // выдачу.
    Array.prototype.forEach.call(tbody.rows, function (tr) {
      var id = tr.getAttribute('data-id') || '';
      var cb = tr.querySelector('._ip-cb');
      if (!id || !cb) return;
      var saved = Object.prototype.hasOwnProperty.call(obPickerSearch.picked, id)
        ? obPickerSearch.picked[id] : null;
      if (saved) {
        cb.checked = true;
        cols.forEach(function (c) {
          if (!c.editable) return;
          var inp = tr.querySelector('._ip-val[data-col="' + c.name + '"]');
          if (inp && Object.prototype.hasOwnProperty.call(saved, c.name)) inp.value = saved[c.name];
        });
        return;
      }
      // Строки, отмеченные конфигом checkAll, тоже часть выбора.
      if (cb.checked) rememberRow(tr);
    });
  }
  tbody.addEventListener('input', function (e) {
    var inp = e.target;
    if (!inp.classList.contains('_ip-val')) return;
    var tr = inp.closest('tr');
    if (!tr) return;
    if (cfg.qtyField && inp.getAttribute('data-col') !== cfg.qtyField) {
      if (serverMode) rememberRow(tr);
      return;
    }
    var cb = tr.querySelector('._ip-cb');
    if (!cb) return;
    var val = parseFloat(inp.value);
    cb.checked = (!isNaN(val) && val > 0);
    if (serverMode) rememberRow(tr);
    updateCounter();
  });
  table.appendChild(tbody);
  scroll.appendChild(table);
  box.appendChild(scroll);
  var displayCol = null;
  for (var ci = 0; ci < cols.length; ci++) {
    if (cols[ci].name !== cfg.qtyField) {
      displayCol = cols[ci];
      break;
    }
  }
  var qtyCol = null;
  for (var qi = 0; qi < cols.length; qi++) {
    if (cols[qi].name === cfg.qtyField) {
      qtyCol = cols[qi];
      break;
    }
  }
  var basketHead = document.createElement('div');
  basketHead.style.cssText = 'display:flex;align-items:center;justify-content:space-between;margin-top:10px;padding:6px 10px;background:#f1f5f9;border-radius:7px;cursor:pointer;user-select:none;font-weight:600;font-size:13px;color:#334155';
  var basketTitle = document.createElement('span');
  basketTitle.textContent = 'Корзина';
  var basketBadge = document.createElement('span');
  basketBadge.style.cssText = 'font-size:12px;color:#64748b;font-weight:400';
  basketHead.appendChild(basketTitle);
  basketHead.appendChild(basketBadge);
  // Корзина — про «набрать позиций с количествами». Без колонки количества она
  // всё равно всегда пуста, а в одиночном выборе не нужна по смыслу.
  if (!single && !noSelect && cfg.qtyField) box.appendChild(basketHead);
  var basketScroll = document.createElement('div');
  basketScroll.style.cssText = 'overflow:auto;max-height:180px;margin-top:4px;border:1px solid #e2e8f0;border-radius:7px;display:none';
  var basketTable = document.createElement('table');
  basketTable.className = 'tp-table';
  basketTable.style.cssText = 'width:100%;font-size:13px;margin:0';
  var bThead = document.createElement('thead');
  var bHtr = document.createElement('tr');
  var bTh1 = document.createElement('th');
  bTh1.textContent = displayCol ? (displayCol.title || displayCol.name) : 'Номенклатура';
  bHtr.appendChild(bTh1);
  var bTh2 = document.createElement('th');
  bTh2.style.cssText = 'width:90px;text-align:right';
  bTh2.textContent = qtyCol ? (qtyCol.title || qtyCol.name) : 'Кол-во';
  bHtr.appendChild(bTh2);
  bThead.appendChild(bHtr);
  basketTable.appendChild(bThead);
  var bTbody = document.createElement('tbody');
  basketTable.appendChild(bTbody);
  basketScroll.appendChild(basketTable);
  if (!single && !noSelect && cfg.qtyField) box.appendChild(basketScroll);
  basketHead.addEventListener('click', function () {
    basketScroll.style.display = basketScroll.style.display === 'none' ? '' : 'none';
  });
  var foot = document.createElement('div');
  foot.style.cssText = 'margin-top:12px;display:flex;justify-content:flex-end;gap:8px';
  var btnCancel = document.createElement('button');
  btnCancel.type = 'button';
  btnCancel.textContent = 'Отмена';
  btnCancel.style.cssText = 'padding:7px 18px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px';
  var btnOk = document.createElement('button');
  btnOk.type = 'button';
  btnOk.textContent = single ? 'Выбрать' : 'Перенести в документ';
  btnOk.style.cssText = 'padding:7px 18px;border:1px solid #2563eb;border-radius:7px;background:#2563eb;color:#fff;cursor:pointer;font-size:13px;font-weight:600';
  foot.appendChild(btnCancel);
  if (noSelect) btnCancel.textContent = 'Закрыть';
  else foot.appendChild(btnOk);
  box.appendChild(foot);
  modal.appendChild(box);
  document.body.appendChild(modal);
  function checkedRows() {
    return Array.prototype.slice.call(tbody.querySelectorAll('._ip-cb')).filter(function (cb) {
      return cb.checked && cb.closest('tr').style.display !== 'none';
    });
  }
  // rowObject — строка в том виде, в каком она уходит обработчику события Выбор.
  function rowObject(tr) {
    // Имена колонок, включая __proto__, должны стать собственными полями JSON.
    var obj = Object.create(null);
    obj.id = tr.getAttribute('data-id');
    cols.forEach(function (c) {
      if (c.editable) {
        var inp = tr.querySelector('._ip-val[data-col="' + c.name + '"]');
        obj[c.name] = inp ? inp.value : '';
      } else {
        var td = tr.querySelector('td[data-col="' + c.name + '"]');
        obj[c.name] = td ? td.textContent : '';
      }
    });
    return obj;
  }
  // rememberRow — запомнить или забыть строку в выборе, переживающем смену
  // выдачи. Строка без id между выдачами неузнаваема, её не запоминаем.
  function rememberRow(tr) {
    var id = tr.getAttribute('data-id') || '';
    if (!id) return;
    var cb = tr.querySelector('._ip-cb');
    var known = Object.prototype.hasOwnProperty.call(obPickerSearch.picked, id);
    if (cb && cb.checked) {
      if (single) {
        obPickerSearch.picked = {};
        obPickerSearch.order = [];
        known = false;
      }
      if (!known) obPickerSearch.order.push(id);
      obPickerSearch.picked[id] = rowObject(tr);
      return;
    }
    if (!known) return;
    delete obPickerSearch.picked[id];
    var at = obPickerSearch.order.indexOf(id);
    if (at >= 0) obPickerSearch.order.splice(at, 1);
  }
  function updateCounter() {
    var n = serverMode ? obPickerSearch.order.length : checkedRows().length;
    counter.textContent = (single || noSelect) ? '' : ('Выбрано: ' + n);
    updateBasket();
  }
  function updateBasket() {
    bTbody.innerHTML = '';
    var cnt = 0;
    if (!cfg.qtyField) return;
    function appendBasketRow(name, qty) {
      cnt++;
      var bTr = document.createElement('tr');
      var tdName = document.createElement('td');
      tdName.textContent = name;
      var tdQty = document.createElement('td');
      tdQty.style.cssText = 'text-align:right;font-weight:600';
      tdQty.textContent = qty;
      bTr.appendChild(tdName);
      bTr.appendChild(tdQty);
      bTbody.appendChild(bTr);
    }
    if (serverMode) {
      // Корзина показывает тот же полный выбор и порядок, что «Перенести»,
      // включая позиции, отсутствующие в текущей серверной выдаче.
      obPickerSearch.order.forEach(function (id) {
        var saved = obPickerSearch.picked[id];
        appendBasketRow(displayCol ? saved[displayCol.name] : '', saved[cfg.qtyField]);
      });
    } else {
      Array.prototype.forEach.call(tbody.rows, function (tr) {
        if (tr.style.display === 'none') return;
        var inp = tr.querySelector('._ip-val[data-col="' + cfg.qtyField + '"]');
        if (!inp) return;
        var val = parseFloat(inp.value);
        if (isNaN(val) || val <= 0) return;
        var srcTd = displayCol ? tr.querySelector('td[data-col="' + displayCol.name + '"]') : null;
        appendBasketRow(srcTd ? srcTd.textContent : '', inp.value);
      });
    }
    basketBadge.textContent = cnt > 0 ? (cnt + ' поз.') : 'пусто';
    if (cnt > 0 && basketScroll.style.display === 'none') basketScroll.style.display = '';
    if (cnt === 0) basketScroll.style.display = 'none';
  }
  updateCounter();
  search.focus();
  if (serverSearch && search.value) {
    // Каретка в конец: окно пересобрано ответом сервера, а человек продолжает
    // набирать — без этого следующая буква уехала бы в начало строки.
    try { search.setSelectionRange(search.value.length, search.value.length); } catch (e) { /* старый браузер */ }
  }
  function scheduleServerSearch(q) {
    obPickerSearch.query = q;
    if (obPickerSearch.timer) clearTimeout(obPickerSearch.timer);
    // 250 мс: меньше — запрос на каждую букву, больше — задержка заметна.
    obPickerSearch.timer = setTimeout(function () {
      obPickerSearch.timer = null;
      obPickerSendSearch(q);
    }, 250);
  }
  if (serverMode) obPickerFirePending();
  search.addEventListener('input', function () {
    if (serverSearch) { scheduleServerSearch(this.value); return; }
    // Поля шапки пересобирают окно ответом сервера: клиентский фильтр
    // строки поиска должен это пережить.
    if (serverMode) obPickerSearch.query = this.value;
    applyVisibility();
  });
  // Одиночный выбор — с клавиатуры, как форма «…» ссылочного поля: стрелки
  // ведут отметку по видимым строкам, Enter выбирает (без отметки — первую
  // видимую).
  search.addEventListener('keydown', function (e) {
    if (!single || noSelect) return;
    var key = e.key;
    if (key !== 'ArrowDown' && key !== 'ArrowUp' && key !== 'Enter') return;
    if (e.preventDefault) e.preventDefault();
    // Поле уже изменилось, а строки могут быть от предыдущего запроса —
    // включая ошибку поиска, после которой inFlight уже освобождён.
    if (serverSearch && (obPickerSearch.timer || obPickerSearch.inFlight ||
        obPickerSearch.pending !== null || search.value !== obPickerSearch.appliedQuery)) return;
    if (serverMode && obPickerSearch.inFlight) return;
    var visible = Array.prototype.filter.call(tbody.rows, function (tr) { return tr.style.display !== 'none'; });
    if (!visible.length) return;
    var at = -1;
    for (var i = 0; i < visible.length; i++) {
      var vcb = visible[i].querySelector('._ip-cb');
      if (vcb && vcb.checked) { at = i; break; }
    }
    if (key === 'Enter') {
      if (at < 0) markRow(visible[0]);
      submitPick();
      return;
    }
    var next = at < 0 ? 0 : at + (key === 'ArrowDown' ? 1 : -1);
    if (next < 0) next = visible.length - 1;
    if (next >= visible.length) next = 0;
    markRow(visible[next]);
  });
  function markRow(tr) {
    var mcb = tr.querySelector('._ip-cb');
    if (!mcb) return;
    // Отметка одна: снимаем остальные явно, не полагаясь на группу радиокнопок.
    Array.prototype.forEach.call(tbody.querySelectorAll('._ip-cb'), function (other) { other.checked = false; });
    mcb.checked = true;
    if (serverMode) rememberRow(tr);
    if (tr.scrollIntoView) tr.scrollIntoView({ block: 'nearest' });
    updateCounter();
  }
  function rowValue(tr, name) {
    var data = (tr._obRow && tr._obRow.data) || {};
    var v = data[name];
    return v == null ? '' : String(v);
  }
  // rowPasses — строка подходит под все отборы, кроме skip: значения отбора
  // строятся из строк, подходящих под ОСТАЛЬНЫЕ отборы, — выбор филиала сужает
  // список направлений, и наоборот.
  function rowPasses(tr, skip) {
    for (var i = 0; i < filterCols.length; i++) {
      var name = filterCols[i];
      if (name === skip || !fltState[name]) continue;
      if (rowValue(tr, name) !== fltState[name]) return false;
    }
    return true;
  }
  function rebuildFilters() {
    // Выбранное значение, которого больше нет среди подходящих строк,
    // сбрасывается на «Все»; сброс меняет списки соседей — ещё проход.
    for (var pass = 0; pass <= filterCols.length; pass++) {
      var reset = false;
      filterCols.forEach(function (name) {
        var seen = Object.create(null);
        var values = [];
        Array.prototype.forEach.call(tbody.rows, function (tr) {
          if (!rowPasses(tr, name)) return;
          var v = rowValue(tr, name);
          if (v === '' || seen[v]) return;
          seen[v] = true;
          values.push(v);
        });
        values.sort(function (a, b) { return a.localeCompare(b, 'ru'); });
        if (fltState[name] && !seen[fltState[name]]) { fltState[name] = ''; reset = true; }
        var sel = fltSelects[name];
        sel.innerHTML = '';
        var all = document.createElement('option');
        all.value = '';
        all.textContent = 'Все';
        sel.appendChild(all);
        values.forEach(function (v) {
          var opt = document.createElement('option');
          opt.value = v;
          opt.textContent = v;
          sel.appendChild(opt);
        });
        sel.value = fltState[name] || '';
      });
      if (!reset) break;
    }
  }
  // applyVisibility — строка видна, если подходит под клиентский поиск и все
  // отборы. При серверном поиске выдачу уже отобрал сервер — здесь только отборы.
  function applyVisibility() {
    var q = serverSearch ? '' : search.value.toLowerCase();
    Array.prototype.forEach.call(tbody.rows, function (tr) {
      var hit = !q || (tr.getAttribute('data-search') || '').indexOf(q) >= 0;
      tr.style.display = (hit && rowPasses(tr, null)) ? '' : 'none';
    });
    updateCounter();
  }
  if (filterCols.length) {
    rebuildFilters();
    applyVisibility();
  } else if (serverMode && !serverSearch && search.value) {
    applyVisibility();
  }
  cbAll.addEventListener('change', function () {
    if (single) return;
    Array.prototype.forEach.call(tbody.rows, function (tr) {
      if (tr.style.display === 'none') return;
      var cb = tr.querySelector('._ip-cb');
      if (cb) cb.checked = cbAll.checked;
      if (serverMode) rememberRow(tr);
    });
    updateCounter();
  });
  // Esc закрывает диалог тем же путём, что «Отмена»: общий обработчик Escape
  // зовёт modal._obClose, если он есть.
  modal._obClose = function () {
    obPickerForget();
    modal.remove();
  };
  btnCancel.addEventListener('click', function () {
    obPickerForget();
    modal.remove();
  });
  btnOk.addEventListener('click', function () { submitPick(); });
  function submitPick() {
    if (noSelect) return;
    // Общий гейт для Enter, двойного щелчка и кнопки: прежние строки нельзя
    // отправить с новым контекстом шапки, в том числе после ошибки обновления.
    // Проверяем также ответ с пустой шапкой: у него ещё может быть запрос в очереди.
    if ((headerFields.length || searchResponse) && (obPickerSearch.inFlight || obPickerSearch.pending !== null ||
        !obPickerSearch.appliedFields ||
        Object.keys(obPickerSearch.fields).length !== Object.keys(obPickerSearch.appliedFields).length ||
        Object.keys(obPickerSearch.fields).some(function (k) {
          return !Object.prototype.hasOwnProperty.call(obPickerSearch.appliedFields, k) ||
            obPickerSearch.fields[k] !== obPickerSearch.appliedFields[k];
        }))) return;
    var result;
    // Поля шапки уходят и с выбором: где выбрано (склад, филиал) обработчику
    // бывает нужно не меньше, чем что.
    var fieldsParam = obPickerFieldsParam();
    if (serverMode) {
      // Выбор собран по всем запросам, а не только по последней выдаче.
      result = obPickerSearch.order.map(function (id) { return obPickerSearch.picked[id]; });
      // Строка без id не может пережить смену выдачи, но текущий одиночный
      // выбор всё равно должен попасть в ответ.
      if (single && !result.length) result = checkedRows().map(function (cb) { return rowObject(cb.closest('tr')); });
    } else {
      result = checkedRows().map(function (cb) {
        return rowObject(cb.closest('tr'));
      });
    }
    obPickerForget();
    modal.remove();
    if (typeof obFire === 'function') {
      var params = {};
      if (eventContext) {
        Object.keys(eventContext).forEach(function (key) { params[key] = eventContext[key]; });
      }
      params._pick_result = JSON.stringify(result);
      delete params._pick_fields;
      if (fieldsParam) params._pick_fields = fieldsParam;
      obFire(elementName, 'Выбор', params);
    }
  }
}

// ── Отбор подбора: подчинённые справочники и связи параметров выбора ──────────
//
// Разметка несёт на поле data-ref-filter вида
//     {"Владелец":{"from":"Контрагент","value":"<uuid>"}}
// «from» — имя поля-источника НА ЭТОЙ ЖЕ форме, «value» — его значение на момент
// отрисовки. Живое поле важнее: пользователь мог сменить контрагента секунду
// назад, до того как форма съездила на сервер. Значение из разметки — запасной
// вариант для источника, которого на форме нет (реквизит объекта, не вынесенный
// на форму).
function obRefFilterValues(sel) {
  if (!sel || !sel.getAttribute) return null;
  var raw = sel.getAttribute('data-ref-filter');
  if (!raw) return null;
  var spec;
  try { spec = JSON.parse(raw); } catch (e) { return null; }
  var scope = (sel.closest && sel.closest('form')) || document;
  var out = {};
  var any = false;
  for (var key in spec) {
    if (!Object.prototype.hasOwnProperty.call(spec, key)) continue;
    var item = spec[key] || {};
    var value = item.value || '';
    if (item.from) {
      var sourceValue = obRefSourceValue(scope, item.from);
      if (sourceValue !== null) value = sourceValue;
    }
    // Ключ кладём даже с пустым значением: сервер по нему отличает «владельца
    // ещё не выбрали» (список пуст) от «на этой форме владельца не спрашивают»
    // (список целиком).
    out[key] = value;
    any = true;
  }
  return any ? out : null;
}

// Read the single submitted source, rather than RadioNodeList.value or the
// first DOM copy. Multiple scalar copies are ambiguous even with equal values;
// keep the existing first-checked value for ordinary radio/checkbox groups.
// A hidden_when copy is disabled by its fieldset; a readonly select instead
// submits its enabled hidden mirror. null means the source is absent, so the
// legacy owner filter can still use the value supplied by the server.
function obRefSourceValue(scope, name) {
  if (!scope || !name) return null;
  var controls;
  if (scope.elements && scope.elements.namedItem) {
    var named = scope.elements.namedItem(name);
    // Select elements have a length too; only a RadioNodeList is a group.
    controls = !named ? [] : ((named.tagName || named.nodeType === 1 ||
      typeof named.length !== 'number') ? [named] : named);
  } else if (scope.getElementsByName) {
    controls = scope.getElementsByName(name);
  } else {
    var escaped = window.CSS && CSS.escape ? CSS.escape(name) : name;
    controls = scope.querySelectorAll('[name="' + escaped + '"]');
  }
  if (!controls || !controls.length) return null;
  var value = null;
  var groupType = '';
  for (var i = 0; i < controls.length; i++) {
    var control = controls[i];
    if (control.disabled) continue;
    if (control.matches ? control.matches(':disabled') :
        control.closest && control.closest('fieldset[disabled]')) continue;
    var type = String(control.type || '').toLowerCase();
    if ((type === 'radio' || type === 'checkbox') && !control.checked) continue;
    if (type === 'button' || type === 'submit' || type === 'reset' || type === 'file') continue;
    if (control.value == null) continue;
    if (value !== null) {
      if (type === groupType && (type === 'radio' || type === 'checkbox')) continue;
      return '';
    }
    value = String(control.value);
    groupType = type;
  }
  return value === null ? '' : value;
}

// obRefFilterParam — тот же отбор строкой для запроса /ui/_ref-options.
function obRefFilterParam(sel) {
  var values = obRefFilterValues(sel);
  if (!values) return '';
  return '&flt=' + encodeURIComponent(JSON.stringify(values));
}
window.obRefFilterParam = obRefFilterParam;

// obRefreshDependentSelects — сменили контрагента: списки, отобранные по нему,
// перестраиваем сразу, не дожидаясь перерисовки формы. Значение, выпавшее из
// нового отбора, очищаем: договор чужого контрагента в поле — это молча
// сохранённая ошибка, а пустое поле человек видит.
function obRefreshDependentSelects(sourceEl) {
  if (!sourceEl || !sourceEl.name || !window.fetch) return;
  var scope = (sourceEl.closest && sourceEl.closest('form')) || document;
  var targets = scope.querySelectorAll('select[data-ref-filter]');
  for (var i = 0; i < targets.length; i++) {
    (function (sel) {
      var raw = sel.getAttribute('data-ref-filter');
      if (!raw || raw.indexOf('"' + sourceEl.name + '"') < 0) return;
      var entity = sel.getAttribute('data-ref-entity') || '';
      if (!entity) return;
      // У managed-поля с choice_filter есть один владелец запроса и один
      // sequence gate. Два независимых ответа перезаписывали друг другу select.
      if (sel.getAttribute('data-ref-choice-context')) {
        obRefreshChoiceSelect(sel, true);
        return;
      }
      var filter = obRefFilterParam(sel);
      var seq = (sel._obOwnerRefreshSeq || 0) + 1;
      sel._obOwnerRefreshSeq = seq;
      var url = '/ui/_ref-options/' + encodeURIComponent(entity) + '?limit=50' + filter;
      fetch(url, { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
        .then(function (resp) { return resp.ok ? resp.json() : null; })
        .then(function (data) {
          // An older response must not replace options for a newer owner,
          // including when the user has switched A → B → A in the meantime.
          if (!data || sel._obOwnerRefreshSeq !== seq || obRefFilterParam(sel) !== filter) return;
          var rows = data.items || [];
          var current = sel.value;
          // choice_dropdown: false — список закрыт, и смена владельца его не
          // раскрывает. Проверка допустимости значения та же, что у открытого
          // списка (присутствие в странице ответа нового владельца); отличается
          // только разметка: в закрытом списке остаётся одно подтверждённое
          // значение, а выбирают в таком поле кнопкой подбора.
          var collapsed = sel.getAttribute('data-ref-choice-dropdown') === 'false';
          var keep = false;
          while (sel.options.length) sel.remove(0);
          var empty = document.createElement('option');
          empty.value = '';
          empty.textContent = obEmptyOptionLabel(sel);
          sel.appendChild(empty);
          for (var j = 0; j < rows.length; j++) {
            var id = String(rows[j].id);
            // keep считается ДО отсева: закрытый список не показывает строку,
            // но знать, что владелец её подтвердил, обязан.
            if (id === String(current)) keep = true;
            if (collapsed && id !== String(current)) continue;
            var opt = document.createElement('option');
            opt.value = rows[j].id;
            opt.textContent = rows[j]._label != null ? rows[j]._label : rows[j].id;
            if (rows[j]['\u0000ref_style']) opt.setAttribute('style', rows[j]['\u0000ref_style']);
            sel.appendChild(opt);
          }
          sel.value = keep ? current : '';
        })
        .catch(function () {});
    })(targets[i]);
  }
}
// refContextForRequest собирает choice_context из ТЕКУЩИХ контролов формы.
// В data-ref-context лежит карта «параметр → путь», а не значения серверного
// рендера: пользователь мог поменять Филиал уже после открытия карточки.
// Функция вызывается для каждого запроса подбора, поэтому поиск в уже открытом
// диалоге тоже не отправляет устаревший снимок.
function refContextForRequest(sel) {
  var raw = sel.getAttribute('data-ref-context') || '';
  if (!raw || !sel.form || !sel.form.elements) return '';
  var paths;
  try { paths = JSON.parse(raw); } catch (e) { return ''; }
  if (!paths || typeof paths !== 'object' || Array.isArray(paths)) return '';
  var context = Object.create(null);
  Object.keys(paths).forEach(function (name) {
    var parts = String(paths[name] == null ? '' : paths[name]).split('.');
    var fieldName = parts[parts.length - 1];
    context[name] = obRefSourceValue(sel.form, fieldName) || '';
  });
  return JSON.stringify(context);
}


// BEGIN onebase-question-modal
/* ПоказатьВопрос (#1528, план 158 срез A): модал вопроса фазы 1. Ответ
   пользователя уходит событием Ответ с _question_answer — сервер кладёт его
   в переменную ВопросОтвет и вызывает обработчик Ответ того же элемента.
   Щелчок мимо обычного окна его не закрывает — раньше закрывал молча, без
   события Ответ. Кнопка варианта закрывает окно и отправляет Ответ.
   Это не блокирует прежнюю обработку Escape в managed.js: при фокусе на
   кнопке она может запустить закрытие формы без события Ответ.
   handlers (необязательно) — {onAnswer(variant), onDismiss()}: ответ уходит не
   событием Ответ элемента, а вызывающему (вопрос ПередПроведением). Только
   такому вызывающему щелчок мимо закрывает окно и зовёт onDismiss: там это
   «не проводить», безопасный выход, а не обход ответа. */
function obOpenQuestion(payload, elementName, handlers) {
  if (!payload || !payload.variants || !payload.variants.length) return;
  var old = document.getElementById('_question-modal');
  if (old) old.remove();
  var modal = document.createElement('div');
  modal.id = '_question-modal';
  modal.style.cssText = 'position:fixed;top:0;left:0;right:0;bottom:0;background:rgba(0,0,0,.4);z-index:9999;display:flex;align-items:center;justify-content:center';
  var box = document.createElement('div');
  // Многострочному полю (текст ошибки, примечание) узко в 460px: окно шире, а
  // поле занимает всю его ширину. На узком экране — не шире 94% окна.
  var hasMultiline = (payload.fields || []).some(function (f) { return f && f.editable && f.multiline; });
  box.style.cssText = 'background:#fff;border-radius:10px;padding:20px;width:' + (hasMultiline ? '640px' : '460px') + ';max-width:94vw;box-shadow:0 8px 32px rgba(0,0,0,.18)';
  if (payload.title) {
    var title = document.createElement('div');
    title.style.cssText = 'font-weight:600;font-size:15px;color:#1e293b;margin-bottom:8px';
    title.textContent = payload.title;
    box.appendChild(title);
  }
  var text = document.createElement('div');
  text.style.cssText = 'font-size:14px;color:#1e293b;white-space:pre-line;margin-bottom:16px';
  text.textContent = payload.text;
  box.appendChild(text);
  // Строки данных: итог операции (номер записанного документа, клиент, дата)
  // и, при необходимости, поле ввода. Значения редактируемых уезжают обратно в
  // обработчик Ответ вместе с нажатой кнопкой — переменной ДиалогПоля.
  var inputs = {};
  (payload.fields || []).forEach(function (field) {
    if (!field || !field.name) return;
    var line = document.createElement('div');
    line.style.cssText = 'margin-bottom:10px';
    if (field.label) {
      var label = document.createElement('div');
      label.style.cssText = 'font-size:12px;color:#64748b;margin-bottom:3px';
      // color — «важность: error» или «цветтекста», цвет уже проверен сервером.
      if (field.color) label.style.color = field.color;
      label.textContent = field.label;
      line.appendChild(label);
    }
    if (field.editable) {
      var input = document.createElement(field.multiline ? 'textarea' : 'input');
      // rows — «строк» из DSL (видимых строк), по умолчанию 4.
      if (field.multiline) input.rows = field.rows > 0 ? field.rows : 4; else input.type = 'text';
      input.value = field.value == null ? '' : String(field.value);
      input.style.cssText = 'width:100%;box-sizing:border-box;padding:8px 10px;border:1px solid #e2e8f0;border-radius:7px;font-size:14px;outline:none'
        + (field.multiline ? ';resize:vertical;font-family:inherit' : '');
      if (field.color) input.style.color = field.color;
      line.appendChild(input);
      inputs[field.name] = input;
    } else {
      var value = document.createElement('div');
      value.style.cssText = (field.strong
        ? 'font-size:15px;font-weight:650;color:#0f172a'
        : 'font-size:14px;color:#1e293b') + ';white-space:pre-line';
      value.textContent = field.value == null ? '' : String(field.value);
      if (field.color) value.style.color = field.color;
      line.appendChild(value);
    }
    box.appendChild(line);
  });
  if (payload.fields && payload.fields.length) {
    var gap = document.createElement('div');
    gap.style.cssText = 'height:8px';
    box.appendChild(gap);
  }
  var row = document.createElement('div');
  // Два-три варианта («Да / Нет / Отмена») — в ряд справа, как привычную пару
  // кнопок. Четыре и больше («укажите причину жалобы») — столбиком во всю
  // ширину: в ряд они не помещались и вылезали за окно.
  var manyVariants = payload.variants.length > 3;
  row.style.cssText = manyVariants
    ? 'display:flex;flex-direction:column;gap:6px;align-items:stretch;max-height:50vh;overflow-y:auto'
    : 'display:flex;flex-wrap:wrap;gap:8px;justify-content:flex-end';
  payload.variants.forEach(function (variant) {
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.textContent = variant;
    btn.style.cssText = 'padding:8px 16px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:14px;white-space:normal'
      + (manyVariants ? ';text-align:left;width:100%' : ';max-width:100%');
    btn.addEventListener('click', function () {
      modal.remove();
      var extra = { _question_answer: variant };
      var names = Object.keys(inputs);
      if (names.length) {
        var values = {};
        names.forEach(function (name) { values[name] = inputs[name].value; });
        extra._question_fields = JSON.stringify(values);
      }
      if (handlers && typeof handlers.onAnswer === 'function') { handlers.onAnswer(variant, extra); return; }
      if (typeof obFire === 'function') obFire(elementName, 'Ответ', extra);
    });
    row.appendChild(btn);
  });
  box.appendChild(row);
  modal.appendChild(box);
  // Закрыть мимо кнопок можно только вопрос с onDismiss (ПередПроведением).
  if (handlers && typeof handlers.onDismiss === 'function') {
    modal.addEventListener('click', function (ev) {
      if (ev.target !== modal) return;
      modal.remove();
      handlers.onDismiss();
    });
  }
  document.body.appendChild(modal);
}
window.obOpenQuestion = obOpenQuestion;
// END onebase-question-modal

/* Live refresh for managed-form choice_filter controls (plan 170/C).
   The server remains authoritative: the browser only snapshots declared
   source values and never reconstructs field/operator predicates. */
function obRefChoiceSnapshot(sel) {
  if (!sel) return null;
  var raw = sel.getAttribute('data-ref-choice-context') || '';
  if (!raw) return null;
  var ctx;
  try { ctx = JSON.parse(raw); } catch (e) { return null; }
  if (!ctx || !ctx.form_entity || !ctx.form || !ctx.element) return null;
  var values = {};
  var declared = ctx.sources || {};
  var form = sel.form || sel._obChoiceForm;
  var rowID = sel.getAttribute("data-ref-row-id");
  // Structural no_grid operations reindex names without dispatching change.
  // Read the live row index so pickers and pending-response fingerprints use
  // the current row immediately. Detached SlickGrid carriers keep their id.
  if (ctx.table_part && !sel._obChoiceRow) {
    var rowName = (sel.name || '').split('.');
    if (rowName.length === 4 && rowName[0] === 'tp' &&
        rowName[1] === ctx.table_part && /^[0-9]+$/.test(rowName[2])) {
      rowID = rowName[2];
    }
  }
  var paths = Object.keys(declared).sort();
  paths.forEach(function (path) {
    var name = declared[path];
    if (ctx.table_part && path.split(".")[0].toLowerCase() === ctx.table_part.toLowerCase()) {
      if (sel._obChoiceRow) { var key=Object.keys(sel._obChoiceRow).find(function(key){return key.toLowerCase()===String(name).toLowerCase();});
        values[path] = obChoiceRowValue(sel._obChoiceRow[key]); return; }
      name = "tp." + ctx.table_part + "." + rowID + "." + name;
    }
    values[path] = obRefSourceValue(form || document, name) || '';
  });
  var query = '&form_entity=' + encodeURIComponent(ctx.form_entity) +
    // Форма обработки (#1840): вид владельца — из серверного контекста.
    (ctx.form_kind ? '&form_kind=' + encodeURIComponent(ctx.form_kind) : '') +
    '&form=' + encodeURIComponent(ctx.form) +
    '&element=' + encodeURIComponent(ctx.element) +
    (ctx.table_part ? '&row_id=' + encodeURIComponent(rowID == null ? '' : rowID) : '') +
    '&sources=' + encodeURIComponent(JSON.stringify(values));
  if (sel.value) query += '&selected_id=' + encodeURIComponent(sel.value);
  var ownerQuery = obRefFilterParam(sel);
  query += ownerQuery;
  var fingerprintParts = paths.map(function (path) { return [path, values[path]]; });
  return {
    query: query,
    fingerprint: JSON.stringify([ctx.form_entity, ctx.form_kind || '', ctx.form, ctx.element, rowID, fingerprintParts, ownerQuery]),
    selected: sel.value == null ? '' : String(sel.value)
  };
}

function obChoiceRowValue(value) {
  if (value && typeof value === 'object') return String(value.id || value.ID || '');
  return value == null ? '' : String(value);
}
window.obTPChoiceCarrier = function(context, row, rowID, form, field, entity, filter) {
  var carrier = document.createElement('select');
  carrier.setAttribute('data-ref-choice-context', context);
  carrier.setAttribute('data-ref-row-id', String(rowID));
  carrier.setAttribute('data-ref-entity', entity);
  if (filter) carrier.setAttribute('data-ref-filter', filter);
  carrier._obChoiceRow = row;
  carrier._obChoiceForm = form;
  // Detached selects have no option matching the UUID. The snapshot must read
  // the row's value rather than the DOM select's empty fallback.
  Object.defineProperty(carrier, 'value', {get: function(){return obChoiceRowValue(row[field]);}, configurable:true});
  return carrier;
};
window.obRefChoiceSnapshot = obRefChoiceSnapshot;
function obRefChoiceQuery(sel) {
  if (!sel || !sel.getAttribute || !sel.getAttribute('data-ref-choice-context')) return '';
  var snapshot = obRefChoiceSnapshot(sel);
  // A malformed opt-in context must fail closed at the endpoint, not silently
  // turn into the legacy unfiltered request.
  return snapshot ? snapshot.query : '&form_entity=';
}

function obChoiceSelectIsLive(sel) {
  if (!sel) return false;
  if (typeof sel.isConnected === 'boolean') return sel.isConnected;
  return !document.documentElement || !document.documentElement.contains || document.documentElement.contains(sel);
}

function obChoiceDispatchChange(sel) {
  try {
    sel.dispatchEvent(new Event('change', { bubbles: true }));
  } catch (e) {
    try {
      var ev = document.createEvent('Event');
      ev.initEvent('change', true, false);
      sel.dispatchEvent(ev);
    } catch (_) {}
  }
}

// Подпись пустого пункта списка — по ТЕКУЩЕЙ доступности поля, как у
// серверной отрисовки: доступно — «— выбрать —», только чтение — «—». Шаблон
// подписывает пункт по состоянию на момент отрисовки, поэтому у поля, которое
// открылось позже (readonly_when, доступность из события формы), оставалось
// «—», а у соседних сразу доступных — «— выбрать —».
function obEmptyOptionLabel(sel) {
  // Поле без списка (choice_dropdown: false) пустое значение показывает
  // пустым, как в 1С: выбирают кнопкой «…», подсказке в нём не место.
  if (sel && sel.getAttribute && sel.getAttribute('data-ref-choice-dropdown') === 'false') return '';
  return sel && sel.disabled ? '—' : '— выбрать —';
}
window.obEmptyOptionLabel = obEmptyOptionLabel;

function obSyncEmptyOption(sel) {
  if (!sel || sel.tagName !== 'SELECT' || !sel.options || !sel.options.length) return;
  var first = sel.options[0];
  if (first.value !== '') return;
  var label = obEmptyOptionLabel(sel);
  if (first.textContent !== label) first.textContent = label;
}
window.obSyncEmptyOption = obSyncEmptyOption;

function obChoiceApplyResponse(sel, data, selectedAtRequest) {
  var rows = data && Array.isArray(data.items) ? data.items : [];
  var selectedAllowed = null;
  if (selectedAtRequest) {
    if (!data || typeof data.selected_allowed !== 'boolean') {
      throw new Error('choice_filter response has no selected_allowed');
    }
    selectedAllowed = data.selected_allowed;
  }

  // Подпись пустого пункта — по доступности поля сейчас, а не прежняя: та
  // могла остаться «—» от отрисовки запертого поля.
  var blankLabel = obEmptyOptionLabel(sel);
  var selectedLabel = selectedAtRequest;
  for (var i = 0; i < sel.options.length; i++) {
    var current = sel.options[i];
    if (String(current.value) === selectedAtRequest) selectedLabel = current.textContent || selectedAtRequest;
  }
  while (sel.options.length) sel.remove(0);
  var blank = document.createElement('option');
  blank.value = '';
  blank.textContent = blankLabel;
  sel.appendChild(blank);

  var selectedPresent = false;
  var collapsed = sel.getAttribute('data-ref-choice-dropdown') === 'false';
  rows.forEach(function (row) {
    var id = row && row.id != null ? String(row.id) : '';
    if (!id) return;
    if (collapsed && (id !== selectedAtRequest || selectedAllowed === false)) return;
    var opt = document.createElement('option');
    opt.value = id;
    opt.textContent = String((row && row._label) || id);
    if (row && row['\u0000ref_style']) opt.setAttribute('style', row['\u0000ref_style']);
    if (id === selectedAtRequest) selectedPresent = true;
    sel.appendChild(opt);
  });
  if (selectedAtRequest && selectedAllowed === true && !selectedPresent) {
    // The exact server-side EXISTS is independent of the first page. Keep the
    // current value even when its row is not present in items.
    var selected = document.createElement('option');
    selected.value = selectedAtRequest;
    selected.textContent = selectedLabel || selectedAtRequest;
    sel.appendChild(selected);
  }

  var cleared = !!selectedAtRequest && selectedAllowed === false;
  sel.value = cleared ? '' : selectedAtRequest;
  sel.removeAttribute('data-ob-choice-error');
  sel.removeAttribute('data-ob-choice-loading');
  sel.removeAttribute('aria-busy');
  if (cleared) obChoiceDispatchChange(sel);
}

function obChoiceRefreshState(sel) {
  if (!sel._obChoiceRefreshState) {
    sel._obChoiceRefreshState = {
      seq: 0,
      appliedFingerprint: '',
      pendingFingerprint: '',
      pendingSelected: '',
      controller: null,
      promise: null
    };
  }
  return sel._obChoiceRefreshState;
}

function obRefreshChoiceSelect(sel, force) {
  if (!sel || !sel.getAttribute || !sel.getAttribute('data-ref-choice-context') || !window.fetch) {
    return Promise.resolve();
  }
  var snapshot = obRefChoiceSnapshot(sel);
  if (!snapshot) return Promise.resolve();
  var state = obChoiceRefreshState(sel);

  if (state.pendingFingerprint &&
      (state.pendingFingerprint !== snapshot.fingerprint || state.pendingSelected !== snapshot.selected || force)) {
    if (state.controller) state.controller.abort();
    state.seq++;
    state.pendingFingerprint = '';
    state.pendingSelected = '';
    state.controller = null;
    state.promise = null;
  }
  if (!force && state.appliedFingerprint === snapshot.fingerprint) return Promise.resolve();
  if (!force && state.pendingFingerprint === snapshot.fingerprint && state.pendingSelected === snapshot.selected) {
    return state.promise || Promise.resolve();
  }

  var seq = ++state.seq;
  var controller = window.AbortController ? new window.AbortController() : null;
  state.controller = controller;
  state.pendingFingerprint = snapshot.fingerprint;
  state.pendingSelected = snapshot.selected;
  sel.setAttribute('data-ob-choice-loading', '1');
  sel.setAttribute('aria-busy', 'true');
  sel.removeAttribute('data-ob-choice-error');

  var refEntity = sel.getAttribute('data-ref-entity') || '';
  var url = '/ui/_ref-options/' + encodeURIComponent(refEntity) + '?limit=50&q=' + snapshot.query;
  var options = { credentials: 'same-origin', headers: { 'Accept': 'application/json' } };
  if (controller) options.signal = controller.signal;
  state.promise = window.fetch(url, options)
    .then(function (resp) {
      if (!resp.ok) throw new Error('HTTP ' + resp.status);
      return resp.json();
    })
    .then(function (data) {
      if (seq !== state.seq || !obChoiceSelectIsLive(sel)) return;
      var current = obRefChoiceSnapshot(sel);
      if (!current || current.fingerprint !== snapshot.fingerprint || current.selected !== snapshot.selected) {
        state.pendingFingerprint = '';
        state.pendingSelected = '';
        state.controller = null;
        state.promise = null;
        return obRefreshChoiceSelect(sel, false);
      }
      state.appliedFingerprint = snapshot.fingerprint;
      state.pendingFingerprint = '';
      state.pendingSelected = '';
      state.controller = null;
      state.promise = null;
      obChoiceApplyResponse(sel, data, snapshot.selected);
    })
    .catch(function (err) {
      if (seq !== state.seq) return;
      state.pendingFingerprint = '';
      state.pendingSelected = '';
      state.controller = null;
      state.promise = null;
      var current = obRefChoiceSnapshot(sel);
      if (!current || current.fingerprint !== snapshot.fingerprint) {
        return obRefreshChoiceSelect(sel, false);
      }
      if (err && err.name === 'AbortError') return;
      // Fail closed: keep the previously rendered options and current value.
      // The red state is visible, while no local full-list fallback is used.
      sel.removeAttribute('data-ob-choice-loading');
      sel.removeAttribute('aria-busy');
      sel.setAttribute('data-ob-choice-error', '1');
    });

  var picker = document.getElementById('_ref-picker-modal');
  if (picker && window._rpTarget === sel && typeof picker._obChoiceReload === 'function') {
    picker._obChoiceReload();
  }
  return state.promise;
}

window.obRefreshChoiceFilters = function () {
  if (!document.querySelectorAll) return Promise.resolve([]);
  var selects = document.querySelectorAll('select[data-ref-choice-context]');
  var pending = [];
  for (var i = 0; i < selects.length; i++) pending.push(obRefreshChoiceSelect(selects[i], false));
  if(window.obRefreshTPChoiceFilters)pending.push(window.obRefreshTPChoiceFilters());
  return Promise.all(pending);
};

function obAttachTPChoiceContexts(scope) {
  if (!scope || !scope.querySelectorAll) return;
  var bodies = scope.querySelectorAll('tbody[data-tp-choice]');
  for (var i=0; i<bodies.length; i++) {
    var contexts; try { contexts=JSON.parse(bodies[i].getAttribute('data-tp-choice') || '{}') || {}; } catch(e) {continue;}
    var controls=bodies[i].querySelectorAll('select[name]');
    for(var j=0;j<controls.length;j++) {
      var parts=controls[j].name.split('.'), context=contexts[parts[3]];
      if(!context)continue;
      controls[j].setAttribute('data-ref-choice-context',context);
      controls[j].setAttribute('data-ref-row-id',parts[2]);
    }
  }
}
window.obAttachTPChoiceContexts=obAttachTPChoiceContexts;
function obInitChoiceFilterRefresh() {
  if (!document.querySelectorAll) return;
  var selects = document.querySelectorAll('select[data-ref-choice-context]');
  for (var i = 0; i < selects.length; i++) {
    var snapshot = obRefChoiceSnapshot(selects[i]);
    if (snapshot) obChoiceRefreshState(selects[i]).appliedFingerprint = snapshot.fingerprint;
  }
  document.addEventListener('change', function () { obAttachTPChoiceContexts(document); window.obRefreshChoiceFilters(); });
}
obReady(obInitChoiceFilterRefresh);

// BEGIN onebase-ref-picker-claim
// obOpenRefPickerOnce — один щелчок открывает окно выбора один раз. Кнопку 🔍
// ловят несколько делегатов document: делегат списка и формы в ui.js и
// делегат управляемой формы в managed.js. Второй вызов openRefPicker закрывал
// только что открытое окно — его запрос отменялся (nginx 499, сервер писал
// 500), и тот же запрос уходил заново: двойная нагрузка на каждый щелчок.
// Отметка живёт на самом событии, поэтому следующий щелчок открывает окно как
// обычно. Берётся только тем делегатом, который нашёл поле: делегат списка
// видит у кнопки управляемой формы «closest», а не id, — заберёт он отметку
// первым, и окно не откроет никто.
function obOpenRefPickerOnce(e, selOrId) {
  var sel = (typeof selOrId === 'string') ? (selOrId ? document.getElementById(selOrId) : null) : selOrId;
  if (!sel) return;
  if (e) {
    if (e.__obRefPickerOpened) return;
    try { e.__obRefPickerOpened = true; } catch (_) {}
  }
  openRefPicker(sel);
}
window.obOpenRefPickerOnce = obOpenRefPickerOnce;
// END onebase-ref-picker-claim

function openRefPicker(selOrId) {
  var sel = (typeof selOrId === 'string') ? document.getElementById(selOrId) : selOrId;
  if (!sel) return;
  if (sel.disabled || sel.readOnly || sel.hasAttribute('readonly')) return;
  var refEntity = sel.getAttribute('data-ref-entity') || '';
  var pickerView = document.body && document.body.hasAttribute &&
    !document.body.hasAttribute('data-ob-legacy-entity-ui') ? 'tree' : '';
  var pickerHierarchical = false;
  var pickerBranches = Object.create(null);
  var pickerExpanded = Object.create(null);
  // Контекст подбора (choice_context вызывающей формы): «для чего выбираем».
  // Уезжает на сервер вместе с запросом строк — по нему конфигурация собирает
  // текст просмотра, который зависит не только от строки (памятка по
  // направлению у филиалов разная).
  var allowCreate = sel.getAttribute('data-ref-allow-create') === '1';
  var localOpts = [];
  for (var i = 0; i < sel.options.length; i++) {
    var o = sel.options[i];
    // A saved legacy value outside choice_filter stays visible in the field,
    // but must not become a candidate merely because it is an <option>.
    if (o.value && o.getAttribute('data-ob-choice-outside-filter') !== '1') {
      // choice_row_style: оформление строки переносится из <option> в подбор.
      localOpts.push({ id: o.value, label: o.text, style: o.getAttribute('style') || '', bg: o.getAttribute('data-ob-bg') || (o.style ? o.style.background || '' : '') });
    }
  }
  var old = document.getElementById('_ref-picker-modal');
  if (old) {
    if (typeof old._obClose === 'function') old._obClose();
    else old.remove();
  }
  var modal = document.createElement('div');
  modal.id = '_ref-picker-modal';
  // Ширина зависит от preview в первом ответе. До него скрываем именно этот
  // диалог, а не независимый openItemPicker; rpReveal покажет его после layout.
  modal.style.cssText = 'position:fixed;top:0;left:0;right:0;bottom:0;background:rgba(0,0,0,.4);z-index:9999;display:flex;align-items:center;justify-content:center;visibility:hidden';
  var inner = '<div id="_rp-card" style="background:#fff;border-radius:10px;padding:20px;width:480px;max-width:95vw;max-height:80vh;display:flex;flex-direction:column;box-shadow:0 8px 32px rgba(0,0,0,.18)">';
  inner += '<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px"><div style="font-weight:600;font-size:15px;color:#1e293b">Выбор из списка</div>';
  if (allowCreate && refEntity) {
    inner += '<button type="button" id="_rp-create" style="padding:5px 12px;border:1px solid #16a34a;border-radius:6px;background:#f0fdf4;cursor:pointer;font-size:12px;font-weight:600;color:#16a34a" title="Создать новый">+ Создать</button>';
  }
  inner += '</div>';
  if (pickerView) {
    inner += '<div id="_rp-views" role="group" aria-label="Вид справочника" style="display:flex;gap:6px;margin-bottom:8px">' +
      '<button class="btn btn-sm" type="button" id="_rp-tree" disabled>Иерархический вид</button>' +
      '<button class="btn btn-sm" type="button" id="_rp-flat" aria-pressed="true">Список</button></div>';
  }
  inner += '<input id="_rp-search" type="text" placeholder="Поиск..." autocomplete="off" style="padding:8px 12px;border:1px solid #e2e8f0;border-radius:7px;font-size:14px;margin-bottom:10px;outline:none">';
  // Список и область просмотра — РЯДОМ, и высота у обоих не зависит от того,
  // есть ли у строки текст. Просмотр под списком не годился дважды: длинный
  // список уводил его за нижний край, а появление и исчезновение текста при
  // переводе курсора меняло высоту диалога — он прыгал под мышью.
  inner += '<div id="_rp-body" style="display:flex;gap:12px;align-items:stretch;flex:1;min-height:0">';
  inner += '<div id="_rp-list" style="overflow-y:auto;flex:1 1 auto;min-width:0;border:1px solid #e2e8f0;border-radius:7px"></div>';
  // Колонки просмотра нет вовсе, пока сущность не объявила choice_preview:
  // подбор по остальным справочникам остаётся ровно таким, каким был.
  inner += '<div id="_rp-preview" style="display:none;flex:0 0 340px;padding:12px 14px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;font-size:13px;line-height:1.5;color:#334155;white-space:pre-wrap;overflow-y:auto"></div>';
  inner += '</div>';
  inner += '<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:12px"><div id="_rp-status" style="font-size:12px;color:#94a3b8"></div><button type="button" id="_rp-cancel" style="padding:6px 18px;border:1px solid #e2e8f0;border-radius:7px;background:#f8fafc;cursor:pointer;font-size:13px">Отмена</button></div>';
  inner += '</div>';
  modal.innerHTML = inner;
  document.body.appendChild(modal);
  var list = document.getElementById('_rp-list');
  var status = document.getElementById('_rp-status');
  var treeButton = pickerView && document.getElementById('_rp-tree');
  var flatButton = pickerView && document.getElementById('_rp-flat');
  function paintPickerView() {
    if (!treeButton) return;
    treeButton.disabled = !pickerHierarchical;
    treeButton.setAttribute('aria-pressed', String(pickerHierarchical && pickerView === 'tree'));
    flatButton.setAttribute('aria-pressed', String(!pickerHierarchical || pickerView === 'list'));
    treeButton.classList.toggle('btn-primary', pickerHierarchical && pickerView === 'tree');
    flatButton.classList.toggle('btn-primary', !pickerHierarchical || pickerView === 'list');
  }
  function pickerTreeRows(parent, depth, rows) {
    var branch = pickerBranches[parent];
    if (!branch) return;
    branch.rows.forEach(function (row) {
      rows.push(Object.assign({ depth: depth }, row));
      if (row.folder && pickerExpanded[row.id]) pickerTreeRows(row.id, depth + 1, rows);
    });
    if (branch.total > branch.rows.length) rows.push({ more: true, parent: parent, depth: depth });
  }
  function renderPickerTree(keepId) {
    var rows = [];
    pickerTreeRows('', 0, rows);
    renderItems(rows, keepId);
  }
  function togglePickerFolder(item) {
    var id = item.getAttribute('data-id');
    if (!id) return;
    pickerExpanded[id] = !pickerExpanded[id];
    renderPickerTree(id);
    if (pickerExpanded[id] && !pickerBranches[id]) loadServer('', id);
    search.focus();
  }
  // rpReveal — показать диалог. Зовётся с первым отрисованным списком, а если
  // сервер молчит — по таймауту: невидимый диалог хуже прыгающего.
  var rpRevealed = false;
  function rpReveal() {
    if (rpRevealed) return;
    rpRevealed = true;
    modal.style.visibility = 'visible';
  }
  setTimeout(rpReveal, 400);
  // rpActive — подсвеченная строка списка. Форма выбора обязана работать с
  // клавиатуры целиком: ищем в поле, ↑/↓ ведут по найденному, Enter выбирает.
  // Раньше выбрать пункт можно было только мышью.
  var rpActive = -1;
  function rpItems() { return list ? list.querySelectorAll('._rp-item') : []; }
  function rpActiveId() {
    var items = rpItems();
    return (rpActive >= 0 && items[rpActive]) ? items[rpActive].getAttribute('data-id') : '';
  }
  // rpPreviewField — имя реквизита области просмотра; приезжает вместе со
  // строками (choice_preview сущности). Пусто — области просмотра нет.
  var rpPreviewField = '';
  // Preview всегда обычный текст, даже для реквизита richtext.
  function rpApplyPreviewLayout() {
    var box = document.getElementById('_rp-preview');
    var card = document.getElementById('_rp-card');
    var body = document.getElementById('_rp-body');
    if (!box || !card) return;
    var on = !!rpPreviewField;
    box.style.display = on ? 'block' : 'none';
    // Диалог со списком — 480px и высота по содержимому, как был всегда. Диалог
    // со списком И просмотром — шире и с фиксированной высотой: иначе текст под
    // курсором тянул бы окно то вверх, то вниз. Справочник без choice_preview
    // этой геометрии не видит вовсе.
    card.style.width = on ? '900px' : '480px';
    if (body && on) {
      // Высота фиксированная, но карточка обязана уместиться в экран:
      // flex-shrink оставлен, поэтому на низком окне тело сжимается вместе с
      // карточкой. Дрожания от этого нет — высота зависит от размера окна, а не
      // от того, на какой строке стоит курсор.
      body.style.flex = '1 1 auto';
      body.style.height = '52vh';
      body.style.minHeight = '180px';
    }
  }
  function rpPaintPreview() {
    var box = document.getElementById('_rp-preview');
    if (!box || !rpPreviewField) return;
    var items = rpItems();
    var text = (rpActive >= 0 && items[rpActive]) ? (items[rpActive].getAttribute('data-preview') || '') : '';
    // Пустой текст — прочерк, а не исчезающая колонка: строка без пояснения не
    // должна ни двигать вёрстку, ни оставлять на экране чужой текст.
    box.textContent = text || '—';
    // Сохраняем переносы строк и пробелы обычного текста.
    box.style.whiteSpace = 'pre-wrap';
    box.style.color = text ? '#334155' : '#cbd5e1';
  }
  var rpGroupColors = ['#e8eef8', '#e9f2ec', '#f4eee4'];
  function rpPaint() {
    var items = rpItems();
    // У активной строки свой фон, у остальных сохраняется оформление справочника.
    for (var i = 0; i < items.length; i++) {
      var item = items[i];
      var background = item.getAttribute('data-ob-bg') || item.getAttribute('data-rp-group-bg') || '';
      item.style.background = i === rpActive ? '#eef2ff' : background;
    }
    if (rpActive >= 0 && items[rpActive] && items[rpActive].scrollIntoView) {
      items[rpActive].scrollIntoView({ block: 'nearest' });
    }
    rpPaintPreview();
  }
  // keepId — не сбрасывать подсветку на первую строку, когда список
  // перестраивается ответом серверного поиска, а не действием пользователя.
  function renderItems(opts, keepId) {
    if (!list) return;
    list.innerHTML = '';
    rpActive = -1;
    if (!opts || opts.length === 0) {
      var empty = document.createElement('div');
      empty.style.cssText = 'padding:16px;color:#94a3b8;font-size:13px;text-align:center';
      empty.textContent = 'Список пуст';
      list.appendChild(empty);
      return;
    }
    for (var i = 0, rowIndex = 0; i < opts.length; i++) {
      if (opts[i].more) {
        var more = document.createElement('button');
        more.type = 'button';
        more.className = 'btn btn-sm';
        more.textContent = 'Ещё';
        more.style.margin = '5px 8px 5px ' + (8 + 16 * opts[i].depth) + 'px';
        more.setAttribute('data-rp-more', opts[i].parent);
        list.appendChild(more);
        continue;
      }
      var item = document.createElement('div');
      var groupStyle = pickerHierarchical && pickerView === 'tree' && opts[i].folder;
      item.className = '_rp-item';
      item.setAttribute('data-id', opts[i].id);
      item.setAttribute('data-label', opts[i].label);
      if (opts[i].style) item.setAttribute('data-ob-style', opts[i].style);
      if (opts[i].preview) item.setAttribute('data-preview', opts[i].preview);
      item.style.cssText = 'padding:9px 14px;cursor:pointer;border-bottom:1px solid #f1f5f9;font-size:14px;color:#1e293b' + (opts[i].style ? ';' + opts[i].style : '');
      if (opts[i].bg) item.setAttribute('data-ob-bg', opts[i].bg);
      if (groupStyle) {
        var groupDepth = opts[i].depth != null ? opts[i].depth : (opts[i].path || []).length;
        item.setAttribute('data-rp-group-bg', rpGroupColors[groupDepth % rpGroupColors.length]);
        item.style.fontWeight = '600';
      }
      // choice_row_style disabled: строка видна (архивная реклама), но не выбирается.
      if (opts[i].disabled) { item.setAttribute('data-ob-ref-disabled', '1'); item.style.cursor = 'not-allowed'; item.style.opacity = '0.7'; }
      item.textContent = opts[i].label;
      if (opts[i].depth != null) {
        item.style.paddingInlineStart = (10 + 16 * opts[i].depth) + 'px';
        if (opts[i].folder) {
          item.setAttribute('data-rp-folder', '1');
          if (!opts[i].pick) item.setAttribute('data-rp-browse-only', '1');
          var disclosure = document.createElement('button');
          disclosure.type = 'button';
          disclosure.tabIndex = -1;
          disclosure.setAttribute('data-rp-disclosure', '');
          disclosure.setAttribute('aria-expanded', String(!!pickerExpanded[opts[i].id]));
          disclosure.setAttribute('aria-label', (pickerExpanded[opts[i].id] ? 'Свернуть ' : 'Раскрыть ') + opts[i].label);
          disclosure.style.cssText = 'background:none;border:0;margin-right:6px;padding:0 3px;color:#475569;cursor:pointer';
          disclosure.textContent = pickerExpanded[opts[i].id] ? '▾' : '▸';
          item.prepend(disclosure);
        }
      }
      if (opts[i].path && opts[i].path.length) {
        var path = document.createElement('small');
        path.style.cssText = 'display:block;color:#64748b;margin-top:3px';
        path.textContent = opts[i].path.join(' › ');
        item.appendChild(path);
      }
      if (opts[i].pick === false && (!opts[i].folder || opts[i].depth == null)) item.setAttribute('data-ob-ref-disabled', '1');
      (function (idx) {
        item.addEventListener('mouseenter', function () { rpActive = idx; rpPaint(); });
      })(rowIndex++);
      list.appendChild(item);
    }
    rpActive = 0;
    if (keepId) {
      var visible = rpItems();
      for (var k = 0; k < visible.length; k++) {
        if (visible[k].getAttribute('data-id') === String(keepId)) { rpActive = k; break; }
      }
    }
    rpPaint();
  }
  function renderLocal(q) {
    q = (q || '').toLowerCase();
    var filtered = localOpts;
    if (q) {
      filtered = localOpts.filter(function (opt) {
        return String(opt.label || '').toLowerCase().indexOf(q) >= 0;
      });
    }
    renderItems(filtered);
    if (status) status.textContent = '';
    rpReveal();
  }
  function selectItem(item) {
    if (!window._rpTarget || item.getAttribute('data-ob-ref-disabled') === '1') return false;
    var id = item.getAttribute('data-id') || '';
    var label = item.getAttribute('data-label') || item.textContent || id;
    var opt = null;
    for (var i = 0; i < window._rpTarget.options.length; i++) {
      if (window._rpTarget.options[i].value === id) {
        opt = window._rpTarget.options[i];
        break;
      }
    }
    if (!opt && id) {
      opt = document.createElement('option');
      opt.value = id;
      window._rpTarget.appendChild(opt);
    }
    if (opt) {
      opt.textContent = label;
      // rpPaint меняет фон активной строки и добавляет геометрию диалога.
      // В поле переносим только исходное оформление серверного варианта.
      var css = item.getAttribute('data-ob-style') || '';
      var bg = item.getAttribute('data-ob-bg') || '';
      if (css) opt.setAttribute('style', css); else opt.removeAttribute('style');
      if (bg) opt.setAttribute('data-ob-bg', bg); else opt.removeAttribute('data-ob-bg');
    }
    window._rpTarget.value = id;
    try {
      window._rpTarget.dispatchEvent(new Event('change', { bubbles: true }));
    } catch (e) {}
    return true;
  }
  var pickerRequests = Object.create(null);
  var searchTimer = null;
  function cancelPickerRequests() {
    var pending = pickerRequests;
    pickerRequests = Object.create(null);
    Object.keys(pending).forEach(function (parent) {
      if (pending[parent].controller) pending[parent].controller.abort();
    });
  }
  function resetPickerResults() {
    cancelPickerRequests();
    pickerBranches = Object.create(null);
    pickerExpanded = Object.create(null);
    if (!pickerView) return;
    list.innerHTML = '';
    rpActive = -1;
    rpPaintPreview();
    if (status) status.textContent = 'Загрузка...';
  }
  function loadServer(q, parent, offset) {
    parent = parent || '';
    offset = offset || 0;
    if (!refEntity || refEntity === '_users' || !window.fetch) {
      renderLocal(q);
      return;
    }
    var previous = pickerRequests[parent];
    if (previous && previous.controller) previous.controller.abort();
    var request = { controller: window.AbortController ? new window.AbortController() : null };
    pickerRequests[parent] = request;
    if (status) status.textContent = 'Загрузка...';
    var choiceSnapshot = obRefChoiceSnapshot(sel);
    var choiceQuery = choiceSnapshot ? choiceSnapshot.query : obRefChoiceQuery(sel);
    var choiceFingerprint = choiceSnapshot ? choiceSnapshot.fingerprint : '';
    var choiceSelected = sel.value == null ? '' : String(sel.value);
    var filterParam = obRefFilterParam(sel);
    // План 168: у элемента с choice_context страница запрашивается POST-ом
    // /_ref-options/{entity}/page — значения незаписанной формы не попадают в
    // URL и access log, а allowlist контекста сервер восстанавливает сам.
    // Ответ 422 — «Пояснение недоступно»: выбор блокируется (fail-closed),
    // тихий откат к списку без просмотра запрещён.
    var refContextRaw = sel.getAttribute('data-ref-context') || '';
    var usePreviewPage = !!refContextRaw;
    var url = '/ui/_ref-options/' + encodeURIComponent(refEntity) + '?limit=50&q=' + encodeURIComponent(q || '') + choiceQuery;
    // Отбор подбора: владелец подчинённого справочника.
    if (!choiceSnapshot) url += filterParam;
    if (pickerView) {
      url += '&picker_view=' + pickerView + '&picker_parent=' + encodeURIComponent(parent);
      if (offset) url += '&offset=' + offset;
    }
    var fetchOptions = { credentials: 'same-origin', headers: { 'Accept': 'application/json' } };
    if (request.controller) fetchOptions.signal = request.controller.signal;
    if (usePreviewPage) {
      url = '/ui/_ref-options/' + encodeURIComponent(refEntity) + '/page';
      fetchOptions.method = 'POST';
      fetchOptions.headers['Content-Type'] = 'application/json';
      var sourceElement = sel.getAttribute('data-ref-element') || '';
      var sourceEntity = sel.getAttribute('data-ref-source-entity') || '';
      var contextValues = {};
      try {
        var bindings = JSON.parse(refContextRaw);
        Object.keys(bindings).forEach(function (name) {
          var parts = String(bindings[name]).split('.');
          contextValues[name] = obRefSourceValue(sel.form, parts[parts.length - 1]) || '';
        });
      } catch (e) {}
      var previewRequest = {
        q: q || '', limit: 50, offset: offset,
        source: { entity: sourceEntity, element: sourceElement },
        context: contextValues,
        filters: obRefFilterValues(sel) || {}
      };
      if (pickerView) {
        previewRequest.picker_view = pickerView;
        previewRequest.picker_parent = parent;
      }
      fetchOptions.body = JSON.stringify(previewRequest);
    }
    // Соседние ветви загружаются независимо. Ответ нужен, пока не вытеснен
    // запросом этой же ветви и пока живы диалог, поле и контекст выбора.
    // Проверка общая для успешного ответа и для 422 — иначе поздний отказ
    // старого запроса (тело дочитывается уже после нового ответа) стирал бы
    // свежий результат поиска.
    var responseIsCurrent = function () {
      if (pickerRequests[parent] !== request || !obChoiceSelectIsLive(sel) ||
          !obChoiceSelectIsLive(modal) || obRefFilterParam(sel) !== filterParam) return false;
      if (!choiceSnapshot) return true;
      var currentSnapshot = obRefChoiceSnapshot(sel);
      return !!currentSnapshot && currentSnapshot.fingerprint === choiceFingerprint &&
        (sel.value == null ? '' : String(sel.value)) === choiceSelected;
    };
    function clearUnavailablePage() {
      if (parent) {
        delete pickerExpanded[parent];
        delete pickerBranches[parent];
        renderPickerTree(parent);
      } else {
        pickerBranches = Object.create(null);
        pickerExpanded = Object.create(null);
        renderItems([], '');
      }
    }
    fetch(url, fetchOptions)
      .then(function (resp) {
        if (resp.status === 422) {
          return resp.json().catch(function () { return {}; }).then(function (d) {
            if (!responseIsCurrent()) throw new Error('choice-response-stale');
            if (!parent) rpPreviewField = '';
            rpReveal();
            clearUnavailablePage();
            // Сломана функция поиска (choice_search_proc): показываем её отказ,
            // а не результат подстроки — тихий откат скрыл бы ошибку.
            if (d && d.preview !== false && d.error) {
              if (status) status.textContent = String(d.error);
              throw new Error('choice-search-unavailable');
            }
            // Пояснение недоступно: блокируем выбор (fail-closed, инвариант 10).
            if (status) status.textContent = 'Пояснение недоступно: повторите запрос';
            throw new Error('preview-unavailable');
          });
        }
        if (!resp.ok) throw new Error('HTTP ' + resp.status);
        return resp.json();
      })
      .then(function (data) {
        if (!responseIsCurrent()) return;
        var tree = data && data.picker_tree;
        if (parent && !tree) throw new Error('choice-branch-unavailable');
        var keep = rpActiveId();
        var rows = (data && data.items) || [];
        rpPreviewField = (data && data.preview) || '';
        rpApplyPreviewLayout();
        pickerHierarchical = !!(data && data.picker_hierarchy);
        paintPickerView();
        var opts = rows.map(function (row) {
          var id = row && row.id != null ? String(row.id) : '';
          var preview = '';
          if (rpPreviewField && row && row[rpPreviewField] != null) preview = String(row[rpPreviewField]);
          var meta = tree && tree[id] || {};
          return { id: id, label: String((row && row._label) || id), preview: preview, style: (row && row['\u0000ref_style']) || '', bg: (row && row['\u0000ref_style_bg']) || '', disabled: !!(row && row['\u0000ref_disabled']), folder: !!meta.folder, pick: meta.pick, path: meta.path };
        }).filter(function (opt) { return opt.id !== ''; });
        var total = data && typeof data.total === 'number' ? data.total : opts.length;
        var shown = opts.length;
        if (tree && !String(q || '').trim()) {
          var items = offset && pickerBranches[parent] ? pickerBranches[parent].rows.concat(opts) : opts;
          items = items.filter(function (opt) { return opt.folder; }).concat(items.filter(function (opt) { return !opt.folder; }));
          pickerBranches[parent] = {rows: items, total: total};
          shown = items.length;
          renderPickerTree(keep);
        } else {
          pickerBranches = Object.create(null);
          pickerExpanded = Object.create(null);
          renderItems(opts, keep);
        }
        rpReveal();
        if (status) {
          status.textContent = total > shown ? 'Показано ' + shown + ' из ' + total : '';
        }
      })
      .catch(function (err) {
        if (!responseIsCurrent()) return;
        if (err && err.name === 'AbortError') return;
        if (err && (err.message === 'choice-search-unavailable' || err.message === 'choice-response-stale')) return;
        if (parent && !pickerBranches[parent]) clearUnavailablePage();
        // A form-scoped picker is server-authoritative. Falling back to an
        // untrusted or stale full list would bypass choice_filter; retain the
        // already rendered filtered options and surface the failure instead.
        if (sel.getAttribute('data-ref-choice-context') || pickerHierarchical && pickerView === 'tree') {
          if (status) status.textContent = 'Ошибка загрузки';
          return;
        }
        renderLocal(q);
      })
      .finally(function () {
        if (pickerRequests[parent] === request) delete pickerRequests[parent];
      });
  }
  window._rpTarget = sel;
  var search = document.getElementById('_rp-search');
  function closePicker() {
    clearTimeout(searchTimer);
    cancelPickerRequests();
    if (window._rpTarget === sel) window._rpTarget = null;
    modal.remove();
  }
  modal._obClose = closePicker;
  modal._obChoiceReload = function () {
    clearTimeout(searchTimer);
    resetPickerResults();
    loadServer(search.value);
  };
  function selectPickerView(view) {
    if (pickerView === view) return;
    pickerView = view;
    paintPickerView();
    modal._obChoiceReload();
    search.focus();
  }
  if (treeButton) {
    treeButton.addEventListener('click', function () { selectPickerView('tree'); });
    flatButton.addEventListener('click', function () { selectPickerView('list'); });
  }
  search.focus();
  search.addEventListener('input', function () {
    var q = this.value;
    clearTimeout(searchTimer);
    resetPickerResults();
    searchTimer = setTimeout(function () { loadServer(q); }, 180);
  });
  search.addEventListener('keydown', function (e) {
    var items = rpItems();
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (!items.length) return;
      var next = rpActive + (e.key === 'ArrowDown' ? 1 : -1);
      if (next < 0) next = items.length - 1;
      if (next >= items.length) next = 0;
      rpActive = next;
      rpPaint();
      return;
    }
    var item = items[rpActive];
    var folder = item && item.getAttribute('data-rp-folder') === '1';
    if (folder && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
      e.preventDefault();
      if (!!pickerExpanded[item.getAttribute('data-id')] !== (e.key === 'ArrowRight')) togglePickerFolder(item);
      return;
    }
    if (e.key === 'Enter') {
      e.preventDefault();
      if (folder && item.getAttribute('data-rp-browse-only') === '1') togglePickerFolder(item);
      else if (item && selectItem(items[rpActive])) closePicker();
      return;
    }
    // Esc закрываем здесь же: глобальный обработчик живёт в managed.js, а форма
    // выбора открывается и на автогенерируемых страницах, где его нет.
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closePicker(); }
  });
  renderItems(localOpts);
  loadServer('');
  document.getElementById('_rp-list').addEventListener('click', function (e) {
    var more = e.target.closest('[data-rp-more]');
    if (more && more.hasAttribute && more.hasAttribute('data-rp-more')) {
      var parent = more.getAttribute('data-rp-more');
      loadServer('', parent, pickerBranches[parent].rows.length);
      search.focus();
      return;
    }
    var item = e.target.closest('._rp-item');
    if (!item) return;
    if (item.getAttribute('data-rp-folder') === '1' &&
        (item.getAttribute('data-rp-browse-only') === '1' || e.target.closest('[data-rp-disclosure]'))) {
      togglePickerFolder(item);
    } else if (selectItem(item)) closePicker();
  });
  var createBtn = document.getElementById('_rp-create');
  if (createBtn) {
    createBtn.addEventListener('click', function () {
      closePicker();
      openRefCreate(sel, refEntity);
    });
  }
  document.getElementById('_rp-cancel').addEventListener('click', closePicker);
}

function openRefCurrent(selOrId) {
  var sel = (typeof selOrId === 'string') ? document.getElementById(selOrId) : selOrId;
  if (!sel) return;
  var refEntity = sel.getAttribute('data-ref-entity') || '';
  if (!refEntity || !sel.value) return;
  var refPage = sel.getAttribute('data-ref-page') || '';
  var refURL = refPage ? '/ui/page/' + encodeURIComponent(refPage) + '?ref=' + encodeURIComponent(sel.value)
    : '/ui/_ref-open/' + encodeURIComponent(refEntity) + '/' + encodeURIComponent(sel.value);
  try {
    if (window.__obEmbedded && window.parent && window.parent.obOpenTab) {
      window.parent.postMessage({ source: 'obOpenTab', url: refURL, title: refEntity }, '*');
      return;
    }
  } catch (e) {}
  window.open(refURL, '_blank');
}

function openRefCreate(targetSelect, refEntity) {
  if (!targetSelect || !refEntity) return;
  var old = document.getElementById('_ref-create-modal');
  // A repeated picker command must not destroy an already open managed iframe
  // without its close-intent. Keep the existing popup; its own Cancel/cross/Esc
  // paths own the asynchronous close handshake.
  if (old) return;
  var modal = document.createElement('div');
  modal.id = '_ref-create-modal';
  modal.style.cssText = 'position:fixed;top:0;left:0;right:0;bottom:0;background:rgba(0,0,0,.5);z-index:10000;display:flex;align-items:center;justify-content:center';
  var box = document.createElement('div');
  box.style.cssText = 'background:#fff;border-radius:10px;width:780px;max-width:95vw;height:78vh;max-height:680px;display:flex;flex-direction:column;box-shadow:0 12px 40px rgba(0,0,0,.22);overflow:hidden';
  var toolbar = document.createElement('div');
  toolbar.style.cssText = 'display:flex;align-items:center;justify-content:flex-end;gap:8px;padding:8px 10px;border-bottom:1px solid #e2e8f0;background:#f8fafc';
  var cancelBtn = document.createElement('button');
  cancelBtn.type = 'button';
  cancelBtn.setAttribute('data-ob-ref-create-cancel', '1');
  cancelBtn.textContent = 'Отмена';
  cancelBtn.style.cssText = 'padding:5px 10px;border:1px solid #cbd5e1;border-radius:6px;background:#fff;color:#475569;cursor:pointer';
  var closeBtn = document.createElement('button');
  closeBtn.type = 'button';
  closeBtn.setAttribute('aria-label', 'Закрыть');
  closeBtn.textContent = '×';
  closeBtn.style.cssText = 'padding:1px 9px;border:0;background:transparent;color:#64748b;cursor:pointer;font-size:24px;line-height:1';
  toolbar.appendChild(cancelBtn);
  toolbar.appendChild(closeBtn);
  var iframe = document.createElement('iframe');
  iframe.src = '/ui/_ref-create/' + encodeURIComponent(refEntity);
  iframe.style.cssText = 'flex:1;border:0;width:100%';
  box.appendChild(toolbar);
  box.appendChild(iframe);
  modal.appendChild(box);
  document.body.appendChild(modal);

  var frameDocument = null;
  function closeFailure() {
    if (window.alert) window.alert(window.obUIMessage
      ? window.obUIMessage('closeNotConfirmed', 'Форма не закрыта: сервер не подтвердил закрытие.')
      : 'Форма не закрыта: сервер не подтвердил закрытие.');
  }
  function popupFrameIsManaged() {
    try {
      var child = iframe.contentWindow;
      var doc = child && child.document;
      return !doc || doc.readyState === 'loading' ||
        typeof child.obRequestFormClose === 'function' ||
        !!(doc.getElementById && doc.getElementById('ob-managed-config'));
    } catch (_) {
      return true;
    }
  }
  function handler(ev) {
    if (ev.origin !== window.location.origin || ev.source !== iframe.contentWindow) return;
    var d = ev.data;
    if (!d || typeof d !== 'object') return;
    if (d.source === 'obRefCreate' && d.id) {
	  var managedCreate = popupFrameIsManaged();
	  // Any intent-bearing result belongs to one exact managed Document even
	  // if the iframe has since navigated to an error/autogenerated page.
	  // Legacy no-intent create is accepted only from a current non-managed page.
	  if (d.intentId || managedCreate) {
        var savedDecision = {
          allowed: d.allowed === true,
          intentId: d.intentId ? String(d.intentId) : '',
          error: d.error ? String(d.error) : ''
        };
        if (savedDecision.allowed && savedDecision.intentId && typeof window.obBindFrameCloseDecision === 'function') {
          savedDecision = window.obBindFrameCloseDecision(iframe, savedDecision, d.documentToken);
        }
        if (!savedDecision || !savedDecision.allowed || !savedDecision.intentId ||
            typeof window.obFinalizeFrameClose !== 'function' ||
            !window.obFinalizeFrameClose(iframe, savedDecision)) {
          closeFailure();
          return;
        }
      }
      var exists = false;
      for (var i = 0; i < targetSelect.options.length; i++) {
        if (targetSelect.options[i].value === d.id) {
          exists = true;
          break;
        }
      }
      if (!exists) {
        var o = document.createElement('option');
        o.value = d.id;
        o.textContent = d.label || d.id;
        targetSelect.appendChild(o);
      }
      targetSelect.value = d.id;
      try {
        targetSelect.dispatchEvent(new Event('change', { bubbles: true }));
      } catch (e) {}
      cleanup();
    } else if (d.source === 'obRefCancel') {
      if (!popupFrameIsManaged() && !d.intentId) {
        cleanup();
        return;
      }
      var decision = {
        allowed: d.allowed === true,
        intentId: d.intentId ? String(d.intentId) : '',
        error: d.error ? String(d.error) : ''
      };
      if (decision.allowed && decision.intentId && typeof window.obBindFrameCloseDecision === 'function') {
        decision = window.obBindFrameCloseDecision(iframe, decision, d.documentToken);
      }
      if (decision && decision.allowed && decision.intentId &&
          typeof window.obFinalizeFrameClose === 'function' &&
          window.obFinalizeFrameClose(iframe, decision)) {
        cleanup();
        return;
      }
      closeFailure();
    }
  }
  var popupClosePending = null;
  var popupAwaitingSaveResult = false;
  function requestPopupClose() {
    // save_and_select has committed ownership of this popup. Until its exact
    // obRefCreate result arrives, another Cancel/cross must not start discard
    // and remove the popup (and therefore lose the committed selection).
    if (popupAwaitingSaveResult) return Promise.resolve(false);
    if (popupClosePending) return popupClosePending;
    if (typeof window.obRequestFrameClose !== 'function') {
      closeFailure();
      return Promise.resolve(false);
    }
    cancelBtn.disabled = true;
    closeBtn.disabled = true;
    popupClosePending = Promise.resolve(window.obRequestFrameClose(iframe, 'popup_cancel')).then(function(decision){
      if (!decision || !decision.allowed) return false;
	  // A child Save-and-select may already own the shared single-flight
	  // promise. Its own adapter must publish obRefCreate; Cancel must not
	  // consume the same allowed intent and remove the popup first.
	  if (decision.mode === 'save_and_select' && decision.terminal !== true) {
	    popupAwaitingSaveResult = true;
	    return false;
	  }
      if (typeof window.obFinalizeFrameClose === 'function' && window.obFinalizeFrameClose(iframe, decision)) {
        cleanup();
        return true;
      }
      closeFailure();
      return false;
    }, function(){ return false; }).finally(function(){
      popupClosePending = null;
      cancelBtn.disabled = popupAwaitingSaveResult;
      closeBtn.disabled = popupAwaitingSaveResult;
    });
    return popupClosePending;
  }
  function closeOnEscape(ev) {
    if (ev.defaultPrevented || (ev.key !== 'Escape' && ev.keyCode !== 27)) return;
    var child = frameDocument && frameDocument.defaultView;
    if (child && child.obImageViewerIsOpen && child.obImageViewerIsOpen()) {
      child.obImageViewerClose();
      ev.preventDefault();
      ev.stopImmediatePropagation();
      return;
    }
    requestPopupClose();
    ev.preventDefault();
    ev.stopPropagation();
  }
  function bindFrameEscape() {
    var previousDocument = frameDocument;
    try {
      if (frameDocument) frameDocument.removeEventListener('keydown', closeOnEscape, true);
      frameDocument = iframe.contentDocument;
      if (frameDocument) frameDocument.addEventListener('keydown', closeOnEscape, true);
    } catch (e) { frameDocument = null; }
    // The save-and-select lock belongs to one exact iframe Document. If that
    // Document navigated before publishing obRefCreate, its stale result is
    // rejected by the bridge and must not leave Cancel/close disabled forever
    // for the newly loaded form.
    if (popupAwaitingSaveResult && previousDocument && frameDocument !== previousDocument) {
      popupAwaitingSaveResult = false;
      cancelBtn.disabled = false;
      closeBtn.disabled = false;
    }
  }
  function cleanup() {
    window.removeEventListener('message', handler);
    if (frameDocument) frameDocument.removeEventListener('keydown', closeOnEscape, true);
    modal.remove();
  }
  modal._obCleanup = cleanup;
  modal._obClose = requestPopupClose;
  cancelBtn.addEventListener('click', requestPopupClose);
  closeBtn.addEventListener('click', requestPopupClose);
  iframe.addEventListener('load', bindFrameEscape);
  window.addEventListener('message', handler);
}

// Модальные окна закрываются только явным действием: кнопкой («Отмена», «×»)
// или Esc — но НЕ кликом мимо окна.
//
// Клик по фону закрывал окно и терял введённые данные: браузер шлёт click
// общему предку mousedown и mouseup, поэтому «размашистое» выделение текста
// в поле ввода, где кнопку мыши отпустили уже за границей окна, приходило как
// клик по фону. Проверено в браузере: подбор с введёнными количествами
// закрывался и данные пропадали. Модальные диалоги 1С ведут себя так же —
// мимо окна не закрываются.
//
// Esc для managed-форм обрабатывает managed.js (в фазе перехвата, с отменой
// правки ячейки грида и подтверждением «данные не записаны»); здесь — тот же
// быстрый выход для автогенерируемых форм, которые грузят только ui.js.
// У окна создания есть собственный cleanup: простое modal.remove() оставило бы
// message-слушатель и позволило старому iframe изменить поле после закрытия.
(function () {
  if (window.__obModalEsc) return;
  window.__obModalEsc = true;
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape' && e.keyCode !== 27) return;
    var modal = document.getElementById('_ref-create-modal') || document.getElementById('_item-picker-modal') || document.getElementById('_ref-picker-modal');
    if (!modal) return;
    if (typeof modal._obClose === 'function') modal._obClose();
    else modal.remove();
    e.preventDefault();
    e.stopPropagation();
  });
})();

// onebaseDevice — тонкий мост браузер→локальный device-agent кассира.
// Сервер onebase к агенту не ходит (агент за NAT на машине кассира); ходит
// сам браузер кассира — он на той же машине, что и агент. Адрес и токен агента
// per-машина, поэтому живут в localStorage (см. «Настройки агента»).
window.onebaseDevice = {
  get base() {
    return (localStorage.getItem('obAgentURL') || 'http://127.0.0.1:8765').replace(/\/+$/, '');
  },
  get token() {
    return localStorage.getItem('obAgentToken') || '';
  },
  async call(path, body) {
    const r = await fetch(this.base + path, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Agent-Token': this.token }, body: JSON.stringify(body || {}) });
    let d = {};
    try {
      d = await r.json();
    } catch (e) {}
    if (!r.ok) throw new Error(d.error || ('HTTP ' + r.status));
    return d;
  },
  health() {
    return fetch(this.base + '/health').then(function (r) { return r.json(); });
  },
  printReceipt(driver, params, receipt) {
    return this.call('/print', { driver, params, receipt });
  },
  drawer(driver, params) {
    return this.call('/drawer', { driver, params });
  },
  display(driver, params, lines) {
    return this.call('/display', { driver, params, lines });
  },
  weight(driver, params) {
    return this.call('/weight', { driver, params });
  },
  pay(driver, params, amount) {
    return this.call('/pay', { driver, params, amount });
  },
  fiscal(driver, params, receipt) {
    return this.call('/fiscal', { driver, params, receipt });
  },
  // events — SSE-поток сканера ШК в форму. EventSource не шлёт заголовки,
  // поэтому токен и параметры устройства передаются строкой запроса.
  events(driver, params, onCode) {
    const q = new URLSearchParams(Object.assign({ driver: driver, token: this.token }, params || {}));
    const es = new EventSource(this.base + '/events?' + q.toString());
    es.onmessage = function (e) { onCode(e.data, es); };
    return es;
  }
};

/* План 74: real-time-шина уведомлений сервер->браузер.
   Любая страница слушает window-событие 'onebase:<имя>'. Событие
   "уведомление" со строкой показывается тостом без дополнительного кода. */
(function () {
  if (window.__obEventsInit) return;
  window.__obEventsInit = true;
  function afterPaint(fn) {
    var raf = window.requestAnimationFrame || function (cb) { return setTimeout(cb, 0); };
    raf(fn);
  }
  function emitOnebaseEvent(name, data, closeSource) {
    try {
      if (typeof window.CustomEvent === 'function') {
        var event = new CustomEvent(name, { detail: data });
        event.obCloseSource = closeSource || '';
        window.dispatchEvent(event);
        return;
      }
      var ev = document.createEvent('CustomEvent');
      ev.initCustomEvent(name, false, false, data);
      ev.obCloseSource = closeSource || '';
      window.dispatchEvent(ev);
    } catch (_) {}
  }
  // В режиме вкладок SSE принадлежит оболочке. Ретранслируем уже разобранное
  // JSON-событие во все её same-origin iframe, чтобы сохранить публичный
  // контракт window-событий onebase:<имя> для страниц и live-панелей.
  function forwardOnebaseEvent(msg) {
    var frames = document.querySelectorAll('.ob-tabbody iframe');
    for (var i = 0; i < frames.length; i++) {
      try {
        if (frames[i].contentWindow) {
          frames[i].contentWindow.postMessage({
            source: 'obRealtime',
            name: msg.name,
            data: msg.data
          }, window.location.origin);
        }
      } catch (_) {}
    }
  }
  if (window.__obEmbedded) {
    window.addEventListener('message', function (ev) {
      // Принимаем realtime-события только от своей same-origin оболочки.
      if (ev.source !== window.parent || ev.origin !== window.location.origin) return;
      var msg = ev.data;
      if (!msg || msg.source !== 'obRealtime' || typeof msg.name !== 'string' || !msg.name) return;
      emitOnebaseEvent('onebase:' + msg.name, msg.data);
    });
  }
  function toast(text) {
    var box = document.getElementById('ob-toasts');
    if (!box) {
      box = document.createElement('div');
      box.id = 'ob-toasts';
      box.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:9999;display:flex;flex-direction:column;gap:8px;max-width:360px';
      (document.body || document.documentElement).appendChild(box);
    }
    var el = document.createElement('div');
    el.style.cssText = 'background:#1f2937;color:#fff;padding:10px 14px;border-radius:8px;box-shadow:0 6px 16px rgba(0,0,0,.25);font-size:14px;line-height:1.35;opacity:0;transition:opacity .2s';
    el.textContent = text;
    box.appendChild(el);
    afterPaint(function () { el.style.opacity = '1'; });
    setTimeout(function () {
      el.style.opacity = '0';
      setTimeout(function () { el.remove(); }, 250);
    }, 6000);
  }
  /* План 75 (телефония/CTI): входящий звонок -> «скрин-поп» на любой странице.
     Конфигурация публикует ОтправитьУведомление(логин,"звонок.входящий",
     {номер,клиент,ссылка,id}); здесь рисуем тост с именем клиента и ссылкой на
     карточку. Слушатель безвреден вне телефонии: срабатывает только на это
     событие. DOM собираем textContent/href — без innerHTML (защита от XSS). */
  function callToast(d) {
    d = d || {};
    var box = document.getElementById('ob-toasts');
    if (!box) {
      box = document.createElement('div');
      box.id = 'ob-toasts';
      box.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:9999;display:flex;flex-direction:column;gap:8px;max-width:360px';
      (document.body || document.documentElement).appendChild(box);
    }
    var el = document.createElement('div');
    el.style.cssText = 'position:relative;background:#065f46;color:#fff;padding:12px 28px 12px 14px;border-radius:8px;box-shadow:0 6px 16px rgba(0,0,0,.3);font-size:14px;line-height:1.4';
    var head = document.createElement('div');
    head.style.cssText = 'font-weight:600;margin-bottom:4px';
    head.textContent = '📞 Входящий звонок';
    el.appendChild(head);
    var line = document.createElement('div');
    line.textContent = (d['номер'] || '') + (d['клиент'] ? (' — ' + d['клиент']) : '');
    el.appendChild(line);
    var url = d['ссылка'];
    if (typeof url === 'string' && url.charAt(0) === '/') {
      var a = document.createElement('a');
      a.href = url;
      a.textContent = 'Открыть карточку клиента';
      a.style.cssText = 'display:inline-block;margin-top:6px;color:#a7f3d0;text-decoration:underline';
      el.appendChild(a);
    }
    var x = document.createElement('button');
    x.textContent = '×';
    x.setAttribute('aria-label', 'Закрыть');
    x.style.cssText = 'position:absolute;top:4px;right:8px;background:none;border:none;color:#fff;font-size:18px;line-height:1;cursor:pointer';
    x.onclick = function () { el.remove(); };
    el.appendChild(x);
    box.appendChild(el);
    setTimeout(function () {
      if (el.parentNode) el.remove();
    }, 20000);
  }
  // Событие ретранслируется и во фреймы для пользовательских слушателей, но
  // встроенную всплывашку рисует только оболочка — иначе снова будут дубли.
  if (!window.__obEmbedded) {
    window.addEventListener('onebase:звонок.входящий', function (ev) { callToast(ev.detail); });
  }

  /* Ступень B (план 87): клиентские команды ui.*. Рисует/исполняет только
     оболочка (как callToast) — событие ретранслируется во фреймы, но всплывашку и
     открытие вкладки делает верхнее окно, иначе дубли. */
  // Адрес формы по ссылке команды ui.открытьФорму. Списку без id можно
  // передать «отбор» — Структура «Поле → значение» становится отбором списка
  // (f.<Поле>=…, как панель «Отбор»); отчёту — «параметры» (имена параметров
  // отчёта) и «сформировать» = Истина, чтобы отчёт сразу построился, как
  // СкомпоноватьРезультат в 1С. Ссылки приходят идентификатором.
  function formURL(link) {
    link = link || {};
    var kind = String(link['вид'] || link.kind || 'document').toLowerCase();
    var ent = link['сущность'] || link.entity || '';
    var id = link['id'] || link.id || '';
    if (!ent) return '';
    function pairs(obj, prefix) {
      var out = [];
      if (!obj || typeof obj !== 'object') return out;
      Object.keys(obj).forEach(function (k) {
        var v = obj[k];
        if (v === null || v === undefined) return;
        out.push(encodeURIComponent(prefix + k) + '=' + encodeURIComponent(String(v)));
      });
      return out;
    }
    if (kind === 'processor' || kind === 'report' || kind === 'page') {
      var path = '/ui/' + kind + '/' + encodeURIComponent(String(ent));
      if (kind !== 'report') return path;
      var q = pairs(link['параметры'] || link.params, '');
      var run = link['сформировать'] || link.run;
      if (run === true || run === 'true') q.push('__run=1');
      return q.length ? path + '?' + q.join('&') : path;
    }
    var base = '/ui/' + kind + '/' + encodeURIComponent(String(ent).toLowerCase());
    if (id) return base + '/' + encodeURIComponent(String(id));
    var f = pairs(link['отбор'] || link.filter, 'f.');
    return f.length ? base + '?' + f.join('&') : base;
  }
  function openFormTab(link) {
    var url = formURL(link);
    if (!url) return;
    var title = (link && (link['сущность'] || link.entity)) || '';
    try {
      // Вкладочная оболочка в этом окне.
      if (typeof window.obOpenTab === 'function') { window.obOpenTab(url, title); return; }
      // Мы во фрейме оболочки — просим родителя открыть вкладку.
      if (window.parent && window.parent !== window && typeof window.parent.obOpenTab === 'function') {
        window.parent.postMessage({ source: 'obOpenTab', url: url, title: title }, window.location.origin);
        return;
      }
    } catch (_) {}
    // Нет оболочки (например нативное GUI-окно): переходим в ТЕКУЩЕМ окне, а не
    // через window.open — иначе WebView2 откроет внешнее окно/браузер с базой.
    window.location.assign(url);
  }
  // Закрыть вкладку формы по той же ссылке {вид, сущность, id}, какой её
  // открывают. АДРЕС, А НЕ «АКТИВНАЯ ВКЛАДКА»: событие приходит в верхнее окно,
  // и какая вкладка активна в этот момент — вопрос порядка доставки (команда
  // «открой заявку, закрой звонок» закрыла бы только что открытую заявку).
  //
  // Для каждой совпавшей вкладки оболочка сначала запрашивает её lifecycle-
  // решение. Для несохранённых изменений перед ним остаётся обычное
  // подтверждение: серверная команда не доказывает, что независимый дубликат
  // формы уже записан.
  function closeFormTab(link, closeSource) {
    var url = formURL(link);
    if (!url) return;
    try {
      // Вкладочная оболочка в этом окне.
      if (typeof window.obCloseTabByURL === 'function') { window.obCloseTabByURL(url, 'programmatic', closeSource); return; }
      // Мы во фрейме оболочки — просим родителя закрыть вкладку с этим адресом.
      if (window.parent && window.parent !== window && typeof window.parent.obOpenTab === 'function') {
        window.parent.postMessage({ source: 'obCloseTab', url: url, closeSource: closeSource }, window.location.origin);
      }
    } catch (_) {}
    // Оболочки нет (нативное GUI-окно, отдельная вкладка браузера) — закрывать
    // нечего: window.close() для не открытого скриптом окна браузер игнорирует.
  }
  // Богатый тост (аналог ПоказатьОповещениеПользователя): заголовок/текст,
  // «важное» не исчезает само, клик по тосту со ссылкой открывает форму.
  function richToast(d) {
    d = d || {};
    var box = document.getElementById('ob-toasts');
    if (!box) {
      box = document.createElement('div');
      box.id = 'ob-toasts';
      box.style.cssText = 'position:fixed;right:16px;bottom:16px;z-index:9999;display:flex;flex-direction:column;gap:8px;max-width:360px';
      (document.body || document.documentElement).appendChild(box);
    }
    var important = String(d['важность'] || '') === 'важное';
    var link = d['ссылка'];
    var el = document.createElement('div');
    el.style.cssText = 'position:relative;background:' + (important ? '#7c2d12' : '#1f2937') + ';color:#fff;padding:12px 28px 12px 14px;border-radius:8px;box-shadow:0 6px 16px rgba(0,0,0,.3);font-size:14px;line-height:1.4' + (link ? ';cursor:pointer' : '');
    if (d['заголовок']) {
      var head = document.createElement('div');
      head.style.cssText = 'font-weight:600;margin-bottom:4px';
      head.textContent = d['заголовок'];
      el.appendChild(head);
    }
    if (d['текст']) {
      var body = document.createElement('div');
      body.textContent = d['текст'];
      el.appendChild(body);
    }
    if (link) { el.addEventListener('click', function () { openFormTab(link); }); }
    var x = document.createElement('button');
    x.textContent = '×';
    x.setAttribute('aria-label', 'Закрыть');
    x.style.cssText = 'position:absolute;top:4px;right:8px;background:none;border:none;color:#fff;font-size:18px;line-height:1;cursor:pointer';
    x.addEventListener('click', function (e) { e.stopPropagation(); el.remove(); });
    el.appendChild(x);
    box.appendChild(el);
    if (!important) {
      setTimeout(function () { if (el.parentNode) el.remove(); }, 8000);
    }
  }
  if (!window.__obEmbedded) {
    window.addEventListener('onebase:ui.оповещение', function (ev) { richToast(ev.detail); });
    window.addEventListener('onebase:ui.открытьФорму', function (ev) { openFormTab(ev.detail); });
    window.addEventListener('onebase:ui.закрытьФорму', function (ev) { closeFormTab(ev.detail, ev.obCloseSource); });
  }
  // BEGIN onebase-dev-system-handler (executed directly by the Node regression test)
  function obHandleDevSystem(msg, devEnabled, state, reload) {
    if (!devEnabled || !msg || !msg.system) return false;
    if (msg.system === 'dev-generation') {
      if (state.generation !== null && state.generation !== msg.data) reload();
      state.generation = msg.data;
      return true;
    }
    if (msg.system === 'dev-reload') {
      reload();
      return true;
    }
    return false;
  }
  // END onebase-dev-system-handler
  var sseOpened = false;
  var devState = { generation: null };
  function connect() {
    if (typeof EventSource === 'undefined') return;
    if (window.__obEvents) return;
    var es = new EventSource('/ui/events');
    window.__obEvents = es;
    es.onopen = function () {
      // План 87: служебные события данные.* не переигрываются из replay-окна.
      // После РЕконнекта (не первого open) просим живые списки перечитаться —
      // один актуальный GET безопаснее, чем догадка по устаревшему снимку прав.
      if (sseOpened) {
        emitOnebaseEvent('onebase:__oblive_refresh_all__', null);
        forwardOnebaseEvent({ name: '__oblive_refresh_all__', data: null });
      }
      sseOpened = true;
    };
    es.onmessage = function (ev) {
      var msg;
      try {
        msg = JSON.parse(ev.data);
      } catch (e) {
        return;
      }
      if (!msg) return;
      // Only the server can create a system envelope, and the rendered page
      // must independently opt in to dev behavior. A DSL notification with a
      // look-alike name remains an ordinary onebase:<name> event.
      var devEnabled = !!(document.body && document.body.getAttribute('data-ob-dev') === '1');
      if (obHandleDevSystem(msg, devEnabled, devState, function () { location.reload(); })) return;
      if (!msg.name) return;
      emitOnebaseEvent('onebase:' + msg.name, msg.data, msg.closeSource);
      forwardOnebaseEvent(msg);
      if (msg.name === 'уведомление' || msg.name === 'notify') {
        toast(typeof msg.data === 'string' ? msg.data : JSON.stringify(msg.data));
      }
    };
    es.onerror = function () {};
  }
  // Вкладочная оболочка (issue #322/#323): единственный SSE-поток /ui/events
  // держит верхнее окно оболочки. Во фрейме не подключаемся — иначе N вкладок =
  // N постоянных соединений (упор в лимит браузера ~6/хост) и дубли тостов
  // (Hub.Publish доставляет каждому подписчику). Произвольные onebase:<имя>
  // события оболочка ретранслирует во фреймы через проверенный postMessage.
  if (!window.__obEmbedded) {
    // Back/forward cache can retain the previous document and its EventSource.
    // Release the HTTP connection before navigation: six retained streams can
    // otherwise block the next page on HTTP/1.1. A restored document reconnects
    // and uses the existing reconnect refresh path to catch up on live data.
    window.addEventListener('pagehide', function () {
      if (window.__obEvents) window.__obEvents.close();
      window.__obEvents = null;
    });
    window.addEventListener('pageshow', function (ev) {
      if (ev.persisted) connect();
    });
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', connect);
    else connect();
  }
})();

// BEGIN onebase-live-list
/* План 87, ступень A — «Живой список». Контейнер списка помечается
   data-ob-refresh-on="имя1 имя2" (+ data-ob-live="ключ" для сопоставления при
   перечитывании). Универсальный слушатель ловит window-событие onebase:<имя>,
   помечает подписанные контейнеры dirty и перечитывает тем же GET (как F5), но с
   debounce и только в видимой вкладке. Ни одного НОВОГО обязательного запроса:
   перечитывание — тот же GET, что делает пользователь по F5, реже и лишь когда
   видно. Событие __oblive_refresh_all__ (SSE reconnect) помечает dirty все. */
(function () {
  if (window.__obLiveListInit) return;
  window.__obLiveListInit = true;
  var DEBOUNCE = 700;
  var timers = {}; // key -> timeout id
  var dirty = {};  // key -> true, ждёт видимости вкладки

  function liveContainers() { return document.querySelectorAll('[data-ob-refresh-on]'); }
  function keyOf(el, idx) { return el.getAttribute('data-ob-live') || ('__idx' + idx); }
  function eventsOf(el) {
    return (el.getAttribute('data-ob-refresh-on') || '').split(/\s+/).filter(Boolean);
  }
  function findByKey(root, key) {
    // data-ob-live есть у всех списков (и статичных) — так императивный
    // ui.обновитьСписок находит контейнер, даже если он не подписан декларативно.
    var all = root.querySelectorAll('[data-ob-live]');
    for (var i = 0; i < all.length; i++) {
      if (keyOf(all[i], i) === key) return all[i];
    }
    return null;
  }

  function doRefresh(el, key) {
    // Карточка виджета (план 182B) перечитывается своим partial-endpoint'ом
    // через контроллер карточки: debounce/склейка/hidden-tab здесь, свежие
    // данные и нетронутые фильтры — там. Атрибуты контейнера не меняются.
    if (el.hasAttribute && el.hasAttribute('data-ob-widget-card')) {
      if (window.obRefreshWidgetCard) window.obRefreshWidgetCard(el);
      return;
    }
    var src = el.getAttribute('data-ob-refresh-src') || window.location.href;
    fetch(src, { credentials: 'same-origin', headers: { 'X-Requested-With': 'obLiveList' } })
      .then(function (r) { return r.ok ? r.text() : Promise.reject(r.status); })
      .then(function (html) {
        var doc = new DOMParser().parseFromString(html, 'text/html');
        var cur = findByKey(document, key);
        var fresh = findByKey(doc, key);
        if (!cur || !fresh) return;
        var sc = cur.scrollTop;
        // Строки заменяются целиком, поэтому выбранная строка отцепляется от
        // документа. Запоминаем запись до замены и возвращаем выделение на неё
        // после — иначе автообновление молча съедало бы выбор пользователя.
        // Трогаем выделение, только если оно жило в ЭТОМ списке: на странице
        // может быть несколько живых списков, чужой выбор не наше дело.
        obReplaceLiveListContents(cur, fresh); // содержимое; атрибуты контейнера сохраняются
        try { cur.scrollTop = sc; } catch (_) {}
      })
      .catch(function () {}); // офлайн/редирект логина — тихо, F5 пользователя выручит
  }

  // Помечаем контейнер dirty и планируем перечитывание (или откладываем до
  // видимости вкладки). Склейка пачки событий в один GET допустима: семантика —
  // «показать актуальное состояние», от объединения не страдает.
  function schedule(key) {
    if (document.visibilityState === 'hidden') { dirty[key] = true; return; }
    if (timers[key]) clearTimeout(timers[key]);
    timers[key] = setTimeout(function () {
      timers[key] = null;
      var el = findByKey(document, key);
      if (el) doRefresh(el, key);
    }, DEBOUNCE);
  }

  function markAll() {
    var cs = liveContainers();
    for (var i = 0; i < cs.length; i++) schedule(keyOf(cs[i], i));
  }

  // Обработчик конкретного события: помечает те контейнеры, что на него подписаны.
  function onNamed(name) {
    var cs = liveContainers();
    for (var i = 0; i < cs.length; i++) {
      if (eventsOf(cs[i]).indexOf(name) >= 0) schedule(keyOf(cs[i], i));
    }
  }

  // Собираем уникальные имена событий со страницы и вешаем по слушателю на каждое.
  var bound = {};
  function bindEvents() {
    var cs = liveContainers();
    for (var i = 0; i < cs.length; i++) {
      var names = eventsOf(cs[i]);
      for (var j = 0; j < names.length; j++) {
        (function (name) {
          if (bound[name]) return;
          bound[name] = true;
          window.addEventListener('onebase:' + name, function () { onNamed(name); });
        })(names[j]);
      }
    }
  }
  // После подмены рабочего стола добавляем только ещё не привязанные события.
  window.obInitLiveList = bindEvents;

  // Скрытая вкладка копит dirty; при возврате — один перечитывающий GET.
  document.addEventListener('visibilitychange', function () {
    if (document.visibilityState !== 'visible') return;
    var keys = Object.keys(dirty);
    dirty = {};
    for (var i = 0; i < keys.length; i++) schedule(keys[i]);
  });

  // SSE reconnect: события данные.* не переигрываются → перечитать все живые списки.
  window.addEventListener('onebase:__oblive_refresh_all__', markAll);

  // Ступень B — императивная команда «обнови список сейчас»: ui.обновитьСписок
  // ({сущность}) дёргает контейнеры этой сущности независимо от YAML-подписки.
  function refreshByEntity(name) {
    if (!name) return;
    var want = String(name).toLowerCase();
    var all = document.querySelectorAll('[data-ob-live]');
    for (var i = 0; i < all.length; i++) {
      var key = all[i].getAttribute('data-ob-live') || '';
      var slash = key.lastIndexOf('/');
      var ename = slash >= 0 ? key.slice(slash + 1) : key;
      if (ename === want) schedule(key);
    }
  }
  window.addEventListener('onebase:ui.обновитьСписок', function (ev) {
    var d = ev.detail || {};
    refreshByEntity(d['сущность'] || d.entity);
  });

  function init() { bindEvents(); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
// END onebase-live-list

/* ===== Боковая панель деталей активной записи (план 118B, issue #670) =====

   Журналы и регистры используют уже проверенный inline payload. Списки сущностей
   запрашивают выбранную запись лениво: endpoint заново проверяет объектные права,
   строковые политики, серверный read-hook формы и маску ПДн.

   Живёт СНАРУЖИ контейнера [data-ob-live]: живой список подменяет его innerHTML
   целиком, и панель внутри пересоздавалась бы, теряя вкладку и ширину.

   Состояние (включена, ширина, активная вкладка) — в localStorage по объекту,
   как ширина панелей конфигуратора. Серверная настройка потребовала бы нового
   POST-маршрута и записи в БД на каждое перетаскивание ручки. */

var OB_DETAIL_MIN = 220, OB_DETAIL_MAX = 640;

function obDetailKey(suffix) {
  var live = document.querySelector('[data-ob-live]');
  var scope = live ? live.getAttribute('data-ob-live') : (location.pathname || 'list');
  return 'obdetail:' + scope + ':' + suffix;
}

function obDetailStore(suffix, value) {
  try { localStorage.setItem(obDetailKey(suffix), value); } catch (e) {}
}

function obDetailRead(suffix) {
  try { return localStorage.getItem(obDetailKey(suffix)); } catch (e) { return null; }
}

function obDetailEl() { return document.getElementById('ob-detail'); }

function obDetailEnabled() { return obDetailRead('on') === '1'; }

// obDetailRender перерисовывает панель по выбранной строке. Вызывается из
// listSetSel, поэтому стрелки ↑↓ двигают курсор — панель следует за ним.
// obDetailCache хранит последний загруженный payload панели: одна строка за раз,
// как и сама панель. Больше не нужно — переключение строк перезапрашивает.
// BEGIN onebase-detail-fetch
var obDetailCache = { url: '', body: '' };
var obDetailRequestSeq = 0;
var obDetailPending = { url: '', controller: null };

function obDetailInvalidate() {
  obDetailRequestSeq++;
  if (obDetailPending.controller) obDetailPending.controller.abort();
  obDetailPending = { url: '', controller: null };
  obDetailCache = { url: '', body: '' };
}

// obDetailFetch подгружает payload панели для строки и перерисовывает её.
// Ошибку показываем в самой панели: молча пустая панель неотличима от «у записи
// нет данных», и человек будет считать, что так и надо.
function obDetailFetch(row, url) {
  var panel = obDetailEl();
  if (!panel) return;
  // Повторный render той же строки не должен порождать второй параллельный GET.
  if (obDetailPending.url === url) return;
  obDetailRequestSeq++;
  if (obDetailPending.controller) obDetailPending.controller.abort();
  var seq = obDetailRequestSeq;
  var controller = (typeof AbortController === 'function') ? new AbortController() : null;
  obDetailPending = { url: url, controller: controller };
  var fieldsEl = panel.querySelector('[data-ob-detail-fields]');
  var emptyEl = panel.querySelector('[data-ob-detail-empty]');
  if (emptyEl) emptyEl.hidden = true;
  if (fieldsEl) fieldsEl.textContent = '…';
  var options = { credentials: 'same-origin', headers: { 'X-Onebase-Ajax': '1' } };
  if (controller) options.signal = controller.signal;
  fetch(url, options)
    .then(function (resp) {
      if (!resp.ok) throw new Error('HTTP ' + resp.status);
      return resp.text();
    })
    .then(function (body) {
      if (seq !== obDetailRequestSeq) return;
      obDetailPending = { url: '', controller: null };
      // Строка могла смениться, пока ответ шёл. Старый ответ не должен даже
      // попадать в общий кэш, иначе следующий render покажет чужую версию.
      var current = (typeof listSel === 'function') ? listSel() : null;
      if (!current || obRowUrl(current, 'detail') !== url) return;
      obDetailCache = { url: url, body: body };
      obDetailRender();
    })
    .catch(function (err) {
      if (seq !== obDetailRequestSeq) return;
      obDetailPending = { url: '', controller: null };
      if (err && err.name === 'AbortError') return;
      var current = (typeof listSel === 'function') ? listSel() : null;
      if (!current || obRowUrl(current, 'detail') !== url) return;
      obDetailCache = { url: '', body: '' };
      if (fieldsEl) fieldsEl.textContent = 'Не удалось загрузить детали: ' + err.message;
    });
}
// END onebase-detail-fetch

function obDetailRender() {
  var panel = obDetailEl();
  if (!panel) return;
  if (!obDetailEnabled()) { panel.hidden = true; return; }
  panel.hidden = false;

  var titleEl = panel.querySelector('[data-ob-detail-title]');
  var tabsEl = panel.querySelector('[data-ob-detail-tabs]');
  var fieldsEl = panel.querySelector('[data-ob-detail-fields]');
  var emptyEl = panel.querySelector('[data-ob-detail-empty]');
  var row = (typeof listSel === 'function') ? listSel() : null;
  // Payload берётся либо из разметки (журналы и регистры сведений: там в панели
  // ровно те поля, что уже показаны в таблице), либо отдельным запросом
  // (списки сущностей: полная карточка не должна лежать в DOM каждой строки —
  // #860). Ответ кэшируется на строку: переключение закладок не должно
  // дёргать сервер.
  var raw = row ? row.getAttribute('data-ob-detail') : '';
  var lazyURL = row ? obRowUrl(row, 'detail') : '';
  if (!raw && lazyURL) {
    if (obDetailCache.url === lazyURL) {
      raw = obDetailCache.body;
    } else {
      obDetailFetch(row, lazyURL);
      return;
    }
  }
  var data = null;
  if (raw) { try { data = JSON.parse(raw); } catch (e) { data = null; } }

  if (!data || !data.tabs || !data.tabs.length) {
    if (titleEl) titleEl.textContent = '';
    if (tabsEl) tabsEl.innerHTML = '';
    if (fieldsEl) fieldsEl.innerHTML = '';
    if (emptyEl) emptyEl.hidden = false;
    return;
  }
  if (emptyEl) emptyEl.hidden = true;
  if (titleEl) titleEl.textContent = data.title || '';

  function tabKey(tab) { return tab.key || tab.title; }
  var active = obDetailRead('tab') || tabKey(data.tabs[0]);
  var found = false;
  data.tabs.forEach(function (t) { if (tabKey(t) === active) found = true; });
  if (!found) active = tabKey(data.tabs[0]);

  if (tabsEl) {
    tabsEl.innerHTML = '';
    if (data.tabs.length > 1) {
      data.tabs.forEach(function (tab) {
        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'ob-detail-tab' + (tabKey(tab) === active ? ' active' : '');
        btn.textContent = tab.title;
        btn.addEventListener('click', function () {
          obDetailStore('tab', tabKey(tab));
          obDetailRender();
        });
        tabsEl.appendChild(btn);
      });
    }
  }

  if (fieldsEl) {
    fieldsEl.innerHTML = '';
    data.tabs.forEach(function (tab) {
      if (tabKey(tab) !== active) return;
      (tab.fields || []).forEach(function (f) {
        var wrap = document.createElement('div');
        wrap.className = 'ob-detail-field';
        var label = document.createElement('span');
        label.className = 'ob-detail-label';
        label.textContent = f.label;
        wrap.appendChild(label);
        if (f.kind === 'image' && f.value) {
          wrap.className += ' ob-detail-field-image';
          var img = document.createElement('img');
          img.className = 'ob-detail-image';
          img.src = '/ui/_image/' + encodeURIComponent(f.value);
          img.alt = f.label;
          wrap.appendChild(img);
        } else {
          var val = document.createElement('span');
          val.className = 'ob-detail-value';
          val.textContent = f.value || '—';
          wrap.appendChild(val);
        }
        fieldsEl.appendChild(wrap);
      });
    });
  }
}

function obDetailApplyWidth() {
  var panel = obDetailEl();
  if (!panel) return;
  var saved = obDetailRead('w');
  var configured = panel.getAttribute('data-ob-default-width') || '320';
  var w = parseInt(saved === null ? configured : saved, 10);
  if (isNaN(w) || w === 0) w = 320;
  w = Math.max(OB_DETAIL_MIN, Math.min(OB_DETAIL_MAX, w));
  panel.style.width = w + 'px';
}

function obDetailToggle(on) {
  obDetailStore('on', on ? '1' : '0');
  if (!on) obDetailInvalidate();
  var btn = document.querySelector('[data-ob-detail-toggle]');
  if (btn) {
    btn.classList.toggle('active', on);
    btn.setAttribute('aria-expanded', on ? 'true' : 'false');
  }
  obDetailApplyWidth();
  obDetailRender();
}

function initDetailPanel() {
  var panel = obDetailEl();
  if (!panel) return;
  var btn = document.querySelector('[data-ob-detail-toggle]');
  if (btn) {
    btn.classList.toggle('active', obDetailEnabled());
    btn.setAttribute('aria-expanded', obDetailEnabled() ? 'true' : 'false');
    btn.addEventListener('click', function (e) {
      e.preventDefault();
      obDetailToggle(!obDetailEnabled());
    });
  }
  var close = panel.querySelector('[data-ob-detail-close]');
  if (close) close.addEventListener('click', function () { obDetailToggle(false); });

  var grip = panel.querySelector('[data-ob-detail-grip]');
  if (grip) {
    var startX = 0, startW = 0, dragging = false;
    grip.addEventListener('mousedown', function (e) {
      dragging = true; startX = e.clientX; startW = panel.offsetWidth;
      e.preventDefault();
    });
    document.addEventListener('mousemove', function (e) {
      if (!dragging) return;
      var w = Math.max(OB_DETAIL_MIN, Math.min(OB_DETAIL_MAX, startW + (startX - e.clientX)));
      panel.style.width = w + 'px';
    });
    document.addEventListener('mouseup', function () {
      if (!dragging) return;
      dragging = false;
      obDetailStore('w', String(panel.offsetWidth));
    });
  }
  obDetailApplyWidth();
  obDetailRender();
}

/* Стили боковой панели деталей (план 118B). Живут рядом с остальным
   JS-строимым UI: страницы со своим <head> без общего стиля приложения
   получают панель в рабочем виде. */
(function () {
  var css = '' +
    '.ob-list-wrap{display:flex;gap:12px;align-items:flex-start}' +
    '.ob-list-wrap>.card,.ob-list-content{flex:1 1 auto;min-width:0}' +
    '.ob-detail{position:relative;flex:0 0 auto;width:320px;background:#fff;border:1px solid #e2e8f0;' +
    'border-radius:8px;padding:0;align-self:stretch;max-height:calc(100vh - 160px);overflow:auto}' +
    '.ob-detail-grip{position:absolute;left:-4px;top:0;bottom:0;width:8px;cursor:col-resize}' +
    '.ob-detail-body{padding:12px 14px}' +
    '.ob-detail-head{display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px}' +
    '.ob-detail-close{border:0;background:transparent;color:#94a3b8;cursor:pointer;font-size:14px}' +
    '.ob-detail-tabs{display:flex;gap:4px;flex-wrap:wrap;margin-bottom:10px}' +
    '.ob-detail-tab{border:1px solid #e2e8f0;background:#f8fafc;border-radius:6px;padding:3px 9px;' +
    'font-size:12px;cursor:pointer;color:#475569}' +
    '.ob-detail-tab.active{background:#e0e7ff;border-color:#c7d2fe;color:#3730a3}' +
    '.ob-detail-field{display:flex;gap:8px;padding:4px 0;border-bottom:1px solid #f1f5f9;font-size:13px}' +
    '.ob-detail-label{flex:0 0 42%;color:#64748b}' +
    '.ob-detail-value{flex:1 1 auto;word-break:break-word}' +
    '.ob-detail-field-image{display:block;overflow:hidden}' +
    '.ob-detail-field-image .ob-detail-label{display:block;margin-bottom:6px}' +
    '.ob-detail-image{display:block;width:100%;height:auto;max-width:100%;max-height:calc(100vh - 260px);' +
    'object-fit:contain;object-position:center;border-radius:6px}' +
    '.ob-detail-empty{color:#94a3b8;font-size:13px;margin:4px 0 0}' +
    /* Узкий экран: третья колонка недопустима — панель уходит под список. */
    '@media(max-width:820px){.ob-list-wrap{flex-direction:column;align-items:stretch}.ob-detail{width:auto!important;max-height:none}}';
  var st = document.createElement('style');
  st.textContent = css;
  (document.head || document.documentElement).appendChild(st);
})();

/* Индикатор выполнения у форм с data-ob-busy (обработки, отчёты).
   Обычная отправка формы не меняет страницу, пока сервер не ответит: браузер
   рисует крошечный волчок во вкладке, и всё. Обработка, которая качает каталог
   минуту, выглядела как несработавшее нажатие — человек жал «Выполнить» второй
   раз и запускал ту же работу заново поверх первой.
   Кнопка выключается ПОСЛЕ отправки (в setTimeout): выключенная кнопка не
   отправляет форму, и снятие обработчика раньше времени просто отменило бы
   запуск. Значение подписи приходит из разметки — переводы живут на сервере. */
(function () {
  var css = '' +
    '.ob-busy{position:relative;opacity:.75;cursor:progress}' +
    '.ob-busy-spin{display:inline-block;width:12px;height:12px;margin-right:7px;vertical-align:-1px;' +
    'border:2px solid currentColor;border-right-color:transparent;border-radius:50%;' +
    'animation:ob-busy-rot .7s linear infinite}' +
    '@keyframes ob-busy-rot{to{transform:rotate(360deg)}}' +
    /* Уважаем системную настройку «меньше движения»: индикатор остаётся, но
       перестаёт крутиться. */
    '@media(prefers-reduced-motion:reduce){.ob-busy-spin{animation:none}}';
  var st = document.createElement('style');
  st.textContent = css;
  (document.head || document.documentElement).appendChild(st);

  document.addEventListener('submit', function (e) {
    var form = e.target;
    if (!form || !form.getAttribute) return;
    var label = form.getAttribute('data-ob-busy');
    if (label === null) return;
    if (e.defaultPrevented) return;
    // Проверка обязательных полей могла не пройти: форма никуда не уходит, и
    // выключать кнопку нельзя — иначе повторно отправить будет нечем.
    if (form.checkValidity && !form.checkValidity()) return;
    var btn = form.querySelector('button[type=submit],input[type=submit]');
    if (!btn || btn.disabled) return;
    setTimeout(function () {
      btn.disabled = true;
      btn.classList.add('ob-busy');
      var text = label || 'Выполняется…';
      if (btn.tagName === 'INPUT') {
        btn.value = text;
        return;
      }
      btn.textContent = '';
      var spin = document.createElement('span');
      spin.className = 'ob-busy-spin';
      btn.appendChild(spin);
      btn.appendChild(document.createTextNode(text));
    }, 0);
  }, true);
})();

// ─── Enter — навигация по полям формы (#1486) ──────────────────────────────
//
// Прежнее «Enter записывает объект» не было спроектированным контрактом: это
// неявная отправка HTML-формы. В табличной части и в ссылочных редакторах Enter
// уже вёл себя иначе, то есть поведение и так было непоследовательным, а
// оператор, вводящий данные потоком, ожидает перевода фокуса — как в 1С.
//
// Умолчание платформы: Enter переводит фокус к следующему полю. Форма может
// вернуть себе прежнее поведение ключом enter_submits_form — тогда на ней стоит
// data-ob-enter-submits="1". Явные команды записи (Ctrl+S, Ctrl+Enter, кнопки
// «Записать»/«Провести») этой правкой не затронуты вовсе.

// obEnterOwnedByElement — элементы, у которых Enter имеет собственный смысл.
function obEnterOwnedByElement(el) {
  if (!el || el.nodeType !== 1) return false;
  var tag = String(el.tagName || '').toLowerCase();
  // textarea — перенос строки; кнопка/ссылка/summary — активация.
  if (tag === 'textarea' || tag === 'button' || tag === 'a' || tag === 'summary') return true;
  if (tag === 'input') {
    var type = String(el.type || 'text').toLowerCase();
    if (type === 'submit' || type === 'button' || type === 'reset' || type === 'file') return true;
  }
  if (el.isContentEditable) return true;
  return false;
}

// obEnterFieldUsable — поле, на которое имеет смысл ставить фокус. Скрытые,
// readonly и disabled пропускаются: по решению они не участвуют в переходе.
function obEnterFieldUsable(el) {
  if (!el || el.disabled || el.readOnly) return false;
  if (String(el.type || '').toLowerCase() === 'hidden') return false;
  if (typeof el.tabIndex === 'number' && el.tabIndex < 0) return false;
  if (typeof obElementVisible === 'function' && !obElementVisible(el)) return false;
  return true;
}

// obEnterStops — остановки маршрута Enter в порядке разметки: обычные поля и
// табличные части целиком. Грид — одна остановка, а не набор полей: его ячейки
// рисует SlickGrid, отдельных input'ов в разметке у них нет, и внутри грида
// Enter обслуживает он сам.
function obEnterStops(form, source) {
  var out = [];
  var nodes = form.querySelectorAll('input,select,textarea,.ob-grid[data-sg-tp]');
  for (var i = 0; i < nodes.length; i++) {
    var el = nodes[i];
    if (el.classList && el.classList.contains('ob-grid')) {
      if (obElementVisible(el)) out.push(el);
      continue;
    }
    if (el.closest && el.closest('.ob-grid[data-sg-tp]')) continue; // редактор ячейки грида
    // readonly/tabindex=-1 не являются остановками, но могут получить фокус
    // мышью. Сохраняем позицию источника, чтобы Enter и оттуда не записывал форму.
    if (el !== source && !obEnterFieldUsable(el)) continue;
    out.push(el);
  }
  return out;
}

// obEnterNavigateFrom переводит фокус с поля target к следующей остановке.
// Возвращает true, если нажатие обработано (и форму отправлять не нужно).
function obEnterNavigateFrom(target) {
  if (!target || obEnterOwnedByElement(target)) return false;
  var form = target.form || (target.closest ? target.closest('form') : null);
  if (!form) return false;
  // Только форма объекта/обработки. Поиск в шапке, фильтр списка и прочие
  // маленькие формы обязаны отправляться по Enter: там нажатие и есть команда,
  // а не переход к следующему полю.
  if (form.id !== 'main-form') return false;
  // Прежнее поведение оставлено форме явным ключом конфигурации.
  if (form.getAttribute && form.getAttribute('data-ob-enter-submits') === '1') return false;
  // Внутри грида Enter обслуживает сам грид: коммит ячейки и переход вправо.
  if (target.closest && target.closest('.ob-grid[data-sg-tp]')) return false;

  // В no_grid ячейки — обычные поля DOM, но маршрут из ячейки ограничен
  // её табличной частью: конец последней строки не ведёт в следующее поле формы.
  var table = target.closest ? target.closest('table[data-ob-dom-table]') : null;
  var stops = obEnterStops(table || form, target);
  var idx = -1;
  for (var i = 0; i < stops.length; i++) {
    if (stops[i] === target) { idx = i; break; }
  }
  if (idx < 0) return false;
  for (var j = idx + 1; j < stops.length; j++) {
    var next = stops[j];
    if (next.classList && next.classList.contains('ob-grid')) {
      // Из последнего поля шапки — в первую доступную ячейку табличной части.
      if (typeof window.obGridFocusFirstCell === 'function' && window.obGridFocusFirstCell(next)) return true;
      continue; // грид не принял фокус (пустой или только для чтения) — идём дальше
    }
    next.focus();
    if (typeof next.select === 'function') {
      try { next.select(); } catch (err) { /* select() есть не у всех типов */ }
    }
    return true;
  }
  // Конец формы или табличной части: фокус остаётся на месте. Неявной записи
  // не происходит — для неё есть Ctrl+S, Ctrl+Enter и кнопки формы.
  return true;
}

(function () {
  if (window.__obEnterNav) return;
  window.__obEnterNav = true;
  document.addEventListener('keydown', function (e) {
    if (e.defaultPrevented) return;
    if (e.key !== 'Enter' && e.keyCode !== 13) return;
    if (e.ctrlKey || e.altKey || e.metaKey || e.shiftKey) return;
    // Активная IME-композиция: Enter подтверждает набранное, а не переходит.
    if (e.isComposing === true || e.keyCode === 229) return;
    if (typeof obHasBlockingModal === 'function' && obHasBlockingModal()) return;
    if (obEnterNavigateFrom(e.target)) e.preventDefault();
  });
})();
