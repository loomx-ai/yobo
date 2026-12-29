const assert = require("node:assert/strict");
const test = require("node:test");
const { createServer } = require("node:http");
const { build } = require("esbuild");
const path = require("node:path");

test("Chromium retains encrypted device state across reloads and probes a new route before sending credentials", async () => {
  const { app, BrowserWindow } = require("electron");
  const result = await build({ stdin: { contents: `
    import {cache, purgeCache, DeviceConnection, deviceID} from './shared/device-sync.ts';
    const environment = {id:"env", name:"A", publicKey:"saved-key", profile:"lan", routes:[location.origin], trusted:true};
    window.storeDraft = () => cache(environment, "draft", "private draft");
    window.loadDraft = () => cache(environment, "draft");
    window.storeAttachment = () => cache(environment, "outbox-files/c/command/attachment", Uint8Array.of(0, 100, 255));
    window.loadAttachment = async () => {
      const bytes = await cache(environment, "outbox-files/c/command/attachment");
      return bytes && Array.from(bytes);
    };
    window.removeEnvironment = () => purgeCache(environment);
    window.deviceID = () => deviceID(environment.profile);
    window.probe = async () => {
      try { await DeviceConnection.open(environment); }
      catch (error) { return error.message; }
    };
  `, resolveDir: path.resolve(__dirname, "../../.."), loader: "ts" }, bundle: true, write: false });
  const probed = [];
  const server = createServer((request, response) => {
    if (request.url === "/test.js") {
      response.setHeader("content-type", "text/javascript");
      response.end(result.outputFiles[0].contents);
    } else if (request.url.startsWith("/sync/v1/descriptor?")) {
      probed.push({ authorization: request.headers.authorization, proof: request.headers["x-yobo-proof"] });
      response.setHeader("content-type", "application/json");
      response.end(JSON.stringify({ protocol: 1, environmentId: "other", publicKey: "unexpected" }));
    } else {
      response.setHeader("content-type", "text/html");
      response.end('<!doctype html><script src="/test.js"></script>');
    }
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  await app.whenReady();
  const browser = new BrowserWindow({ show: false, webPreferences: { sandbox: true, partition: "yobo-test-device-sync" } });
  try {
    const origin = "http://127.0.0.1:" + server.address().port;
    const run = (source) => browser.webContents.executeJavaScript(source);
    await browser.loadURL(origin);
    const identity = await run("window.deviceID()");
    assert.match(identity, /^[a-f0-9]{64}$/);
    await run("window.storeDraft()");
    await run("window.storeAttachment()");
    assert.equal(await run("window.loadDraft()"), "private draft");
    assert.deepEqual(await run("window.loadAttachment()"), [0, 100, 255]);
    assert.equal(await run("window.probe()"), "host_identity_changed");
    assert.deepEqual(probed, [{ authorization: undefined, proof: undefined }]);
    await browser.loadURL(origin);
    assert.equal(await run("window.deviceID()"), identity);
    assert.equal(await run("window.loadDraft()"), "private draft");
    assert.deepEqual(await run("window.loadAttachment()"), [0, 100, 255]);
    await run("window.removeEnvironment()");
    assert.equal(await run("window.loadDraft()"), undefined);
    assert.equal(await run("window.loadAttachment()"), undefined);
  } finally {
    browser.destroy();
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
    app.quit();
  }
});
