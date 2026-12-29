const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

test("table headers stay pinned when the chat scrolls before its callbacks run", async () => {
  const { app, BrowserWindow } = require("electron");
  const { build } = require("esbuild");
  const out = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-table-scroll-"));
  let win;
  try {
    const src = path.resolve(__dirname, "../../src");
    await build({
      stdin: { loader: "tsx", resolveDir: src, contents: `
        import { createRoot } from "react-dom/client";
        import { WebMarkdown } from "./features/chat/markup/web-links-view";
        import "./features/chat/transcript/messages.css";
        import "./app/layout/responsive.css";
        const cells = (text, columns) => "| " + Array(columns).fill(text).join(" | ") + " |";
        const table = columns => [cells("Heading", columns), cells("---", columns), ...Array(25).fill(cells("Value", columns))].join("\\n");
        createRoot(document.getElementById("root")).render([3, 12].map(columns => (
          <div key={columns} className="transcript" style={{ width: 360, height: 300, overflow: "auto" }}>
            <div style={{ height: 80 }} />
            <div className="message-content"><WebMarkdown onTableCopyError={() => {}}>{table(columns)}</WebMarkdown></div>
            <div style={{ height: 400 }} />
          </div>
        )));
      ` },
      bundle: true, outfile: path.join(out, "app.js"), jsx: "automatic",
      define: { "process.env.NODE_ENV": '"production"' },
    });
    fs.writeFileSync(path.join(out, "index.html"), '<!doctype html><link rel="stylesheet" href="app.css"><div id="root"></div><script src="app.js"></script>');
    await app.whenReady();
    win = new BrowserWindow({ width: 760, height: 760, show: false, webPreferences: { backgroundThrottling: false } });
    await win.loadFile(path.join(out, "index.html"));
    await win.webContents.debugger.attach("1.3");
    await win.webContents.debugger.sendCommand("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    const result = await win.webContents.executeJavaScript(`(async () => {
      const paint = () => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      await paint();
      const readings = [];
      for (const transcript of document.querySelectorAll('.transcript')) {
        const scroller = transcript.querySelector('.message-table-scroll');
        const table = scroller.querySelector('table');
        const header = table.tHead;
        const top = transcript.getBoundingClientRect().top;
        const start = table.getBoundingClientRect().top - top;
        transcript.scrollTop = start + 100;
        await paint();
        let drift = Math.abs(header.getBoundingClientRect().top - top);
        // The compositor can scroll before the renderer runs JS callbacks.
        transcript.addEventListener('scroll', event => event.stopImmediatePropagation(), true);
        for (const delta of [48, -36, 64, -52, 70, -60]) {
          transcript.scrollTop += delta;
          await paint();
          drift = Math.max(drift, Math.abs(header.getBoundingClientRect().top - top));
        }
        scroller.scrollLeft = scroller.scrollWidth;
        await paint();
        const x = element => element.getBoundingClientRect().right;
        const columnsAligned = x(header.rows[0].cells[0]) === x(table.tBodies[0].rows[0].cells[0]);
        transcript.scrollTop = start + table.offsetHeight + 12;
        await paint();
        readings.push({ drift, columnsAligned, horizontal: scroller.scrollLeft > 0, released: header.getBoundingClientRect().bottom < top });
      }
      return readings;
    })()`);
    assert.equal(result.length, 2);
    assert.deepEqual(result.map(reading => reading.horizontal), [false, true]);
    for (const { drift, columnsAligned, released } of result) {
      assert.ok(drift < 1, `header drifted ${drift}px during bidirectional scroll`);
      assert.ok(columnsAligned, "header and body scroll horizontally together");
      assert.ok(released, "header leaves with the end of its table");
    }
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
