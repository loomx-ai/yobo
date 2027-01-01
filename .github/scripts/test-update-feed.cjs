// Test fixture for the GitHub-hosted macOS VM only. Route the two GitHub GETs
// to a local release fixture before Electron starts the app. All archive,
// signature, installation, storage and application code runs as distributed.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const { createHash } = require("node:crypto");
const { createServer } = require("node:http");
const { once } = require("node:events");
const { setTimeout: delay } = require("node:timers/promises");
const path = require("node:path");

module.exports = async function connectTestFeed(child, directory) {
  assert.equal(process.env.RUNNER_ENVIRONMENT, "github-hosted");
  assert.equal(process.env.GITHUB_REF, "refs/heads/verify/desktop-0.2.1");
  const name = "Yobo-0.2.1-mac-arm64.zip";
  const zip = path.join(directory, "test", name);
  const size = fs.statSync(zip).size;
  const digest = "sha256:" + createHash("sha256").update(fs.readFileSync(zip)).digest("hex");
  assert.equal(digest,"sha256:"+process.env.DIGEST);
  const release = { tag_name: "v0.2.1", prerelease: false, draft: false, assets: [
    { name, size, state: "uploaded", digest }
  ] };
  let offers = 0, downloads = 0;
  const server = createServer(async (req, res) => {
    if (req.method === "GET" && req.url === "/release") {
      offers++;
      res.setHeader("Content-Type", "application/json");
      res.end(JSON.stringify(release));
    } else if (req.method === "GET" && req.url === "/archive") {
      downloads++;
      if (downloads === 1) {
        console.log("Sending an incomplete download");
        await delay(1100);
        res.end("short response");
      } else {
        assert.equal(downloads, 2);
        console.log("Retry serves the signed archive", size, digest);
        res.setHeader("Content-Length", size);
        for await (const chunk of fs.createReadStream(zip, { highWaterMark: 1024 * 1024 })) {
          if (!res.write(chunk)) await once(res, "drain");
          await delay(10);
        }
        res.end();
      }
    } else {
      res.writeHead(404).end();
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  const origin = "http://127.0.0.1:" + server.address().port;
  const mock = `(() => {
    const request = globalThis.fetch;
    if (typeof request !== "function") return "missing fetch";
    globalThis.fetch = function(input, init) {
      if (input === "https://api.github.com/repos/loomx-ai/yobo/releases/latest") return request("${origin}/release", init);
      if (input === "https://github.com/loomx-ai/yobo/releases/download/v0.2.1/${name}") return request("${origin}/archive", init);
      return request(input, init);
    };
    return "ready";
  })()`;
  // Use the main process test debugger supplied by this freshly launched child.
  const endpoint = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(Error("Timed out starting Electron test debugger")), 20000);
    const receive = data => {
      const url = /Debugger listening on (ws:\/\/127\.0\.0\.1:\d+\/[0-9a-f-]+)/.exec(String(data))?.[1];
      if (!url) return;
      clearTimeout(timer);
      child.stderr.off("data", receive);
      resolve(url);
    };
    child.stderr.on("data", receive);
  });
  const client = new WebSocket(endpoint);
  await once(client, "open");
  let id = 0;
  async function call(method, params = {}) {
    const seq = ++id;
    const result = new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(Error("Timed out in " + method)), 10000);
      client.onmessage = event => {
        const message = JSON.parse(event.data);
        if (message.id !== seq) return;
        clearTimeout(timer);
        if (message.error || message.result?.exceptionDetails) reject(Error("Test setup failed at " + method));
        else resolve(message.result);
      };
    });
    client.send(JSON.stringify({ id: seq, method, params }));
    return result;
  }
  try {
    await call("Runtime.enable");
    const state = await call("Runtime.evaluate", { expression: mock, returnByValue: true });
    assert.equal(state.result.value, "ready");
    await call("Runtime.runIfWaitingForDebugger");
    console.log("Using local test feed for this launch");
  } finally {
    client.close();
  }
  return {
    idle() { assert.equal(offers, 1); assert.equal(downloads, 0); },
    finish() { assert.equal(downloads, 2); server.close(); }
  };
};
