const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

function bridge(clipboard) {
  const handlers = new Map();
  const trustedContents = {};
  const event = { sender: trustedContents, senderFrame: { url: "http://127.0.0.1:45731/" } };
  const context = {
    require: (name) => name === "electron" ? {
      app: { setName() {}, getPath: () => "/tmp/yobo-test", requestSingleInstanceLock: () => false, quit() {}, on() {} },
      ipcMain: { handle: (name, fn) => handlers.set(name, fn) },
      clipboard,
    } : require(name),
    process: { env: { YOBO_DEV: "0" } },
    __dirname: path.resolve(__dirname, "../.."), URL,
    trustedContents,
  };
  vm.runInNewContext(fs.readFileSync(path.join(context.__dirname, "main.cjs"), "utf8") +
    '\nwindow = { webContents: trustedContents }; session = { url: "http://127.0.0.1:45731" };', context);
  let desktop;
  vm.runInNewContext(fs.readFileSync(path.join(context.__dirname, "preload.cjs"), "utf8"), {
    require: () => ({
      contextBridge: { exposeInMainWorld: (_name, api) => { desktop = api; } },
      ipcRenderer: { invoke: async (name, ...args) => handlers.get(name)(event, ...args) },
    }),
    process: { platform: process.platform, argv: [] },
  });
  return { desktop, handler: handlers.get("copy-text"), event };
}

module.exports = { bridge };
