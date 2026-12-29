import assert from "node:assert/strict";
import test from "node:test";
import simplified from "../../shared/locales/zh-CN.json" with { type: "json" };
import traditional from "../../shared/locales/zh-TW.json" with { type: "json" };
import chinese from "../../shared/test-data/chinese.json" with { type: "json" };
import { createSearchMatcher } from "./search.ts";

test("Chinese search matches full and abbreviated pinyin in either script", () => {
  for (const label of [simplified["NetEase Mail"], traditional["NetEase Mail"]]) {
    for (const query of ["wangyiyouxiang", " WANG YI YOU XIANG ", "wyyx", "youxiang"]) {
      assert.ok(createSearchMatcher(query, true)(undefined, label), query);
    }
    assert.ok(!createSearchMatcher("wx", true)(label), "pinyin should match consecutive characters");
    assert.ok(!createSearchMatcher("wyyx", false)(label), "English search keeps literal matching");
  }
  assert.ok(createSearchMatcher("126yx", true)(simplified["126 Mail"]));
});

test("search still accepts Chinese text, English names and empty input", () => {
  assert.ok(createSearchMatcher(chinese["Mailbox"], true)(simplified["NetEase Mail"]));
  assert.ok(createSearchMatcher("GITHUB", true)("GitHub"));
  assert.ok(createSearchMatcher(" ", true)(undefined));
});
