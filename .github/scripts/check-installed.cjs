const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const { spawn, execFileSync } = require("node:child_process");
const { setTimeout: delay } = require("node:timers/promises");
const [executable, mode, catalogFile] = process.argv.slice(2);
const directory = process.env.RUNNER_TEMP || process.env.YOBO_SMOKE_ROOT;
assert(directory && path.isAbsolute(directory));
const previousVersion = process.env.PREVIOUS || '0.2.0';
assert(['0.1.0','0.2.0'].includes(previousVersion));
const profile = path.join(directory, "test-profile");
const storage = path.join(directory, "test-storage");
const port = 28417;
const endpoint = "http://127.0.0.1:" + port;
const catalog = JSON.parse(fs.readFileSync(catalogFile, "utf8"));
const mac = process.platform === "darwin";
const windows = process.platform === "win32";
let resources = path.resolve(path.dirname(executable), mac ? "../Resources" : "resources");
const version = p => mac ? execFileSync("plutil", ["-extract", "CFBundleShortVersionString", "raw", path.resolve(path.dirname(p), "../Info.plist")], {encoding:"utf8"}).trim() : "";
async function eventually(fn, ms, message) {
  const end = Date.now() + ms;
  while (Date.now()<end) {
    if (await fn()) return;
    await delay(200);
  }
  throw Error(message);
}

async function connect() {
  const pages = await fetch(endpoint + "/json/list", {signal:AbortSignal.timeout(2000)}).then(r=>r.json());
  const page = pages.find(p => p.type === "page" && p.url.startsWith("http://127.0.0.1:"));
  if(!page) return;
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((ok,fail)=>{ws.onopen=ok; ws.onerror=()=>fail(Error("Cannot connect to test window"))});
  let id = 0;
  const waiting = new Map();
  ws.onmessage = event => {
    const message=JSON.parse(event.data);
    if(waiting.has(message.id)) {
      waiting.get(message.id)(message.result);
      waiting.delete(message.id);
    }
  };
  const evaluate = expression => new Promise((ok,fail)=>{
    const request = ++id;
    const timeout = setTimeout(()=>fail(Error("App UI request timed out")), 15000);
    waiting.set(request, value=>{
      clearTimeout(timeout);
      if (!value || value.exceptionDetails) return fail(Error("App UI rejected test interaction"));
      ok(value.result.value);
    });
    ws.send(JSON.stringify({id:request,method:"Runtime.evaluate",params:{expression,awaitPromise:true,returnByValue:true}}));
  });
  return { ws, evaluate };
}

