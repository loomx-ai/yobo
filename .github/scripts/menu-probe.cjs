const { once } = require("node:events");
const assert = require("node:assert/strict");
const { setTimeout: delay } = require("node:timers/promises");
const mac = process.platform === "darwin";

const labels = {
  "zh-CN": ["Yobo","关于 Yobo",mac?"退出 Yobo":"退出","编辑","撤销","重做","剪切","复制","粘贴","全选","窗口","最小化",...(mac?["缩放"]:[]),mac?"关闭窗口":"关闭"],
  "zh-TW": ["Yobo","關於 Yobo",mac?"結束 Yobo":"結束","編輯","還原","重做","剪下","複製","貼上","全選","視窗","最小化",...(mac?["縮放"]:[]),mac?"關閉視窗":"關閉"],
  en: ["Yobo","About Yobo",mac?"Quit Yobo":"Quit","Edit","Undo","Redo","Cut","Copy","Paste","Select All","Window","Minimize",...(mac?["Zoom"]:[]),mac?"Close Window":"Close"],
};

// Only observe the menu of the fresh disposable process the test launched.
// The language is changed by interacting with Settings in the renderer.
module.exports = function observe(child) {
  let endpoint;
  child.stderr.on("data", data => {
    endpoint ||= /Debugger listening on (ws:\/\/127\.0\.0\.1:\d+\/[0-9a-f-]+)/i.exec(String(data))?.[1];
  });
  let id = 0;
  return async function verify(locale) {
    assert(endpoint, "Test process did not advertise the menu probe");
    const client = new WebSocket(endpoint);
    await once(client, "open");
    try {
      const expression = `(() => {
        const { Menu } = process.getBuiltinModule("module").createRequire(process.execPath)("electron");
        return Menu.getApplicationMenu().items.flatMap(menu => [menu.label,...menu.submenu.items.filter(it=>it.role).map(it=>it.label)]);
      })()`;
      async function read() {
        const seq=++id;
        const response = new Promise((resolve,reject) => {
          const timer = setTimeout(()=>reject(Error("Timed out reading the native menu")),7000);
          client.onmessage = event => {
            const message = JSON.parse(event.data);
            if (message.id !== seq) return;
            clearTimeout(timer);
            const error = message.result?.exceptionDetails;
            if (error || message.error) return reject(Error(error?.exception?.description?.split("\n")[0] || "Cannot inspect the test app menu"));
            resolve(message.result.result.value);
          };
        });
        client.send(JSON.stringify({id:seq,method:"Runtime.evaluate",params:{expression,returnByValue:true}}));
        return response;
      }
      const deadline=Date.now()+5000;
      let actual;
      do {
        actual=await read();
        if (JSON.stringify(actual)===JSON.stringify(labels[locale])) break;
        await delay(80);
      } while(Date.now()<deadline);
      assert.deepEqual(actual,labels[locale]);
      console.log("Verified",actual.length-3,"native actions and all headings in",locale);
    } finally {
      client.close();
    }
  };
};
