// Captures the screenshots used in the README.
//
// Usage: start the app, then
//   node docs/capture.mjs <session-cookie> [base-url]
//
// It drives a headless Chrome over the DevTools protocol so the images are
// reproducible rather than hand-cropped: same viewport, same theme, same data.

import { writeFileSync, mkdirSync } from 'node:fs';
import { setTimeout as sleep } from 'node:timers/promises';

const SESSION = process.argv[2];
const BASE = process.argv[3] || 'http://localhost:8080';
const OUT = 'docs/screenshots';
const WIDTH = 1440;

if (!SESSION) {
  console.error('usage: node docs/capture.mjs <pos_session cookie> [base-url]');
  process.exit(1);
}
mkdirSync(OUT, { recursive: true });

// --- a minimal CDP client ---------------------------------------------------

const targets = await (await fetch('http://127.0.0.1:9222/json')).json();
const page = targets.find((t) => t.type === 'page');
if (!page) {
  console.error('no page target on 9222 — is Chrome running with --remote-debugging-port?');
  process.exit(1);
}

const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((resolve, reject) => {
  ws.onopen = resolve;
  ws.onerror = reject;
});

let nextId = 1;
const pending = new Map();
ws.onmessage = (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result);
  }
};

function send(method, params = {}) {
  const id = nextId++;
  return new Promise((resolve, reject) => {
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
}

// --- session and viewport ---------------------------------------------------

await send('Page.enable');
await send('Network.enable');
await send('Runtime.enable');
await send('Emulation.setDeviceMetricsOverride', {
  width: WIDTH, height: 900, deviceScaleFactor: 2, mobile: false,
});
await send('Network.setCookie', {
  name: 'pos_session', value: SESSION, domain: 'localhost', path: '/',
});

async function goto(url) {
  await send('Page.navigate', { url: BASE + url });
  await sleep(1400);
  // Light theme, and no scrollbar in the shot.
  await send('Runtime.evaluate', {
    expression: `
      localStorage.setItem('pos.theme','light');
      document.documentElement.setAttribute('data-theme','light');
      document.documentElement.style.setProperty('scrollbar-width','none');
    `,
  });
  // Roboto is self-hosted and loads with font-display: swap, so without this
  // the first shot of a run can catch the fallback face mid-swap.
  await send('Runtime.evaluate', {
    expression: 'document.fonts.ready', awaitPromise: true,
  });
  await sleep(250);
}

// Capture the visible viewport, or the full height of the content region when
// the page is taller than the window.
async function shot(name, { fullPage = false } = {}) {
  let clip;
  if (fullPage) {
    const { result } = await send('Runtime.evaluate', {
      expression: `(() => {
        const s = document.getElementById('scroller');
        const h = s ? Math.min(s.scrollHeight + 56, 2600) : document.body.scrollHeight;
        return JSON.stringify({ h: Math.max(h, 620) });
      })()`,
      returnByValue: true,
    });
    const { h } = JSON.parse(result.value);
    await send('Emulation.setDeviceMetricsOverride', {
      width: WIDTH, height: Math.ceil(h), deviceScaleFactor: 2, mobile: false,
    });
    await sleep(400);
    clip = undefined;
  }

  const { data } = await send('Page.captureScreenshot', {
    format: 'png', captureBeyondViewport: false, clip,
  });
  writeFileSync(`${OUT}/${name}.png`, Buffer.from(data, 'base64'));
  console.log('captured', name);

  if (fullPage) {
    await send('Emulation.setDeviceMetricsOverride', {
      width: WIDTH, height: 900, deviceScaleFactor: 2, mobile: false,
    });
    await sleep(200);
  }
}

async function click(selector) {
  await send('Runtime.evaluate', {
    expression: `document.querySelector(${JSON.stringify(selector)})?.click()`,
  });
  await sleep(1400);
}

// Page scripts are wrapped in a function so each call gets its own scope —
// Runtime.evaluate shares one global lexical scope, and a second `const f`
// would otherwise throw. Exceptions are reported rather than swallowed: a step
// that quietly does nothing produces a screenshot of the wrong thing, which is
// worse than a failed run.
async function evaluate(expression) {
  const { exceptionDetails } = await send('Runtime.evaluate', {
    expression: `(() => { ${expression} })()`,
  });
  if (exceptionDetails) {
    throw new Error(
      `page script failed: ${exceptionDetails.exception?.description || exceptionDetails.text}`,
    );
  }
  await sleep(900);
}

// --- setup ------------------------------------------------------------------

// The till shots need a shift open and something in the basket. Doing it here
// rather than by hand is what lets the whole set be regenerated from a freshly
// seeded database.
async function prepareTill() {
  await goto('/shifts');
  const open = await send('Runtime.evaluate', {
    expression: `!!document.querySelector('[hx-get="/shifts/open"]')`,
    returnByValue: true,
  });
  if (open.result.value) {
    await click('[hx-get="/shifts/open"]');
    await evaluate(`
      const f = document.getElementById('float');
      if (f) { f.value = '150.00'; f.dispatchEvent(new Event('input', {bubbles:true})); }
      document.querySelector('dialog.modal form')?.requestSubmit();
    `);
  }
  await goto('/register');
  await evaluate(`
    // Chewing gum, two colas, milk. Two of the same line is deliberate: it is
    // what makes the multibuy fire, so the till shot shows a promotion working
    // rather than merely configured.
    [0, 4, 4, 14].forEach((i, n) => setTimeout(
      () => document.querySelectorAll('.tile')[i]?.click(), n * 450));
  `);
  await sleep(2600);
}

// A shop with no offers running has nothing to photograph, so the tour sets up
// one of each kind — a multibuy, a category percentage, and one scheduled for
// next week — through the same dialog a shopkeeper would use.
async function preparePromotions() {
  await goto('/promotions');
  const existing = await send('Runtime.evaluate', {
    expression: `document.querySelectorAll('#promotion-list tbody tr').length`,
    returnByValue: true,
  });
  if (existing.result.value > 0) return;

  // Products and categories are chosen by name rather than id: a reseed
  // renumbers the rows, and a screenshot tour should survive that.
  const offers = [
    `f.querySelector('[name=name]').value = 'Cola 2 for 3';
     setKind('bundle');
     pick('[name=product_id]', 'Cola 500ml');
     f.querySelector('[name=bundle_qty]').value = '2';
     f.querySelector('[name=bundle_price]').value = '3.00';`,

    `f.querySelector('[name=name]').value = 'Chocolate week';
     setKind('percent_off');
     f.querySelector('[name=scope]').value = 'category';
     pick('[name=category_id]', 'Confectionery');
     f.querySelector('[name=percent]').value = '15';`,

    `f.querySelector('[name=name]').value = 'Half-term lunch deal';
     setKind('sale_price');
     pick('[name=product_id]', 'Chicken Salad Sandwich');
     f.querySelector('[name=price]').value = '3.49';
     f.querySelector('[name=starts_on]').value = plusDays(7);
     f.querySelector('[name=ends_on]').value = plusDays(14);`,
  ];

  for (const fill of offers) {
    await click('[hx-get="/promotions/new"]');
    await evaluate(`
      const f = document.querySelector('dialog.modal form');
      const setKind = (v) => {
        const k = f.querySelector('[data-promo-kind]');
        k.value = v; k.dispatchEvent(new Event('change', {bubbles:true}));
      };
      const pick = (sel, label) => {
        const s = f.querySelector(sel);
        const o = [...s.options].find((o) => o.textContent.trim().startsWith(label));
        if (o) s.value = o.value;
        s.dispatchEvent(new Event('change', {bubbles:true}));
      };
      const plusDays = (n) => new Date(Date.now() + n * 864e5).toISOString().slice(0, 10);
      ${fill}
      f.requestSubmit();
    `);
  }
}

// Raise the orders the worksheet suggests and take a delivery against one of
// them, so the purchasing shots show a shop mid-cycle rather than an empty one.
async function preparePurchasing() {
  await evaluate(`document.getElementById('replenish-form')?.requestSubmit()`);
  await sleep(1600);

  await goto('/purchasing');
  const first = await send('Runtime.evaluate', {
    expression: `document.querySelector('a[href^="/purchasing/"]:not([href*="replenishment"])')
                 ?.getAttribute('href') || ''`,
    returnByValue: true,
  });
  if (!first.result.value) {
    console.error('no purchase order was raised — skipping the order shot');
    return '';
  }

  await goto(first.result.value);
  // Part of the delivery turns up and the rest does not — which is the normal
  // case, and the one the page has to explain well.
  await evaluate(`
    document.querySelectorAll('input[name=qty_received]').forEach((box, i) => {
      const outstanding = Number(box.value) || 0;
      box.value = i === 0 ? Math.ceil(outstanding * 0.6) : (i < 3 ? outstanding : 0);
    });
    document.querySelector('#po-detail form')?.requestSubmit();
  `);
  await sleep(1600);
  return first.result.value;
}

// Ring up and pay for the promoted basket, so the receipt shot is a real one
// that shows what the offer was worth.
async function sellPromotedBasket() {
  await goto('/register');
  await evaluate(`
    [4, 4].forEach((i, n) => setTimeout(
      () => document.querySelectorAll('.tile')[i]?.click(), n * 450));
  `);
  await sleep(1800);
  await click('[data-shortcut="pay"]');
  await evaluate(`
    const cash = document.getElementById('tender-cash');
    if (cash) { cash.value = '10.00'; cash.dispatchEvent(new Event('input', {bubbles:true})); }
    document.querySelector('dialog.modal form')?.requestSubmit();
  `);
  await sleep(1600);
  await evaluate(`document.querySelector('dialog.modal')?.close()`);
}

// --- the tour ---------------------------------------------------------------

// Sign-in is the only page that needs no session.
await send('Network.clearBrowserCookies');
await goto('/login');
await shot('login');
await send('Network.setCookie', {
  name: 'pos_session', value: SESSION, domain: 'localhost', path: '/',
});

await preparePromotions();
await prepareTill();

await goto('/');
await shot('dashboard', { fullPage: true });

await goto('/register');
await shot('register');

await click('[data-shortcut="pay"]');
await evaluate(`
  const cash = document.getElementById('tender-cash');
  if (cash) { cash.value = '20.00'; cash.dispatchEvent(new Event('input', {bubbles:true})); }
`);
await shot('payment');
await evaluate(`document.querySelector('dialog.modal')?.close()`);

// The age check, triggered by scanning a restricted line.
await goto('/register');
await evaluate(`
  const b = document.getElementById('scan-input');
  b.value = '5000139000010';
  htmx.trigger(b.closest('form'), 'submit');
`);
await sleep(900);
await shot('age-check');
await evaluate(`document.querySelector('dialog.modal')?.close()`);

await goto('/register');
await click('[data-shortcut="held"]');
await shot('held-sales');
await evaluate(`document.querySelector('dialog.modal')?.close()`);

await goto('/products');
await shot('products', { fullPage: true });

await goto('/products/8');
await shot('product-detail', { fullPage: true });

await goto('/inventory');
await shot('inventory', { fullPage: true });

await goto('/inventory?stock=low');
await click('#inventory-results tbody tr button');
await shot('stock-adjust');
await evaluate(`document.querySelector('dialog.modal')?.close()`);

// The worksheet is shot before anything is raised from it, so the suggestions
// are the ones the arithmetic actually produced. It is filtered to one supplier
// first: the whole list runs past the height cap, and a shot that loses its own
// totals and its "raise orders" button is not showing the thing it is about.
await goto('/purchasing/replenishment');
const supplier = await send('Runtime.evaluate', {
  expression: `(() => {
    const s = document.querySelector('[name=supplier]');
    const o = [...s.options].find((o) => o.textContent.includes('Northgate'))
           || s.options[1];
    return o ? o.value : '';
  })()`,
  returnByValue: true,
});
await goto(`/purchasing/replenishment?supplier=${supplier.result.value}`);
await shot('replenishment', { fullPage: true });

await goto('/purchasing/replenishment');
const orderPath = await preparePurchasing();

await goto('/purchasing');
await shot('purchasing', { fullPage: true });

if (orderPath) {
  await goto(orderPath);
  await shot('purchase-order', { fullPage: true });
}

await goto('/sales?period=all');
await shot('sales', { fullPage: true });

await goto('/sales?period=all');
await click('#sale-results tbody tr:nth-child(2) button');
await shot('refund');
await evaluate(`document.querySelector('dialog.modal')?.close()`);

await goto('/shifts');
await shot('shifts', { fullPage: true });

await goto('/reports?report=overview&period=30d');
await shot('reports', { fullPage: true });

await goto('/reports?report=products&period=30d');
await shot('reports-products', { fullPage: true });

await goto('/accounting?period=all');
await shot('accounting-summary', { fullPage: true });

await goto('/accounting?view=pl&period=all');
await shot('accounting-pl', { fullPage: true });

await goto('/accounting?view=balance&period=all');
await shot('accounting-balance', { fullPage: true });

await goto('/accounting?view=trial&period=all');
await shot('accounting-trial', { fullPage: true });

await goto('/accounting?view=journal&period=all');
await shot('accounting-journal', { fullPage: true });

await goto('/expenses?period=30d');
await shot('expenses', { fullPage: true });

await goto('/payables');
await shot('payables', { fullPage: true });

await goto('/customers');
await shot('customers', { fullPage: true });

await goto('/settings');
await shot('settings', { fullPage: true });

await goto('/staff');
await shot('staff', { fullPage: true });

// The same till in Burmese, to show the switch is not cosmetic.
await send('Network.setCookie', {
  name: 'pos_lang', value: 'my', domain: 'localhost', path: '/',
});
await goto('/register');
await shot('burmese');
await send('Network.setCookie', {
  name: 'pos_lang', value: 'en', domain: 'localhost', path: '/',
});
await goto('/register');

// Sell the promoted basket. It has to happen after every shot that needs
// something in the till, and before the promotions page, which is only worth
// photographing once its "used this month" column has something in it.
await sellPromotedBasket();

await goto('/promotions');
await shot('promotions', { fullPage: true });

await click('[hx-get="/promotions/new"]');
await evaluate(`
  const f = document.querySelector('dialog.modal form');
  f.querySelector('[name=name]').value = 'Weekend cola';
  const k = f.querySelector('[data-promo-kind]');
  k.value = 'bundle'; k.dispatchEvent(new Event('change', {bubbles:true}));
`);
await shot('promotion-form');
await evaluate(`document.querySelector('dialog.modal')?.close()`);

// The receipt renders on its own minimal page. Read the id off the sales list
// rather than hardcoding one, so a reseed doesn't quietly break the shot.
await goto('/sales?period=all');
const { result: latest } = await send('Runtime.evaluate', {
  expression: `document.querySelector('#sale-results a[href*="/sales/"]')?.getAttribute('href')
               ?.match(/\\/sales\\/(\\d+)/)?.[1] || ''`,
  returnByValue: true,
});
if (!latest.value) {
  console.error('no sale found to render a receipt for');
  process.exit(1);
}
await goto(`/sales/${latest.value}/receipt`);
await shot('receipt');

ws.close();
console.log('done');
