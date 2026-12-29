const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");
const { createServer } = require("node:http");
const path = require("node:path");
const { app, BrowserWindow } = require("electron");
const { buildSync } = require("esbuild");

const attachment = Buffer.from("authorized source bytes");
const checksum = createHash("sha256").update(attachment).digest("hex");
const requests = [];
let revoked = false;
const server = createServer((request, response) => {
  const url = new URL(request.url, "http://127.0.0.1");
  if (url.pathname === "/") {
    response.writeHead(200, { "Content-Type": "text/html" }).end('<!doctype html><main id="app"></main>');
    return;
  }
  if (url.pathname !== "/v1/device-sync/client/environments/target/sync/v1/handoffs/example") {
    response.writeHead(404).end();
    return;
  }
  requests.push({ query: Object.fromEntries(url.searchParams), range: request.headers.range });
  if (revoked) {
    response.writeHead(403, { "Content-Type": "application/json" }).end('{"error":"access_revoked"}');
    return;
  }
  if (url.searchParams.has("file")) {
    response.writeHead(206, { "Content-Type": "application/octet-stream" }).end(attachment);
    return;
  }
  const page = url.searchParams.has("before")
    ? { context: JSON.stringify({ id: "old", role: "user", text: "Older source message" }) }
    : { context: JSON.stringify({ id: "new", role: "assistant", text: "Latest source message" }), before: "new",
      files: [{ id: "file", messageId: "new", checksum, size: attachment.length, name: "source.txt" }] };
  response.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(page));
});

const bundle = buildSync({
  stdin: {
    resolveDir: path.join(__dirname, "../../.."), loader: "tsx", contents: `
      import { createRoot } from "react-dom/client";
      import { DeviceConnection } from "./shared/device-sync";
      import { HandoffPreview } from "./desktop/src/features/devices/handoff";
      import { LocaleContext } from "./desktop/src/i18n";
      const root = createRoot(document.getElementById("app")!);
      const connection = new DeviceConnection({ id: "target", name: "Target", profile: "test", trusted: true,
        native: true, publicKey: "target-key", routes: [location.origin] }, location.origin);
      let selected = false;
      HTMLAnchorElement.prototype.click = function() { document.body.dataset.saved = this.download; };
      function render(canDownload = true) {
        root.render(<LocaleContext.Provider value="en">
          <HandoffPreview id="example" reference started={false} connection={connection} canDownload={canDownload}
            canStart selected={selected} start={() => { selected = true; render(canDownload); }} />
        </LocaleContext.Provider>);
      }
      globalThis.renderReference = render;
      render();`,
  },
  jsx: "automatic", bundle: true, write: false, platform: "browser", format: "iife",
}).outputFiles[0].text;

app.whenReady().then(async () => {
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const window = new BrowserWindow({ show: false });
  try {
    await window.loadURL("http://127.0.0.1:" + server.address().port);
    const script = (code) => window.webContents.executeJavaScript(code);
    await script(bundle);
    const waitFor = (predicate) => script(`new Promise((resolve, reject) => {
      const until = Date.now() + 5000;
      function check() {
        const result = (${predicate})();
        if (result) resolve(result);
        else if (Date.now() >= until) reject(Error("Reference preview did not render expected state: " + document.body.innerText));
        else setTimeout(check, 20);
      }
      check();
    })`);
    const button = (label) => `Array.from(document.querySelectorAll("button")).find(
      (entry) => entry.textContent === ${JSON.stringify(label)} && !entry.disabled)`;
    const click = (label) => waitFor(`() => { const target = ${button(label)}; if (target) { target.click(); return true; } }`);
    await click("View history");
    await click("Load older messages");
    const history = await waitFor(`() => {
      const lines = [...document.querySelectorAll("ol li p")].map((element) => element.textContent);
      return lines.length === 2 && lines;
    }`);
    assert.deepEqual(history, ["Older source message", "Latest source message"]);
    await click("source.txt");
    assert.equal(await waitFor("() => document.body.dataset.saved"), "source.txt");
    assert.deepEqual(requests, [
      { query: {}, range: undefined },
      { query: { before: "new" }, range: undefined },
      { query: { file: "file", message: "new", version: checksum }, range: `bytes=0-${attachment.length - 1}` },
    ]);
    await click("Start work from this history");
    await waitFor(`() => document.querySelector('button[aria-pressed="true"]')?.disabled === true`);
    revoked = true;
    await click("source.txt");
    assert.match(await waitFor(`() => document.querySelector('[role="alert"]')?.textContent`), /Access has been revoked/);
    assert.equal(await script(`document.querySelectorAll("ol li").length`), 0);
    console.log("Reference preview paginates, downloads through the native bridge, selects work, and clears revoked history");
  } finally {
    window.destroy();
    await new Promise((resolve) => server.close(resolve));
  }
}).then(() => app.exit(0), (error) => { console.error(error, requests); app.exit(1); });
