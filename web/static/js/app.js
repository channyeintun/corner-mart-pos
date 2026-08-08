/* ============================================================================
   Corner POS — client behaviour
   Everything here exists to make htmx feel like a native till application:
   scroll never jumps, dialogs manage themselves, and the scanner keeps focus.
   ========================================================================= */
(function () {
  'use strict';

  // ---------------------------------------------------------------- htmx --
  // No View Transitions API: the till fires swaps faster than a transition can
  // finish, and the browser aborts one that starts while another is running.
  // The page cross-fade is a plain CSS animation on the swapped region instead.
  htmx.config.globalViewTransitions = false;
  htmx.config.scrollBehavior = 'instant';
  // Back and forward re-fetch instead of replaying a cached snapshot. The
  // server is on this machine, and a till must never show stale stock.
  htmx.config.historyCacheSize = 0;
  htmx.config.refreshOnHistoryMiss = false;
  htmx.config.selfRequestsOnly = true;
  htmx.config.defaultFocusScroll = false;
  htmx.config.includeIndicatorStyles = false;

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

  const pathKey = () => location.pathname + location.search;
  const scroller = () => $('#scroller');

  // currentKey is the URL the visible content belongs to. It only changes when
  // a swap actually navigated somewhere, which is exactly when scroll should
  // move — filters, paging, and cart updates all leave it alone.
  let currentKey = pathKey();

  function remember(key) {
    const el = scroller();
    if (el) scrollMemory.set(key || currentKey, el.scrollTop);
  }

  // Remember where we were before any request that might navigate away.
  document.addEventListener('htmx:beforeRequest', function () { remember(); });
  window.addEventListener('beforeunload', function () { remember(); });

  function settled() {
    const key = pathKey();
    if (key === currentKey) return;   // same page re-render: do not move
    currentKey = key;
    const el = scroller();
    if (el) el.scrollTop = scrollMemory.get(key) || 0;
    syncShell();
  }

  // Both a boosted navigation and a back/forward restore end in a settle.
  document.addEventListener('htmx:afterSettle', settled);
  document.addEventListener('htmx:historyRestore', function () {
    requestAnimationFrame(settled);
  });

  // syncShell keeps the parts outside the swapped region honest: the sidebar's
  // active item and the topbar heading.
  function syncShell() {
    const path = location.pathname;
    $$('.navlink').forEach(function (link) {
      const href = link.getAttribute('href');
      const active = href === '/' ? path === '/' : path.startsWith(href);
      if (active) link.setAttribute('aria-current', 'page');
      else link.removeAttribute('aria-current');
    });
    const heading = $('[data-page-title]');
    const title = $('#topbar-title');
    if (heading && title) title.textContent = heading.dataset.pageTitle;
  }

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

  // Dismissing takes the dialog out of the DOM immediately. Leaving a closed
  // dialog behind would let the settle handler below re-open it, since the
  // server's close event arrives before the swap it accompanies.
  function closeDialogs() {
    $$('dialog.modal').forEach((dlg) => { dlg.close(); dlg.remove(); });
    const host = $('#modal-host');
    if (host) host.innerHTML = '';
    refocusScanner();
  }
  window.posCloseModal = closeDialogs;

  document.body.addEventListener('pos:closeModal', closeDialogs);

  // Any dialog that lands in the DOM — as the swap target, inside it, or via an
  // out-of-band swap — is opened once the settle is done.
  document.addEventListener('htmx:afterSettle', function () {
    const dlg = $('dialog.modal:not([open])');
    if (dlg) openDialog(dlg);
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

  // The header tick on the reorder worksheet takes the whole list at once,
  // which is what the owner does on a Monday morning: order everything, then
  // untick the two things they know are already in the back room.
  document.addEventListener('change', function (evt) {
    const all = evt.target.closest('[data-select-all]');
    if (!all) return;
    const form = document.getElementById(all.dataset.selectAll);
    if (!form) return;
    $$('input[type="checkbox"][name="selected"]', form).forEach((box) => {
      box.checked = all.checked;
    });
  });

  // The promotion dialog asks for a price, a percentage, or a multibuy — never
  // all three. Showing the fields that do not apply invites someone to fill one
  // in and wonder why it had no effect.
  function syncPromotionForm(root) {
    const scope = $('[data-promo-scope]', root);
    const kind = $('[data-promo-kind]', root);
    if (!scope || !kind) return;
    $$('[data-promo-target]', root).forEach((el) => {
      el.classList.toggle('hidden', el.dataset.promoTarget !== scope.value);
    });
    $$('[data-promo-field]', root).forEach((el) => {
      el.classList.toggle('hidden', el.dataset.promoField !== kind.value);
    });
  }

  document.addEventListener('change', function (evt) {
    if (!evt.target.matches('[data-promo-scope], [data-promo-kind]')) return;
    syncPromotionForm(evt.target.closest('form') || document);
  });

  // Run it once whenever the dialog lands, since it is swapped in by htmx
  // rather than being on the page at load.
  document.addEventListener('htmx:afterSettle', function () {
    $$('[data-promo-kind]').forEach((el) => syncPromotionForm(el.closest('form')));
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

})();

// Show the chosen photograph straight away. Waiting for a round trip to find out
// you picked the wrong file is a poor way to learn it.
//
// The preview is a blob: URL, which is why img-src allows blob:. If it fails to
// decode — an iPhone HEIC is the common case, since the file picker's accept
// list is a hint rather than a rule — put the placeholder back and say so,
// rather than leaving a broken-image icon in the box with no explanation.
document.addEventListener('change', (event) => {
  const input = event.target.closest('[data-photo-input]');
  if (!input || !input.files || !input.files[0]) return;
  const field = input.closest('.photofield');
  const preview = field && field.querySelector('[data-photo-preview]');
  if (!preview) return;

  const previous = [...preview.childNodes];
  const url = URL.createObjectURL(input.files[0]);
  const img = new Image();
  img.alt = '';
  img.addEventListener('load', () => URL.revokeObjectURL(url));
  img.addEventListener('error', () => {
    URL.revokeObjectURL(url);
    preview.replaceChildren(...previous);
    input.value = '';
    window.posToast?.('error', field.dataset.badFormat || 'That file is not an image we can use');
  });
  img.src = url;
  preview.replaceChildren(img);

  // Choosing a new picture and also ticking "remove" is contradictory; the
  // choice the operator just made wins.
  const remove = field.querySelector('input[name="remove_image"]');
  if (remove) remove.checked = false;
});
