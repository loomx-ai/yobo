const chinese = require("../../../shared/test-data/chinese.json");
const speedLabels = require("../../../shared/locales/zh-CN.json");
const traditionalSpeedLabels = require("../../../shared/locales/zh-TW.json");
// Run with: electron desktop/tests/electron/settings-model.test.cjs
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

test("settings and model controls follow authoritative state through pending requests", async () => {
  const { app, BrowserWindow } = require("electron");
  const { buildRenderer } = require("./renderer-build.cjs");
  const profiles = path.resolve(__dirname, "../../../../server/internal/engine/agents");
  const externalAgents = fs.readdirSync(profiles).filter(file => file.endsWith(".json"))
    .map(file => JSON.parse(fs.readFileSync(path.join(profiles, file), "utf8")));
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-settings-model-"));
  let win;
  try {
    await buildRenderer({
      entryPoints: [path.resolve(__dirname, "../../src/main.tsx")],
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"', "import.meta.env": "true", "import.meta.glob": "window.agentProfiles" },
      banner: { js: `
        window.agentProfiles = () => ${JSON.stringify(externalAgents)};
        const now = new Date().toISOString();
        window.snapshot = {sequence:1,streams:{},runtimes:[{
          engine:'qoder',path:'/qoder',version:'1',status:'detecting',authenticated:true,authMode:'account'
        },{
          engine:'codex',path:'/codex',version:'1',status:'ready',authenticated:true,authMode:'account'
        },{
          engine:'deepseek',path:'/dsh',version:'1',status:'ready',authenticated:true,authMode:'key'
        },{
          engine:'antigravity',path:'/agy',version:'1.4.2',status:'incompatible',authenticated:false,authMode:''
        }],state:{routines:[],workItems:[],deliveries:[],environmentHold:"",
          settings:{workdir:'/tmp',theme:'system',language:'zh-CN',codexPath:'',deepseekPath:'',qoderPath:'',defaultEngine:'codex'},
          bots:[{id:'bot',name:'Test',role:'Helper',instructions:'',engine:'qoder',model:'',color:'blue'},
            ...['qoder','codex','codex'].map((engine,i)=>({id:'other-'+i,name:'Other '+i,role:'Helper',instructions:'',engine,model:'',color:'blue'}))],
          conversations:[{id:'chat',botId:'bot',workdir:'/tmp',created:now}],
          messages:[],runs:[],files:[],tools:[],approvals:[]
        }};
        window.settingsRequests = [];
        window.modelRequests = [];
        window.modelWrites = [];
        window.modelFetches = 0;
        window.modelAgents = [];
        window.deferModels = false;
        window.EventSource = class {constructor(){window.events=this;}close(){}};
        window.fetch = async (url, options = {}) => {
          if (String(url).split("?")[0] === '/v1/state') return Response.json(window.snapshot);
          if (url === '/v1/account') return Response.json({userId:'',email:'',signingIn:false});
          if (url === '/v1/runtimes/detect' && window.claude) {
            window.claude.progress = 'Detecting';
            window.snapshot.sequence++;
            return Response.json({ok:true});
          }
          const agent = window.snapshot.runtimes.find(entry => url.startsWith('/v1/runtimes/' + entry.engine + '/'));
          if (agent && (url.endsWith('/prepare') || url.endsWith('/cancel-install'))) {
            agent.status = url.endsWith('/prepare') ? 'installing' : 'missing';
            window.snapshot.sequence++;
            return Response.json({ok:true});
          }
          if (url === '/v1/runtimes/claude/login') {
            return new Promise((resolve, reject) => {
              window.claudeLogin = options.signal;
              options.signal.addEventListener('abort', () => reject(options.signal.reason));
              window.finishClaudeLogin = account => {
                if (!account) return resolve(Response.json({error:'Sign-in did not complete. Please try again.'}, {status:400}));
                Object.assign(window.claude, {status:'ready', authenticated:true, account});
                window.snapshot.sequence++;
                resolve(Response.json({ok:true}));
              };
            });
          }
          if (agent && (url.endsWith('/login') || url.endsWith('/auth'))) {
            const request = JSON.parse(options.body);
            window.lastLogin = { url, ...request };
            Object.assign(agent, {status:'ready', authenticated:true, authMode:request.key ? 'api_key' : 'cli'});
            window.snapshot.sequence++;
            return Response.json({ok:true});
          }
          if (url === '/v1/settings') {
            const settings = JSON.parse(options.body);
            return new Promise((resolve, reject) => window.settingsRequests.push({
              settings,
              fail: () => resolve(Response.json({error:'Invalid theme.'}, {status:400})),
              finish: () => {
                window.snapshot.state.settings = settings;
                window.snapshot.sequence++;
                resolve(Response.json(settings));
              }
            }));
          }
          if (url === '/v1/bots/bot/model' && options.method === 'PUT') {
            const selection = JSON.parse(options.body);
            window.modelWrites.push(selection);
            if (window.deferNextModelWrite) {
              window.deferNextModelWrite = false;
              return new Promise(resolve => {
                window.rejectModelWrite = () => resolve(Response.json({error:'Write rejected'}, {status:409}));
              });
            }
            const {engine, model, reasoningEffort, serviceTier} = selection;
            const bot = Object.assign(window.snapshot.state.bots[0], {engine, model, reasoningEffort, serviceTier});
            window.snapshot.sequence++;
            return Response.json(bot);
          }
          if (url.endsWith('/models')) {
            window.modelFetches++;
            const engine = url.split('/')[3];
            window.modelAgents.push(engine);
            if (engine === 'antigravity') {
              if (window.rawAntigravityCatalog) return Response.json([
                {id:'gemini-4-neon-high',label:'Gemini 4 Neon (High)'},
                {id:'gemini-4-neon-low',label:'Gemini 4 Neon (Low)'}
              ]);
              return Response.json([
                {id:'gemini-4-neon',label:'Gemini 4 Neon',isDefault:true,defaultReasoningEffort:'medium',
                  reasoningEfforts:['high','xhigh','medium','low'].map(effort => ({
                    reasoningEffort:effort,description:effort,nativeModelId:'gemini-4-neon-' + effort
                  }))},
                {id:'gemini-4-carbon',label:'Gemini 4 Carbon'}
              ]);
            }
            if (engine === 'codex') {
              const fast = {id:'priority', name:'Fast', description:'2x speed, increased usage'};
              const ultrafast = {id:'ultrafast', name:'Ultrafast', description:'The fastest available responses for latency-sensitive work.'};
              return Response.json([
                {id:'codex/gpt-6.2-sol', aliasId:'gpt-6.2-sol', label:'GPT-6.2-Sol', isDefault:true, serviceTiers:[fast, ultrafast], reasoningEfforts:[
                  {reasoningEffort:'low', description:'Quick'}, {reasoningEffort:'high', description:'Thorough'}
                ]},
                {id:'gpt-6.3-astra', label:'GPT-6.3-Astra', defaultReasoningEffort:'medium', serviceTiers:[fast],
                  reasoningEfforts:['low','medium','high','xhigh','max','ultra','persistent'].map(reasoningEffort => ({
                    reasoningEffort,description:reasoningEffort === 'persistent' ? 'Keep working on long-running tasks' : ''
                  }))},
                {id:'another', label:'Another Ultrafast model', serviceTiers:[ultrafast]},
                {id:'fast', label:'Fast model', serviceTiers:[{...fast, description:'1.5x speed'}]},
                {id:'standard', label:'Standard model'}
              ]);
            }
            if (!window.deferModels) return Response.json([{id:'original',label:'Original model'}]);
            const version = window.snapshot.runtimes[0].version;
            return new Promise((resolve, reject) => window.modelRequests.push({
              version,
              finish: () => resolve(Response.json([{id:'model-' + version,label:'Runtime ' + version + ' model'}])),
              fail: () => reject(Error('Obsolete model lookup failed'))
            }));
          }
          return Response.json({});
        };
      ` },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 1100, height: 850, show: false, webPreferences: { backgroundThrottling: false } });
    await win.loadFile(path.join(out, "index.html"));
    const run = script => win.webContents.executeJavaScript(script).catch(error => {
      throw new Error("Renderer script failed: " + script, { cause: error });
    });
    const waitFor = predicate => run(`new Promise((resolve,reject)=>{
      const start=Date.now();
      const check=()=>{if(${predicate})resolve();else if(Date.now()-start>3000)reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(check,20);};check();
    })`);
    const settle = () => run("new Promise(resolve => setTimeout(resolve, 50))");
    const update = script => run(`${script};window.snapshot.sequence++;window.events.onmessage()`);
    const openSettings = async () => {
      await run("document.querySelector('.profile-button').click()");
      await waitFor("document.querySelector('.profile-menu button')");
      await run(`[...document.querySelectorAll('.profile-menu button')].find(button => button.textContent.includes('${chinese["Settings simplified"]}')).click()`);
      await waitFor("document.querySelector('#default-workdir')");
    };
    const chooseTheme = async label => {
      await run(`document.querySelector('.select-trigger[aria-label=${chinese["Theme"]}]').click()`);
      await waitFor(`document.querySelector('.select-menu[aria-label=${chinese["Theme"]}]:popover-open')`);
      await run(`[...document.querySelectorAll('.select-menu[aria-label=${chinese["Theme"]}]:popover-open [role=option]')].find(option => option.textContent === ${JSON.stringify(label)}).click()`);
      await waitFor(`document.querySelector('.select-trigger[aria-label=${chinese["Theme"]}]').textContent === ${JSON.stringify(label)}`);
    };
    const enterDirectory = value => run(`{
      const input = document.querySelector('#default-workdir');
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, ${JSON.stringify(value)});
      input.dispatchEvent(new Event('input', {bubbles:true}));
    }`);
    await waitFor("document.querySelector('.model-pill') && window.events");
    await waitFor("window.modelFetches === 1");
    assert.deepEqual(await run("window.modelAgents"), ['codex'], 'Startup must preload an unselected Bot agent while waiting for runtime detection');
    await update("window.snapshot.runtimes[0].status='ready'");
    await waitFor("window.modelFetches === 2");
    assert.deepEqual(await run("[...window.modelAgents].sort()"), ['codex', 'qoder'], 'Startup must preload the two agents used by four Bots without opening their menus');
    await openSettings();

    // The second write sees the first optimistic theme, but neither failure may
    // turn that rejected value into the dialog's new committed value.
    await chooseTheme(chinese["Dark"]);
    await waitFor("window.settingsRequests.length === 1");
    await chooseTheme(chinese["Light"]);
    await run("window.settingsRequests[0].fail()");
    await waitFor("window.settingsRequests.length === 2");
    await run("window.settingsRequests[1].fail()");
    await waitFor("document.querySelector('.settings-content [role=alert]')");
    await settle();
    assert.equal(await run(`document.querySelector('.select-trigger[aria-label=${chinese["Theme"]}]').textContent`), chinese["System default"]);
    assert.equal(await run("document.documentElement.dataset.theme"), await run("matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'"));

    // Keep canonical errors in state: existing feedback changes language with
    // the workspace instead of retaining the locale from a failed request.
    assert.equal(await run("document.querySelector('.error-toast > span').textContent"), chinese["Invalid theme simplified"]);
    await run("window.desktop = { setMenuLocale: async locale => { window.menuLocale = locale; } }; void 0");
    await update("window.snapshot.state.settings.language='en'");
    await waitFor("window.menuLocale === 'en'");
    await waitFor("document.querySelector('.error-toast > span').textContent === 'Invalid theme.'");
    assert.equal(await run("document.querySelector('.settings-content [role=alert]').textContent"), 'Invalid theme.');
    await update("window.snapshot.state.settings.language='zh-TW'");
    await waitFor("window.menuLocale === 'zh-TW'");
    await waitFor(`document.querySelector('.error-toast > span').textContent === '${chinese["Invalid theme traditional"]}'`);
    await update("window.snapshot.state.settings.language='zh-CN'");
    await waitFor("window.menuLocale === 'zh-CN'");
    await waitFor(`document.querySelector('.error-toast > span').textContent === '${chinese["Invalid theme simplified"]}'`);

    await run("delete window.desktop");

    // An unrelated fresh snapshot updates committed fields without replacing a
    // text edit that is still inside its debounce window.
    await enterDirectory('/pending-directory');
    await update("window.snapshot.state.settings.theme='dark';window.snapshot.state.settings.workdir='/server-directory'");
    await waitFor(`document.querySelector('.select-trigger[aria-label=${chinese["Theme"]}]').textContent === '${chinese["Dark"]}'`);
    assert.equal(await run("document.querySelector('#default-workdir').value"), '/pending-directory');
    await waitFor("window.settingsRequests.length === 3");
    assert.equal(await run("window.settingsRequests[2].settings.workdir"), '/pending-directory');
    await run("window.settingsRequests[2].finish()");
    await settle();
    assert.equal(await run("document.querySelector('#default-workdir').value"), '/pending-directory');

    // Closing submits the remaining text once; reopening reads the store's
    // optimistic value and then follows its failed-write rollback.
    await enterDirectory('/close-directory');
    await run(`document.querySelector('[aria-label=${chinese["Close settings"]}]').click()`);
    await waitFor("!document.querySelector('#default-workdir') && window.settingsRequests.length === 4");
    await openSettings();
    assert.equal(await run("document.querySelector('#default-workdir').value"), '/close-directory');
    await run("window.settingsRequests[3].fail()");
    await waitFor("document.querySelector('#default-workdir').value === '/pending-directory'");
    await run(`document.querySelector('[aria-label=${chinese["Close settings"]}]').click()`);
    await waitFor("!document.querySelector('#default-workdir')");

    // Qoder's prefetched catalog remains immediately usable across menu opens.
    await waitFor("document.querySelector('.model-options').textContent.includes('Original model')");
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu').matches(':popover-open') && document.querySelector('.model-options').getAttribute('aria-busy') === 'false'");
    await run("document.querySelector('.model-menu').hidePopover()");
    await settle();
    await run("window.deferModels=true;document.querySelector('.model-pill').click()");
    await settle();
    assert.equal(await run("window.modelFetches"), 2, 'Reopening a Qoder model menu must reuse the loaded catalog');
    assert.equal(await run("document.querySelector('.model-options').getAttribute('aria-busy')"), 'false');
    assert.equal(await run("[...document.querySelectorAll('.model-options [role=option]')].every(option => !option.disabled)"), true);
    const refreshModels = "document.querySelector('.model-menu:popover-open .model-refresh')";
    assert.equal(await run(`${refreshModels}.getAttribute('aria-label')`), speedLabels["Refresh models"]);
    await run("document.querySelector('.model-search input').focus();document.execCommand('insertText',false,'model')");
    await run(`${refreshModels}.click();${refreshModels}.click()`);
    await waitFor(`${refreshModels}.disabled && ${refreshModels}.querySelector('.spin') && window.modelRequests.length === 1`);
    assert.equal(await run("document.querySelector('.model-options').textContent.includes('Original model')"), true);
    await run("window.modelRequests.shift().fail()");
    await waitFor(`!${refreshModels}.disabled && document.querySelector('.model-menu [role=alert]')`);
    assert.equal(await run("document.querySelector('.model-options').textContent.includes('Original model')"), true);
    await run(`${refreshModels}.click()`);
    await waitFor("window.modelRequests.length === 1");
    await run("window.modelRequests.shift().finish()");
    await waitFor("document.querySelector('.model-options').textContent.includes('Runtime 1 model')");
    assert.equal(await run("document.querySelector('.model-search input').value"), 'model');
    assert.equal(await run("document.querySelector('.model-menu [role=alert]')"), null);
    assert.equal(await run("window.modelWrites.length"), 0);
    assert.deepEqual(await run("window.modelAgents.slice(2)"), ['qoder', 'qoder']);
    await run("document.querySelector('.model-menu').hidePopover()");
    await settle();

    // Changing the active runtime while its menu request is pending starts a
    // replacement lookup. An older completion must not finish the new lookup.
    await update("window.snapshot.runtimes[0].path='/updated-qoder'");
    await run("window.deferModels=true;document.querySelector('.model-pill').click()");
    await waitFor("window.modelRequests.length === 1 && document.querySelector('.model-options').getAttribute('aria-busy') === 'true'");
    await run("document.querySelector('.model-menu').hidePopover()");
    await settle();
    await run("document.querySelector('.model-pill').click()");
    await settle();
    assert.equal(await run("window.modelRequests.length"), 1, 'Reopening during loading must share the pending request');
    await update("window.snapshot.runtimes[0].version='2'");
    await waitFor("window.modelRequests.length === 2");
    await run("window.modelRequests[0].finish()");
    await settle();
    assert.equal(await run("document.querySelector('.model-options').getAttribute('aria-busy')"), 'true');
    await run("window.modelRequests[1].finish()");
    await waitFor("document.querySelector('.model-options').getAttribute('aria-busy') === 'false' && document.querySelector('.model-options').textContent.includes('Runtime 2 model')");
    assert.equal(await run("[...document.querySelectorAll('.model-options [role=option]')].every(option => !option.disabled)"), true);

    // A stale rejection arriving after the replacement succeeds cannot poison
    // the visible list or restore a perpetual loading state.
    await update("window.snapshot.runtimes[0].version='3'");
    await waitFor("window.modelRequests.length === 3");
    await update("window.snapshot.runtimes[0].version='4'");
    await waitFor("window.modelRequests.length === 4");
    await run("window.modelRequests[3].finish()");
    await waitFor("document.querySelector('.model-options').textContent.includes('Runtime 4 model') && document.querySelector('.model-options').getAttribute('aria-busy') === 'false'");
    await run("window.modelRequests[2].fail()");
    await settle();
    assert.equal(await run("document.querySelector('.model-menu [role=alert]')"), null);
    assert.equal(await run("document.querySelector('.model-options').getAttribute('aria-busy')"), 'false');
    assert.equal(await run("document.querySelector('.model-options').textContent.includes('Runtime 4 model')"), true);

    // A failed lookup remains retryable when the menu is reopened.
    await update("window.snapshot.runtimes[0].version='5'");
    await waitFor("window.modelRequests.length === 5");
    await run("window.modelRequests[4].fail()");
    await waitFor("document.querySelector('.model-menu [role=alert]')");
    await run("document.querySelector('.model-menu').hidePopover()");
    await settle();
    await run("document.querySelector('.model-pill').click()");
    await waitFor("window.modelRequests.length === 6");
    await run("window.modelRequests[5].finish()");
    await waitFor("document.querySelector('.model-options').textContent.includes('Runtime 5 model') && document.querySelector('.model-options').getAttribute('aria-busy') === 'false'");
    assert.equal(await run("document.querySelector('.model-menu [role=alert]')"), null);

    await run("document.querySelector('.model-menu').hidePopover()");
    await settle();
    // The picker stays editable throughout a reply, including effort and speed saves.
    await update(`
      window.snapshot.state.settings.theme='light';
      Object.assign(window.snapshot.state.bots[0], {engine:'codex', model:'gpt-6.2-sol', reasoningEffort:'low', serviceTier:'priority'});
      window.snapshot.state.runs = [{id:'reply', botId:'bot', conversationId:'chat', role:'router', phase:'router',
        engine:'codex', model:'gpt-6.2-sol', status:'running', created:now, updated:now, files:[], nativeIds:[]}];
    `);
    await waitFor("document.querySelector('.model-pill')?.textContent.includes('GPT-6.2-Sol')");
    assert.equal(await run("document.querySelector('.model-pill').disabled"), false);
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open .model-speed .select-trigger')");
    // Opening the picker schedules focus on the next frame, before the slider takes keyboard input.
    await waitFor("document.activeElement === document.querySelector('.model-menu .model-search input')");
    const openSpeed = async () => {
      await run("document.querySelector('.model-speed .select-trigger').click()");
      await waitFor("document.querySelector('.model-speed .select-menu:popover-open')");
    };
    const chooseModel = label => run(`[...document.querySelectorAll('.model-options > [role=option]')].find(option => option.textContent === ${JSON.stringify(label)}).click()`);
    const changeEffort = async (key) => {
      await waitFor("document.querySelector('.effort-range:enabled')");
      await run("document.querySelector('.effort-range').focus()");
      win.webContents.sendInputEvent({ type: "keyDown", keyCode: key });
      win.webContents.sendInputEvent({ type: "keyUp", keyCode: key });
    };
    const toggle = "document.querySelector('.effort-persistent:enabled')";
    assert.equal(await run(toggle), null);
    assert.equal(await run(`document.querySelector('.model-options [aria-selected="true"]').textContent`), 'GPT-6.2-Sol');
    await changeEffort("End");
    await waitFor("window.modelWrites.at(-1)?.reasoningEffort === 'high' && document.querySelector('.effort-range:enabled')");
    assert.equal(await run("window.modelWrites.at(-1).model"), "gpt-6.2-sol");
    await changeEffort("Home");
    await waitFor("document.querySelector('.effort-range:enabled') && window.modelWrites.at(-1)?.reasoningEffort !== 'high'");
    await chooseModel("GPT-6.3-Astra");
    await waitFor(`${toggle}?.getAttribute('aria-pressed') === 'false'`);
    assert.equal(await run("document.querySelector('.effort-range').max"), "5");
    const tip = `getComputedStyle(${toggle}, '::after').content`;
    const center = await run(`(() => {
      const rect = ${toggle}.getBoundingClientRect();
      return { x: Math.round(rect.left + rect.width / 2), y: Math.round(rect.top + rect.height / 2) };
    })()`);
    win.webContents.sendInputEvent({ type: "mouseMove", ...center });
    await waitFor(`${toggle}.matches(':hover')`);
    assert.equal(await run(tip), JSON.stringify(speedLabels.Persistent));
    assert.equal(await run(`${toggle}.title`), "", "do not show a second native tooltip");
    const captureEffort = async (name) => {
      if (!process.env.YOBO_SETTINGS_SCREENSHOT_DIR) return;
      await settle();
      fs.mkdirSync(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, { recursive: true });
      const footer = await run(`(() => {
        const { x, y, width, height } = document.querySelector('.model-effort-footer').getBoundingClientRect();
        return { x: Math.floor(x) - 8, y: Math.floor(y) - 8, width: Math.ceil(width) + 16, height: Math.ceil(height) + 16 };
      })()`);
      fs.writeFileSync(path.join(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, name), (await win.webContents.capturePage(footer)).toPNG());
    };
    await captureEffort('model-persistent-tip.png');
    win.webContents.sendInputEvent({ type: "mouseMove", x: 1, y: 1 });
    await waitFor(`${tip} === 'none'`);
    // All three displays change on commit, including while the write is pending.
    const effortDisplay = () => run(`[document.querySelector('.effort-range').value,
      document.querySelector('.effort-control-heading strong').dataset.effort,
      document.querySelector('.model-pill-effort').textContent]`);
    const previousEffort = await effortDisplay();
    const writesBeforePreview = await run("window.modelWrites.length");
    const dots = await run(`[...document.querySelectorAll('.effort-range-track i')].map(dot => {
      const rect = dot.getBoundingClientRect();
      return { x: Math.round(rect.left + rect.width / 2), y: Math.round(rect.top + rect.height / 2) };
    })`);
    const levels = ["Low", "Medium", "High", "Extra high", "Max", "Ultra"];
    assert.equal(dots.length, levels.length);
    for (const [i, dot] of dots.entries()) {
      win.webContents.sendInputEvent({ type: "mouseMove", ...dot });
      await waitFor(`document.querySelector('.effort-range-tip')?.textContent === ${JSON.stringify(speedLabels[levels[i]])}`);
      assert.equal(await run(`(() => {
        const tip = document.querySelector('.effort-range-tip').getBoundingClientRect();
        return tip.width > 0 && tip.bottom < ${dot.y} && Math.abs(tip.left + tip.width / 2 - ${dot.x}) <= 1;
      })()`), true, levels[i]);
      assert.deepEqual(await effortDisplay(), previousEffort);
      if (levels[i] === "Max") await captureEffort('model-effort-tip.png');
    }
    win.webContents.sendInputEvent({ type: "mouseMove", x: 1, y: 1 });
    await waitFor("!document.querySelector('.effort-range-tip')");
    assert.equal(await run("window.modelWrites.length"), writesBeforePreview);
    await run("window.deferNextModelWrite = true; document.querySelector('.effort-range').focus()");
    win.webContents.sendInputEvent({ type: "keyDown", keyCode: "End" });
    await waitFor("document.querySelector('.effort-range').value === '5'");
    assert.deepEqual(await effortDisplay(), ["5", "ultra", "· Ultra"]);
    assert.equal(await run("window.modelWrites.length"), writesBeforePreview);
    win.webContents.sendInputEvent({ type: "keyUp", keyCode: "End" });
    await waitFor("window.rejectModelWrite && document.querySelector('.model-picker[data-saving=true]')");
    assert.deepEqual(await effortDisplay(), ["5", "ultra", "· Ultra"]);
    await run("window.rejectModelWrite()");
    await waitFor("document.querySelector('.model-menu [role=alert]') && document.querySelector('.effort-range:enabled')");
    assert.deepEqual(await effortDisplay(), previousEffort);
    assert.equal(await run("window.modelWrites.length"), writesBeforePreview + 1);
    await changeEffort("End");
    await waitFor("document.querySelector('.model-pill:enabled')?.textContent.includes('Ultra')");
    assert.equal(await run("window.modelWrites.at(-1).reasoningEffort"), "ultra");
    await run(`${toggle}.click()`);
    await waitFor(`${toggle}?.getAttribute('aria-pressed') === 'true' && document.querySelector('.effort-range:disabled')`);
    win.webContents.sendInputEvent({ type: "mouseMove", ...dots[2] });
    await waitFor("document.querySelector('.effort-range:disabled:hover')");
    assert.equal(await run("document.querySelector('.effort-range-tip')"), null);
    win.webContents.sendInputEvent({ type: "mouseMove", x: 1, y: 1 });
    assert.deepEqual(await run("window.modelWrites.at(-1)"), {
      expectedEngine: "codex", engine: "codex", model: "gpt-6.3-astra", reasoningEffort: "persistent", serviceTier: "priority",
    });
    const verifyPersistent = async (labels) => {
      await waitFor(`document.querySelector('.model-pill-effort').textContent === ${JSON.stringify("· " + labels.Persistent)}`);
      assert.equal(await run("document.querySelector('.effort-control-heading strong').textContent"), labels.Persistent);
      assert.equal(await run("document.querySelector('.effort-description').textContent"), labels["Keep working on long tasks. This can use more tokens."]);
      assert.equal(await run(`${toggle}.getAttribute('aria-label')`), labels.Persistent);
    };
    await verifyPersistent(speedLabels);
    await update("window.snapshot.state.settings.language='zh-TW'");
    await verifyPersistent(traditionalSpeedLabels);
    await update("window.snapshot.state.settings.language='zh-CN'");
    await verifyPersistent(speedLabels);
    await run("document.querySelector('.model-menu').hidePopover()");
    win.setContentSize(480, 640);
    await waitFor("innerWidth === 480 && document.querySelector('.model-pill-persistent')?.getClientRects().length");
    assert.ok((await run("document.querySelector('.model-pill').getAttribute('aria-label')")).includes(speedLabels.Persistent));
    assert.equal(await run("document.querySelector('.model-pill-effort').getClientRects().length"), 0);
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open .effort-persistent[aria-pressed=true]')");
    if (process.env.YOBO_SETTINGS_SCREENSHOT_DIR) {
      await settle();
      fs.mkdirSync(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, { recursive: true });
      fs.writeFileSync(path.join(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, 'model-persistent.png'), (await win.webContents.capturePage()).toPNG());
    }
    await run(`${toggle}.click()`);
    await waitFor(`${toggle}?.getAttribute('aria-pressed') === 'false' && document.querySelector('.effort-range:enabled')?.value === '5'`);
    assert.equal(await run("window.modelWrites.at(-1).reasoningEffort"), "ultra");
    await run("document.querySelector('.model-menu').hidePopover()");
    win.setContentSize(1100, 850);
    await waitFor("innerWidth === 1100");
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open')");
    await run(`${toggle}.click()`);
    await waitFor(`${toggle}?.getAttribute('aria-pressed') === 'true'`);
    await chooseModel("GPT-6.2-Sol");
    await waitFor("document.querySelector('.model-pill:enabled')?.textContent.includes('GPT-6.2-Sol')");
    assert.equal(await run("document.querySelector('.effort-persistent')"), null);
    assert.equal(await run("window.modelWrites.at(-1).reasoningEffort"), "");
    const speedOptions = () => run("[...document.querySelectorAll('.model-speed [role=option] .select-label > span')].map(option => option.firstChild.textContent)");
    const speedDescriptions = () => run("[...document.querySelectorAll('.model-speed [role=option] small')].map(description => description.textContent)");
    const verifySpeedMenu = async (screenshot) => {
      assert.equal(await run(`(() => {
        const menu = document.querySelector('.model-speed .select-menu:popover-open');
        const {left, right, width} = menu.getBoundingClientRect();
        return width >= 220 && left >= 12 && right <= innerWidth - 12 && menu.scrollHeight === menu.clientHeight;
      })()`), true, 'Speed menu should fit near the right edge without compressing the descriptions');
      if (process.env.YOBO_SETTINGS_SCREENSHOT_DIR) {
        await settle();
        const directory = process.env.YOBO_SETTINGS_SCREENSHOT_DIR;
        fs.mkdirSync(directory, { recursive: true });
        fs.writeFileSync(path.join(directory, screenshot), (await win.webContents.capturePage()).toPNG());
      }
    };
    await openSpeed();
    assert.deepEqual(await speedOptions(), [speedLabels.Standard, speedLabels.Fast, speedLabels.Ultrafast]);
    assert.deepEqual(await speedDescriptions(), [
      speedLabels["Default speed"],
      speedLabels["{multiplier}x speed, increased usage"].replace("{multiplier}", "1.5"),
      speedLabels["The fastest available responses for latency-sensitive work."],
    ]);
    assert.deepEqual(await run("[...document.querySelectorAll('.model-speed [role=option] .model-speed-icon')].map(icon => icon.dataset.tier)"), ["standard", "priority", "ultrafast"]);
    assert.equal(await run("document.querySelector('.model-pill .model-speed-icon').dataset.tier"), "priority");
    assert.equal(await run(`(() => {
      const fast = document.querySelector('.model-pill .model-speed-icon');
      const ultrafast = document.querySelector('.model-speed [role=option] .model-speed-icon[data-tier=ultrafast]');
      const solid = fast.querySelector("path[fill=currentColor]");
      return fast.children.length === 1 && fast.getAttribute('viewBox') === ultrafast.getAttribute('viewBox') &&
        solid?.getAttribute('d') === ultrafast.querySelector("path[fill=currentColor]").getAttribute('d');
    })()`), true, 'Fast and Ultrafast should share the same filled bolt');
    await verifySpeedMenu("model-speed.png");
    await run(`[...document.querySelectorAll('.model-speed [role=option]')].find(option => option.textContent.startsWith(${JSON.stringify(speedLabels.Ultrafast)})).click()`);
    await waitFor(`document.querySelector('.model-speed .select-trigger:enabled')?.textContent === ${JSON.stringify(speedLabels.Ultrafast)}`);
    assert.equal(await run("window.modelWrites.at(-1).serviceTier"), "ultrafast");
    assert.equal(await run("document.querySelector('.model-pill .model-speed-icon').dataset.tier"), "ultrafast");
    assert.equal(await run("document.querySelector('.model-pill .agent-icon + .model-speed-icon + span')?.textContent"), "GPT-6.2-Sol");
    assert.equal(await run(`(() => {
      const icon = document.querySelector('.model-pill .model-speed-icon');
      return getComputedStyle(icon).color === getComputedStyle(icon.nextElementSibling).color;
    })()`), true, 'The pill bolt should match the model name color');
    assert.equal(await run(`(() => {
      const [outline, solid] = document.querySelectorAll('.model-pill .model-speed-icon > path');
      if (outline?.getAttribute('stroke') !== 'currentColor' || solid?.getAttribute('fill') !== 'currentColor') return false;
      const front = solid.getBBox();
      return outline.getBBox().x < front.x + front.width;
    })()`), true, 'Ultrafast should layer an outlined bolt behind the filled bolt');
    assert.match(await run("document.querySelector('.model-pill').getAttribute('aria-label')"), new RegExp(`${speedLabels.Ultrafast}$`));
    await run("document.querySelector('.model-menu').hidePopover()");
    win.setContentSize(480, 640);
    await waitFor("innerWidth === 480");
    await update("window.snapshot.state.settings.language='zh-TW'");
    await waitFor(`document.querySelector('.model-pill').getAttribute('aria-label').endsWith(${JSON.stringify(traditionalSpeedLabels.Ultrafast)})`);
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open')");
    await openSpeed();
    assert.deepEqual(await speedOptions(), [traditionalSpeedLabels.Standard, traditionalSpeedLabels.Fast, traditionalSpeedLabels.Ultrafast]);
    assert.equal((await speedDescriptions())[2], traditionalSpeedLabels["The fastest available responses for latency-sensitive work."]);
    await verifySpeedMenu("model-speed-narrow.png");
    await run("document.querySelector('.model-menu').hidePopover()");
    win.setContentSize(1100, 850);
    await waitFor("innerWidth === 1100");
    await update("window.snapshot.state.settings.language='zh-CN'");
    await waitFor(`document.querySelector('.model-pill').getAttribute('aria-label').endsWith(${JSON.stringify(speedLabels.Ultrafast)})`);
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open')");
    await chooseModel("Another Ultrafast model");
    await waitFor("document.querySelector('.model-pill:enabled')?.textContent.includes('Another Ultrafast model')");
    assert.equal(await run("window.modelWrites.at(-1).serviceTier"), "ultrafast");
    await chooseModel("Fast model");
    await waitFor("document.querySelector('.model-pill:enabled')?.textContent.includes('Fast model')");
    assert.equal(await run("window.modelWrites.at(-1).serviceTier"), "");
    assert.equal(await run("document.querySelector('.effort-range')"), null);
    assert.equal(await run("document.querySelector('.model-pill .model-speed-icon')"), null);
    await openSpeed();
    assert.deepEqual(await speedOptions(), [speedLabels.Standard, speedLabels.Fast]);
    assert.equal((await speedDescriptions())[1], speedLabels["{multiplier}x speed"].replace("{multiplier}", "1.5"));
    await run("document.querySelector('.model-speed .select-menu').hidePopover()");
    await chooseModel("Standard model");
    await waitFor("document.querySelector('.model-pill:enabled')?.textContent.includes('Standard model')");
    assert.equal(await run("document.querySelector('.model-speed')"), null);
    assert.equal(await run("document.querySelector('.model-pill .model-speed-icon')"), null);

    // Agent search keeps the compact overview separate from editable details.
    await run("document.querySelector('.model-menu').hidePopover()");
    await update("window.snapshot.state.runs=[]");
    await openSettings();
    await run("[...document.querySelectorAll('.settings-layout > nav button')].find(button => button.textContent === 'Agent').click()");
    await waitFor("document.querySelectorAll('.agent-card').length === 4");
    assert.equal(await run("getComputedStyle(document.querySelector('.agent-grid')).gridTemplateColumns.split(' ').length"), 2);
    assert.equal(await run("document.querySelector('.settings-content .agent-path')"), null);
    const searchAgents = value => run(`{
      const input = document.querySelector('.agent-search input');
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, ${JSON.stringify(value)});
      input.dispatchEvent(new Event('input', {bubbles:true}));
    }`);
    await searchAgents('  dEePsEeK  ');
    await waitFor("document.querySelectorAll('.agent-card').length === 1");
    assert.equal(await run("document.querySelector('.agent-card').getAttribute('aria-label')"), 'DeepSeek Harness');
    await searchAgents('unknown-agent');
    await waitFor("document.querySelector('.agent-empty')");
    assert.equal(await run("document.querySelectorAll('.agent-card').length"), 0);
    await searchAgents('');
    await waitFor("document.querySelectorAll('.agent-card').length === 4");
    win.setContentSize(620, 850);
    await waitFor("innerWidth <= 620");
    assert.equal(await run("getComputedStyle(document.querySelector('.agent-grid')).gridTemplateColumns.split(' ').length"), 1);
    assert.equal(await run("document.querySelector('.settings-content').scrollWidth <= document.querySelector('.settings-content').clientWidth"), true);
    win.setContentSize(1100, 850);
    await waitFor("innerWidth === 1100");
    await run("document.querySelector('.agent-card[aria-label=Codex]').click()");
    await waitFor("document.querySelector('.agent-details')");
    assert.equal(await run("document.querySelector('.setup-header .success-text').textContent"), speedLabels.Connected);
    assert.equal(await run("document.querySelector('.setup-extra input')"), null);
    await run("document.querySelector('.setup-path').click()");
    await waitFor("document.querySelector('.setup-extra input')?.placeholder === '/codex'");
    if (process.env.YOBO_SETTINGS_SCREENSHOT_DIR) {
      await settle();
      const directory = process.env.YOBO_SETTINGS_SCREENSHOT_DIR;
      fs.mkdirSync(directory, { recursive: true });
      fs.writeFileSync(path.join(directory, 'agent-details.png'), (await win.webContents.capturePage()).toPNG());
    }

    await run(`document.querySelector('[aria-label=\"${chinese["Back"]} Agent ${chinese["List"]}\"]').click()`);
    await waitFor("document.querySelector('.agent-grid')");
    await waitFor("document.activeElement.getAttribute('aria-label') === 'Codex'");

    const extraEngines = ["opencode", ...externalAgents.map(agent => agent.id)];
    await update(`window.snapshot.runtimes.push(...${JSON.stringify(extraEngines)}.map(engine => ({engine, status:'missing'})))`);
    await waitFor(`document.querySelectorAll('.agent-card .agent-icon').length === ${4 + extraEngines.length}`);
    await waitFor(`[...document.querySelectorAll('.agent-card img.agent-icon')].every(image => image.naturalWidth > 0)`);
    const logoNames = await run(`[...document.querySelectorAll('.agent-card img.agent-icon')].map(image =>
      new URL(image.currentSrc).pathname.split('/').at(-1).split('-icon')[0])`);
    const expected = ["qoder", "codex", "deepseek", "antigravity", ...extraEngines];
    assert.deepEqual(logoNames, expected.map(logoName));

    if (process.env.YOBO_SETTINGS_SCREENSHOT_DIR) {
      await settle();
      fs.writeFileSync(path.join(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, 'agent-list.png'), (await win.webContents.capturePage()).toPNG());
    }
    await verifyAllAgents({ run, update, waitFor, settle, win });
    await update("window.snapshot.runtimes.splice(4)");

    await run("document.querySelector('.agent-card[aria-label=Codex]').click()");
    await waitFor("document.querySelector('.setup-path')");
    await run("document.querySelector('.setup-path').click()");
    await waitFor("document.querySelector('.setup-extra input')");
    await run(`{
      const input = document.querySelector('.setup-extra input');
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, '/custom-codex');
      input.dispatchEvent(new Event('input', {bubbles:true}));
    }`);
    await run("document.querySelector('.setup-extra button').click()");
    await run(`document.querySelector('[aria-label=${chinese["Close settings"]}]').click()`);
    await waitFor("!document.querySelector('.settings-layout') && window.settingsRequests.length === 5");
    assert.equal(await run("window.settingsRequests[4].settings.codexPath"), '/custom-codex');
    await openSettings();
    await run("[...document.querySelectorAll('.settings-layout > nav button')].find(button => button.textContent === 'Agent').click()");
    await waitFor("document.querySelector('.agent-card[aria-label=Codex]')");
    await run("document.querySelector('.agent-card[aria-label=Codex]').click()");
    await waitFor("document.querySelector('.setup-path')");
    await run("document.querySelector('.setup-path').click()");
    await waitFor("document.querySelector('.setup-extra input')?.value === '/custom-codex'");
    await update("window.snapshot.runtimes[1].status = 'failed'");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels["Clear path and detect again"])}`);
    await run("window.settingsRequests[4].fail()");
    await waitFor("document.querySelector('.setup-extra input')?.value === ''");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels.Retry)}`);
    await update("window.snapshot.state.settings.codexPath = '  '");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels["Clear path and detect again"])}`);
    await run("document.querySelector('.setup-header button').click()");
    await waitFor("window.settingsRequests.length === 6");
    assert.equal(await run("window.settingsRequests[5].settings.codexPath"), "");
    await run("window.settingsRequests[5].finish()");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels.Retry)}`);
    await update("window.snapshot.runtimes[1].status = 'ready'");
    assert.equal(await run("document.querySelector('.setup-extra input').placeholder"), '/codex');

    await run(`document.querySelector('[aria-label=\\"${chinese["Back"]} Agent ${chinese["List"]}\\"]').click()`);
    await waitFor("document.querySelector('.agent-grid')");
    await update(`window.desktop = { platform: 'win32' };
      Object.assign(window.snapshot.runtimes[0], { status: 'missing', authenticated: false })`);
    await run("document.querySelector('.agent-card[aria-label=Qoder]').click()");
    await waitFor(`document.querySelector('.setup-header .primary')?.textContent === ${JSON.stringify(speedLabels["Download and install"])}`);
    await update("window.snapshot.state.settings.qoderPath = 'C:/Tools/qoder.exe'");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels["Clear path and detect again"])}`);
    await update("window.snapshot.state.settings.qoderPath = ''; window.snapshot.runtimes[0].status = 'authentication_required'");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels["Sign in to Qoder"])}`);
    await run("document.querySelector('.setup-header button').click()");
    await waitFor("window.lastLogin.url === '/v1/runtimes/qoder/login' && document.querySelector('.setup-header .success-text')");
    await update("window.desktop.platform = 'linux'; window.snapshot.runtimes[0].status = 'missing'");
    await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels["Download and install"])}`);
    await update("delete window.desktop; Object.assign(window.snapshot.runtimes[0], { status: 'ready', authenticated: true })");
    await run(`document.querySelector('[aria-label="${speedLabels["Back to agents"]}"]').click()`);
    await waitFor("document.querySelector('.agent-grid')");
    await searchAgents('agy');
    await waitFor("document.querySelectorAll('.agent-card').length === 1");
    const logoLoaded = async (image) => {
      await waitFor(`(${image})?.naturalWidth === 180`);
      return run(`(${image}).currentSrc`);
    };
    const antigravityLogo = await logoLoaded("document.querySelector('.agent-card[aria-label=Antigravity] img[alt=\"\"]')");
    assert.match(antigravityLogo, /antigravity-icon/);
    await run("document.querySelector('.agent-card[aria-label=Antigravity]').click()");
    await waitFor("document.querySelector('#agent-settings-heading').textContent === 'Antigravity'");
    assert.equal(await run("document.querySelector('.setup-header .primary').textContent"), speedLabels.Retry);
    await run("document.querySelector('.setup-path').click()");
    await waitFor("document.querySelector('.setup-extra input')?.placeholder === '/agy'");
    await run(`{
      const input = document.querySelector('.setup-extra input');
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, '/custom-agy');
      input.dispatchEvent(new Event('input', {bubbles:true}));
    }`);
    await run("document.querySelector('.setup-extra button').click()");
    await waitFor("window.settingsRequests.length === 7");
    assert.equal(await run("window.settingsRequests[6].settings.antigravityPath"), '/custom-agy');
    assert.equal(await run("window.settingsRequests[6].settings.deepseekPath"), '');
    await run("window.settingsRequests[6].finish()");
    await update("Object.assign(window.snapshot.runtimes[3], {status:'authentication_required', path:'/custom-agy', version:'1.5.25'})");
    await waitFor(`document.querySelector('.setup-header .primary')?.textContent === ${JSON.stringify(speedLabels["Sign in to {provider}"].replace("{provider}", "Antigravity"))}`);
    assert.equal(await run("document.querySelector('.agent-details').textContent.includes('agy acp --login')"), false);
    await update("Object.assign(window.snapshot.runtimes[3], {status:'ready', authenticated:true});window.snapshot.runtimes[2].status='authentication_required';window.snapshot.state.settings.language='en'");
    await waitFor("document.querySelector('.agent-details .success-text')?.textContent === 'Connected'");
    await run("document.querySelector('[aria-label=\"Back to agents\"]').click()");
    await waitFor("document.querySelector('.agent-search input')");
    await searchAgents('');
    await verifyClaudeSetup({ run, update, waitFor, settle, win });
    await run("document.querySelector('[aria-label=\"Close settings\"]').click()");
    await waitFor("!document.querySelector('.settings-layout')");
    await run("document.querySelector('.model-pill').click()");
    await waitFor("document.querySelector('.model-menu:popover-open .model-agent-trigger')");
    await run("document.querySelector('.model-menu .model-agent-trigger').click()");
    const agentLabels = () => run("[...document.querySelectorAll('.agent-option-label')].map(option => option.textContent)");
    assert.deepEqual(await agentLabels(), ['Codex', 'Qoder', 'Antigravity']);
    await run("document.querySelector('.model-search input').focus();document.execCommand('insertText',false,'DeepSeek')");
    assert.deepEqual(await agentLabels(), []);
    assert.equal(await run("document.querySelector('.model-menu-note').textContent"), 'No matching agents');
    await run("document.querySelector('.model-search input').select();document.execCommand('delete')");
    const antigravityOption = "[...document.querySelectorAll('.model-options [role=option]')].find(option => option.textContent.startsWith('Antigravity'))";
    assert.equal(await logoLoaded(`${antigravityOption}?.querySelector('img[alt=""]')`), antigravityLogo);
    await run(`${antigravityOption}.click()`);
    const modelLabels = () => run("[...document.querySelectorAll('.model-options > [role=option]')].map(option => option.textContent)");
    await waitFor("document.querySelector('.model-options').textContent.includes('Gemini 4 Neon')");
    assert.deepEqual(await modelLabels(), ['Default model', 'Gemini 4 Neon', 'Gemini 4 Carbon']);
    assert.equal(await logoLoaded("document.querySelector('.model-agent-trigger img[alt=\"\"]')"), antigravityLogo);
    await chooseModel("Gemini 4 Neon");
    await waitFor("document.querySelector('.model-pill:enabled')?.textContent.includes('Gemini 4 Neon')");
    assert.equal(await logoLoaded("document.querySelector('.model-pill img[alt=\"\"]')"), antigravityLogo);
    assert.equal(await run("window.modelWrites.at(-1).engine"), 'antigravity');
    assert.equal(await run("window.modelWrites.at(-1).model"), 'gemini-4-neon');
    assert.equal(await run("window.modelWrites.at(-1).reasoningEffort"), '');
    await changeEffort("End");
    await waitFor("document.querySelector('.model-pill-effort').textContent.includes('Extra high')");
    assert.equal(await run("window.modelWrites.at(-1).model"), 'gemini-4-neon');
    assert.equal(await run("window.modelWrites.at(-1).reasoningEffort"), 'xhigh');

    await update("Object.assign(window.snapshot.state.bots[0], {model:'gemini-4-neon-high', reasoningEffort:''})");
    await waitFor("document.querySelector('.model-pill-effort').textContent === '· High'");
    assert.deepEqual(await modelLabels(), ['Default model', 'Gemini 4 Neon', 'Gemini 4 Carbon']);
    assert.equal(await run("document.querySelector('.model-options [aria-selected=true]').textContent"), 'Gemini 4 Neon');
    assert.equal(await run("document.querySelector('.effort-range').value"), '2');
    await changeEffort("Home");
    await waitFor("document.querySelector('.model-pill-effort').textContent === '· Low'");
    assert.equal(await run("window.modelWrites.at(-1).model"), 'gemini-4-neon');
    assert.equal(await run("window.modelWrites.at(-1).reasoningEffort"), 'low');

    await update("window.rawAntigravityCatalog=true;window.snapshot.runtimes[3].version='raw-catalog';Object.assign(window.snapshot.state.bots[0], {model:'gemini-4-neon-high', reasoningEffort:''})");
    await waitFor("document.querySelector('.model-pill').textContent.includes('Gemini 4 Neon (High)')");
    assert.deepEqual(await modelLabels(), ['Default model', 'Gemini 4 Neon (High)', 'Gemini 4 Neon (Low)']);
    assert.equal(await run("document.querySelector('.effort-range')"), null);

    await run("document.querySelector('.model-agent-trigger').click()");
    await update("window.snapshot.runtimes[3].status='missing'");
    await waitFor(`!(${antigravityOption})`);
    assert.deepEqual(await agentLabels(), ['Codex', 'Qoder']);
    assert.equal(await run("document.querySelector('.model-options [aria-selected=true]')"), null);
    if (process.env.YOBO_SETTINGS_SCREENSHOT_DIR) {
      fs.writeFileSync(path.join(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, 'capsule-agents.png'), (await win.webContents.capturePage()).toPNG());
    }
    await update("window.snapshot.runtimes.forEach(runtime => runtime.status='missing')");
    await waitFor("document.querySelector('.model-menu-note')?.textContent === 'No Agent is ready on this device.'");
    assert.deepEqual(await agentLabels(), []);

    await run("document.querySelector('.model-menu').hidePopover();document.querySelector('.chat-pill').click()");
    assert.equal(await logoLoaded("document.querySelector('#bot-details .detail-link img[alt=\"\"]')"), antigravityLogo);
  } catch (error) {
    console.error(error);
    process.exitCode = 1;
    throw error;
  } finally {
    win?.destroy();
    fs.rmSync(out, { recursive: true, force: true });
    setImmediate(() => app.exit(process.exitCode || 0));
  }
});

function logoName(engine) {
  if (engine === "opencode2") return "opencode";
  if (engine === "qoder-cn") return "qoder";
  return engine;
}

async function verifySetupLogo(run, waitFor, engine) {
  await waitFor("document.querySelector('.setup-logo img.agent-icon')?.naturalWidth > 0");
  const src = await run("document.querySelector('.setup-logo img.agent-icon').currentSrc");
  assert.equal(new URL(src).pathname.split('/').at(-1).split('-icon')[0], logoName(engine));
}

async function verifyAllAgents({ run, update, waitFor, settle, win }) {
  const original = await run("window.snapshot.runtimes");
  assert.equal(original.length, 29);
  const click = selector => run(`document.querySelector('${selector}').click()`);
  for (const { engine } of original) {
    if (engine === 'claude') continue;
    const key = ['qwen', 'mimo', 'deepseek', 'opencode', 'opencode2', 'pi', 'omp', 'goose', 'hermes', 'kilo', 'droid', 'muse'].includes(engine);
    const local = engine === "opencode";
    await update(`window.lastLogin = null; window.subject = window.snapshot.runtimes.find(entry => entry.engine === '${engine}');
      Object.assign(window.subject, {status:'missing', authenticated:false, version:'', path:'', authMode:''})`);
    await waitFor(`document.querySelector('#agent-status-${engine}.missing')`);
    await click(`#agent-status-${engine}`);
    await waitFor(`document.querySelector('.setup-header .primary')?.textContent === ${JSON.stringify(speedLabels["Download and install"])}`);
    await verifySetupLogo(run, waitFor, engine);
    assert.equal(await run("document.querySelectorAll('.agent-setup .primary').length"), 1, engine);
    assert.deepEqual(await run(`(() => {
      const button = document.querySelector('.setup-toolbar .icon-button');
      return [button.textContent, button.title, button.getAttribute('aria-label'), !!button.querySelector('svg')];
    })()`), ["", speedLabels["Check again"], speedLabels["Check again"], true], engine);
    assert.doesNotMatch(await run("document.querySelector('.agent-setup').textContent"), /npm|terminal|--acp|--cli/);
    await click('.setup-header .primary');
    await waitFor("window.subject.status === 'installing' && document.querySelector('.setup-header .secondary:not(:disabled)')");
    await update(`Object.assign(window.subject, {status:'${local ? "ready" : "authentication_required"}', version:'2.0.0',
      path:'/managed/${engine}', authenticated:${local}, authMode:'${local ? "local" : ""}'})`);
    await waitFor("document.querySelectorAll('.agent-setup .primary').length === 1");
    if (local) await click('.setup-row .primary');
    if (key) {
      await waitFor("document.querySelector('.setup-key input[type=password]') && document.querySelector('.setup-key .primary:disabled')");
      await run(`{
        const input = document.querySelector('.setup-key input');
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, 'fixture');
        input.dispatchEvent(new Event('input', {bubbles:true}));
      }`);
      await waitFor("document.querySelector('.setup-key .primary:not(:disabled)')");
    } else {
      assert.match(await run("document.querySelector('.setup-header .primary').textContent"), new RegExp("^" + speedLabels["Sign in"] + " "), engine);
    }
    const regional = ['minimax', 'kimi', 'zcode'].includes(engine);
    assert.equal(await run("!!document.querySelector('.setup-row .select-trigger')"), regional, engine);
    if (regional) {
      await click('.setup-row .select-trigger');
      await waitFor("document.querySelector('.setup-row .select-menu:popover-open')");
      await click('.setup-row [role=option]:last-child');
    }
    if (process.env.YOBO_SETTINGS_SCREENSHOT_DIR && ['kimi', 'qwen', 'gemini'].includes(engine)) {
      await settle();
      const bounds = await run(`(() => {
        const rect = document.querySelector('.settings-layout').getBoundingClientRect();
        return { x: Math.round(rect.x), y: Math.round(rect.y), width: Math.round(rect.width), height: Math.round(rect.height) };
      })()`);
      fs.writeFileSync(path.join(process.env.YOBO_SETTINGS_SCREENSHOT_DIR, `${engine}-setup.png`), (await win.webContents.capturePage(bounds)).toPNG());
    }
    await click('.agent-setup .primary');
    await waitFor("window.lastLogin && document.querySelector('.setup-header .success-text')");
    const login = await run("window.lastLogin");
    assert.equal(login.url, `/v1/runtimes/${engine}/${engine === 'deepseek' ? 'auth' : 'login'}`);
    assert.equal(login.key, key ? 'fixture' : undefined);
    assert.equal(login.region, regional ? 'global' : undefined);
    assert.equal(await run("document.querySelectorAll('.agent-setup .primary, .agent-setup input[type=password]').length"), 0, engine);
    await click('.setup-toolbar button');
    await waitFor("document.querySelector('.agent-grid')");
  }
  await update(`window.snapshot.runtimes = ${JSON.stringify(original)}`);
  await waitFor("document.querySelector('#agent-status-codex.ready')");
}

