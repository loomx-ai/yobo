import chinese from "../../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { copyText } from "./clipboard.ts";

test("desktop copying works even when the browser clipboard is denied", async () => {
  let copied = "";
  Object.assign(globalThis, { window: { desktop: { copyText: async (text: string) => { copied = text; } } } });
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: { clipboard: { writeText: async () => { throw Error("Permission denied"); } } },
  });
  await copyText(`${chinese["Chinese reply"]}\n${chinese["Second line"]}`);
  assert.equal(copied, `${chinese["Chinese reply"]}\n${chinese["Second line"]}`);
});

test("browser preview uses the browser clipboard", async () => {
  let copied = "";
  Object.assign(globalThis, { window: {} });
  Object.defineProperty(globalThis, "navigator", {
    configurable: true,
    value: { clipboard: { writeText: async (text: string) => { copied = text; } } },
  });
  await copyText(chinese["Browser reply"]);
  assert.equal(copied, chinese["Browser reply"]);
});

test("native copy errors reach the UI instead of claiming success", async () => {
  Object.assign(globalThis, { window: { desktop: { copyText: async () => { throw Error("Native clipboard unavailable"); } } } });
  await assert.rejects(copyText(chinese["Reply"]), /Native clipboard unavailable/);
});
