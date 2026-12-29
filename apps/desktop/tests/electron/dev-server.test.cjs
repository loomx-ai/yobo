const assert = require('node:assert/strict');
const test = require('node:test');
const path = require('node:path');

test('Vite development modules render the workspace and routine controls', async () => {
  const { app, BrowserWindow } = require('electron');
  const { createServer } = await import('vite');
  let server, win;
  const failures = [];
  try {
    const now = new Date().toISOString();
    const snapshot = { sequence: 1, streams: {}, runtimes: [], state: {
      routines: [], workItems: [], deliveries: [], environmentHold: '',
      settings: { workdir: '/tmp', theme: 'light', language: 'en' },
      bots: [{ id: 'bot', name: 'Dev Bot', role: 'Helper', instructions: '', engine: 'codex', model: '', color: 'blue' }],
      conversations: [{ id: 'chat', botId: 'bot', workdir: '/tmp', created: now }],
      messages: [{ id: 'reply', conversationId: 'chat', role: 'assistant', text: '**Development ready**', created: now }],
      runs: [], files: [], tools: [], approvals: [],
    }};
    server = await createServer({
      configFile: path.resolve(__dirname, '../../../vite.config.ts'),
      server: { port: 5183, strictPort: false, proxy: {} }, logLevel: 'warn',
      plugins: [{ name: 'fixture-api', configureServer(vite) {
        vite.middlewares.use((req, res, next) => {
          if (!req.url.startsWith('/v1/')) return next();
          if (req.url.startsWith('/v1/events')) {
            res.writeHead(200, { 'Content-Type': 'text/event-stream' });
            res.write(': connected\n\n'); return;
          }
          res.setHeader('Content-Type', 'application/json');
          const account = { userId: '', email: '', signingIn: false };
          res.end(JSON.stringify(String(req.url).split("?")[0] === '/v1/state' ? snapshot : req.url === '/v1/account' ? account : req.url.endsWith('/models') ? [] : {}));
        });
      }}],
    });
    await server.listen();
    await app.whenReady();
    win = new BrowserWindow({ show: false, width: 1100, height: 800, webPreferences: { backgroundThrottling: false } });
    win.webContents.on('console-message', (event) => { if (event.level === 'error') failures.push(event.message); });
    await win.loadURL(`http://127.0.0.1:${server.httpServer.address().port}`);
    const run = script => win.webContents.executeJavaScript(script);
    const waitFor = predicate => run(`new Promise((resolve,reject)=>{const start=Date.now();const check=()=>{if(${predicate})resolve();else if(Date.now()-start>10000)reject(Error('Workspace did not render'));else setTimeout(check,25)};check()})`);
    await waitFor("document.querySelector('.message-content strong')?.textContent==='Development ready' && document.querySelector('.model-pill')");
    for (const width of [1100, 700]) {
      win.setSize(width, 800);
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      assert.equal(await run(`(()=>{const model=document.querySelector('.model-pill').getBoundingClientRect();const bot=document.querySelector('.chat-pill').getBoundingClientRect();return bot.right <= model.left})()`), true, 'header controls must not overlap');
    }
    await run("document.querySelector('.chat-pill').click()");
    await waitFor("document.querySelector('#bot-details[aria-hidden=false]')");
    assert.match(await run("document.querySelector('#bot-details .bot-routines-empty').textContent"), /Ask this Bot to set one up in chat/);
    assert.deepEqual(failures, []);
  } catch (error) {
    console.error(error, failures.join('\n'));
    process.exitCode = 1;
    throw error;
  } finally {
    win?.destroy();
    await server?.close();
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});