async function verifyClaudeSetup({ run, update, waitFor, settle, win }) {
  const capture = async name => {
    const directory = process.env.YOBO_SETTINGS_SCREENSHOT_DIR;
    if (!directory) return;
    await settle();
    const bounds = await run(`(() => {
      const rect = document.querySelector('.settings-layout').getBoundingClientRect();
      return { x: Math.round(rect.x), y: Math.round(rect.y), width: Math.round(rect.width), height: Math.round(rect.height) };
    })()`);
    fs.writeFileSync(path.join(directory, `claude-${name}.png`), (await win.webContents.capturePage(bounds)).toPNG());
  };
  const click = selector => run(`document.querySelector('.agent-setup ${selector}').click()`);
  const expectAction = key => waitFor(`document.querySelectorAll('.agent-setup .primary').length === 1 &&
    document.querySelector('.setup-header .primary').textContent === ${JSON.stringify(speedLabels[key])}`);
  await update(`window.claude = {engine:'claude', status:'missing', authenticated:false, path:'', version:''};
    window.snapshot.runtimes.push(window.claude);
    window.snapshot.state.settings.language='zh-CN'`);
  await waitFor("document.querySelector('#agent-status-claude')");
  await run("document.querySelector('#agent-status-claude').closest('button').click()");
  await expectAction('Download and install');
  await verifySetupLogo(run, waitFor, "claude");
  await waitFor("document.activeElement.id === 'agent-settings-heading'");
  assert.doesNotMatch(await run("document.querySelector('.agent-setup').textContent"), /npm|--cli|claude-agent-acp/);
  assert.equal(await run("document.querySelectorAll('.agent-setup [aria-expanded=false]').length"), 2);
  await capture('install');
  await click('.primary');
  await waitFor("document.querySelector('.setup-header .secondary:not(:disabled)')");
  await click('.setup-header .secondary');
  await expectAction('Download and install');
  await click('.primary');
  await waitFor("window.claude.status === 'installing'");
  await update("Object.assign(window.claude, {status:'failed',error:'Could not install the agent. Check your network and try again.'})");
  await expectAction('Retry');
  await click('.primary');
  await waitFor("window.claude.status === 'installing'");
  await update("Object.assign(window.claude, {status:'authentication_required',version:'0.120.1',path:'/managed/claude-agent-acp',error:''})");
  await expectAction('Sign in to Claude');
  await capture('login');
  await click('.setup-toolbar button:last-child');
  await waitFor("window.claude.progress && document.querySelector('.setup-toolbar button:disabled')");
  assert.equal(await run("document.querySelector('.setup-header .primary')"), null);
  await update("window.claude.progress=''");
  await expectAction('Sign in to Claude');
  await click('.primary');
  await waitFor(`document.querySelector('.setup-value').textContent === ${JSON.stringify(speedLabels["Waiting for browser approval…"])}`);
  await click('.setup-header .secondary');
  await waitFor("window.claudeLogin.aborted");
  await expectAction('Sign in to Claude');
  await click('.primary');
  await run("window.finishClaudeLogin('')");
  await waitFor("document.querySelector('.agent-setup [role=alert]')");
  await expectAction('Sign in to Claude');
  await click('.primary');
  await run("window.finishClaudeLogin('first@example.com')");
  await waitFor("document.querySelector('.setup-value').textContent === 'first@example.com'");
  assert.equal(await run("document.querySelector('.setup-header .success-text').textContent"), speedLabels.Connected);
  assert.equal(await run("document.querySelector('.agent-setup .primary')"), null);
  await click('.setup-row .secondary');
  await run("window.finishClaudeLogin('second@example.com')");
  await waitFor("document.querySelector('.setup-value').textContent === 'second@example.com'");
  await capture('connected');
  await click('.setup-options > div:last-child button');
  await waitFor("document.querySelector('p.setup-extra')");
  await click('.setup-path');
  await waitFor("document.querySelector('.setup-extra input')");
  assert.equal(await run("document.querySelector('.setup-extra input').placeholder"), '/managed/claude-agent-acp');
  assert.equal(await run("document.querySelector('p.setup-extra')"), null);
  await update("window.snapshot.state.settings.theme='dark'");
  win.setContentSize(620, 850);
  await waitFor("innerWidth === 620");
  assert.ok(await run("document.querySelector('.settings-content').scrollWidth <= document.querySelector('.settings-content').clientWidth"));
  await capture('narrow');
  await run(`{
    const input = document.querySelector('.setup-extra input');
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, '/custom/claude-agent-acp');
    input.dispatchEvent(new Event('input', {bubbles:true}));
  }`);
  await click('.setup-extra button');
  await waitFor("window.settingsRequests.at(-1).settings.acpPaths?.claude === '/custom/claude-agent-acp'");
  await waitFor("!document.querySelector('.setup-row .secondary')");
  await run("Object.assign(window.claude, {status:'failed',authenticated:false});window.settingsRequests.at(-1).finish()");
  await waitFor(`document.querySelector('.setup-header button')?.textContent === ${JSON.stringify(speedLabels["Clear path and detect again"])}`);
  await click('.setup-header button');
  await waitFor("window.settingsRequests.at(-1).settings.acpPaths?.claude === ''");
  await run("Object.assign(window.claude, {status:'ready',authenticated:true,authMode:'api_key'});window.settingsRequests.at(-1).finish()");
  await waitFor(`document.querySelector('.setup-value').textContent === ${JSON.stringify(speedLabels["API key configured"])}`);
  assert.equal(await run("document.querySelector('.setup-row .secondary')"), null);
  win.setContentSize(1100, 850);
  await click('.setup-toolbar button');
  await waitFor("document.activeElement.querySelector('#agent-status-claude')");
  await update("window.snapshot.runtimes.pop(); window.snapshot.state.settings.language='en'; window.snapshot.state.settings.theme='light'");
  await waitFor("document.querySelector('[aria-label=\"Close settings\"]')");
}
