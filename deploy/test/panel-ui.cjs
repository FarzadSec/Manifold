// What an admin sees: creates an OpenVPN, a WireGuard, an L2TP and a Browser
// inbound and a client through the panel's own forms in a real browser, then requires the
// client's windows and its subscription page to show something to hand out for
// each: on the page, the tab of each kind and the files it downloads. The API alone
// passing says nothing about this.
//
//   PANEL_URL=http://host:port/path PANEL_USER=… PANEL_PASSWORD=… node deploy/test/panel-ui.cjs
//
// Needs frontend/node_modules (npm ci) with a Chromium for Playwright, and the
// three engines' programs on the panel's server. Run there, from the repository
// root: the Browser inbound gets a certificate made by openssl in a file.
// It also makes and withdraws a tunnel test link on the Tunnels page.
const { execFileSync } = require('child_process');
const fs = require('fs');
const { createRequire } = require('module');
const os = require('os');
const path = require('path');

const { chromium } = createRequire(path.join(__dirname, '../../frontend/'))('playwright');

const BASE = (process.env.PANEL_URL || '').replace(/\/$/, '');
const USER = process.env.PANEL_USER;
const PASSWORD = process.env.PANEL_PASSWORD;
const CLIENT = 'ui-client';
const DOMAIN = 'ui.example.com';

function certificateFields() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'panel-ui-'));
  process.on('exit', () => fs.rmSync(dir, { recursive: true, force: true }));
  const [cert, key] = ['fullchain.pem', 'privkey.pem'].map((name) => path.join(dir, name));
  execFileSync('openssl', ['req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:prime256v1', '-nodes',
    '-keyout', key, '-out', cert, '-days', '2', '-subj', `/CN=${DOMAIN}`, '-addext', `subjectAltName=DNS:${DOMAIN}`], { stdio: 'ignore' });
  return { Domain: DOMAIN, 'Public Key': cert, 'Private Key': key };
}

const INBOUNDS = [
  { remark: 'ui-ovpn', protocol: 'openvpn', port: '21390' },
  { remark: 'ui-wg', protocol: 'wireguard', port: '51990' },
  // The form fixes the port of an L2TP inbound itself.
  { remark: 'ui-l2tp', protocol: 'l2tp' },
  { remark: 'ui-browser', protocol: 'browser', port: '21391', fields: certificateFields },
];
const HANDED_OUT = ['OpenVPN profile', 'WireGuard config', 'L2TP account', `Username: ${CLIENT}`];

function fail(message) {
  console.error(`FAIL: ${message}`);
  process.exit(1);
}

async function saved(page, route, action) {
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.url().includes(route) && r.request().method() === 'POST'),
    action(),
  ]);
  const body = await response.text();
  if (!body.includes('"success":true')) fail(`${route} was refused: ${body.slice(0, 300)}`);
}

async function shows(what, locator, texts) {
  const text = (await locator.innerText()).replace(/\s+/g, ' ');
  for (const wanted of texts) {
    if (!text.includes(wanted)) fail(`${what} does not show "${wanted}". It shows: ${text.slice(0, 1500)}`);
  }
  console.log(`== ${what} shows ${texts.length} things to hand out`);
}

// downloaded clicks a download button and returns what the customer saved, which has to hold each of texts.
async function downloaded(what, page, button, texts) {
  const [file] = await Promise.all([page.waitForEvent('download'), button.click()]);
  const failure = await file.failure();
  if (failure) fail(`${what} (${file.suggestedFilename()}) did not download: ${failure}`);
  const body = fs.readFileSync(await file.path(), 'utf8');
  for (const wanted of texts) {
    if (!body.includes(wanted)) fail(`${what} (${file.suggestedFilename()}) has no "${wanted}". It holds: ${body.slice(0, 800)}`);
  }
  console.log(`== ${what} downloads as ${file.suggestedFilename()}`);
}

