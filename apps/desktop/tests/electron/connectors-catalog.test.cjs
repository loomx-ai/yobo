const chinese = require("../../../shared/test-data/chinese.json");
const zh = require("../../../shared/locales/zh-CN.json");
const languageNames = require("../../../shared/locales/language-names.json");
const assert = require('node:assert/strict');
const test = require('node:test');
const path = require('node:path');
const { readFileSync } = require('node:fs');
const { gzipSync, gunzipSync } = require('node:zlib');

test('hosted catalog opens a new provider and links only the selected account tools', async () => {
  const { app, BrowserWindow } = require('electron');
  const { createServer } = await import('vite');
  let server, win, linked, githubLink, replacedGitHub, access, sequence = 1, catalogRequests = 0, slackAttempts = 0;
  let finishAccess;
  const accessHeld = new Promise((resolve) => { finishAccess = resolve; });
  let startCatalog, releaseCatalog;
  const catalogStarted = new Promise((resolve) => { startCatalog = resolve; });
  const catalogHeld = new Promise((resolve) => { releaseCatalog = resolve; });
  let startRemoval, releaseRemoval;
  const removalStarted = new Promise((resolve) => { startRemoval = resolve; });
  const removalHeld = new Promise((resolve) => { releaseRemoval = resolve; });
  const refreshedSummary = 'Updated GitHub catalog entry';
  const iconRequests = [];
  const labelRequests = [];
  const events = new Set();
  let updates;
  const created = new Date().toISOString();
  const read = 'read.slack.conversations_members';
  const write = 'call.slack.send_message';
  const { adyen: adyenCopy, netease_mail: neteaseCopy } = JSON.parse(gunzipSync(readFileSync(path.resolve(__dirname, '../../../../server/assets/connector_copy.json.gz'))));
  const adyenTools = Object.fromEntries(Object.keys(adyenCopy.tools).map(id => [id, { en: 'Retrieve details for this Adyen account.' }]));
  const adyenNote = 'Adyen Management API environment for this key. Use test for Customer Area test keys or live for live Customer Area keys.';
  let failed = false;
  const verificationAlias = 'GitHub OAuth permission verification';
  const youtubeTools = {
    'read.youtube.search': { 'zh-CN': `${chinese["Search videos"]}、${chinese["Channels and playlists"]}。` },
    'read.youtube.list_video_categories': { en: 'List YouTube video categories.' },
    ...Object.fromEntries(Array.from({ length: 11 }, (_, i) => ['call.youtube.fixture_' + i, { en: 'Fixture action' }])),
  };
  const youtubeSummary = {
    en: 'Search and publish videos, and manage playlists.',
    'zh-CN': `${chinese["Search and publish videos"]}\uff0c${chinese["Manage playlists"]}\u3002`,
  };
  const account = { userId: 'owner', email: 'owner@example.test', signingIn: false };
  const runtimes = [];
  const state = {
    appInstalls: [{ id: 'github', enabled: true, revision: 1 }],
    connections: [], connectionGrants: [], connectionRequests: [], connectorIntents: [], connectorReceipts: [],
    settings: { workdir: '/tmp', theme: 'light', language: 'en' },
    bots: [{ id: 'bot', name: 'Test Bot', role: 'Helper', instructions: '', engine: 'codex', model: '', color: 'blue' }],
    conversations: [{ id: 'chat', botId: 'bot', workdir: '/tmp', created }],
    messages: [], runs: [], files: [], tools: [], approvals: [], routines: [], workItems: [], deliveries: [],
  };
  try {
    server = await createServer({ configFile: path.resolve(__dirname, '../../../vite.config.ts'), server: { port: 5190, strictPort: false, proxy: {} }, logLevel: 'warn',
      plugins: [{ name: 'hosted-catalog-fixture', configureServer(vite) {
        vite.middlewares.use(async (req, res, next) => {
          const labelAsset = req.url.match(/\/(connector-(?:tool|detail)-labels\.json)$/)?.[1];
          if (labelAsset) labelRequests.push(labelAsset);
          if (req.url.endsWith('/connector_copy.json.gz')) {
            res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Encoding': 'gzip' });
            res.end(gzipSync(JSON.stringify({ adyen: adyenCopy, netease_mail: neteaseCopy })));
            return;
          }
          if (req.url === '/fixture-icon.gif') {
            res.setHeader('Content-Type', 'image/gif');
            res.end(Buffer.from('R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==', 'base64'));
            return;
          }
          if (!req.url.startsWith('/v1/')) return next();
          if (req.url.startsWith('/v1/events')) {
            res.writeHead(200, { 'Content-Type': 'text/event-stream' }); res.write(': connected\n\n');
            events.add(res); req.on('close', () => events.delete(res)); return;
          }
          let value = {};
          if (String(req.url).split("?")[0] === '/v1/state') value = { sequence, streams: {}, runtimes, state };
          if (req.url.endsWith('/models')) value = [{ id: 'original', label: 'Original model' }];
          if (req.url === '/v1/account') value = account;
          if (req.url === '/v1/connector-apps') {
            if (++catalogRequests === 1) {
              startCatalog();
              await catalogHeld;
              res.writeHead(503, { 'Content-Type': 'application/json' });
              res.end(JSON.stringify({ error: 'Catalog temporarily offline' })); return;
            }
            value = [
              { id: 'github', name: 'GitHub', homepageUrl: 'https://github.com', categories: ['Developer Tools'], catalogDriven: true, connectable: true, installed: state.appInstalls[0].enabled,
                summary: state.appInstalls[0].enabled ? undefined : { en: refreshedSummary }, actions: [] },
              { id: 'slack', name: 'Slack', iconUrl: 'https://icons.example.test/slack.png', categories: ['Communication', 'Productivity'], catalogDriven: true, connectable: true, installed: !!linked, actions: [] },
              { id: '126', name: `126 ${chinese["Mailbox"]}`, available: false, actions: [] },
              { id: '163', name: `163 ${chinese["Mailbox"]}`, available: false, actions: [] },
              { id: 'netease_mail', name: 'NetEase Mail', categories: ['Communication', 'Productivity'], catalogDriven: true, connectable: true, actions: [] },
              { id: 'apify', name: 'Apify', homepageUrl: 'https://apify.com', categories: ['Developer Tools', 'Data'], catalogDriven: true, connectable: true, actions: [] },
              { id: 'youtube', name: 'YouTube', homepageUrl: 'https://www.youtube.com/', categories: ['Design & Media', 'Social'], summary: youtubeSummary, catalogDriven: true, actions: [] },
              { id: 'future_app', name: 'Future App', iconUrl: 'https://icons.example.test/future.png', categories: ['Cross-border E-commerce'], catalogDriven: true, available: true, actions: [] },
              { id: 'broken_icon', name: 'Broken Icon', iconUrl: 'https://icons.example.test/broken.png', catalogDriven: true, available: true, actions: [] },
              { id: 'adyen', name: 'Adyen', catalogDriven: true, connectable: true, actions: [] },
              ...Array.from({ length: 98 }, (_, i) => ({ id: `fixture_app_${i + 1}`, name: `Fixture App ${i + 1}`, actions: [] })),
            ];
          }
          if (req.url === '/v1/connector-apps/slack/setup') value = { id: 'slack', methods: [
            { type: 'oauth2', label: 'OAuth', managed: true, fields: [{ id: 'clientId', label: 'Client ID' }], actions: [read, write] },
            { type: 'api_key', label: 'API Key', fields: [{ id: 'apiKey', label: 'Slack token', required: true, secret: true, inputType: 'password' }], actions: [read, write] },
          ] };
          if (req.url === '/v1/connector-apps/github/install' && req.method === 'DELETE') {
            state.appInstalls[0] = { id: 'github', enabled: false, revision: 2 };
            sequence++;
            for (const response of events) response.write('data: {}\n\n');
            startRemoval();
            await removalHeld;
          }
          if (req.url === '/v1/connector-apps/github/setup') value = { id: 'github', methods: [
            { type: 'oauth2', label: 'OAuth', managed: true, defaultActions: ['read.github.get_repository', 'call.github.create_issue'], actions: ['read.github.get_repository', 'call.github.create_issue', 'call.github.delete_file'] },
            { type: 'api_key', label: 'Personal access token', fields: [{ id: 'apiKey', label: 'Personal access token', required: true, secret: true, inputType: 'password' }],
              defaultActions: ['read.github.get_repository'], actions: ['read.github.get_repository', 'call.github.create_issue'] },
            { type: 'custom_credential', label: 'GitHub App installation', actions: ['read.github.get_repository'] },
          ] };
          if (req.url === '/v1/connector-apps/apify/setup') value = { id: 'apify', categories: ['Developer Tools', 'Data'], methods: [
            { type: 'api_key', label: 'API Token', actions: ['read.apify.get_actor', 'read.apify.get_current_user', 'read.apify.get_dataset_items', 'read.apify.get_run', 'call.apify.run_actor'] },
          ] };
          if (req.url === '/v1/connector-apps/netease_mail/setup') value = { id: 'netease_mail', methods: [
            { type: 'custom_credential', label: 'Client authorization code', actions: Object.keys(neteaseCopy.tools) },
          ] };
          if (req.url === '/v1/connector-apps/adyen/setup') value = {
            id: 'adyen', description: 'Enterprise payment processing', categories: ['Finance'], tools: adyenTools,
            methods: [{ type: 'api_key', label: 'API Key', actions: Object.keys(adyenTools), fields: [
              { id: 'environment', label: 'Environment', description: adyenNote, inputType: 'text' },
            ] }],
          };
          if (req.url === '/v1/connector-apps/youtube/setup') value = {
            id: 'youtube', methods: [], tools: youtubeTools,
            summary: youtubeSummary,
            overview: { 'zh-CN': `${chinese["View video comments"]}，${chinese["Organize audience questions"]}。` },
          };
          if (req.url === '/v1/connector-apps/slack/links') {
            let raw = ''; for await (const chunk of req) raw += chunk;
            if (++slackAttempts === 1) {
              res.writeHead(503, { 'Content-Type': 'application/json' });
              res.end(JSON.stringify({ error: 'This connection method is not available' })); return;
            }
            linked = JSON.parse(raw);
            value = { id: 'attempt', status: 'pending', expires: created };
          }
          if (req.url === '/v1/connector-links/attempt') {
            state.connections = [{ id: 'slack-account', appId: 'slack', alias: 'Slack test', subject: 'U01', status: 'active', revision: 1, canRead: true, canSend: true, actions: linked.actions, created }];
            sequence++;
            value = { id: 'attempt', status: 'connected', connectionId: 'slack-account', expires: created };
          }
          if (req.url === '/v1/connector-apps/github/links') {
            let raw = ''; for await (const chunk of req) raw += chunk;
            githubLink = JSON.parse(raw);
            value = { id: 'github-attempt', status: 'pending', expires: created };
          }
          if (req.url === '/v1/connector-links/github-attempt') {
            assert.equal(githubLink.replaceConnectionId, 'github-old');
            Object.assign(state.connections.find((c) => c.id === 'github-old'), { revision: 2, actions: githubLink.actions });
            replacedGitHub = true;
            sequence++;
            value = { id: 'github-attempt', status: 'connected', connectionId: 'github-old', expires: created };
          }
          if (req.url === '/v1/connection-requests/access/resolve') {
            let raw = ''; for await (const chunk of req) raw += chunk;
            access = JSON.parse(raw);
            await accessHeld;
            state.connectionRequests = [];
            sequence++;
          }
          res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify(value));
        });
      } }],
    });
    await server.listen(); await app.whenReady();
    win = new BrowserWindow({ show: true, width: 1100, height: 780, webPreferences: { backgroundThrottling: false } });
    const base = `http://127.0.0.1:${server.httpServer.address().port}`;
    win.webContents.session.webRequest.onBeforeRequest({ urls: ['https://icons.example.test/*'] }, ({ url }, callback) => {
      iconRequests.push(new URL(url).pathname);
      callback(url.endsWith('/broken.png') ? { cancel: true } : { redirectURL: base + '/fixture-icon.gif' });
    });
    await win.loadURL(base);
    const run = (script) => win.webContents.executeJavaScript(script).catch((cause) => {
      throw new Error(`Renderer script failed: ${script}`, { cause });
    });
    const trigger = (label) => `document.querySelector(${JSON.stringify(`.select-trigger[aria-label="${label}"]`)})`;
    const menu = '.select-menu:popover-open';
    const options = `[...document.querySelectorAll('${menu} [role=option]')]`;
    const choose = (label) => run(`${options}.find(option=>option.textContent.trim()===${JSON.stringify(label)}).click()`);
    const key = (keyCode) => {
      win.webContents.sendInputEvent({ type: 'keyDown', keyCode });
      win.webContents.sendInputEvent({ type: 'keyUp', keyCode });
    };
    const wait = (predicate) => run(`new Promise((resolve,reject)=>{const start=Date.now();const check=()=>{if(${predicate})resolve();else if(Date.now()-start>10000)reject(Error(${JSON.stringify(predicate)}));else setTimeout(check,25)};check()})`);
    await wait("document.querySelector('[aria-label=Apps]') && document.querySelector('.profile-name')");
    await catalogStarted;
    updates = setInterval(() => {
      sequence++;
      for (const response of events) response.write('data: {}\n\n');
    }, 60);
    await run("document.querySelector('[aria-label=Apps]').click()");
    const row = (name) => `[...document.querySelectorAll('.connector-app-row')].find(b=>b.querySelector('strong').textContent===${JSON.stringify(name)})`;
    await wait(`${row('Slack')}?.querySelector('svg image') && ${row('Slack')}.querySelector('.connector-row-status').textContent==='Connect'`);
    assert.equal(await run("document.querySelector('.connector-notice')"), null, 'loading local metadata does not announce an availability check');
    assert.equal(await run(`${row('Slack')}.querySelector('.connector-app-copy small').textContent`), 'Team messages, channels, and conversations.');
    const atlas = require('../../src/features/connectors/icon-atlas.json');
    for (const [name, id] of [['GitHub', 'github'], ['Gmail', 'gmail'], ['NetEase Mail', 'netease_mail'], ['Slack', 'slack']]) {
      const artwork = await run(`(async () => {
        const tile = ${row(name)}.querySelector('svg image');
        const image = new Image();
        image.src = tile.getAttribute('href');
        await image.decode();
        return [image.naturalWidth, image.naturalHeight, tile.parentNode.getAttribute('viewBox')];
      })()`);
      const [x, y] = atlas.cells[id];
      assert.deepEqual(artwork, [atlas.width, atlas.height, `${x} ${y} ${atlas.size} ${atlas.size}`], name);
    }
    assert.equal(catalogRequests, 1, 'the modal reuses the running background request');
    releaseCatalog();
    await wait("Array.from(document.querySelectorAll('.connector-notice button')).some(b=>b.textContent==='Retry')");
    assert.equal(catalogRequests, 1, 'workspace updates must not restart the catalog request');
    await run("document.querySelector('.connector-notice button').click()");
    await wait(`${row('Future App')}?.querySelector('img')?.naturalWidth > 0`);
    await wait(`${row('Broken Icon')}?.querySelector('.lucide-plug')`);
    assert.equal(catalogRequests, 2, 'only an explicit retry should reload the catalog');
    assert.equal(await run(`${row('YouTube')}.querySelector('.connector-app-copy small').textContent`), youtubeSummary.en);
    const appNames = () => run("[...document.querySelectorAll('.connector-app-row strong')].map(e=>e.textContent)");
    const enterSearch = (selector, term) => run(`(() => {
      const input = document.querySelector(${JSON.stringify(selector)});
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, ${JSON.stringify(term)});
      input.dispatchEvent(new Event('input', { bubbles: true }));
    })()`);
    const searchApps = (term) => enterSearch('.connector-search input', term);
    assert.deepEqual((await appNames()).slice(0, 7), ['GitHub', 'NetEase Mail', 'Slack', 'Apify', 'YouTube', 'Future App', 'Broken Icon']);
    assert.equal((await appNames()).length, 48, 'only the first batch is rendered on open');
    assert.ok(!await run("document.querySelector('.connector-body').textContent.includes('Show more apps')"));
    await searchApps('Fixture App 98');
    assert.deepEqual(await appNames(), ['Fixture App 98'], 'search finds apps beyond the first batch');
    await searchApps('');
    const scrollNearEnd = () => run("(() => { const body = document.querySelector('.connector-body'); body.scrollTop = body.scrollHeight - body.clientHeight - 100; })()");
    await scrollNearEnd();
    await wait("document.querySelectorAll('.connector-app-row').length===96");
    await scrollNearEnd();
    await wait(`${row('Fixture App 98')}`);
    assert.equal((await appNames()).length, 106, 'scrolling appends all remaining local results');
    assert.equal(catalogRequests, 2, 'scrolling does not request more catalog data');
    assert.ok(await run(`Boolean(${row('Slack')}.querySelector('svg image'))`));
    assert.ok(!iconRequests.includes('/slack.png'), 'packaged icons take precedence over the online URL');
    assert.equal(await run("document.querySelector('.connector-error')"), null);
    await searchApps('126');
    await wait("document.querySelectorAll('.connector-app-row').length===1 && document.querySelector('.connector-app-row').textContent.includes('NetEase Mail')");
    await searchApps('');
    assert.equal((await appNames()).length, 48, 'clearing a search returns to the first batch');
    assert.equal(await run("document.querySelector('.connector-body').scrollTop"), 0);
    const pick = (name) => run(`Array.from(document.querySelectorAll('.connector-categories > button')).find(b=>b.textContent===${JSON.stringify(name)}).click()`);
    await pick('Developer Tools');
    assert.deepEqual(await appNames(), ['GitHub', 'Apify']);
    await pick('Data');
    assert.deepEqual(await appNames(), ['Apify'], 'an app matches each OpenConnector category');
    await searchApps('manage playlists');
    await wait("document.querySelector('.connector-empty')?.textContent==='No matching apps.'");
    await pick('All apps');
    assert.deepEqual(await appNames(), ['YouTube'], 'description matches respect the selected category');
    await searchApps('');
    await run(`${trigger('More')}.click()`);
    await choose('Social');
    assert.deepEqual(await appNames(), ['YouTube']);
    assert.equal(await run(`${trigger('More')}.textContent.trim()`), 'Social');
    await run("document.querySelector('.connector-connected-filter').click()");
    assert.equal(await run("document.querySelector('.connector-categories')"), null);
    await run("document.querySelector('[aria-label=\"Back to apps\"]').click()");
    await pick('All apps');
    assert.ok((await appNames()).includes('Broken Icon'), 'all apps includes entries without a category');
    clearInterval(updates);
    const backToCatalog = () => run("document.querySelector('[aria-label=\"Back to apps\"]').click()");
    const action = (label) => `[...document.querySelectorAll('.connector-detail-actions button')].find(b=>b.textContent.trim()===${JSON.stringify(label)})`;
    const debuggerClient = win.webContents.debugger;
    debuggerClient.attach('1.3');
    const setMotion = async (value) => {
      await debuggerClient.sendCommand('Emulation.setEmulatedMedia', {
        features: [{ name: 'prefers-reduced-motion', value }],
      });
      await wait(`matchMedia('(prefers-reduced-motion: ${value})').matches`);
    };
    await setMotion('no-preference');
    await run(`window.confirm = () => true; ${row('GitHub')}.querySelector('.connector-app-details').click()`);
    await run("document.querySelector('.connector-detail-actions summary').click()");
    await run(`${action('Remove app')}.click()`);
    await removalStarted;
    await backToCatalog();
    await run(`${row('Slack')}.querySelector('.connector-app-details').click()`);
    await wait("document.querySelector('.connector-add-account:not(:disabled)')");
    assert.equal(await run("!!document.querySelector('.connector-link-form')"), false, 'the card opens details');
    assert.equal(await run(`document.querySelector('.connector-feature-row .connector-icon svg')?.getAttribute('viewBox')`),
      [...atlas.cells.slack.slice(0, 2), atlas.size, atlas.size].join(' '), 'the connector row uses Slack artwork');
    await backToCatalog();
    await wait(`${row('GitHub')}?.querySelector('.connector-app-copy small').textContent===${JSON.stringify(refreshedSummary)}`);
    assert.ok(await run(`document.activeElement === ${row('Slack')}.querySelector('.connector-app-details')`), 'back restores focus to the catalog row');
    await run(`${row('GitHub')}.querySelector('.connector-app-details').click()`);
    const removing = action('Removing app…');
    await run("document.querySelector('.connector-detail-actions summary').click()");
    const removalProgress = () => run(`(() => {
      const button = ${removing};
      const icon = button.querySelector('svg');
      return { disabled: button.disabled, busy: button.getAttribute('aria-busy'), visible: icon.checkVisibility(),
        animation: getComputedStyle(icon).animationName,
        running: icon.getAnimations().some(animation => animation.animationName === 'spin' && animation.playState === 'running') };
    })()`);
    assert.deepEqual(await removalProgress(), { disabled: true, busy: 'true', visible: true, animation: 'spin', running: true },
      'the app still shows animated removal progress after the catalog refreshes');
    await setMotion('reduce');
    assert.deepEqual(await removalProgress(), { disabled: true, busy: 'true', visible: true, animation: 'none', running: false },
      'reduced motion keeps removal progress visible without spinning');
    debuggerClient.detach();
    releaseRemoval();
    await wait(`!${removing} && !${action('Remove app')} && !document.querySelector('.connector-add-account').disabled`);
    await backToCatalog();
    await run(`${row('Slack')}.querySelector('.connector-row-status').click()`);
    await wait(`${trigger('Connection method')}?.textContent.trim()==='OAuth authorization'`);
    assert.equal(await run("!!document.querySelector('.connector-detail-actions')"), false, 'the connection page uses the toolbar back button');
    assert.equal(await run(`(() => {
      const form = document.querySelector('.connector-link-form').getBoundingClientRect();
      const heading = document.querySelector('.connector-detail-heading').getBoundingClientRect();
      const method = ${trigger('Connection method')}.getBoundingClientRect();
      return Math.abs(form.width - heading.width) < 1 && Math.abs(method.width - form.width) < 1;
    })()`), true, 'the form and its fields span the detail content width');
    assert.equal(await run("document.querySelector('.connector-link-form input[type=password]')"), null);
    assert.equal(await run("document.querySelectorAll('.connector-link-form input:not([type=checkbox])').length"), 0, 'managed OAuth never displays client fields from an older gateway');
    win.focus();
    await run(`${trigger('Connection method')}.focus()`);
    key('Down');
    await wait(`document.activeElement.matches('${menu} [aria-selected=true]')`);
    key('Escape');
    await wait(`!document.querySelector('${menu}') && document.activeElement===${trigger('Connection method')} && document.querySelector('dialog:modal')`);
    key('Down');
    await wait(`document.activeElement.matches('${menu} [aria-selected=true]')`);
    key('Down');
    await wait(`document.activeElement.matches('${menu} [aria-selected=false]')`);
    key('Enter');
    await wait(`${trigger('Connection method')}?.textContent.trim()==='API Key' && document.querySelector('.connector-link-form input[type=password]')`);
    await run("document.querySelector('.connector-tool-list').open=true;document.querySelector('[aria-label=\"send message\"]').click()");
    await wait("document.querySelector('.connector-tool-list summary').textContent.trim()==='1/2 tools selected'");
    assert.equal(slackAttempts, 0, 'browsing and choosing credentials do not start a connection');
    await run("document.querySelector('.connector-link-form input[type=password]').focus();document.execCommand('insertText',false,'fixture-token');document.querySelector('.connector-link-form').requestSubmit()");
    await wait("document.querySelector('.connector-error')?.textContent==='This connection method is not available'");
    await run("document.querySelector('.connector-link-form input[type=password]').focus();document.execCommand('insertText',false,'fixture-token');document.querySelector('.connector-link-form').requestSubmit()");
    await wait("document.querySelector('.connector-account')?.textContent.includes('Slack test')");
    assert.equal(slackAttempts, 2);
    assert.deepEqual(linked.credentials, { apiKey: 'fixture-token' });
    assert.deepEqual(linked.actions, [read]);
    assert.equal(await run("document.querySelector('.connector-shell').textContent.includes('fixture-token')"), false);
    state.connections.push({ id: 'github-old', appId: 'github', alias: verificationAlias, subject: 'octocat',
      status: 'active', revision: 1, canRead: true, canSend: false, actions: ['read.github.get_repository'], created });
    assert.deepEqual(labelRequests, [], "English catalog browsing does not read Chinese label assets");
    state.settings.language = 'zh-CN';
    sequence++;
    for (const response of events) response.write('data: {}\n\n');
    await wait("document.documentElement.lang==='zh-CN' && document.querySelector('.connector-toolbar button')");
    await run("document.querySelector('.connector-toolbar button').click()");
    assert.equal(await run(`${row('YouTube')}.querySelector('.connector-app-copy small').textContent`), youtubeSummary['zh-CN']);
    for (const term of ['WANG YI YOU XIANG', 'wyyx']) {
      await searchApps(term);
      assert.deepEqual(await appNames(), [zh["NetEase Mail"]]);
    }
    assert.equal(await run(`${row(zh["NetEase Mail"])}.querySelector('.connector-row-status').textContent`), zh.Connect);
    await run(`${row(zh["NetEase Mail"])}.querySelector('.connector-app-details').click()`);
    const toolSummary = "document.querySelector('.connector-tool-list summary')";
    const toolDescriptions = () => run("[...document.querySelectorAll('.connector-tool-row p')].map(e=>e.textContent)");
    await wait(toolSummary);
    await run(`${toolSummary}.click()`);
    const previewDescriptions = await toolDescriptions();
    assert.equal(previewDescriptions.length, 12, 'NetEase Mail previews all 12 tool descriptions');
    await run("document.querySelector('.connector-add-account').click()");
    await wait("document.querySelector('.connector-link-form .connector-tool-list summary')");
    await run(`${toolSummary}.click()`);
    assert.deepEqual(await toolDescriptions(), previewDescriptions, 'tool selection shows the same localized descriptions as the preview');
    await run("document.querySelector('.connector-toolbar button').click()");
    await run("document.querySelector('.connector-toolbar button').click()");
    for (const term of [chinese["Manage playlists"], 'guanli bofang liebiao']) {
      await searchApps(term);
      assert.deepEqual(await appNames(), ['YouTube'], 'search matches the Chinese description');
    }
    await searchApps('');
    await run(`${row('Apify')}.querySelector('.connector-app-details').click()`);
    await wait(`document.querySelector('.connector-detail-section .connector-tool-list summary')?.textContent==='${chinese["Supported"]} 5 ${chinese["Tools counted"]}'`);
    assert.match(await run("document.querySelector('.connector-description').textContent"), new RegExp(String.raw`${chinese["Scrape web pages"]}`));
    const info = await run("document.querySelector('.connector-info').textContent");
    assert.match(info, new RegExp(String.raw`${chinese["Developer tools"]} · ${chinese["Data"]}`));
    assert.match(info, new RegExp(String.raw`API ${chinese["Token"]}`));
    assert.match(info, /apify.com/);
    assert.equal(await run("document.querySelector('.connector-link-form')"), null, 'connector details preview tools before authorization');
    await run("document.querySelector('.connector-tool-list summary').click()");
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-tool-list .connector-tool-row small')].map(e=>e.textContent)"), [chinese["Read"], chinese["Read"], chinese["Read"], chinese["Read"], chinese["Write"]]);
    await run("document.querySelector('.connector-toolbar button').click()");
    assert.equal(await run(`${row('YouTube')}.querySelector('.connector-row-status').textContent`), zh['View details']);
    await run(`${row('YouTube')}.querySelector('.connector-app-details').click()`);
    await wait(`document.querySelector('.connector-tool-list summary')?.textContent==='13 ${chinese["Count"]} OpenConnector ${chinese["Tools"]} · ${chinese["For reference only"]}'`);
    assert.equal(await run("document.querySelector('.connector-add-account')"), null);
    assert.equal(await run("document.querySelector('.connector-detail-description').textContent"), `${chinese["View video comments"]}，${chinese["Organize audience questions"]}。`);
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-info a')].map(a=>a.href)"), ['https://www.youtube.com/']);
    assert.equal(await run("document.querySelector('.connector-tool-list').open"), false);
    await run("document.querySelector('.connector-tool-list summary').click()");
    assert.doesNotMatch(await run("document.querySelector('.connector-tool-list[open]').textContent"), new RegExp(String.raw`${chinese["Audience"]}`));
    assert.match(await run("document.querySelectorAll('.connector-tool-copy span')[1].textContent"), /\p{Script=Han}/u);
    await run(`document.querySelector('.connector-tool-search input').focus();document.execCommand('insertText',false,'${chinese["Playlist"]}')`);
    await wait("document.querySelectorAll('.connector-tool-row').length===1");
    assert.equal(await run("document.querySelector('.connector-tool-copy span').textContent"), chinese["Search"]);
    assert.match(await run("document.querySelector('.connector-tool-copy p').textContent"), new RegExp(String.raw`${chinese["Search videos"]}`));
    await run("document.querySelector('.connector-tool-search input').select();document.execCommand('insertText',false,'bofang liebiao')");
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-tool-copy span')].map(e=>e.textContent)"), [chinese["Search"]]);
    await run("document.querySelector('.connector-toolbar button').click()");
    await searchApps('Adyen');
    assert.equal(await run(`${row('Adyen')}.querySelector('.connector-app-copy small').textContent`), adyenCopy.description['zh-CN']);
    await run(`${row('Adyen')}.querySelector('.connector-app-details').click()`);
    await wait("document.querySelector('.connector-tool-list summary')");
    await run("document.querySelector('.connector-tool-list summary').click()");
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-tool-copy > p')].map(e=>e.textContent)"),
      Object.values(adyenCopy.tools).map(text => text['zh-CN']));
    await run("document.querySelector('.connector-add-account').click()");
    assert.match(await run("document.querySelector('.connector-link-form label small').textContent"), /\p{Script=Han}.*test.*live/u);
    assert.deepEqual([...labelRequests].sort(), ['connector-detail-labels.json', 'connector-tool-labels.json'],
      'the Chinese connector views share one request per local label asset');
    await run("document.querySelector('.connector-toolbar button').click()");
    await wait("!document.querySelector('.connector-link-form')");
    await run("document.querySelector('.connector-toolbar button').click()");
    await searchApps('');
    await run(`${row('GitHub')}.querySelector('.connector-app-details').click();`);
    await wait("document.querySelector('.connector-detail-heading h3')?.textContent==='GitHub'");
    assert.ok(await run(`(() => {
      const heading = document.querySelector('.connector-detail-heading');
      const icon = heading.querySelector('.connector-icon').getBoundingClientRect();
      const title = heading.querySelector('h3').getBoundingClientRect();
      const description = document.querySelector('.connector-detail-description').getBoundingClientRect();
      const actions = heading.querySelector('.connector-detail-actions').getBoundingClientRect();
      return description.top >= icon.bottom && description.left === icon.left &&
        title.left > icon.right && title.right <= actions.left;
    })()`), 'detail description spans below the icon, title and actions');
    assert.equal(await run("document.querySelector('.connector-body select')"), null, 'account detail has no Bot selector');
    assert.equal(await run("document.querySelector('.connector-account-header strong').textContent"), zh[verificationAlias]);
    assert.match(await run("document.querySelector('.connector-detail-section .connector-tool-list summary')?.textContent"), /0\/1/);
    await wait("document.querySelector('.connector-info a')?.textContent==='github.com'");
    assert.equal(await run("document.querySelector('.connector-info a')?.textContent"), 'github.com');
    await wait("document.querySelector('.connector-detail-actions .connector-reconnect') && document.querySelector('.connector-detail-actions .connector-disconnect')");
    await run("document.querySelector('.connector-reconnect').click()");
    await wait(`${trigger(chinese["Connection method"])}?.textContent.trim()==='OAuth ${chinese["Authorization"]}'`);
    await run(`${trigger(chinese["Connection method"])}.click()`);
    assert.deepEqual(await run(`${options}.map(x=>x.textContent.trim())`), [`OAuth ${chinese["Authorization"]}`, chinese["Personal access token"]]);
    key('Escape');
    await wait(`!document.querySelector('${menu}')`);
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-tool-list [role=switch]')].map(x=>x.getAttribute('aria-checked'))"), ['true', 'false', 'false']);
    await run("document.querySelector('.connector-link-form').requestSubmit()");
    await wait("!document.querySelector('.connector-link-form, .connector-notice') && document.querySelector('.connector-account-header')");
    assert.equal(replacedGitHub, true);
    assert.equal(githubLink.alias, verificationAlias, 'localizing the displayed alias does not rename the stored account');
    // The account row is rendered while the successful link still refreshes
    // the workspace. A click on the disabled button would be silently ignored.
    await wait("document.querySelector('.connector-add-another:enabled')");
    await run("document.querySelector('.connector-add-another').click()");
    await wait(`${trigger(chinese["Connection method"])}?.textContent.trim()==='OAuth ${chinese["Authorization"]}'`);
    await run(`${trigger(chinese["Connection method"])}.click()`);
    await choose(chinese["Personal access token"]);
    await wait("document.querySelector('.connector-link-form input[type=password]')");
    assert.equal(await run("document.querySelector('.connector-tool-list summary span').textContent"), `${chinese["Selected"]} 1/2 ${chinese["Tools counted"]}`);
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-tool-list [role=switch]')].map(x=>[x.getAttribute('aria-label'),x.getAttribute('aria-checked')])"),
      [[chinese["Get repository"], 'true'], [chinese["Create issue"], 'false']]);
    const bulk = "document.querySelector('.connector-tool-heading input[type=checkbox]')";
    const toolCount = "document.querySelector('.connector-tool-list summary span').textContent";
    assert.equal(await run(bulk + '.indeterminate'), true);
    await run(bulk + '.click()');
    assert.equal(await run(toolCount), `${chinese["Selected"]} 2/2 ${chinese["Tools counted"]}`);
    assert.equal(await run(bulk + '.checked'), true);
    await run(bulk + '.click()');
    assert.equal(await run(toolCount), `${chinese["Selected"]} 0/2 ${chinese["Tools counted"]}`);
    assert.equal(await run("document.querySelector('.connector-link-form .primary').disabled"), true);
    await run("document.querySelector('.connector-tool-list summary').click(); document.querySelector('.connector-tool-list [role=switch]').click()");
    assert.equal(await run(toolCount), `${chinese["Selected"]} 1/2 ${chinese["Tools counted"]}`);
    assert.equal(await run(bulk + '.indeterminate'), true);

    await run("document.querySelector('.connector-toolbar button:last-child').click()");
    state.settings.language = 'en';
    state.settings.theme = 'dark';
    state.workItems.push({ id: 'work', botId: 'bot', conversationId: 'chat', status: 'waiting_connection', goal: 'Read Slack', source: 'message', runIds: [] });
    state.connectionRequests.push({ id: 'access', workItemId: 'work', botId: 'bot', appId: 'slack', reason: 'Slack account required', status: 'pending' });
    sequence++;
    for (const response of events) response.write('data: {}\n\n');
    win.setSize(640, 650);
    await wait("window.innerWidth <= 640 && document.querySelector('[data-connection-request=access] button:enabled')");
    await run("document.querySelector('[data-connection-request=access] button').click()");
    await wait(trigger('Choose an account'));
    await run(`${trigger('Choose an account')}.scrollIntoView({block:'center'}); ${trigger('Choose an account')}.click()`);
    await choose('Slack test · U01');
    await run("document.querySelector('[data-connection-request=access] input[type=checkbox]').click()");
    await run(`${trigger('Access duration')}.scrollIntoView({block:'end'}); ${trigger('Access duration')}.click()`);
    await wait(`document.activeElement.matches('${menu}[aria-label="Access duration"] [aria-selected=true]')`);
    await run("new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))");
    const point = await run(`(() => {
      const option = ${options}.find(item => item.textContent.trim() === 'Also allow this Bot in future');
      const rect = option.getBoundingClientRect();
      const x = Math.round((rect.left + rect.right) / 2);
      const y = Math.round((rect.top + rect.bottom) / 2);
      return option.contains(document.elementFromPoint(x, y)) ? { x, y } : null;
    })()`);
    assert.ok(point, 'the duration options can be clicked in a narrow scrolled window');
    win.webContents.sendInputEvent({ type: 'mouseDown', button: 'left', clickCount: 1, ...point });
    win.webContents.sendInputEvent({ type: 'mouseUp', button: 'left', clickCount: 1, ...point });
    await wait(`${trigger('Access duration')}.textContent.trim()==='Also allow this Bot in future'`);
    await run("document.querySelector('[data-connection-request=access] .primary').click()");
    await wait(`${trigger('Choose an account')}.disabled && ${trigger('Access duration')}.disabled`);
    finishAccess();
    await wait("!document.querySelector('[data-connection-request=access]')");
    assert.equal(access.connectionId, 'slack-account');
    assert.equal(access.remember, true);
    assert.deepEqual(access.actions, [read]);

    win.setSize(1100, 780);
    await run("document.querySelector('.profile-button').click()");
    await run("[...document.querySelectorAll('#profile-menu button')].find(button=>button.textContent.trim()==='Settings').click()");
    await wait(trigger('Theme'));
    await run(`${trigger('Theme')}.click()`);
    assert.equal(await run(`${options}.find(option=>option.getAttribute('aria-selected')==='true')?.textContent.trim()`), 'Dark');
    await run("document.querySelector('dialog [aria-label=\"Close settings\"]').click()");
    await run("document.querySelector('.sidebar [aria-label=Add]').click(); document.querySelector('.sidebar-add-menu:popover-open [aria-label=\"Create Bot\"]').click()");
    await wait(trigger('Agent'));
    await run(`${trigger('Agent')}.click()`);
    await choose('Qoder');
    await wait(`${trigger('Agent')}.textContent.trim()==='Qoder'`);

    // Check the other searchable surfaces in the same running workspace.
    await run("document.querySelector('dialog [aria-label=Close]').click()");
    state.settings.language = 'zh-CN';
    state.bots.push({ ...state.bots[0], id: 'peer', name: chinese["Chinese reply"] });
    for (const engine of ['codex', 'deepseek']) runtimes.push({ engine, path: '/' + engine, version: '1', status: 'ready' });
    sequence++;
    for (const response of events) response.write('data: {}\n\n');
    await wait("document.documentElement.lang==='zh-CN' && document.querySelectorAll('.bot-row').length===2");
    await run("document.querySelector('.sidebar-top button').click()");
    await enterSearch('.sidebar .search input', 'zhongwen huifu');
    assert.deepEqual(await run("[...document.querySelectorAll('.bot-row')].map(row=>row.getAttribute('aria-label'))"), [chinese["Chinese reply"]]);
    await run("document.querySelector('.sidebar .search button').click()");
    await run("document.querySelector('.mention-editor').focus();document.execCommand('insertText',false,'@zwhf')");
    await wait("document.querySelector('.bot-mention-menu [role=option]')");
    assert.deepEqual(await run("[...document.querySelectorAll('.bot-mention-menu [role=option] span')].map(el=>el.textContent)"), [chinese["Chinese reply"]]);
    await run("document.querySelector('.bot-mention-menu [role=option]').click()");
    await wait("document.querySelector('.mention-editor [data-bot-id=peer]')");

    await run("document.querySelector('.model-pill').click()");
    await wait("document.querySelector('.model-menu:popover-open .model-options[aria-busy=false]')");
    await enterSearch('.model-search input', 'mrmx');
    assert.deepEqual(await run("[...document.querySelectorAll('.model-options [role=option]')].map(el=>el.textContent)"), [zh["Default model"]]);
    await run("document.querySelector('.model-agent-trigger').click()");
    await enterSearch('.model-search input', 'sdqs');
    assert.deepEqual(await run("[...document.querySelectorAll('.agent-option-label')].map(el=>el.firstChild.textContent)"), ['DeepSeek Harness']);
    await run("document.querySelector('.model-menu').hidePopover();document.querySelector('.profile-button').click()");
    await run("document.querySelector('#profile-menu button').click()");
    await wait("document.querySelector('.searchable-select .select-trigger')");
    await run("document.querySelector('.searchable-select .select-trigger').click()");
    await enterSearch('.searchable-select-search input', 'fantizhongwen');
    assert.deepEqual(await run("[...document.querySelectorAll('.searchable-select-menu:popover-open [role=option] > span:first-child')].map(el=>el.textContent)"), [languageNames["zh-TW"]]);
    await run("document.querySelector('.searchable-select .select-trigger').click()");
    await run("[...document.querySelectorAll('.settings-layout > nav button')].find(button=>button.textContent==='Agent').click()");
    await enterSearch('.agent-search input', 'shendu qiusuo');
    assert.deepEqual(await run("[...document.querySelectorAll('.agent-card')].map(el=>el.getAttribute('aria-label'))"), ['DeepSeek Harness']);
  } catch (error) {
    if (win) console.error(await win.webContents.executeJavaScript("document.querySelector('.connector-shell')?.innerText.slice(0, 1500)"));
    failed = true; console.error(error); process.exitCode = 1; throw error;
  }
  finally { releaseCatalog(); releaseRemoval(); finishAccess(); clearInterval(updates); win?.destroy(); await server?.close(); setImmediate(() => app.exit(failed ? 1 : process.exitCode || 0)); }
});
