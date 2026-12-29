import { deepEqual, equal } from "node:assert/strict";
import { test } from "node:test";
import { createDraftAttachments } from "./draft-attachments.ts";

test("send completion consumes its own attachments without clearing a newer draft", () => {
  const drafts = createDraftAttachments();
  const original = [new File(["old"], "old.txt")];
  const replacement = [new File(["new"], "new.txt")];
  const other = [new File(["another conversation"], "other.txt")];
  drafts.write("first", original);
  drafts.write("second", other);
  drafts.write("first", replacement);

  drafts.consume("first", original);
  equal(drafts.read("first"), replacement);
  drafts.consume("first", replacement);
  deepEqual(drafts.read("first"), []);
  equal(drafts.read("second"), other);
});

test("sending clears previous attachments and retains files appended while it completes", () => {
  const drafts = createDraftAttachments();
  const submitted = [new File(["submitted"], "submitted.txt")];
  const added = new File(["another file"], "added.txt");
  drafts.write("talk", submitted);
  drafts.write("talk", [...submitted, added]);

  drafts.consume("talk", submitted);
  deepEqual(drafts.read("talk"), [added]);
});
