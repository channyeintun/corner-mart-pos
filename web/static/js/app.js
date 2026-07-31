/* ============================================================================
   Corner POS — client behaviour
   Everything here exists to make htmx feel like a native till application:
   scroll never jumps, dialogs manage themselves, and the scanner keeps focus.
   ========================================================================= */
(function () {
  'use strict';

  // ---------------------------------------------------------------- htmx --
  htmx.config.globalViewTransitions = true;
  htmx.config.scrollBehavior = 'instant';
  htmx.config.selfRequestsOnly = true;
  htmx.config.defaultFocusScroll = false;
  htmx.config.includeIndicatorStyles = false;
  htmx.config.historyCacheSize = 20;

  const $ = (sel, root) => (root || document).querySelector(sel);
  const $$ = (sel, root) => Array.from((root || document).querySelectorAll(sel));

  // ------------------------------------------------------------- storage --
  const store = {
    get(key, fallback) {
      try {
        const v = localStorage.getItem('pos.' + key);
        return v === null ? fallback : v;
      } catch (_) {
        return fallback;
      }
    },
    set(key, value) {
      try { localStorage.setItem('pos.' + key, value); } catch (_) { /* private mode */ }
    },
  };

  // ---------------------------------------------------------------- CSRF --
  // The cookie is readable by design; every htmx request echoes it back so the
  // server can verify the double-submit token.
  function csrf() {
    const match = document.cookie.match(/(?:^|;\s*)pos_csrf=([^;]+)/);
    return match ? decodeURIComponent(match[1]) : '';
  }
  document.addEventListener('htmx:configRequest', function (evt) {
    evt.detail.headers['X-CSRF-Token'] = csrf();
  });

  // --------------------------------------------------------------- theme --
  function applyTheme(mode) {
    if (mode === 'system') {
      document.documentElement.removeAttribute('data-theme');
    } else {
      document.documentElement.setAttribute('data-theme', mode);
    }
    store.set('theme', mode);
    $$('[data-theme-option]').forEach((el) => {
      el.setAttribute('aria-pressed', String(el.dataset.themeOption === mode));
    });
  }
  applyTheme(store.get('theme', 'system'));

  // ---------------------------------------------------------------- rail --
  function applyRail(state) {
    const app = $('.app');
    if (app) app.setAttribute('data-rail', state);
    store.set('rail', state);
  }
  applyRail(store.get('rail', 'expanded'));

  // ------------------------------------------------------ scroll memory ---
  // htmx swaps the page region inside a fixed scroll container, so nothing
  // scrolls on its own. We restore a remembered offset when returning to a
  // path and otherwise start a genuinely new page at the top.
  const scrollMemory = new Map();
  let navKeyAtRequest = null;

  const pathKey = () => location.pathname + location.search;
  const scroller = () => $('#scroller');

  function remember() {
    const el = scroller();
    if (el) scrollMemory.set(pathKey(), el.scrollTop);
  }

  document.addEventListener('htmx:beforeRequest', function (evt) {
    if (evt.detail.boosted) {
      remember();
      navKeyAtRequest = pathKey();
    }
  });

  document.addEventListener('htmx:afterSettle', function (evt) {
    if (!evt.detail.boosted) return;
    const el = scroller();
    if (!el) return;
    const key = pathKey();
    if (key === navKeyAtRequest) return;   // same page re-render: do not move
    el.scrollTop = scrollMemory.get(key) || 0;
    navKeyAtRequest = null;
  });

  window.addEventListener('beforeunload', remember);

  // ----------------------------------------------------------- progress ---
  const progress = () => $('#progress');
  let pending = 0;
  function setProgress(value, visible) {
    const bar = progress();
    if (!bar) return;
    bar.style.setProperty('--p', value + '%');
    bar.style.setProperty('--o', visible ? '1' : '0');
  }
  document.addEventListener('htmx:beforeRequest', function () {
    pending += 1;
    setProgress(28, true);
    setTimeout(() => { if (pending > 0) setProgress(72, true); }, 180);
  });
  function finishRequest() {
    pending = Math.max(0, pending - 1);
    if (pending === 0) {
      setProgress(100, true);
      setTimeout(() => { setProgress(0, false); }, 260);
    }
  }
  document.addEventListener('htmx:afterRequest', finishRequest);
  document.addEventListener('htmx:sendError', finishRequest);
  document.addEventListener('htmx:timeout', finishRequest);

  // ------------------------------------------------------------- toasts ---
  const ICONS = { success: '✓', error: '!', info: 'i', warn: '!' };

  function toast(kind, message) {
    const host = $('#toasts');
    if (!host || !message) return;
    const el = document.createElement('div');
    el.className = 'toast';
    el.dataset.kind = kind || 'info';
    el.setAttribute('role', kind === 'error' ? 'alert' : 'status');
    el.innerHTML =
      '<span class="toast__icon">' + (ICONS[kind] || 'i') + '</span>' +
      '<span class="toast__msg"></span>';
    el.querySelector('.toast__msg').textContent = message;
    host.appendChild(el);

    const life = kind === 'error' ? 6000 : 3200;
    const close = () => {
      el.dataset.leaving = 'true';
      setTimeout(() => el.remove(), 200);
    };
    el.addEventListener('click', close);
    setTimeout(close, life);
  }
  window.posToast = toast;

  document.body.addEventListener('pos:toast', function (evt) {
    const d = evt.detail || {};
    toast(d.kind, d.message);
  });

  document.addEventListener('htmx:responseError', function (evt) {
    const status = evt.detail.xhr.status;
    if (status === 403) {
      toast('error', 'Your session expired. Reloading…');
      setTimeout(() => location.reload(), 900);
      return;
    }
    toast('error', 'Request failed (' + status + '). Please try again.');
  });
  document.addEventListener('htmx:sendError', function () {
    toast('error', 'Cannot reach the server. Check the connection.');
  });

  // ------------------------------------------------------------- dialogs --
  function openDialog(dlg) {
    if (!dlg || dlg.open) return;
    dlg.showModal();
    const focusTarget = dlg.querySelector('[autofocus], [data-autofocus]');
    if (focusTarget) {
      requestAnimationFrame(() => { focusTarget.focus(); focusTarget.select && focusTarget.select(); });
    }
  }

  function closeDialogs() {
    $$('dialog.modal[open]').forEach((dlg) => dlg.close());
    const host = $('#modal-host');
    if (host) setTimeout(() => { if (!$('dialog.modal[open]')) host.innerHTML = ''; }, 200);
  }
  window.posCloseModal = closeDialogs;

  document.body.addEventListener('pos:closeModal', closeDialogs);

  document.addEventListener('htmx:afterSwap', function (evt) {
    const dlg = evt.target.querySelector ? evt.target.querySelector('dialog.modal') : null;
    if (dlg) openDialog(dlg);
    else if (evt.target.matches && evt.target.matches('dialog.modal')) openDialog(evt.target);
  });

  // Clicking the backdrop (outside the panel) dismisses the dialog.
  document.addEventListener('click', function (evt) {
    const dlg = evt.target.closest ? evt.target.closest('dialog.modal') : null;
    if (!dlg || !dlg.open) return;
    const box = dlg.querySelector('.modal__inner');
    if (!box) return;
    const r = box.getBoundingClientRect();
    const inside = evt.clientX >= r.left && evt.clientX <= r.right &&
                   evt.clientY >= r.top && evt.clientY <= r.bottom;
    if (!inside) dlg.close();
  });

  document.addEventListener('close', function (evt) {
    if (evt.target.matches && evt.target.matches('dialog.modal')) {
      setTimeout(() => {
        const host = $('#modal-host');
        if (host && !$('dialog.modal[open]')) host.innerHTML = '';
        refocusScanner();
      }, 180);
    }
  }, true);

  // ------------------------------------------------------------ scanner ---
  // A barcode scanner types into whatever has focus, so the scan box has to
  // win it back the moment nothing else needs it.
  function scanBox() { return $('#scan-input'); }

  function refocusScanner() {
    const box = scanBox();
    if (!box) return;
    if ($('dialog.modal[open]')) return;
    const active = document.activeElement;
    if (active && active !== document.body && active !== box) {
      const tag = active.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || active.isContentEditable) return;
    }
    box.focus();
  }
  window.posRefocusScanner = refocusScanner;

  document.addEventListener('htmx:afterSettle', function () {
    requestAnimationFrame(refocusScanner);
  });
  document.addEventListener('click', function (evt) {
    if (evt.target.closest('input, textarea, select, button, a, [contenteditable]')) return;
    refocusScanner();
  });

  document.body.addEventListener('pos:added', function (evt) {
    const box = scanBox();
    if (box) box.value = '';
    const lines = $('#cart-lines');
    if (lines) lines.scrollTop = lines.scrollHeight;
    const detail = evt.detail || {};
    if (detail.name) toast('success', detail.name + (detail.qty > 1 ? ' ×' + detail.qty : ''));
  });

  document.body.addEventListener('pos:scanMiss', function () {
    const box = scanBox();
    if (box) { box.value = ''; box.focus(); }
  });

  document.body.addEventListener('pos:saleComplete', function (evt) {
    const d = evt.detail || {};
    toast('success', 'Sale ' + d.receipt + ' complete');
  });

  // ------------------------------------------------------------ shortcuts --
  const SHORTCUTS = {
    F2: '[data-shortcut="pay"]',
    F3: '[data-shortcut="hold"]',
    F4: '[data-shortcut="held"]',
    F6: '[data-shortcut="discount"]',
    F8: '[data-shortcut="clear"]',
  };

  document.addEventListener('keydown', function (evt) {
    // Escape always steps back one level.
    if (evt.key === 'Escape') {
      const dlg = $('dialog.modal[open]');
      if (dlg) { dlg.close(); return; }
      const search = $('#product-search');
      if (search && search.value) {
        search.value = '';
        htmx.trigger(search, 'search');
        refocusScanner();
      }
      return;
    }

    const target = SHORTCUTS[evt.key];
    if (target) {
      const el = $(target);
      if (el) { evt.preventDefault(); el.click(); }
      return;
    }

    // Cmd/Ctrl-K focuses the product search from anywhere.
    if ((evt.metaKey || evt.ctrlKey) && evt.key.toLowerCase() === 'k') {
      const search = $('#product-search') || $('[data-shortcut="search"]');
      if (search) { evt.preventDefault(); search.focus(); search.select(); }
    }
  });

  // ------------------------------------------------------- delegated UI ---
  document.addEventListener('click', function (evt) {
    const themeBtn = evt.target.closest('[data-theme-option]');
    if (themeBtn) { applyTheme(themeBtn.dataset.themeOption); return; }

    const railBtn = evt.target.closest('[data-rail-toggle]');
    if (railBtn) {
      const app = $('.app');
      applyRail(app && app.getAttribute('data-rail') === 'collapsed' ? 'expanded' : 'collapsed');
      return;
    }

    const closeBtn = evt.target.closest('[data-close-modal]');
    if (closeBtn) {
      const dlg = closeBtn.closest('dialog.modal');
      if (dlg) dlg.close();
      return;
    }

    const printBtn = evt.target.closest('[data-print]');
    if (printBtn) { window.print(); return; }

    // Quick-cash buttons fill the cash tender field and refresh the change due.
    const cash = evt.target.closest('[data-quick-cash]');
    if (cash) {
      const field = $('#tender-cash');
      if (field) { field.value = cash.dataset.quickCash; field.dispatchEvent(new Event('input', { bubbles: true })); }
      return;
    }
  });

  // Live change-due maths in the payment dialog. The server re-checks it, but
  // the cashier needs the number before they commit.
  document.addEventListener('input', function (evt) {
    if (!evt.target.matches('[data-tender]')) return;
    const dlg = evt.target.closest('form');
    if (!dlg) return;
    const due = parseFloat(dlg.dataset.due || '0');
    let paid = 0;
    $$('[data-tender]', dlg).forEach((f) => {
      const v = parseFloat(String(f.value).replace(/[^0-9.\-]/g, ''));
      if (!isNaN(v)) paid += v;
    });
    const diff = paid - due;
    const out = $('#change-due', dlg);
    if (out) {
      const short = diff < -0.0001;
      out.dataset.short = String(short);
      const label = $('[data-change-label]', out);
      const value = $('[data-change-value]', out);
      if (label) label.textContent = short ? 'Still due' : 'Change';
      if (value) value.textContent = formatMoney(Math.abs(diff));
    }
    const submit = $('[data-pay-submit]', dlg);
    if (submit) submit.disabled = paid + 0.0001 < due;
  });

  function formatMoney(v) {
    return (Math.round(v * 100) / 100).toFixed(2).replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  }

  // Forms flagged data-confirm ask once before firing.
  document.addEventListener('htmx:confirm', function (evt) {
    const message = evt.detail.elt.getAttribute('data-confirm');
    if (!message) return;
    evt.preventDefault();
    if (window.confirm(message)) evt.detail.issueRequest(true);
  });

  // -------------------------------------------------------- page titles ---
  // htmx updates document.title from the response, but the in-page heading
  // lives outside the swapped region, so mirror it here.
  document.addEventListener('htmx:afterSettle', function () {
    const heading = $('[data-page-title]');
    const target = $('#topbar-title');
    if (heading && target) target.textContent = heading.dataset.pageTitle;
  });
})();
