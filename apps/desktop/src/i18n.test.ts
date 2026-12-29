import chinese from "../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { resolveLanguage, translator } from "./i18n.ts";

test("Simplified Chinese, Traditional Chinese and English preserve user content", () => {
  assert.equal(resolveLanguage(), "zh-CN");
  assert.equal(resolveLanguage("zh-CN"), "zh-CN");
  assert.equal(resolveLanguage("zh-TW"), "zh-TW");
  assert.equal(resolveLanguage("en"), "en");
  assert.equal(resolveLanguage("system", "en-US"), "en");
  assert.equal(resolveLanguage("system", "zh-Hans-CN"), "zh-CN");
  assert.equal(resolveLanguage("system", "zh-Hant-TW"), "zh-TW");
  assert.equal(resolveLanguage("system", "zh-HK"), "zh-TW");
  assert.equal(translator("en")("General"), "General");
  assert.equal(translator("zh-CN")("General"), chinese["General"]);
  assert.equal(translator("zh-TW")("Settings"), chinese["Settings traditional"]);
  assert.equal(translator("zh-TW")("Language"), chinese["Language traditional"]);
  assert.equal(translator("en")("Details for {name}", { name: `${chinese["My"]} Bot` }), `Details for ${chinese["My"]} Bot`);
});
