import assert from "node:assert/strict";
import test from "node:test";
import translations from "../../../../../shared/locales/zh-CN.json" with { type: "json" };
import chinese from "../../../../../shared/test-data/chinese.json" with { type: "json" };
import { chatTimeFormat } from "./message-time.ts";

test("message timestamps use local calendar days and keep seconds", () => {
  const format = chatTimeFormat("zh-CN");
  const t = (key: "Yesterday" | "Day before yesterday") => translations[key];
  const now = new Date(2026, 11, 16, 0, 1);
  const stamp = (day: number) => format.clock(new Date(2026, 11, day, 23, 59, 46), t, now);
  assert.equal(stamp(16), "23:59:46");
  assert.equal(stamp(15), translations.Yesterday + " 23:59:46");
  assert.equal(stamp(14), translations["Day before yesterday"] + " 23:59:46");
  assert.equal(stamp(13), chinese["December 13"] + " 23:59:46");
  assert.equal(format.clock(new Date(2025, 11, 13, 13, 50, 46), t, now), chinese["December 13, 2025"] + " 13:50:46");
  assert.equal(format.clock(new Date(2025, 11, 31, 13, 50, 46), t, new Date(2026, 0, 2)), translations["Day before yesterday"] + " 13:50:46");
});