(async () => {
  if (!BASE || !USER || !PASSWORD) fail('set PANEL_URL, PANEL_USER and PANEL_PASSWORD');
  // CHROME_PATH runs it with an installed Chrome where Playwright's own cannot be fetched.
  const browser = await chromium.launch(
    process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : {},
  );
  const page = await browser.newPage({ viewport: { width: 1400, height: 1600 } });
  page.on('pageerror', (error) => fail(`the page threw: ${error.message}`));
  const dialog = () => page.locator('.ant-modal-container').last();
  const field = (label) => dialog().locator(`.ant-form-item:has(label:text-is("${label}"))`);

  await page.goto(`${BASE}/`);
  await page.fill('input[type="text"]', USER);
  await page.fill('input[type="password"]', PASSWORD);
  await page.keyboard.press('Enter');
  await page.waitForURL(/\/panel/);

  await page.goto(`${BASE}/panel/inbounds`);
  for (const inbound of INBOUNDS) {
    await page.click('button:has-text("Add Inbound")');
    await field('Remark').locator('input').fill(inbound.remark);
    await field('Protocol').locator('select').selectOption(inbound.protocol);
    if (inbound.port) await field('Port').locator('input').fill(inbound.port);
    if (inbound.fields) {
      await dialog().locator('[role=tab]:has-text("Protocol")').click();
      for (const [label, value] of Object.entries(inbound.fields())) await field(label).locator('input').fill(value);
      if (process.env.SHOT) await page.screenshot({ path: process.env.SHOT });
    }
    await saved(page, '/panel/api/inbounds/add', () => dialog().locator('button:has-text("Create")').click());
    await page.waitForSelector(`tr:has-text("${inbound.remark}")`);
    console.log(`== the form created the ${inbound.protocol} inbound`);
  }

  await page.goto(`${BASE}/panel/clients`);
  await page.click('button:has-text("Add Clients")');
  await field('Email').locator('input').fill(CLIENT);
  await dialog().locator('button:has-text("Select all")').click();
  await saved(page, '/panel/api/clients/add', () => dialog().locator('button:has-text("Create")').click());
  const row = page.locator(`tr:has-text("${CLIENT}")`).first();
  await row.waitFor();
  console.log('== the form created the client on every inbound');

  await row.locator('button[aria-label="Client Information"]').click();
  await dialog().locator('text=L2TP account').first().waitFor({ timeout: 15000 }).catch(() => {});
  await shows('the information window', dialog(), HANDED_OUT);
  const subscription = await dialog().locator('a[href*="://"]').first().getAttribute('href');
  await page.keyboard.press('Escape');

  await row.locator('button[aria-label="QR Code"]').click();
  await dialog().locator('text=L2TP account').first().waitFor({ timeout: 15000 }).catch(() => {});
  await shows('the QR window', dialog(), ['OpenVPN profile', 'WireGuard config', 'L2TP account']);
  await page.keyboard.press('Escape');

  if (!subscription) fail('the information window has no subscription address');
  // The address is built for whoever reads the window; this browser reaches the same server through the panel's host.
  const address = new URL(subscription);
  address.hostname = new URL(BASE).hostname;
  const customer = await browser.newPage({ viewport: { width: 1200, height: 1600 }, acceptDownloads: true });
  const answer = await customer.goto(address.toString());
  if (answer.status() !== 200) fail(`the subscription page answered ${answer.status()} at ${address}`);
  // The page has a tab of its own for each kind of config the account holds, by id whatever its language.
  const panel = customer.locator('#sub-panel');
  const tab = async (kind) => {
    await customer.click(`#sub-tab-${kind}`);
    await customer.locator(`#sub-tab-${kind}[aria-selected="true"]`).waitFor();
    return panel;
  };
  await shows('the OpenVPN tab', await tab('openvpn'), [CLIENT]);
  await downloaded('its OpenVPN profile', customer, panel.locator('button[aria-label$=".ovpn"]').first(), ['client', 'remote ', '<ca>']);
  await tab('wireguard');
  await downloaded('its WireGuard config', customer, panel.locator('button[aria-label$=".conf"]').first(), ['[Interface]', 'PrivateKey', '[Peer]']);
  await shows('the L2TP tab', await tab('l2tp'), ['L2TP/IPsec PSK', CLIENT]);

  // A tunnel test link is made from the Tunnels page and withdrawn there.
  await page.goto(`${BASE}/panel/tunnels`);
  await page.click('button:has-text("Make a test link")');
  await field('This panel\'s address').locator('input').fill(`${BASE}/`);
  await field('This server\'s IPv4').locator('input').fill('192.0.2.10');
  await saved(page, '/panel/api/tunnels/bench/link', () => dialog().locator('button:has-text("Make the link")').click());
  const code = await dialog().locator('textarea').inputValue();
  if (!code.startsWith('manifold-tunnel-test://')) fail(`the test link window shows "${code.slice(0, 80)}"`);
  await page.keyboard.press('Escape');
  await page.locator('text=Waiting for the other server to run this link').waitFor();
  await saved(page, '/panel/api/tunnels/bench/cancel', () => page.click('button:has-text("Withdraw the link")'));
  console.log('== the tunnel test link was made and withdrawn from the Tunnels page');

  await browser.close();
  console.log('PASS');
})().catch((error) => fail(error.message.slice(0, 800)));
