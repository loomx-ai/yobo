const chinese = require("../../../shared/test-data/chinese.json");
const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawn, spawnSync } = require("node:child_process");

function installAutomationFixtures(dir) {
  const codex = path.join(dir, "codex");
  fs.writeFileSync(codex, `#!/usr/bin/env python3
import json, sys

if sys.argv[1] == "--version":
    print("codex 1.0")
    sys.exit(0)
if sys.argv[1] == "login":
    sys.exit(0)
if sys.argv[1] != "app-server":
    sys.exit(1)

def send(value):
    print(json.dumps(value), flush=True)

tools = {}
threads = 0
for raw in sys.stdin:
    req = json.loads(raw)
    if "id" not in req:
        continue
    method, params = req.get("method"), req.get("params", {})
    result = {}
    if method == "model/list":
        result = {"data": [{"id": "test-model", "isDefault": True}]}
    if method == "thread/start":
        threads += 1
        thread = "thread-" + str(threads)
        tools[thread] = {tool["name"] for tool in params.get("dynamicTools", [])}
        result = {"thread": {"id": thread, "ephemeral": params.get("ephemeral")}}
    if method == "turn/start":
        thread = params["threadId"]
        turn = "turn-" + thread
        result = {"turn": {"id": turn}}
    if not method:
        thread = req["id"][len("tool-"):]
        response = req["result"]
        text = "Task saved." if response["success"] else response["contentItems"][0]["text"]
        send({"method": "item/completed", "params": {"threadId": thread, "item": {"type": "agentMessage", "phase": "final_answer", "text": text}}})
        send({"method": "turn/completed", "params": {"threadId": thread, "turn": {"id": "turn-" + thread, "status": "completed"}}})
        continue
    send({"id": req["id"], "result": result})
    if method != "turn/start":
        continue
    if "routine_save_event" not in tools[thread]:
        assert "report_work" in tools[thread]
        request = json.dumps(params.get("input", []))
        assert "Team update" in request and "Summarize the incoming message" in request
        assert "Not my sender" not in request
        send({"method": "item/completed", "params": {"threadId": thread, "item": {"type": "agentMessage", "phase": "final_answer", "text": "Team update received by Agent."}}})
        send({"method": "turn/completed", "params": {"threadId": thread, "turn": {"id": turn, "status": "completed"}}})
        continue
    args = {"requestId": "save-1", "id": "", "expectedVersion": 0, "kind": "query", "enabled": True,
            "name": "Review requested MRs", "instructions": "Review code and report in this chat.", "workflow": "mr_review"}
    if "watch the issue inbox" in json.dumps(params.get("input", [])).lower():
        args.update({"kind": "unconfigured", "workflow": "", "name": "Triage future tickets",
                     "condition": "A new request arrives in the issue inbox.",
                     "instructions": "Label the request and tell me here."})
    send({"method": "turn/started", "params": {"threadId": thread, "turn": {"id": turn}}})
    send({"id": "tool-" + thread, "method": "item/tool/call",
          "params": {"threadId": thread, "turnId": turn, "tool": "routine_save_event", "arguments": args}})
`, { mode: 0o700 });
  const query = path.join(dir, "query");
  const unexpectedDwsCall = path.join(dir, "unexpected-dws-call");
  fs.writeFileSync(query, "#!/bin/sh\nprintf '[]'\n", { mode: 0o700 });
  fs.writeFileSync(path.join(dir, "dws"), `#!/bin/sh
case "$1" in
version) printf 'Version: 1.0.65\n' ;;
profile) printf '{"success":true,"profiles":[]}' ;;
*) touch "$(dirname "$0")/unexpected-dws-call"; exit 1 ;;
esac
`, { mode: 0o700 });
  return { codex, query, unexpectedDwsCall };
}

