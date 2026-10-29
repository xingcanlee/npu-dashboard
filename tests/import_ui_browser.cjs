/* Optional browser integration test. All imports target a temporary config. */
const assert = require('node:assert/strict');
const {chromium} = require('playwright');

async function main() {
  const base = process.argv[2];
  assert(base, 'Provide the isolated test server URL');
  const browser = await chromium.launch({headless: true, channel: process.env.PLAYWRIGHT_CHANNEL || 'msedge'});
  try {
    const page = await browser.newPage({viewport: {width: 1360, height: 1000}});
    const pageErrors = [];
    page.on('pageerror', error => pageErrors.push(error.message));
    const control = name => page.locator('#npu-import-' + name);
    const csvFile = (ip = '192.0.2.10') => ({
      name: 'environments.csv', mimeType: 'text/csv',
      buffer: Buffer.from('IP,账号,密码,备注\n' + ip + ',operator,fixture-browser-password,"Lab <img src=x onerror=""window.importXSS=1"">"\n'),
    });
    async function preview() {
      await control('preview').click();
      await page.waitForFunction(() => !document.getElementById('npu-import-start').disabled);
      assert.equal(await control('preview-rows').locator('tr').count(), 1);
    }
    async function finished() {
      await page.waitForFunction(() => document.getElementById('npu-import-message').textContent.includes('导入完成'));
      assert.match(await control('progress-text').innerText(), /成功 1 台/);
    }

    await page.goto(base, {waitUntil: 'domcontentloaded'});
    await page.locator('#devbtn').click();
    await control('open').click();
    await control('file').waitFor({state: 'visible'});
    assert.equal(await control('start').isDisabled(), true);
    assert.equal(await control('preview').isDisabled(), true);
    await page.locator('.npu-import-advanced summary').click();
    await control('skip').check();
    await control('file').setInputFiles(csvFile());
    await preview();
    assert.match(await control('preview-rows').innerText(), /192\.0\.2\.10/);
    assert.match(await control('preview-rows').innerText(), /<img src=x/);
    assert.equal(await control('preview-rows').locator('img').count(), 0);
    assert.equal(await page.evaluate(() => window.importXSS), undefined);
    assert(!((await page.locator('body').innerText()).includes('fixture-browser-password')));

    // Changing a validated option must invalidate the consumed preview.
    await control('header').fill('2');
    assert.equal(await control('start').isDisabled(), true);
    assert.equal(await control('preview-area').isHidden(), true);
    await control('header').fill('1');
    await preview();
    if (process.env.IMPORT_UI_SCREENSHOT) {
      await page.screenshot({path: process.env.IMPORT_UI_SCREENSHOT, fullPage: true});
    }
    await control('start').click();
    await finished();
    await control('close').click();
    await page.waitForFunction(() => document.getElementById('dev-list').textContent.includes('192.0.2.10'));
    assert.match(await page.locator('#dev-list').innerText(), /operator/);

    // A known 410 response permits a fresh preview instead of locking the UI.
    await control('open').click();
    await control('file').setInputFiles(csvFile('192.0.2.11'));
    await preview();
    const expired = async route => route.fulfill({status: 410, contentType: 'application/json',
      body: JSON.stringify({ok: false, message: '预览已过期，请重新预览。'})});
    await page.route('**/api/import/start', expired);
    await control('start').click();
    await page.waitForFunction(() => document.getElementById('npu-import-message').textContent.includes('已过期'));
    assert.equal(await control('file').isEnabled(), true);
    assert.equal(await control('start').isDisabled(), true);
    await page.unroute('**/api/import/start', expired);

    // Lose only the start response after the server has accepted the task.
    // Recovering the reserved job ID must not resubmit the password/install.
    await preview();
    let submissions = 0;
    const loseResponse = async route => {
      submissions += 1;
      await route.fetch();
      await route.abort('failed');
    };
    await page.route('**/api/import/start', loseResponse);
    await control('start').click();
    await control('recover').waitFor({state: 'visible'});
    assert.equal(await control('start').isDisabled(), true);
    await control('recover').click();
    await finished();
    assert.equal(submissions, 1);
    await page.unroute('**/api/import/start', loseResponse);

    // Missing required columns show a safe error without enabling commit.
    await control('file').setInputFiles({name: 'invalid.csv', mimeType: 'text/csv',
      buffer: Buffer.from('IP,账号\n192.0.2.12,operator\n')});
    await control('preview').click();
    await page.waitForFunction(() => document.getElementById('npu-import-message').textContent.includes('缺少必需表头'));
    assert.equal(await control('start').isDisabled(), true);

    await page.setViewportSize({width: 375, height: 812});
    const bounds = await page.locator('.npu-import-dialog').boundingBox();
    assert(bounds.x >= 0 && bounds.x + bounds.width <= 376, 'Import dialog overflows mobile viewport');
    await control('file').setInputFiles(csvFile('192.0.2.12'));
    await preview();
    const table = page.locator('#npu-import-preview-area .npu-import-table-wrap');
    assert(await table.evaluate(node => node.scrollWidth >= node.clientWidth));
    await control('close').click();
    assert.equal(await page.locator('#npu-import-overlay').isHidden(), true);
    assert.deepEqual(pageErrors, []);
    const response = await page.request.get(base + '/api/devices');
    const devices = (await response.json()).devices;
    assert.deepEqual(devices.map(device => device.ip).sort(), ['192.0.2.10', '192.0.2.11', '192.0.2.99']);
    console.log('Browser checks passed: preview, invalidation, XSS, import, refresh, expiry, recovery and mobile layout.');
  } finally {
    await browser.close();
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
