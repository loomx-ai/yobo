const path = require("node:path");

function createWindow({ BrowserWindow, shell, icon, dev, nativeText, getSession, isQuitting, updatesEnabled }) {
  const mac = process.platform === "darwin";
  const window = new BrowserWindow({
    width: 1280,
    height: 860,
    minWidth: 700,
    minHeight: 560,
    title: nativeText("Yobo"),
    backgroundColor: "#fcfcfc",
    ...(mac ? {
      titleBarStyle: "hiddenInset",
      trafficLightPosition: { x: 19, y: 17 },
    } : { autoHideMenuBar: true }),
    icon,
    webPreferences: {
      preload: path.join(__dirname, "..", "preload.cjs"),
      additionalArguments: updatesEnabled ? ["--yobo-updates"] : [],
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
    },
  });
  window.on("close", (event) => {
    if (mac && !isQuitting()) {
      event.preventDefault();
      window.hide();
    }
  });
  window.webContents.setWindowOpenHandler(({ url }) => {
    try {
      if (["https:", "http:"].includes(new URL(url).protocol))
        shell.openExternal(url);
    } catch {}
    return { action: "deny" };
  });
  window.webContents.on("will-navigate", (event, url) => {
    const origin = dev ? "http://127.0.0.1:5173" : getSession().url;
    if (!url.startsWith(origin + "/")) event.preventDefault();
  });
  window.webContents.session.setPermissionRequestHandler(
    (_webContents, _permission, callback) => callback(false),
  );
  return window;
}

function setApplicationMenu(Menu, nativeText) {
  const mac = process.platform === "darwin";
  Menu.setApplicationMenu(
    Menu.buildFromTemplate([
      {
        label: nativeText("Yobo"),
        submenu: [
          { role: "about", label: nativeText("About Yobo") },
          { type: "separator" },
          { role: "quit", label: nativeText(mac ? "Quit Yobo" : "Quit") },
        ],
      },
      {
        label: nativeText("Edit"),
        submenu: [
          { role: "undo", label: nativeText("Undo") },
          { role: "redo", label: nativeText("Redo") },
          { type: "separator" },
          { role: "cut", label: nativeText("Cut") },
          { role: "copy", label: nativeText("Copy") },
          { role: "paste", label: nativeText("Paste") },
          { role: "selectAll", label: nativeText("Select All") },
        ],
      },
      {
        label: nativeText("Window"),
        submenu: [
          { role: "minimize", label: nativeText("Minimize") },
          ...(mac ? [{ role: "zoom", label: nativeText("Zoom") }] : []),
          { role: "close", label: nativeText(mac ? "Close Window" : "Close"), accelerator: "CmdOrCtrl+W" },
        ],
      },
    ]),
  );
}

module.exports = { createWindow, setApplicationMenu };