test("Bot details manage scheduled tasks and event tasks created in chat", async () => {
  const { app, BrowserWindow } = require("electron");
  app.on("window-all-closed", () => {});
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-routines-ui-"));
  const repo = path.resolve(__dirname, "../../../..");
  let win, backend, exitCode = 0;
  try {
    const { serverName } = require("../../main/service.cjs");
    const executable = path.join(repo, "dist", serverName);
    const staticDir = path.join(repo, "apps/dist");
    const { codex, query, unexpectedDwsCall } = installAutomationFixtures(temp);
    const dataDir = path.join(temp, "data");
    fs.mkdirSync(dataDir);
    const workerDir = path.join(temp, "worker");
    const receiptsDir = path.join(workerDir, "receipts");
    fs.mkdirSync(workerDir, { mode: 0o700 });
    fs.mkdirSync(receiptsDir, { mode: 0o700 });
    fs.writeFileSync(path.join(dataDir, "event-workers.json"), JSON.stringify([
      { id: "test-worker", directory: workerDir, routes: { inbox: "Approval requests" } },
    ]), { mode: 0o600 });
    const routine = {id:"daily", botId:"bot", conversationId:"chat", workdir:temp, name:"Daily digest",
      instructions:`${chinese["Check project progress"]}，${chinese["Organize the summary"]}。\n\n` + "Keep the full prompt readable and selectable.\n".repeat(80),
      enabled:true, stateVersion:1, revision:1, scheduleRevision:1, nextAt:"2099-01-01T07:00:00Z",
      schedule:{kind:"calendar", weekdays:[0,1,2,3,4,5,6], time:"07:00", timeZone:"UTC", workdaysOnly:true, holidayRegion:"US"}};
    const removed = {...routine, id:"removed", name:"Removed digest", enabled:false, deleted:true, nextAt:""};
    const legacy = {...routine, id:"legacy", name:"Check approvals", instructions:"Ask me when there is no saved rule.",
      enabled:true, schedule:undefined, nextAt:"", listenerStatus:"listening",
      eventTrigger:{kind:"dingtalk", workflow:"oa_approval", scope:"direct_and_mentions", profile:"corp:self"}};
    const approval = {...routine, id:"approval", name:"Inbox approvals", schedule:undefined, nextAt:"",
      eventGeneration:1, eventEnabledAt:new Date(Date.now() - 60000).toISOString(),
      eventTrigger:{kind:"worker", workflow:"inbox", scope:"local", profile:"test-worker"}};
    const dingTask = {...routine, id:"ding-task", name:"DingTalk team messages", schedule:undefined, nextAt:"",
      enabled:true, eventGeneration:1, eventEnabledAt:new Date(Date.now() - 60000).toISOString(), instructions:"Summarize the incoming message.",
      eventTrigger:{kind:"dingtalk_event", workflow:"agent", scope:"local", condition:"Direct messages from the team",
        filter:{types:["user_im_message_receive_o2o_all"], senderOpenDingTalkIds:["team"], conversationIds:[], containsAny:[]}}};
    const oaTask = {...dingTask, id:"oa", name:"Approval inbox", enabled:false, eventTrigger:{
      ...dingTask.eventTrigger, profile:"corp:self", condition:"New approval tasks",
      filter:{types:["user_oa_approval_task_created"], senderOpenDingTalkIds:[], conversationIds:[], containsAny:[]}}};
    const initial = {bots:[{id:"bot",name:"Test Bot",engine:"codex",instructions:"Use the project the user names."}], conversations:[{id:"chat",botId:"bot",workdir:temp}],
      settings:{workdir:temp}, routines:[routine, removed, legacy, approval, dingTask, oaTask],
      occurrences:[{id:"oa-incoming", routineId:"oa", observedAt:new Date().toISOString(), source:"dingtalk_event", disposition:"dispatched",
        event:{trigger:oaTask.eventTrigger, sourceId:"prior", message:{text:"Workspace access request"}}}]};
    const launch = () => new Promise((resolve, reject) => {
      backend = spawn(executable, ["--data-dir", dataDir, "--static", staticDir], {
        stdio: ["ignore", "pipe", "pipe"], env: { ...process.env, PATH: temp + path.delimiter + process.env.PATH, YOBO_EVENT_QUERY_ARGV: JSON.stringify([query]) },
      });
      let buffer = "", errors = "";
      backend.stderr.on("data", (data) => { errors += data; });
      backend.stdout.on("data", (data) => { buffer += data; const line = buffer.split("\n")[0]; try { const value = JSON.parse(line); if (value.url) resolve(value); } catch {} });
      backend.once("error", reject);
      backend.once("exit", (code, signal) => reject(Error(errors || `Yobo server exited before startup: ${signal ?? code}`)));
    });
    // Start from a current store so fixture data opens without host recovery.
    await launch();
    await new Promise((resolve) => { backend.once("exit", resolve); backend.kill("SIGTERM"); });
    const seeded = spawnSync("python3", ["-c", `import json, sqlite3, sys
with sqlite3.connect(sys.argv[1]) as db:
    body = json.loads(db.execute("SELECT body FROM state WHERE id = 1").fetchone()[0])
    fixtures = json.load(sys.stdin)
    body["settings"].update(fixtures.pop("settings"))
    for routine in fixtures["routines"]:
        if "eventTrigger" in routine:
            routine["eventTrigger"]["deviceId"] = body["deviceSync"]["environmentId"]
    fixtures["occurrences"][0]["event"]["trigger"]["deviceId"] = body["deviceSync"]["environmentId"]
    body.update(fixtures)
    db.execute("UPDATE state SET body = ? WHERE id = 1", (json.dumps(body),))`, path.join(dataDir, "yobo.sqlite")], {input:JSON.stringify(initial), encoding:"utf8"});
    assert.equal(seeded.status, 0, seeded.stderr);
    let connection = await launch();
    const request = async (route, body, method) => {
      const response = await fetch(connection.url + "/v1" + route, { method: method || (body ? "POST" : "GET"), headers: { Authorization: "Bearer " + connection.token, "Content-Type": "application/json" }, body: body ? JSON.stringify(body) : undefined });
      const result = await response.json(); assert.equal(response.status, 200, result.error); return result;
    };
    const snapshot = await request("/state");
    assert.equal(snapshot.state.routines.find(r => r.id === routine.id)?.enabled, true);
    await assert.rejects(request(`/routines/${routine.id}/control`, {
      action:"delete", expectedVersion:routine.stateVersion, requestId:crypto.randomUUID(),
    }), /Only pause and resume/);
    // Disable all model execution in this UI regression. Real Harness acceptance
    // is independently exercised by TestRealRoutine with installed credentials.
    await request("/settings", { ...snapshot.state.settings, language: "en", theme: "light", codexPath: path.join(temp, "absent-codex"), deepseekPath: path.join(temp, "absent-dsh"), qoderPath: path.join(temp, "absent-qoder") }, "PUT");
    await app.whenReady();
    win = new BrowserWindow({ width: 1180, height: 900, show: false, webPreferences: { backgroundThrottling: false } });
    const failures = [];
    win.webContents.on("console-message", (event) => { if (event.level === "error" && !event.message.includes("status of 400")) { failures.push(event.message); console.error("Renderer:",event.message); } });
    const run = (code) => win.webContents.executeJavaScript(code).catch(e=>{throw new Error("Renderer script failed: "+code,{cause:e})});
    const waitFor = (predicate, ms = 6000) => run(`new Promise((resolve,reject)=>{const start=Date.now();const poll=()=>{if(${predicate})resolve();else if(Date.now()-start>${ms})reject(Error('Timed out: '+${JSON.stringify(predicate)}));else setTimeout(poll,30)};poll()})`);
    await win.loadURL(connection.url + "#token=" + connection.token);
    await waitFor("document.querySelector('.chat-pill')");
    const monitored = "document.querySelector('.chat-history-links .channel-history-link')";
    const history = "document.querySelector('main:not([hidden]) .monitored-messages')";
    const checkIncoming = async () => {
      assert.ok(await run(`[...${history}.querySelectorAll('.channel-author-group')].every(row => {
        const rect = selector => row.querySelector(selector).getBoundingClientRect();
        const avatar = rect('.channel-author-avatar');
        const bubble = rect('.message-body');
        return avatar.left === row.getBoundingClientRect().left && avatar.right < bubble.left &&
          bubble.left === rect('.channel-author-messages').left &&
          getComputedStyle(row.querySelector('.exchange-author-name')).textAlign !== 'right';
      })`), "Monitored senders and their messages should start on the left");
    };
    const selectTask = async name => {
      await run(`${history}.querySelector('.select-trigger').click()`);
      await waitFor(`${history}.querySelector('.select-menu:popover-open')`);
      await run(`[...${history}.querySelectorAll('[role=option]')].find(el => el.textContent.trim() === ${JSON.stringify(name)}).click()`);
    };
    await waitFor(`${monitored}?.textContent === 'Monitored messages'`);
    await run(`${monitored}.focus(); ${monitored}.click()`);
    await waitFor(`${history}?.textContent.includes('Workspace access request')`);
    assert.equal(await run("!!document.querySelector('dialog[open], main .composer-dock')"), false);
    assert.ok(await run(`${history}.querySelector('.channel-chat-pill') && !!${history}.querySelector('.channel-transcript .conversation-date')`));
    await selectTask(dingTask.name);
    await waitFor(`${history}?.textContent.includes('No matching messages yet')`);
    win.webContents.sendInputEvent({type:"keyDown", keyCode:"Escape"});
    win.webContents.sendInputEvent({type:"keyUp", keyCode:"Escape"});
    await waitFor(`!${history} && document.activeElement === ${monitored}`);
    assert.equal(await run("!!document.querySelector('main .bot-routines, main .routine-activity')"), false);
    await run("document.querySelector('.chat-pill').click()");
    const toggle = "document.querySelector('#bot-details [role=switch][aria-label=\"Daily digest\"]')";
    await waitFor(`document.querySelector('#bot-details[aria-hidden=false]') && ${toggle}?.getAttribute('aria-checked')==='true'`);
    assert.equal(await run("document.querySelector('#bot-details .bot-routines h3').textContent"), "Automatic tasks");
    const bioButton = "[...document.querySelectorAll('#bot-details .detail-link')].find(b => b.textContent.trim() === 'Bio')";
    const bioField = "document.querySelector('dialog[open] textarea[aria-label=Bio]')";
    await run(`${bioButton}.focus(); ${bioButton}.click()`);
    await waitFor(bioField);
    assert.equal(await run(`${bioField}.value`), initial.bots[0].instructions);
    const replacement = "Ask for the project when no project is specified.\nUse the same rule in every channel.";
    await assert.rejects(request("/bots/bot/instructions", {}, "PATCH"), /invalid/);
    const editBio = (value) => run(`{
      const field = ${bioField};
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(field, ${JSON.stringify(value)});
      field.dispatchEvent(new Event("input", { bubbles: true }));
    }`);
    const saveBio = () => run("[...document.querySelectorAll('dialog[open] button')].find(b => b.textContent === 'Save').click()");
    await editBio(replacement);
    await saveBio();
    await waitFor(`!document.querySelector('dialog[open]') && document.activeElement === ${bioButton}`);
    assert.deepEqual((await request("/state")).state.bots[0], {...snapshot.state.bots[0], instructions: replacement});
    await run(`${bioButton}.click()`);
    await waitFor(`${bioField}?.value === ${JSON.stringify(replacement)}`);
    await editBio(" \n");
    await saveBio();
    await waitFor(`!document.querySelector('dialog[open]') && !(${bioButton})`);
    assert.deepEqual(await run("[...document.querySelectorAll('.bot-routines [role=switch]')].map(b=>b.getAttribute('aria-label'))"), ["Daily digest", "Check approvals", "Inbox approvals", "DingTalk team messages", "Approval inbox"]);
    assert.match(await run(`${toggle}.closest('.routine-row').querySelector('small').textContent`), /Business days at 07:00 · US workdays \(federal holidays excluded\)/);
    const details = `${toggle}.closest('.routine-row').querySelector('.routine-details-trigger')`;
    await run("Promise.all(document.querySelector('.app').getAnimations({subtree:true}).map(a=>a.finished))");
    const hoverPoint = await run(`(()=>{const r=${details}.getBoundingClientRect();return {x:Math.round(r.left+r.width/2),y:Math.round(r.top+r.height/2)}})()`);
    win.webContents.sendInputEvent({type:"mouseMove", ...hoverPoint});
    await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
    const routineRect = await run("(()=>{const r=document.querySelector('.bot-routines').getBoundingClientRect();return {x:Math.floor(r.x),y:Math.floor(r.y),width:Math.ceil(r.width),height:Math.ceil(r.height)}})()");
    fs.writeFileSync(path.join(os.tmpdir(), "yobo-routine-hover.png"), (await win.webContents.capturePage(routineRect)).toPNG());
    await run(`${details}.focus(); ${details}.click()`);
    await waitFor("document.querySelector('dialog[open] .routine-details')");
    assert.equal(await run("document.querySelector('dialog[open]').getAttribute('aria-label')"), routine.name);
    assert.deepEqual(await run("[...document.querySelectorAll('.routine-details dt')].map(e=>e.textContent)"), ["Schedule", "Time zone", "Prompt"]);
    const detailValues = await run("[...document.querySelectorAll('.routine-details dd')].map(e=>e.textContent)");
    assert.match(detailValues[0], /Business days at 07:00 · US workdays \(federal holidays excluded\)/);
    assert.equal(detailValues[1], "UTC");
    assert.equal(detailValues[2], routine.instructions);
    assert.equal(await run("getComputedStyle(document.querySelector('.routine-prompt')).whiteSpace"), "pre-wrap");
    assert.equal(await run("document.querySelector('.routine-details').scrollHeight > document.querySelector('.routine-details').clientHeight"), true);
    win.webContents.sendInputEvent({type:"keyDown", keyCode:"Escape"});
    win.webContents.sendInputEvent({type:"keyUp", keyCode:"Escape"});
    await waitFor(`!document.querySelector('dialog[open]') && document.activeElement === ${details}`);
    // Keyboard users can open the same details and return with the close button.
    win.webContents.sendInputEvent({type:"keyDown", keyCode:"Enter"});
    win.webContents.sendInputEvent({type:"char", keyCode:"\r"});
    win.webContents.sendInputEvent({type:"keyUp", keyCode:"Enter"});
    await waitFor("document.querySelector('dialog[open] .routine-details')");
    await run("document.querySelector('dialog[open] [aria-label=Close]').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    await run(`${toggle}.click()`);
    await waitFor(`${toggle}.getAttribute('aria-checked')==='false' && !${toggle}.disabled`);
    assert.equal(await run("!!document.querySelector('dialog[open]')"), false);
    await run(`${details}.click()`);
    await waitFor("document.querySelector('dialog[open] .routine-details')");
    assert.equal(await run("document.querySelector('.routine-prompt').textContent"), routine.instructions);
    await run("document.querySelector('dialog[open]').click()");
    await waitFor("!document.querySelector('dialog[open]')");
    assert.equal((await request("/state")).state.routines.find(r=>r.id===routine.id).enabled, false);
    // The real server refuses resume while the native runtime is unavailable.
    await run(`${toggle}.click()`);
    await waitFor("document.querySelector('.bot-routines [role=alert]')?.textContent.includes('unavailable')");
    assert.equal(await run(`${toggle}.getAttribute('aria-checked')`), "false");

    const configured = (await request("/state")).state.settings;
    await request("/settings", { ...configured, codexPath: codex }, "PUT");
    const readyBy = Date.now() + 10000;
    while (!(await request("/state")).runtimes.some((r) => r.engine === "codex" && r.authenticated)) {
      assert.ok(Date.now() < readyBy, "The controlled Codex runtime must be ready before sending chat messages");
      await new Promise((resolve) => setTimeout(resolve, 60));
    }
    await run("document.querySelector('#bot-details button[aria-label=\"Close details\"]').click()");
    const composer = "document.querySelector('.composer [contenteditable=true]')";
    const send = "document.querySelector('button[aria-label=\"Send message\"]')";
    const submit = async (instruction) => {
      await run(`{
        const editor = ${composer};
        editor.textContent = ${JSON.stringify(instruction)};
        editor.dispatchEvent(new Event('input', { bubbles: true }));
      }`);
      await waitFor(`${send} && !${send}.disabled`);
      await run(`${send}.click()`);
    };
    await submit("Review MRs from the configured CLI query.");
    await waitFor("document.querySelector('.chat-column')?.textContent.includes('Task saved.')");
    await run("document.querySelector('.chat-pill').click()");
    const reviewToggle = "document.querySelector('[role=switch][aria-label=\"Review requested MRs\"]')";
    const legacyToggle = "document.querySelector('[role=switch][aria-label=\"Check approvals\"]')";
    const reviewRow = `${reviewToggle}.closest('.routine-row')`;
    const legacyRow = `${legacyToggle}.closest('.routine-row')`;
    const status = (row, label) => `${row}.querySelector('small').textContent === ${JSON.stringify(label)}`;
    await waitFor(`${reviewToggle} && ${status(reviewRow, "CLI query · Listening")} && ${status(legacyRow, "Event source unavailable")}`);
    assert.equal(await run(`${legacyToggle}.disabled && ${legacyToggle}.getAttribute('aria-checked') === 'false'`), true);
    const legacyState = (await request("/state")).state.routines.find(r => r.id === legacy.id);
    await assert.rejects(request(`/routines/${legacy.id}/control`, {
      action: "resume", expectedVersion: legacyState.stateVersion, requestId: crypto.randomUUID(),
    }), /event source is no longer supported/);
    await run(`${legacyRow}.querySelector('.routine-details-trigger').click()`);
    await waitFor("document.querySelector('dialog[open] .routine-details')");
    const detailText = "[...document.querySelectorAll('.routine-details dd')].map(e=>e.textContent)";
    assert.deepEqual(await run(detailText), [
      "This automatic task's event source is no longer supported.", legacy.instructions,
    ]);
    await run("document.querySelector('dialog[open] [aria-label=Close]').click()");
    await run(`${reviewRow}.querySelector('.routine-details-trigger').click()`);
    await waitFor("document.querySelector('dialog[open] .routine-details')");
    assert.deepEqual(await run(detailText), [
      "A new result from a CLI query", "Review code and report in this chat.",
    ]);
    await run("document.querySelector('dialog[open] [aria-label=Close]').click()");
    await run(`${reviewToggle}.click()`);
    await waitFor(`${status(reviewRow, "CLI query · Task paused")} && !${reviewToggle}.disabled`);
    await run("document.querySelector('#bot-details button[aria-label=\"Close details\"]').click()");
    await submit("Watch the issue inbox. When a new request arrives, label it and tell me here.");
    await waitFor("document.querySelector('.chat-column')?.textContent.includes('Saved automatic task “Triage future tickets”')");
    await run("document.querySelector('.chat-pill').click()");
    const triageToggle = "document.querySelector('[role=switch][aria-label=\"Triage future tickets\"]')";
    const triageRow = `${triageToggle}.closest('.routine-row')`;
    await waitFor(`${triageToggle}?.disabled && ${status(triageRow, "Needs configuration")}`);
    assert.equal(await run(`${triageToggle}.getAttribute('aria-checked')`), "false");
    await run(`${triageRow}.querySelector('.routine-details-trigger').click()`);
    await waitFor("document.querySelector('dialog[open] .routine-details')");
    assert.deepEqual(await run(detailText), [
      "A new request arrives in the issue inbox.", "Label the request and tell me here.",
    ]);
    assert.equal(fs.existsSync(unexpectedDwsCall), false);

    await new Promise((resolve) => { backend.once("exit", resolve); backend.kill("SIGTERM"); });
    connection = await launch();
    const restored = await request("/state");
    assert.equal(restored.state.routines.find(r=>r.id===routine.id).enabled, false);
    assert.deepEqual(restored.state.routines.find(r=>r.id===routine.id).schedule, routine.schedule);
    assert.equal(restored.state.routines.find(r=>r.id===removed.id).deleted, true);
    const restoredLegacy = restored.state.routines.find(r => r.id === legacy.id);
    assert.equal(restoredLegacy.enabled, false);
    assert.equal(restoredLegacy.listenerStatus, "unavailable");
    assert.equal(restoredLegacy.instructions, legacy.instructions);
    assert.equal(restored.state.routines.find(r => r.eventTrigger?.kind === "query").enabled, false);
    const pending = restored.state.routines.find(r => r.eventTrigger?.kind === "unconfigured");
    assert.equal(pending.enabled, false);
    assert.equal(pending.listenerStatus, "needs_configuration");
    assert.equal(pending.eventTrigger.condition, "A new request arrives in the issue inbox.");
    await win.loadURL(connection.url + "#token=" + connection.token);
    await waitFor("document.querySelector('.chat-pill')");
    const controlPath = path.join(workerDir, "yobo-control.json");
    let approvalBinding;
    for (let i = 0; i < 100 && !approvalBinding; i++) {
      if (fs.existsSync(controlPath)) approvalBinding = JSON.parse(fs.readFileSync(controlPath, "utf8")).routes?.inbox;
      if (!approvalBinding) await new Promise((resolve) => setTimeout(resolve, 100));
    }
    assert.equal(approvalBinding?.taskId, approval.id);
    for (const [key, summary, question] of [
      ["a", "Database approval skipped by your rules.", ""],
      ["b", "Sign-in is required. [Open request](https://example.com/approval)", "Please record how you handled this request."],
    ]) {
      fs.writeFileSync(path.join(receiptsDir, key.repeat(64) + ".json"), JSON.stringify({
        ...approvalBinding, version: 1, route: "inbox", sourceId: key, messageId: key,
        createdAt: new Date().toISOString(), summary, question,
      }), { mode: 0o600 });
    }
    await waitFor("document.querySelector('.chat-column')?.textContent.includes('Database approval skipped by your rules.')");
    await waitFor("document.querySelector('.question-card')?.textContent.includes('Please record how you handled this request.')");
    assert.equal(await run("document.querySelector('.has-question a')?.getAttribute('href')"), "https://example.com/approval");
    assert.equal(fs.existsSync(unexpectedDwsCall), false);
    fs.writeFileSync(path.join(temp, "dws"), `#!/bin/sh
case "$1" in
version) printf 'Version: 1.0.65\n' ;;
profile)
  if [ -f "$(dirname "$0")/signed-in" ]; then
    printf '{"success":true,"currentProfile":"corp:self","profiles":[{"profile":"corp:alt","corpId":"corp","userId":"alt","status":"active"},{"profile":"corp:self","corpId":"corp","userId":"self","corpName":"Example","userName":"Self","status":"active"}]}'
  else
    printf '{"success":true,"profiles":[]}'
  fi ;;
auth) test "$2" = login && touch "$(dirname "$0")/signed-in" ;;
--profile=corp:self)
  shift
  case "$*" in
  'event consume user_im_message_receive_o2o_all --flatten --format=ndjson')
    printf '[event] ready event_count=1 bus_pid=1\n[event] transport {"observed":true,"state":"idle"}\n' >&2
    ms=$(python3 -c 'import time; print(time.time_ns() // 1000000 + 10)')
    printf '{"type":"user_im_message_receive_o2o_all","event_id":"event1","message_id":"m1","conversation_id":"chat","sender_open_dingtalk_id":"other","content":"Not my sender","timestamp":%s}\n' "$ms"
    printf '{"type":"user_im_message_receive_o2o_all","event_id":"event2","message_id":"m2","conversation_id":"chat","sender_open_dingtalk_id":"team","sender":"Taylor","content":"Team update","quoted_message":{"content":"Weekly check-in"},"timestamp":%s}\n' "$ms"
    /bin/cat >/dev/null ;;
  *) exit 1 ;;
  esac ;;
*) exit 1 ;;
esac
`, { mode: 0o700 });
    const card = "document.querySelector('.chat-column .dingtalk-setup-card')";
    await waitFor(`${card}?.querySelector('button')?.textContent === 'Sign in to DingTalk'`);
    assert.deepEqual(await run(`[...${card}.querySelectorAll('button')].map(button => button.textContent)`), ["Sign in to DingTalk"]);
    assert.equal(await run("Boolean(document.querySelector('dialog[open]'))"), false);
    if (process.env.YOBO_DINGTALK_CARD_CAPTURE) {
      const rect = await run(`(() => {
        const card = ${card};
        card.scrollIntoView({block:'center'});
        const r = card.getBoundingClientRect();
        return {x:Math.floor(r.x)-12,y:Math.floor(r.y)-12,width:Math.ceil(r.width)+24,height:Math.ceil(r.height)+24};
      })()`);
      fs.writeFileSync(process.env.YOBO_DINGTALK_CARD_CAPTURE, (await win.webContents.capturePage(rect)).toPNG());
    }
    await run(`${card}.querySelector('button').click()`);
    const listeningBy = Date.now() + 5000;
    while ((await request("/state")).state.routines.find(r => r.id === dingTask.id).listenerStatus !== "listening") {
      assert.ok(Date.now() < listeningBy, "The configured task must wait for and then observe DWS readiness");
      await new Promise(resolve => setTimeout(resolve, 80));
    }
    assert.equal((await request("/state")).state.routines.find(r => r.id === dingTask.id).eventTrigger.profile, "corp:self");
    await waitFor(`!${card}`);
    assert.equal(await run("Boolean(document.querySelector('dialog[open]'))"), false);
    await waitFor("document.querySelector('.chat-column')?.textContent.includes('Team update received by Agent.')");
    const editor = "document.querySelector('main .composer-dock .mention-editor')";
    await run(`${editor}.focus(); document.execCommand('insertText', false, 'Unsent draft')`);
    await waitFor(`${editor}.textContent.includes('Unsent draft')`);
    await run(`${monitored}.click()`);
    await waitFor(`${history}?.querySelectorAll('article').length === 2`);
    await checkIncoming();
    const incoming = await run(`[...${history}.querySelectorAll('.channel-author-group.inbound')].at(-1).innerText`);
    for (const part of ["Taylor", "Private chat", "Weekly check-in", "Team update", dingTask.name]) assert.ok(incoming.includes(part), incoming);
    assert.doesNotMatch(await run(`${history}.innerText`), /Not my sender|received by Agent|corp:self/);
    await selectTask(oaTask.name);
    await waitFor(`${history}?.querySelectorAll('article').length === 1 && ${history}.innerText.includes('Workspace access request')`);
    assert.equal(await run(`${history}.innerText.includes('Team update')`), false);
    await run(`${history}.querySelector('[aria-label="Open chat with Test Bot"]').click()`);
    await waitFor(`!${history} && ${editor}?.textContent.includes('Unsent draft')`);
    assert.equal((await request("/conversations/chat/monitored-messages?routine=ding-task")).messages[0].message.text, "Team update");
    const zh = require("../../../shared/locales/zh-CN.json");
    await request("/settings", { ...(await request("/state")).state.settings, language: "zh-CN" }, "PUT");
    await waitFor(`${monitored}?.textContent === ${JSON.stringify(zh["Monitored messages"])}`);
    if (process.env.YOBO_MESSAGES_LINK_CAPTURE) {
      await waitFor("!document.querySelector('.chat-column .message-content.typing')");
      const point = await run(`(() => {
        const rect = ${monitored}.getBoundingClientRect();
        return { x: Math.round(rect.left + rect.width / 2), y: Math.round(rect.top + rect.height / 2) };
      })()`);
      win.webContents.sendInputEvent({ type: "mouseMove", ...point });
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      fs.writeFileSync(process.env.YOBO_MESSAGES_LINK_CAPTURE, (await win.webContents.capturePage()).toPNG());
    }
    await run(`${monitored}.click()`);
    await waitFor(`${history}?.querySelectorAll('article').length === 2 && ${history}.innerText.includes(${JSON.stringify(zh["Approval task"])})`);
    if (process.env.YOBO_MESSAGES_CAPTURE) {
      await run("new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve)))");
      fs.writeFileSync(process.env.YOBO_MESSAGES_CAPTURE, (await win.webContents.capturePage()).toPNG());
    }
    win.setContentSize(400, 640);
    await waitFor("innerWidth <= 400");
    await selectTask(dingTask.name);
    await waitFor(`${history}?.querySelectorAll('article').length === 1`);
    await checkIncoming();
    assert.ok(await run(`${history}.scrollWidth <= ${history}.clientWidth`));
    assert.ok(await run(`${history}.querySelector('.channel-chat-pill').getBoundingClientRect().right <= innerWidth`));
    await run(`${history}.querySelector('.exchange-footer button').click()`);
    await waitFor(`!${history} && document.activeElement === ${monitored}`);
    assert.deepEqual(failures, []);
  } catch(error) {
    console.error(error); exitCode=1; process.exitCode=1; throw error;
  } finally {
    win?.destroy();
    if (backend && backend.exitCode === null && backend.signalCode === null) await new Promise((resolve) => { backend.once("exit", resolve); backend.kill("SIGTERM"); });
    fs.rmSync(temp, { recursive: true, force: true });
    setImmediate(() => app.exit(exitCode || process.exitCode || 0));
  }
});