async function check() {
  assert(!await fetch(endpoint+"/json/list").then(()=>true).catch(()=>false));
  if(mac) assert.equal(version(executable),mode==="new"?"0.2.1":previousVersion);
  fs.mkdirSync(profile,{recursive:true});
  const temp = path.join(directory, "desktop-temp");
  fs.mkdirSync(temp, {recursive:true});
  const draft = mode==="upgrade" && process.env.MODE==="draft";
  const child = spawn(executable, [...(draft?["--inspect-brk=127.0.0.1:0"]:mode==="new"?["--inspect=127.0.0.1:0"]:[]),"--remote-debugging-address=127.0.0.1", "--remote-debugging-port="+port, "--user-data-dir="+profile, "--disable-gpu"], {
    stdio:["ignore","ignore","pipe"],
    env:{...process.env,TMPDIR:temp + "/",DO_NOT_TRACK:"1",CI:"true",YOBO_TELEMETRY_DISABLED:"1",YOBO_DATA_DIR:storage},
  });
  const verifyMenu = mode === "new" && require("./menu-probe.cjs")(child);
  child.on("exit",(code,signal)=>console.log("Test app exited",code,signal));
  child.stderr.on("data",buf=>{
    for(const line of buf.toString().split("\n")) {
      if(/Squirrel|ShipIt|SQRL|updat(e|er)|NSCocoaError|Bundle error|FATAL|fuse|sandbox|AppImage/i.test(line))
        console.log("Updater diagnostic",line.replace(/(?:https?|file):\S+/gi,"[url]").replace(/[a-zA-Z0-9_-]{36,}/g,"[redacted]").slice(0,320));
    }
  });
  child.on("error",err=>{throw err});
  let client;
  try {
    const feed = draft && await require("./test-update-feed.cjs")(child, directory);
    await eventually(async()=>{client=await connect().catch(()=>null);return !!client},60000,"Application did not start");
    if (process.platform==="linux" && executable.endsWith(".AppImage")) {
      const mounts=fs.readFileSync("/proc/self/mountinfo","utf8").split("\n")
        .filter(line=>line.includes(" - fuse")&&line.includes("/.mount_"))
        .map(line=>path.join(line.split(" ")[4],"resources"))
        .filter(folder=>fs.existsSync(path.join(folder,"app.asar")));
      assert.equal(mounts.length,1,"Expected one mounted AppImage with Yobo resources");
      resources=mounts[0];
      console.log("Verified direct AppImage launch and active FUSE mount");
    }
    const run=client.evaluate;
    const wait=selector=>eventually(()=>run("!!document.querySelector("+JSON.stringify(selector)+")"),20000,"Missing "+selector);
    const click=async selector=>{await wait(selector);await run("document.querySelector("+JSON.stringify(selector)+").click()")};
    await wait('.profile-button');
    const state=await run(`(async()=>{
      const options={headers:{Authorization:'Bearer '+sessionStorage.getItem('yobo-token')}};
      const state=await fetch('/v1/state',options).then(r=>r.json());
      const apps=await fetch('/v1/connector-apps',options).then(r=>r.json());
      return {runtimes:state.runtimes.length,apps:apps.filter(app=>app.catalogDriven).map(app=>app.id),anonymous:(await fetch('/v1/state',{credentials:'omit'})).status};
    })()`);
    console.log("Installed app session",mode,state.runtimes,"agents,",state.apps.length,"connectors, anonymous access",state.anonymous);
    assert.equal(state.anonymous,401);
    const lang = '.settings-content .searchable-select .select-trigger';
    const options = '.searchable-select-options [role=option]';
    const names=JSON.parse(fs.readFileSync(path.join(path.dirname(catalogFile),'locales/language-names.json'),'utf8'));
    const preserve = mac && process.env.PREVIOUS === '0.2.0';
    const chooseLanguage = async (choice,locale) => {
      await click(lang);
      await wait(options);
      assert(await run(`(() => {const option=[...document.querySelectorAll('${options}')].find(b=>b.firstElementChild.textContent===${JSON.stringify(names[choice])}); if (!option) return false; option.click(); return true;})()`));
      await eventually(()=>run(`document.documentElement.lang === ${JSON.stringify(locale)}`), 5000, "Language not applied "+locale);
    };
    if(mode==="upgrade" && preserve) {
      await click('.profile-button');
      await click('#profile-menu button');
      await chooseLanguage('zh-TW','zh-TW');
      await click('.settings-close button');
      await delay(800);
      console.log('Selected Traditional Chinese on 0.2.0 before the signed update.');
    }
    if(mode==="upgrade") {
      await wait('.update-button[data-phase=available]');
      await click('.update-button');
      await wait('.update-modal .update-version');
      const offer=await run("document.querySelector('.update-version').textContent");
      assert(offer.includes(previousVersion)&&offer.includes("0.2.1"));
      await click('.update-modal .secondary');
      await delay(1000);
      assert(await run("!!document.querySelector('.update-button[data-phase=available]') && !document.querySelector('.update-modal')"));
      await click('.update-button');
      await run(`(window.traceUpdate=[],new MutationObserver(()=>{
        const el=document.querySelector('.update-button');
        const event=[el?.dataset.phase||"none",document.querySelector(".update-ring")?.getAttribute("aria-valuenow")||""].join(" ");
        if(window.traceUpdate.at(-1)!==event)window.traceUpdate.push(event);
      }).observe(document.body,{childList:true,subtree:true,attributes:true,attributeFilter:["data-phase","aria-valuenow"]}),true)`);
      if (draft) feed.idle();
      const roots = new Set([temp, require("node:os").tmpdir(), execFileSync("getconf", ["DARWIN_USER_TEMP_DIR"], {encoding:"utf8"}).trim()]);
      const archives = () => [...roots].flatMap(root => fs.readdirSync(root,{withFileTypes:true})
        .filter(item=>item.isDirectory() && item.name.startsWith("yobo-update-"))
        .map(item=>path.join(root,item.name,"Yobo-0.2.1-mac-arm64.zip")).filter(p=>fs.existsSync(p)));
      assert.equal(archives().length,0,"Later must leave the ZIP untouched");
      // Keep a read-only handle to the ZIP the app itself downloads. The updater
      // removes the pathname as soon as ShipIt accepts it.
      const handles = new Map();
      const watch = setInterval(()=>{
        for(const p of archives()) {
          if(handles.has(p)) continue;
          try { handles.set(p,fs.openSync(p,fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW)); }
          catch (error) { if(error.code!=="ENOENT") throw error; }
        }
      },40);
      watch.unref();
      console.log("The Later action left the update directory empty");
      await click('.update-modal .primary');
      await eventually(()=>run("!!document.querySelector('.update-ring')"),12000,"No download indicator");
      console.log("Confirmed Later, download, and progress");
      let previous="", failed=false;
      await eventually(async()=>{
        if(client.ws.readyState===WebSocket.OPEN){
          const trace=await run("window.traceUpdate.join(',')").catch(()=>"");
          if(trace&&trace!==previous){
            console.log("Trace phase",trace.slice(previous.length).slice(-200));
            previous=trace;
          }
          if(trace.endsWith("failed ")) {
            if(failed)throw Error("Installed client signaled update failure twice");
            failed=true;
            console.log("Retrying via the visible update button");
            await delay(1500);
            await click('.update-button');
          }
        }
        try { return fs.existsSync(executable)&&version(executable)==="0.2.1" }
        catch { return false }
      },120000,"Updated app did not replace the previous version");
      await eventually(()=>{
        try {
          const pids = execFileSync("pgrep",["-x","Yobo"],{stdio:"pipe"}).toString().trim().split(/\s+/);
          return pids.some(pid=>Number(pid)>0&&Number(pid)!==child.pid);
        } catch {return false}
      },45000,"Did not relaunch");
      clearInterval(watch);
      if (draft) {
        assert(failed, "The truncated download should trigger recovery");
        feed.finish();
        console.log("Confirmed interrupted download, retry and automatic restart with the signed draft");
      }
      const received = Array.from(handles.values()).map(fd=>{
        const hash = createHash("sha256").update(fs.readFileSync(fd)).digest("hex");
        fs.closeSync(fd);
        return hash;
      });
      assert.ok(received.length > 0, "The app must download the signed ZIP");
      assert.ok(received.includes(process.env.DIGEST), "Observed the final checked ZIP");
      assert.equal(received.at(-1),process.env.DIGEST);
      console.log("SHA-256 of the actual in-app download",received.at(-1));
      console.log("Verified native update to 0.2.1 and a new running process");
      return;
    }
    await click('.profile-button');
    await click('#profile-menu button');
    if (mode === "new") {
      await wait('#default-workdir');
      if (mac) {
        await wait('.settings-content .statistics');
        assert(await run('document.querySelector(".settings-content .statistics").closest("section").matches(":last-of-type")'));
        console.log("Verified Privacy is the last section in General.");
      }
      const systemLanguage = await run("navigator.language");
      const system = !/^zh/i.test(systemLanguage) ? "en" : /hant|tw|hk|mo/i.test(systemLanguage) ? "zh-TW" : "zh-CN";
      const initial = preserve ? 'zh-TW' : system;
      await eventually(()=>run(`document.documentElement.lang === ${JSON.stringify(initial)}`),5000,'Incorrect startup language');
      await verifyMenu(initial);
      if (preserve) console.log('The previous language setting survived the signed update.');
      const order=system==='en'?['zh-CN','en','zh-TW']:['zh-CN','zh-TW','en'];
      names.system = system==='en'?'跟隨系統':'System';
      for(const choice of [...order,'system']) {
        const locale=choice==='system'?system:choice;
        await chooseLanguage(choice, locale);
        await verifyMenu(locale);
        await delay(270);
      }
      console.log("Verified settings changes and the return to the system language on the native menu.");
    }
    await click('.settings-layout nav button:nth-child(2)');
    await wait('.agent-card img.agent-icon');
    if(mode==="old") {
      console.log("Previous version OK");
      return;
    }
    assert.equal(state.runtimes,catalog.length);
    assert.equal(new Set(state.apps).size,1698);
    await eventually(()=>run(`[...document.querySelectorAll('.agent-card img.agent-icon')].filter(img=>img.naturalWidth&&img.naturalHeight).length===${catalog.length}`),15000,"Some agent icons did not load");
    const data=await run(`[...document.querySelectorAll('.agent-card')].map(card=>[card.getAttribute('aria-describedby').slice('agent-status-'.length), new URL(card.querySelector('img.agent-icon').currentSrc).pathname.split('/').at(-1)])`);
    const files=new Map(data);
    for(const {id,sha256} of catalog) {
      const file=files.get(id);
      assert(file&&path.basename(file)===file,id);
      const image=fs.readFileSync(path.join(resources,"dist","assets",file));
      assert.equal(createHash("sha256").update(image).digest("hex"),sha256,id);
    }
    console.log("Verified all",files.size,"decoded agent marks match published artwork across",new Set(files.values()).size,"files");
    const atlas=fs.readdirSync(path.join(resources,'dist','assets')).filter(f=>f.startsWith('connector-artwork-')&&f.endsWith('.webp'));
    assert.equal(atlas.length,1);
    const fromTag=path.resolve(path.dirname(catalogFile),'../desktop/src/features/connectors');
    const artwork=fs.readFileSync(path.join(resources,'dist','assets',atlas[0]));
    assert(artwork.equals(fs.readFileSync(path.join(fromTag,'connector-artwork.webp'))));
    const {cells,size,width,height}=JSON.parse(fs.readFileSync(path.join(fromTag,'icon-atlas.json'),'utf8'));
    const tiles=state.apps.map(id=>{
      assert(Array.isArray(cells[id]),id);
      return cells[id];
    });
    const verified=await run(`(async()=>{
      const img = new Image(); img.src='/assets/${atlas[0]}'; await img.decode();
      if(img.naturalWidth!==${width}||img.naturalHeight!==${height}) return -1;
      const canvas=document.createElement("canvas");
      canvas.width=img.naturalWidth; canvas.height=img.naturalHeight;
      const ctx=canvas.getContext('2d');ctx.drawImage(img,0,0);
      const pixels=ctx.getImageData(0,0,canvas.width,canvas.height).data;
      const present=(x,y)=>{
        for(let i=0;i<${size};i++) for(let j=0;j<${size};j++)
          if(pixels[4*((i+y)*canvas.width+j+x)+3]>32) return true;
        return false;
      };
      return ${JSON.stringify(tiles)}.filter(([x,y,dx,dy])=>present(x,y)&&(dx===undefined||present(dx,dy))).length;
    })()`);
    assert.equal(verified,1698);
    console.log("Decoded and checked light and dark artwork for all",verified,"connectors");
  } finally {
    client?.ws.close();
    if(child.exitCode===null) child.kill('SIGTERM');
    if(windows && child.exitCode===null) await delay(1500);
  }
}
check().then(()=>process.exit(0),error=>{console.error(error.message);process.exit(1)});
