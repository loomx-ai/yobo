const chinese = require("../../../shared/test-data/chinese.json");
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawn } = require('node:child_process');
const readline = require('node:readline');

// Runs inside the built renderer, using the same catalog and image as the Apps dialog.
async function inspectConnectorArtwork({ cells, size, width, height }) {
  const headers = { Authorization: 'Bearer ' + sessionStorage.getItem('yobo-token') };
  const apps = await fetch('/v1/connector-apps', { headers }).then(response => response.json());
  const ids = apps.filter(app => app.catalogDriven).map(app => app.id);
  const image = new Image();
  image.src = document.querySelector('[data-app=github] svg image').getAttribute('href');
  await image.decode();
  if (image.naturalWidth !== width || image.naturalHeight !== height) throw Error('Atlas dimensions do not match artwork');
  const canvas = document.createElement('canvas');
  canvas.width = canvas.height = size;
  const context = canvas.getContext('2d', { willReadFrequently: true });
  const blank = canvas.toDataURL();
  const marks = new Map();
  for (const id of ids) {
    const cell = cells[id];
    if (cell?.length !== 2 && cell?.length !== 4) throw Error('Missing connector icon: ' + id);
    for (let i = 0; i < cell.length; i += 2) {
      const x = cell[i], y = cell[i + 1];
      if (!Number.isInteger(x) || !Number.isInteger(y) || x < 0 || y < 0 || x + size > width || y + size > height) {
        throw Error('Out-of-bounds connector icon: ' + id);
      }
      context.clearRect(0, 0, size, size);
      context.drawImage(image, x, y, size, size, 0, 0, size, size);
      const tile = canvas.toDataURL();
      if (tile === blank) throw Error('Empty connector icon: ' + id);
      if (!marks.has(tile)) marks.set(tile, new Set());
      marks.get(tile).add(id);
    }
  }
  const shared = [...marks.values()].filter(group => group.size > 1).map(group => [...group]);
  return { count: ids.length, shared };
}

