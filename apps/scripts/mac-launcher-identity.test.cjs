const assert = require("node:assert/strict");
const test = require("node:test");
const { stampLauncher } = require("./mac-launcher-identity.cjs");

function launcher(fill) {
  const image = Buffer.alloc(56);
  image.writeUInt32LE(0xfeedfacf, 0);
  image.writeUInt32LE(1, 16);
  image.writeUInt32LE(24, 20);
  image.writeUInt32LE(0x1b, 32);
  image.writeUInt32LE(24, 36);
  image.fill(fill, 40);
  return image;
}

test("Electron launchers get repeatable UUIDs specific to the app and build", () => {
  const original = launcher(1);
  const expected = Buffer.from(original);
  stampLauncher(expected, "app-one release-one main");
  const repeat = Buffer.from(original);
  stampLauncher(repeat, "app-one release-one main");
  assert.deepEqual(repeat, expected);
  assert.deepEqual(expected.subarray(0, 40), original.subarray(0, 40));
  assert.notDeepEqual(expected.subarray(40), original.subarray(40));
  for (const identity of ["app-two release-one main", "app-one release-two main", "app-one release-one helper"]) {
    const next = Buffer.from(original);
    stampLauncher(next, identity);
    assert.notDeepEqual(next.subarray(40), expected.subarray(40));
  }
});

test("a universal launcher stamps all architecture slices", () => {
  for (const wide of [false, true]) {
    const stride = wide ? 32 : 20;
    const header = Buffer.alloc(8 + 2 * stride);
    header.writeUInt32BE(wide ? 0xcafebabf : 0xcafebabe, 0);
    header.writeUInt32BE(2, 4);
    const slices = [launcher(1), launcher(2)];
    let offset = header.length;
    slices.forEach((slice, index) => {
      const entry = 8 + stride * index;
      if (wide) {
        header.writeBigUInt64BE(BigInt(offset), entry + 8);
        header.writeBigUInt64BE(BigInt(slice.length), entry + 16);
      } else {
        header.writeUInt32BE(offset, entry + 8);
        header.writeUInt32BE(slice.length, entry + 12);
      }
      offset += slice.length;
    });
    const image = Buffer.concat([header, ...slices]);
    stampLauncher(image, "test application");
    for (const slice of slices) stampLauncher(slice, "test application");
    assert.deepEqual(image, Buffer.concat([header, ...slices]));
    assert.notDeepEqual(slices[0].subarray(40), slices[1].subarray(40));
  }
});
