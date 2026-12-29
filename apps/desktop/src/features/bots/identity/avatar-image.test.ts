import assert from "node:assert/strict";
import test from "node:test";
import { defaultAvatarAgent, nativeImage, constrain } from "./avatar-image.ts";

test("avatar generation prefers the Bot's own native generator, then Codex, then agy, then the current SVG Agent", () => {
  const all = ["qoder", "deepseek", "antigravity", "codex"];
  assert.equal(defaultAvatarAgent("antigravity", all), "antigravity");
  assert.equal(defaultAvatarAgent("codex", all), "codex");
  for (const engine of ["qoder", "deepseek"]) {
    assert.equal(defaultAvatarAgent(engine, all), "codex");
    assert.equal(defaultAvatarAgent(engine, all.slice(0, 3)), "antigravity");
    assert.equal(defaultAvatarAgent(engine, all.slice(0, 2)), engine);
    assert.equal(defaultAvatarAgent(engine, [engine]), engine);
    assert.equal(nativeImage(engine), false);
  }
  assert.equal(defaultAvatarAgent("codex", []), "");
  assert.equal(defaultAvatarAgent("codex", ["antigravity"]), "antigravity");
  assert.equal(nativeImage("antigravity"), true);
  assert.equal(nativeImage("codex"), true);
});

test("dragging and zooming never expose empty pixels beyond the source", () => {
  const image = { naturalWidth: 800, naturalHeight: 400 } as HTMLImageElement;
  assert.deepEqual(constrain(image, { zoom: 1, x: -9, y: 9 }), { zoom: 1, x: -0.5, y: 0 });
  assert.deepEqual(constrain(image, { zoom: 2, x: 8, y: -9 }), { zoom: 2, x: 1.5, y: -0.5 });
});