test('built desktop uses local skills without an account and gates cloud connections', async () => {
  const { app, BrowserWindow } = require('electron');
  app.on('window-all-closed', () => {});
  const root = path.resolve(__dirname, '../../../..');
  const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'yobo-connectors-native-'));
  let win, service;
  const errors = [];
  try {
    const { serverName } = require('../../main/service.cjs');
    service = spawn(path.join(root, 'dist', serverName), ['--data-dir', profile, '--static', path.join(root, 'apps/dist')], { stdio: ['ignore', 'pipe', 'pipe'] });
    service.stderr.on('data', (data) => errors.push(data.toString()));
    const session = await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(Error('Backend startup timed out')), 15000);
      readline.createInterface({ input: service.stdout }).once('line', (line) => { clearTimeout(timer); resolve(JSON.parse(line)); });
      service.once('error', (e) => { clearTimeout(timer); reject(e); });
    });
    await app.whenReady();
    const { ipcMain, systemPreferences } = require('electron');
    const preload = path.join(root, 'apps/desktop/preload.cjs');
    const macReads = [];
    const macSettings = [];
    ipcMain.handle('yobo-menu-locale', () => undefined);
    ipcMain.handle('loomx-sign-in', () => ({}));
    ipcMain.handle('take-assistant-notification-click', () => undefined);
    ipcMain.handle('take-device-notification-click', () => undefined);
    ipcMain.handle('mac-app-access', () => {
      macReads.push(true);
      return { screen: systemPreferences.getMediaAccessStatus('screen'),
        accessibility: systemPreferences.isTrustedAccessibilityClient(false) ? 'granted' : 'not-determined' };
    });
    ipcMain.handle('mac-app-settings', (_event, permission) => { macSettings.push(permission); });
    win = new BrowserWindow({ show: true, width: 1100, height: 800, webPreferences: { preload } });
    win.webContents.on('console-message', (event) => { if (event.level === 'error') errors.push(event.message); });
    await win.loadURL(session.url + '/#token=' + encodeURIComponent(session.token));
    win.webContents.debugger.attach("1.3");
    await win.webContents.debugger.sendCommand("Emulation.setFocusEmulationEnabled", { enabled: true });
    const run = (script) => win.webContents.executeJavaScript(script);
    const wait = (predicate) => run(`new Promise((resolve,reject)=>{const start=Date.now();const check=()=>{if(${predicate})resolve();else if(Date.now()-start>10000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(check,25)};check()})`);
    await wait("document.querySelector('.sidebar-bottom>.icon-button')");
    const inset = process.platform === 'darwin';
    assert.equal(await run("document.documentElement.hasAttribute('data-inset-titlebar')"), inset);
    assert.equal(await run("getComputedStyle(document.querySelector('.sidebar-top')).paddingLeft"), inset ? '85px' : '4px');
    assert.equal(await run("getComputedStyle(document.querySelector('.sidebar-top')).webkitAppRegion === 'drag'"), inset);
    await run(`(async()=>{const h={Authorization:'Bearer '+sessionStorage.getItem('yobo-token'),'Content-Type':'application/json'};const s=await fetch('/v1/state',{headers:h}).then(r=>r.json());await fetch('/v1/settings',{method:'PUT',headers:h,body:JSON.stringify({...s.state.settings,language:'zh-CN',theme:'light'})})})()`);
    await wait("document.documentElement.lang==='zh-CN'");
    await run("document.querySelector('.sidebar-bottom>.icon-button').focus();document.querySelector('.sidebar-bottom>.icon-button').click()");
    if (process.platform === 'darwin') {
      await wait("document.querySelector('[data-app=this-mac]')");
      await run("document.querySelector('[data-app=this-mac] .connector-app-details').click()");
      await wait("document.querySelectorAll('.connector-account-header').length===2");
      await run("document.querySelectorAll('.connector-account-header button').forEach((button) => button.click())");
      assert.deepEqual(macSettings, ['screen', 'accessibility']);
      const readsBeforeFocus = macReads.length;
      await run("window.dispatchEvent(new Event('focus'));window.desktop.macAppAccess()");
      assert.ok(macReads.length > readsBeforeFocus + 1, 'device access is rechecked on return');
      await run("document.querySelector('.connector-toolbar button:first-child').click()");
    }
    await wait("document.querySelector('[data-app=yobo-writing]')");
    const atlas = require('../../src/features/connectors/icon-atlas.json');
    const { count, shared } = await run(`(${inspectConnectorArtwork})(${JSON.stringify(atlas)})`);
    assert.ok(count > 0, 'The local catalog must include connector apps');
    // Only connectors for the same brand may share artwork.
    const families = require('../fixtures/connector-shared-marks.json');
    for (const group of shared) {
      assert.ok(families.some(family => group.every(id => family.includes(id))), `Unexpected shared icon: ${group.join(', ')}`);
    }
    console.log(`Checked built artwork for ${count} connectors.`);
    await run(`{
      const search = document.querySelector('.connector-search input');
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(search, 'xingdongxiang');
      search.dispatchEvent(new Event('input', { bubbles: true }));
    }`);
    await wait("document.querySelectorAll('.connector-app-row').length===1");
    await run("document.querySelector('[data-app=yobo-writing] .connector-app-details').click()");
    await wait("document.querySelector('[data-skill=meeting-notes][open]')");
    assert.equal(await run("document.querySelector('[data-skill] button').disabled"), true);
    await run("document.querySelector('.connector-detail-actions .primary').click()");
    await wait("!document.querySelector('[data-skill] button')?.disabled");
    const output = path.join(root, 'dist/connector-evidence');
    fs.mkdirSync(output, { recursive: true });
    fs.writeFileSync(path.join(output, 'apps-skill-zh.png'), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('[data-skill] button').click()");
    await wait("!document.querySelector('dialog') && document.activeElement.getAttribute('role')==='textbox'");
    assert.match(await run("document.querySelector('[role=textbox]').textContent"), /\p{Script=Han}/u);
    assert.equal(await run("document.querySelectorAll('.connector-selection-chip').length"), 1);
    await run("document.querySelector('.sidebar-bottom>.icon-button').click()");
    await run("document.querySelector('.connector-toolbar button:first-child').click()");
    await run("document.querySelector('.connector-connected-filter').click()");
    await wait("document.querySelector('[data-app=yobo-writing]')");
    await run("document.querySelector('[data-app=yobo-writing] .connector-app-details').click();void (window.confirm=()=>true)");
    await run("document.querySelector('.connector-detail-actions summary').click()");
    await run("document.querySelector('.connector-remove-app').click()");
    await wait("document.querySelector('[data-skill] button').disabled");
    await run("document.querySelector('.connector-toolbar button:first-child').click()");
    await wait("!document.querySelector('[data-app=yobo-writing]')");
    await run("document.querySelector('.connector-toolbar button:first-child').click()");
    const labels = require('../../../shared/locales/zh-CN.json');
    const status = (app) => run(`document.querySelector('[data-app=${app}] .connector-row-status').textContent`);
    assert.equal(await status('github'), labels.Connect);
    assert.equal(await status('yobo-writing'), labels['View details']);
    if (process.platform === 'darwin') assert.equal(await status('this-mac'), labels['View details']);
    fs.writeFileSync(path.join(output, 'apps-catalog-zh.png'), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('[data-app=github] .connector-row-status').click()");
    await wait("document.querySelector('.sign-in-screen[open] .sign-in-cancel:not(:disabled)')");
    assert.equal(await run("document.querySelector('dialog').getAttribute('aria-label')"), `${chinese["Sign in"]} LoomX`);
    assert.equal(await run("document.querySelectorAll('.connector-app-row,.connector-link-form').length"), 0);
    assert.equal(await run("document.querySelector('.profile-guest').textContent.trim()"), '');
    await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
    fs.writeFileSync(path.join(output, 'sign-in-gate-zh.png'), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('.sign-in-cancel').click()");
    await wait("!document.querySelector('dialog')");
    assert.deepEqual(errors, []);
    console.log('Verified pinyin skill discovery, installation, editable chat draft, removal, and cloud sign-in using the built renderer and real Go API.');
  } catch (error) { console.error(error, errors); process.exitCode = 1; throw error; }
  finally {
    win?.destroy();
    if (service && service.exitCode === null) { const stopped = new Promise((resolve) => service.once('exit', resolve)); service.kill('SIGTERM'); await stopped; }
    fs.rmSync(profile, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
