import assert from "node:assert/strict";
import test from "node:test";
import { directoryLabel, directoryPrefix } from "./paths.ts";

test("working directory labels handle native separators, roots and UNC shares", () => {
  assert.equal(directoryLabel(""), "");
  assert.equal(directoryLabel("/"), "/");
  assert.equal(directoryLabel("/home/user/project/"), "project");
  assert.equal(directoryLabel("C:\\"), "C:\\");
  assert.equal(directoryLabel("C:\\Users\\Test User\\My Project\\"), "My Project");
  assert.equal(directoryLabel("\\\\server\\shared folder\\"), "shared folder");
});

test("attachment directories preserve the separators supplied by the host", () => {
  assert.equal(directoryPrefix("note.txt"), "");
  assert.equal(directoryPrefix("docs/archive/note.txt"), "docs/archive/");
  assert.equal(directoryPrefix("docs\\archive\\note.txt"), "docs\\archive\\");
  assert.equal(directoryPrefix("docs/archive\\note.txt"), "docs/archive\\");
});
