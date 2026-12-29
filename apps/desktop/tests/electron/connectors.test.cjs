const chinese = require("../../../shared/test-data/chinese.json");
const assert = require('node:assert/strict');
const test = require('node:test');
const path = require('node:path');
const fs = require('node:fs');

test('connector desktop modal, account forms, permission cards and write receipts', async () => {
  const { app, BrowserWindow } = require('electron');
  const { createServer } = await import('vite');
  let server, win;
  const failures = [], requests = [];
  const stamp = new Date().toISOString();
  const state = {
    appInstalls: [{ id: 'gmail', enabled: true, revision: 1 }],
    connections: [{ id: 'work-account', appId: 'gmail', subject: 'work@example.org', organization: '', alias: 'Work', status: 'active', revision: 1, canRead: true, canSend: true, notice: '', created: stamp }, { id: 'private-account', appId: 'gmail', subject: 'private@example.org', organization: '', alias: 'Private', status: 'active', revision: 1, canRead: true, canSend: true, notice: '', created: stamp }],
    connectionGrants: [], connectionRequests: [], connectorIntents: [], connectorReceipts: [],
    routines: [], workItems: [], deliveries: [], environmentHold: '', settings: { workdir: '/tmp', theme: 'light', language: 'en' },
    bots: [{ id: 'bot', name: 'Release assistant', role: 'Helper', instructions: '', engine: 'codex', model: '', color: 'blue' }, { id: 'other', name: 'Other Bot', role: 'Helper', instructions: '', engine: 'codex', model: '', color: 'purple' }], conversations: [{ id: 'chat', botId: 'bot', workdir: '/tmp', created: stamp }], messages: [], runs: [], files: [], tools: [], approvals: [],
  };
  let sequence = 1;
  const signedOut = { userId: '', email: '', signingIn: false };
  const signedIn = { userId: 'fixture-user', email: 'person@example.org', signingIn: false };
  let account = signedOut;
  let blockDiscovery = true;
  const blockedSignIn = 'Access to accounts.loomx.ai was blocked. Allow access on your network and try again.';
  const mailActions = ['mail_search', 'mail_read_message', 'mail_send_message', 'mail_reply_message'];
  const neteaseActions = [...mailActions, 'mail_list_folders', 'mail_folder_status', 'mail_download_attachment', 'mail_mark_read', 'mail_mark_unread', 'mail_move_message', 'mail_delete_message', 'mail_forward_message'];
  for (const id of ['126', '163']) {
    state.connections.push({ id: `legacy-${id}`, appId: id, subject: `legacy@${id}.com`, alias: `Legacy ${id}`, status: 'active', revision: 1, canRead: true, canSend: true, actions: neteaseActions, created: stamp });
  }
  const catalog = ['github', 'gmail', '126', '163'].map((id) => ({ id, name: { github: 'GitHub', gmail: 'Gmail', '126': `126 ${chinese["Mailbox"]}`, '163': `163 ${chinese["Mailbox"]}` }[id], description: 'Scoped access; every write requires approval.', connectable: true, installed: id === 'gmail', notice: id === 'github' ? 'Preview configuration required.' : 'Your accounts and permissions are separate.', actions: id === 'github' ? ['github_repo', 'github_create_issue'] : id === 'gmail' ? mailActions : neteaseActions }));
  try {
    server = await createServer({ configFile: path.resolve(__dirname, '../../../vite.config.ts'), optimizeDeps: { force: true }, server: { port: 5192, strictPort: false, proxy: {} }, logLevel: 'warn', plugins: [{ name: 'connector-fixtures', configureServer(vite) {
      vite.middlewares.use(async (req, res, next) => {
        if (!req.url.startsWith('/v1/')) return next();
        if (req.url.startsWith('/v1/events')) { res.writeHead(200, { 'Content-Type': 'text/event-stream' }); res.write(': connected\n\n'); return; }
        let raw = ''; for await (const chunk of req) raw += chunk;
        const body = raw ? JSON.parse(raw) : {}; requests.push({ path: req.url, method: req.method, body });
        let result = {};
        if (String(req.url).split("?")[0] === '/v1/state') result = { sequence, streams: {}, runtimes: [], state };
        else if (req.url === '/v1/account') result = account;
        else if (req.url === '/v1/account/login') {
          if (blockDiscovery) { res.statusCode = 400; result = { error: blockedSignIn }; }
          else account = { ...signedOut, signingIn: true };
        }
        else if (req.url === '/v1/account/logout' || req.url === '/v1/account/login/cancel') account = signedOut;
        else if (req.url === '/v1/connector-apps') result = catalog;
        else if (req.url.endsWith('/resources')) result = [{ id: 'INBOX', name: 'Inbox' }, { id: 'Label_123', name: 'Release' }];
        else if (req.method === 'PUT' && req.url.includes('/connection-grants/')) {
          const [, botId, connectionId] = req.url.match(/\/bots\/([^/]+)\/connection-grants\/([^/]+)$/);
          state.connectionGrants.push({ id: 'fixture-grant', botId, connectionId, revision: 1, workItemId: '', ...body });
          sequence++;
        }
        else if (req.url.includes('/connector-apps/') && req.url.endsWith('/links')) { res.statusCode = 400; result = { error: 'IMAP sign-in rejected. Open mailbox settings and enable IMAP/SMTP; POP3/SMTP alone is not enough. If already enabled, verify the email address and its current client authorization code, then retry.' }; }
        else if (req.url.endsWith('/models')) result = [];
        else if (req.url === '/v1/connector-intents/intent/preview') result = { intentId: 'intent', account: 'Work · work@example.org', action: 'mail_send_message', payload: { resource: '', to: 'release@example.org', subject: 'Desktop release', body: 'Complete message\n\nSecond paragraph stays visible.' }, baseline: 'sender' };
        else if (req.url === '/v1/connector-intents/restored-intent/recovery-review/close') {
          assert.deepEqual(body, { reviewId: 'current-recovery' });
          state.connectorIntents.find((intent) => intent.id === 'restored-intent').recoveryReviewClosed = true;
          sequence++;
        }
        else if (req.url === '/v1/approvals/approval/resolve') {
          assert.equal(body.digest, 'frozen-digest');
          state.approvals[0].status = body.decision;
          state.connectorIntents[0].status = body.decision === 'approved' ? 'succeeded' : body.decision;
          if (body.decision === 'approved') state.connectorReceipts.push({ id: 'receipt', intentId: 'intent', workItemId: 'work', connectionId: 'work-account', status: 'succeeded', providerId: 'gmail-message-42', url: '', summary: 'Gmail accepted the message.', created: stamp });
          sequence++;
        }
        res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify(result));
      });
    } }] });
    await server.listen(); await app.whenReady();
    win = new BrowserWindow({ show: true, width: 1180, height: 850, webPreferences: { backgroundThrottling: false } });
    win.webContents.on('console-message', (event) => { if (event.level === 'error') failures.push(event.message); });
    await win.loadURL(`http://127.0.0.1:${server.httpServer.address().port}`);
    const run = (script) => win.webContents.executeJavaScript(script);
    const wait = (predicate) => run(`new Promise((resolve,reject)=>{const start=Date.now();const check=()=>{if(${predicate})resolve();else if(Date.now()-start>10000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(check,25)};check()})`);
    const clickText = (text, root = 'document') => run(`Array.from(${root}.querySelectorAll('button')).find(b=>b.textContent.trim()===${JSON.stringify(text)}||b.getAttribute('aria-label')===${JSON.stringify(text)})?.click()`);
    await wait("document.querySelector('[aria-label=Apps]')");
    await run(`void (window.desktop = {
      getKey: async () => '',
      copyText: async (text) => { window.copiedText = text; },
      loomxSignIn: async (action) => {
        if (action === 'start') {
          const response = await fetch('/v1/account/login', { method: 'POST' });
          if (!response.ok) return response.json();
        }
        window.signInStarted = true;
        return {};
      },
      returnFromLoomxSignIn: async () => { window.returnedFromSignIn = true; },
    })`);
    const completeSignIn = async () => {
      await wait("window.signInStarted && document.querySelector('.sign-in-screen[open]')?.textContent.includes('Continue in browser')");
      await run("window.signInStarted = false");
      account = signedIn;
    };
    await run("document.querySelector('.profile-button').click()");
    await clickText('Sign in', 'document.querySelector("#profile-menu")');
    await wait("document.querySelector('dialog[aria-label=\"Sign in to LoomX\"]')");
    await wait("document.querySelector('.sign-in-content [role=alert]')");
    assert.equal(await run("document.querySelector('.sign-in-content [role=alert]').textContent"), blockedSignIn);
    assert.equal(await run("document.querySelector('.sign-in-status')"), null);
    blockDiscovery = false;
    await clickText('Retry', 'document.querySelector(".sign-in-screen")');
    await wait("window.signInStarted && document.querySelector('.sign-in-status')?.textContent.includes('Continue in browser')");
    await run("window.signInStarted = false");
    account = { ...signedOut, error: 'Could not complete sign-in with the selected provider. Try again or use another sign-in method.' };
    await wait("document.querySelector('.sign-in-content [role=alert]')?.textContent.includes('Could not complete sign-in') && !document.querySelector('.sign-in-status')");
    assert.equal(await run("[...document.querySelectorAll('.sign-in-actions button')].some(button => button.textContent === 'Retry' && !button.disabled)"), true);
    await clickText('Retry', 'document.querySelector(".sign-in-screen")');
    await run("document.querySelector('.sign-in-screen').click()");
    await completeSignIn();
    await wait("window.returnedFromSignIn && !document.querySelector('dialog') && document.querySelector('.profile-name')?.textContent==='person'");
    assert.ok(await run("!!document.querySelector('.profile-button .account-avatar svg')"), 'email accounts show a generic avatar');
    account = { ...signedIn, displayName: 'Profile Name', avatarUrl: 'data:image/svg+xml,%3Csvg xmlns=%22http://www.w3.org/2000/svg%22 width=%221%22 height=%221%22/%3E' };
    await wait("document.querySelector('.profile-name')?.textContent==='Profile Name' && document.querySelector('.profile-button .account-avatar img')?.naturalWidth");
    await run("document.querySelector('.profile-button').click()");
    const accountSection = 'document.querySelector("[aria-labelledby=account-heading]")';
    const profileMenu = 'document.querySelector("#profile-menu")';
    const signOutDialog = 'document.querySelector(".sign-out-modal")';
    await wait("document.querySelector('#profile-menu:popover-open') && !document.querySelector('dialog')");
    await clickText('Settings', profileMenu);
    await wait("document.querySelector('.setting-account-name')?.textContent==='Profile Name' && document.querySelector('.setting-account .account-avatar img')?.naturalWidth");
    assert.equal(await run("getComputedStyle(document.querySelector('.setting-account-email button')).opacity"), '0');
    const emailPosition = await run("(()=>{const r=document.querySelector('.setting-account-email span').getBoundingClientRect();return {x:Math.round(r.left+r.width/2),y:Math.round(r.top+r.height/2)}})()");
    win.webContents.sendInputEvent({ type: 'mouseMove', ...emailPosition });
    await wait("getComputedStyle(document.querySelector('.setting-account-email button')).opacity==='1'");
    await clickText('Copy email address', accountSection);
    assert.equal(await run("window.copiedText"), signedIn.email);
    await run("document.querySelector('.setting-account .account-avatar img').dispatchEvent(new Event('error'))");
    await wait("document.querySelector('.setting-account .account-avatar svg')");
    await clickText('Sign out', accountSection);
    await wait("document.querySelector('.sign-out-modal:modal')");
    await clickText('Cancel', signOutDialog);
    await wait("!document.querySelector('.sign-out-modal') && document.querySelector('[aria-labelledby=account-heading]')");
    assert.equal(requests.some(({ path }) => path === '/v1/account/logout'), false);
    await clickText('Sign out', accountSection);
    await clickText('Sign out', signOutDialog);
    await wait("document.querySelector('.profile-guest')");
    assert.equal(await run("document.querySelector('.setting-account')"), null);
    await clickText('Close settings');

    const connectorsPrompt = 'document.querySelector(\'dialog[aria-label="Apps"]\')';
    const loginRequests = requests.filter(({ path }) => path === '/v1/account/login').length;
    const connectorRequests = () => requests.filter(({ path }) => path === '/v1/account/connections/sync').length;
    const beforeSignIn = connectorRequests();
    await run("document.querySelector('[role=textbox]').focus();document.execCommand('insertText',false,'Preserve my draft');document.querySelector('[aria-label=Apps]').focus();document.querySelector('[aria-label=Apps]').click()");
    await wait(`${connectorsPrompt}?.querySelector('[data-app=gmail]')`);
    assert.equal(await run("document.querySelector('.sign-in-screen')"), null);
    await clickText('Close', connectorsPrompt);
    await wait("!document.querySelector('dialog')");
    assert.equal(requests.filter(({ path }) => path === '/v1/account/login').length, loginRequests);
    await run("document.querySelector('[aria-label=Apps]').click()");
    await wait("document.querySelector('[data-app=github]')");
    await run("document.querySelector('[data-app=github] .connector-quick-connect').click()");
    await wait("document.querySelector('dialog[aria-label=\"Sign in to LoomX\"]')");
    assert.equal(connectorRequests(), beforeSignIn, 'cloud sync waits for sign-in');
    await completeSignIn();
    await wait("document.querySelector('.connector-detail-heading h3')?.textContent==='GitHub' && document.querySelector('.connector-link-form')");
    await clickText('Back to apps');
    await wait("document.querySelectorAll('.connector-app-row').length===4");
    assert.equal(await run("document.querySelector('.sidebar-bottom>.icon-button svg').classList.contains('lucide-layout-grid')"), true, 'apps grid replaces the plug entry');
    assert.equal(await run("(()=>{const rows=[...document.querySelectorAll('.connector-app-row')].map(n=>n.getBoundingClientRect());return rows[0].top===rows[1].top&&rows[0].right<rows[1].left&&rows[2].top>rows[0].top})()"), true, 'desktop catalog has two columns');
    assert.equal(await run("document.querySelectorAll('.connector-intro,.connector-tabs').length"), 0, 'catalog omits repeated navigation');
    assert.ok(await run(`[...document.querySelectorAll('.connector-app-row')].every(row => {
      const title = row.querySelector('strong').getBoundingClientRect();
      const description = row.querySelector('small');
      const copy = description.getBoundingClientRect();
      const icon = row.querySelector('.connector-icon').getBoundingClientRect();
      const status = row.querySelector('.connector-row-status').getBoundingClientRect();
      return description.textContent.trim() && copy.top >= title.bottom &&
        copy.left === title.left && copy.left > icon.right && copy.right < status.left;
    })`), 'each app summary sits below the title, to the right of its icon');
    assert.equal(await run("getComputedStyle(document.querySelector('.connector-search input')).borderTopWidth"), '0px', 'search has one outer border');
    await run("document.querySelector('.connector-connected-filter').click()");
    await wait("document.querySelectorAll('.connector-app-row').length===3");
    assert.deepEqual(await run("[...document.querySelectorAll('.connector-app-row strong')].map(row=>row.textContent)"), ['Gmail', '126 Mail', '163 Mail']);
    await clickText('Back to apps');
    await wait("document.querySelectorAll('.connector-app-row').length===4");
    assert.equal(await run("document.querySelector('[role=textbox]').textContent"), 'Preserve my draft');
    assert.equal(await run("(()=>{const p=document.querySelector('.profile-button').getBoundingClientRect(),c=document.querySelector('.sidebar-bottom>.icon-button').getBoundingClientRect();return c.left>=p.right&&Math.abs(c.top-p.top)<5})()"), true);
    const output = path.resolve(__dirname, '../../../../dist/connector-evidence'); fs.mkdirSync(output, { recursive: true });
    fs.writeFileSync(path.join(output, 'catalog-light.png'), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('[data-app=gmail] .connector-app-details').click()");
    await wait("document.querySelectorAll('.connector-account-header').length===2");
    assert.match(await run("document.querySelector('.connector-body').textContent"), /work@example.org.*private@example.org/s);
    assert.equal(await run("document.querySelector('.connector-toolbar').textContent.trim()"), '', 'detail navigation uses icons without a repeated title');
    assert.equal(await run("document.querySelectorAll('.connector-notice,.connector-account-header').length"), 2, 'account details do not show the technical notice');
    const accountHeadingStyle = await run("(()=>{const s=getComputedStyle(document.querySelector('.connector-section-label'));return [s.fontFamily,s.fontSize,s.fontWeight,s.lineHeight,s.color]})()");
    fs.writeFileSync(path.join(output, 'accounts-light.png'), (await win.webContents.capturePage()).toPNG());
    assert.equal(await run("document.querySelector('.connector-body select')"), null, 'connector details do not require choosing a Bot');
    assert.equal(await run("document.querySelector('.connector-tool-list summary').textContent.trim()"), 'Release assistant · 0/4 tools enabled');
    await run("document.querySelector('.connector-tool-list summary').click()");
    await wait("document.querySelector('.connector-resource-list input')");
    await run("document.querySelector('.connector-resource-list input').click();document.querySelector('.connector-operations input').click()");
    await clickText('Save permissions');
    await wait("document.querySelector('.connector-tool-list summary')?.textContent.includes('1/4 tools enabled')");
    const grantPath = '/v1/bots/bot/connection-grants/work-account';
    assert.deepEqual(requests.find((r) => r.path === grantPath).body.actions, ['mail_search']);
    const selectGrantTarget = async (label, option) => {
      await clickText(label);
      await run(`[...document.querySelectorAll('[role=option]')].find(b=>b.textContent.includes(${JSON.stringify(option)})).click()`);
      await wait("document.querySelector('.connector-tool-list summary')?.textContent.includes('0/4 tools enabled')");
      assert.equal(await run("document.querySelector('.connector-operations input').checked"), false);
    };
    await selectGrantTarget('Account', 'Private');
    await clickText('Account');
    await run("[...document.querySelectorAll('[role=option]')].find(b=>b.textContent.includes('work@example.org')).click()");
    await selectGrantTarget('Bot', 'Other Bot');
    await run("document.querySelector('dialog [aria-label=Close]').click()");
    await wait("!document.querySelector('dialog')");
    assert.equal(await run("document.activeElement.getAttribute('aria-label')"), 'Apps');
    assert.equal(await run("document.querySelector('[role=textbox]').textContent"), 'Preserve my draft');
    await run("document.querySelector('[aria-label=Apps]').click()");
    await clickText('Back to apps');
    await run("document.querySelector('[data-app=\\\"126\\\"] .connector-app-details').click()");
    await clickText('Add another account');
    await wait("document.querySelector('input[type=password]')");
    assert.equal(await run("document.querySelectorAll('.connector-link-form > label').length"), 2, 'mailbox form only asks for email and authorization code');
    assert.equal(await run("document.querySelector('.connector-link-form').textContent.includes('Account alias')"), false);
    const formLabelStyles = await run("[...document.querySelectorAll('.connector-link-form > label,.connector-tool-section h4')].map(n=>{const s=getComputedStyle(n);return [s.fontFamily,s.fontSize,s.fontWeight,s.lineHeight,s.color]})");
    for (const style of formLabelStyles) assert.deepEqual(style.slice(0, 4), accountHeadingStyle.slice(0, 4), 'account, form and tool labels share typography');
    assert.equal(await run("new Set([...document.querySelectorAll('.connector-link-form > label,.connector-tool-section h4')].map(n=>n.getBoundingClientRect().left)).size"), 1, 'labels align on the same left edge');
    assert.equal(await run("document.querySelector('.connector-link-details')"), null, 'connection details removed');
    assert.equal(await run("document.querySelector('.connector-tool-list').open"), false, 'tools collapsed initially');
    assert.equal(await run("document.querySelector('.connector-tool-list summary').textContent.trim()"), '12/12 tools enabled');
    assert.equal(await run("document.querySelectorAll('.connector-tool-list [role=switch][aria-checked=true]').length"), 12, 'every tool enabled by default');
    assert.equal(await run("document.querySelector('.connector-link-form input[type=checkbox]:not(.connector-tool-heading input)')"), null, 'coarse read/write checkboxes removed');
    const helpURL = await run("document.querySelector('.connector-code-heading a').href");
    assert.equal(helpURL, 'https://mail.126.com/html/authcode/index.html');
    let openedHelp = '';
    win.webContents.setWindowOpenHandler(({ url }) => { openedHelp = url; return { action: 'deny' }; });
    await run("document.querySelector('.connector-code-heading a').click()");
    assert.equal(openedHelp, helpURL, 'authorization link opens the mailbox settings instead of a help article');
    await run("document.querySelector('.connector-tool-list summary').click()");
    await run("document.querySelector('[role=switch][aria-label=\"Read message\"]').click()");
    await wait("document.querySelector('[role=switch][aria-label=\"Read message\"]').getAttribute('aria-checked')==='false'");
    await run("document.querySelector('[role=switch][aria-label=\"Reply to message\"]').click()");
    await wait("document.querySelector('[role=switch][aria-label=\"Read message\"]').getAttribute('aria-checked')==='true'");
    assert.equal(await run("document.querySelector('[role=switch][aria-label=\"Read message\"]').getAttribute('aria-checked')"), 'true', 'reply enables reading the original');
    assert.equal(await run("document.querySelector('.connector-tool-list summary').textContent.trim()"), '11/12 tools enabled');
    await run("document.querySelector('[role=switch][aria-label=\"Send email\"]').click()");
    assert.equal(await run("document.querySelector('.connector-tool-list summary').textContent.trim()"), '10/12 tools enabled');
    fs.writeFileSync(path.join(output, 'tools-expanded.png'), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('.connector-tool-list summary').click()");
    await wait("!document.querySelector('.connector-tool-list').open");
    await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
    fs.writeFileSync(path.join(output, 'tools-collapsed.png'), (await win.webContents.capturePage()).toPNG());
    await run("document.querySelector('input[type=email]').focus()");
    await win.webContents.insertText('person@126.com');
    await run("document.querySelector('input[type=password]').focus()");
    await win.webContents.insertText('client-code');
    console.log('Connector tools and official help verified');
    await run("document.querySelector('.connector-link-form').requestSubmit()");
    await wait("document.querySelector('.connector-error')?.textContent.includes('IMAP')");
    assert.equal(await run("document.querySelector('input[type=email]').value"), 'person@126.com', 'failed auth retains form');
    assert.deepEqual(requests.find((r) => r.path === '/v1/connector-apps/126/links').body.actions, neteaseActions.filter((a) => !['mail_send_message', 'mail_forward_message'].includes(a)));
    assert.equal(requests.find((r) => r.path === '/v1/connector-apps/126/links').body.alias, '', 'mailbox address identifies the account without an alias');
    assert.match(await run("document.querySelector('.connector-error').textContent"), /IMAP\/SMTP; POP3\/SMTP alone is not enough/);
    assert.equal(await run("document.querySelector('.connector-error a').href"), helpURL, 'rejection provides a direct settings link');
    await run("document.querySelector('.connector-error a').click()");
    assert.equal(openedHelp, helpURL);
    state.settings.language = 'zh-CN'; sequence++;
    await wait("document.documentElement.lang==='zh-CN'");
    assert.equal(await run("document.querySelector('.connector-detail-heading h3').textContent"), `126 ${chinese["Mailbox"]}`);
    await wait(`document.querySelector('.connector-error').textContent.includes('${chinese["Only enabled"]}「POP3/SMTP${chinese["Service"]}」${chinese["Insufficient"]}')`);
    assert.equal(await run("document.querySelector('.connector-error a').textContent"), chinese["Open mailbox settings"]);
    await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
    fs.writeFileSync(path.join(output, 'mailbox-error-guidance-zh.png'), (await win.webContents.capturePage()).toPNG());
    state.settings.language = 'en'; sequence++;
    await wait("document.documentElement.lang==='en'");
    await run("document.querySelector('dialog [aria-label=Close]').click()");
    await wait("!document.querySelector('dialog')");
    await run("document.querySelector('[aria-label=Apps]').click()");
    assert.equal(await run("document.querySelector('.connector-link-form')"), null, 'reopening returns to accounts, with no saved connection form');
    await clickText('Add another account');
    await wait("document.querySelector('input[type=email]')");
    assert.equal(await run("document.querySelector('input[type=email]').value"), '');
    assert.equal(await run("document.querySelector('input[type=password]').value"), '');
    assert.equal(await run("document.querySelector('.connector-error')"), null);
    await run("document.querySelector('input[type=email]').focus()"); await win.webContents.insertText('discard@126.com');
    await run("document.querySelector('input[type=password]').focus()"); await win.webContents.insertText('discard-code');
    await clickText('Back to apps');
    await clickText('Add another account');
    assert.equal(await run("document.querySelector('input[type=email]').value"), '', 'returning from the form discards its values');
    assert.equal(await run("document.querySelector('input[type=password]').value"), '');
    win.webContents.sendInputEvent({ type: 'keyDown', keyCode: 'Escape' }); win.webContents.sendInputEvent({ type: 'keyUp', keyCode: 'Escape' });
    await wait("!document.querySelector('dialog')");
    console.log('Connector authentication guidance, direct close, back and Esc verified');

    await run("document.querySelector('[aria-label=Apps]').click()");
    await clickText('Back to apps');
    await run("document.querySelector('[data-app=\\\"163\\\"] .connector-app-details').click()");
    await clickText('Add another account');
    await wait("document.querySelector('input[type=password]')");
    assert.equal(await run("document.querySelector('.connector-tool-list summary').textContent.trim()"), '12/12 tools enabled', 'a new form resets to all tools enabled');
    assert.equal(await run("document.querySelector('.connector-tool-list').open"), false);
    assert.equal(await run("document.querySelector('.connector-code-heading a').href"), 'https://mail.163.com/html/authcode/index.html');
    await clickText('Back to apps');
    await run("document.querySelector('dialog [aria-label=Close]').click()");

    state.workItems.push({ id: 'work', botId: 'bot', conversationId: 'chat', status: 'waiting_approval', activeRunId: 'run', runIds: ['run'], goal: 'Send release', source: 'message' });
    state.connectorIntents.push({ id: 'intent', workItemId: 'work', originRunId: 'run', botId: 'bot', connectionId: 'work-account', action: 'mail_send_message', resource: '', target: 'release@example.org', approvalId: 'approval', status: 'awaiting_approval', expires: new Date(Date.now() + 1800000).toISOString() });
    state.approvals.push({ id: 'approval', intentId: 'intent', runId: 'run', tool: 'app_gmail_send_message', digest: 'frozen-digest', arguments: {}, status: 'pending' }); sequence++;
    await wait("document.querySelector('[data-connector-intent=intent]')");
    assert.equal(await run("Array.from(document.querySelectorAll('button')).some(b=>b.textContent==='Approve once')"), false, 'content must be fetched before approving');
    await clickText('Review action'); await wait("document.querySelector('.connector-preview pre')");
    assert.equal(await run("document.querySelector('.connector-preview pre').textContent"), 'Complete message\n\nSecond paragraph stays visible.');
    fs.writeFileSync(path.join(output, 'approval.png'), (await win.webContents.capturePage()).toPNG());
    // The host received the revision, but neither its receipt nor a new
    // snapshot has reached the card. Retry the same text, then edit it.
    await run(`(() => {
      const fetch = window.fetch;
      let lost = 0;
      window.fetch = async (...args) => {
        const response = await fetch(...args);
        if (args[0] === '/v1/work-items/work/inputs') throw Error('Lost receipt ' + ++lost);
        return response;
      };
    })()`);
    const submitChanges = async (attempt, text) => {
      if (text) {
        await run("document.querySelector('.connector-work-card textarea').focus()");
        await win.webContents.insertText(text);
      }
      await wait("document.querySelector('.connector-work-card form button:not(:disabled)')");
      await clickText('Request changes');
      await wait(`document.querySelector('.connector-work-card .connector-error')?.textContent === 'Lost receipt ${attempt}'`);
    };
    await submitChanges(1, 'Remove the title');
    await submitChanges(2);
    await submitChanges(3, ' and sign it');
    const revisions = requests.filter((r) => r.path === '/v1/work-items/work/inputs').map((r) => r.body);
    assert.ok(revisions[0].requestId);
    assert.deepEqual(revisions[0], { requestId: revisions[0].requestId, text: 'Remove the title', intentId: 'intent' });
    assert.deepEqual(revisions[1], revisions[0]);
    assert.notEqual(revisions[2].requestId, revisions[0].requestId);
    assert.equal(revisions[2].text, 'Remove the title and sign it');
    await clickText('Defer'); await wait("document.querySelector('.connector-work-card h4')?.textContent==='Deferred; nothing has been sent.'");
    await clickText('Approve once'); await wait("document.querySelector('.connector-work-card').textContent.includes('gmail-message-42')");
    assert.equal(requests.filter((r) => r.path.endsWith('/resolve') && r.body.decision === 'approved').length, 1);
    assert.equal(await run("document.querySelectorAll('.approval-card').length"), 0, 'no duplicate generic approval card');
    state.connectorIntents.push({ ...state.connectorIntents[0], id: 'restored-intent', status: 'unknown', approvalId: '', recoveryReviewId: 'current-recovery' }); sequence++;
    await wait("document.querySelector('[data-connector-intent=restored-intent] h4')?.textContent==='Result needs review'");
    const restoredCard = "document.querySelector('[data-connector-intent=restored-intent]')";
    await clickText('Close review', restoredCard);
    await wait(`${restoredCard}.querySelector('h4')?.textContent==='Review closed · result unknown'`);
    assert.deepEqual(await run(`Array.from(${restoredCard}.querySelectorAll('button'), (button) => button.textContent)`), ['Check result']);
    assert.equal(requests.filter((r) => r.path.endsWith('/recovery-review/close')).length, 1);
    // Dark / narrow layout, focus containment and Esc use Chromium's real dialog.
    state.settings.theme = 'dark'; sequence++;
    win.setSize(640, 750); await run("document.querySelector('[aria-label=Apps]').click()"); await clickText('Back to apps');
    await run("new Promise(resolve=>setTimeout(resolve,100))");
    await wait("document.documentElement.dataset.theme==='dark'");
    assert.equal(await run("(()=>{const r=document.querySelector('dialog').getBoundingClientRect();return r.left>=0&&r.right<=innerWidth})()"), true);
    assert.equal(await run("getComputedStyle(document.querySelector('.connector-catalog')).gridTemplateColumns.split(' ').length"), 2, 'narrow desktop retains two columns');
    fs.writeFileSync(path.join(output, 'catalog-narrow-dark.png'), (await win.webContents.capturePage()).toPNG());
    win.setSize(480, 750); await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
    assert.equal(await run("getComputedStyle(document.querySelector('.connector-catalog')).gridTemplateColumns.split(' ').length"), 1, 'small windows use one readable column');
    win.focus();
    await run("document.querySelector('dialog button').focus()");
    for (let i = 0; i < 9; i++) { win.webContents.sendInputEvent({ type: 'keyDown', keyCode: 'Tab' }); win.webContents.sendInputEvent({ type: 'keyUp', keyCode: 'Tab' }); await run("new Promise(resolve=>requestAnimationFrame(resolve))"); }
    assert.equal(await run("document.querySelector('dialog').contains(document.activeElement)"), true);
    win.webContents.sendInputEvent({ type: 'keyDown', keyCode: 'Escape' }); win.webContents.sendInputEvent({ type: 'keyUp', keyCode: 'Escape' }); await wait("!document.querySelector('dialog')");

    win.setSize(1100, 800);
    state.connectionRequests.push({ id: 'request', botId: 'bot', workItemId: 'work', appId: '126', reason: 'Connect the mailbox', status: 'pending' });
    sequence++;
    await run("document.querySelector('.profile-button').click()");
    await clickText('Sign out', profileMenu);
    await wait("document.querySelector('.sign-out-modal:modal') && !document.querySelector('#profile-menu:popover-open')");
    await clickText('Sign out', signOutDialog);
    await wait("document.querySelector('.profile-guest') && document.querySelector('[data-connection-request=request]')");
    await clickText('Choose an account', 'document.querySelector("[data-connection-request=request]")');
    await clickText('Add another account', 'document.querySelector("[data-connection-request=request]")');
    await wait(`${connectorsPrompt}?.open`);
    await wait("document.querySelector('.connector-add-account')");
    await clickText('Connect account', connectorsPrompt);
    await wait("document.querySelector('dialog')?.getAttribute('aria-label')==='Sign in to LoomX'");
    await completeSignIn();
    await wait("document.querySelector('.connector-detail-heading h3')?.textContent==='126 Mail'");

    assert.deepEqual(failures, []);
    console.log('Connector desktop evidence:', output);
  } catch (error) { console.error(error, failures); process.exitCode = 1; throw error; }
  finally { win?.destroy(); await server?.close(); setImmediate(() => app.exit(process.exitCode || 0)); }
});
