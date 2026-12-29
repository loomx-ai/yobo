const { createHash } = require("node:crypto");
const fs = require("node:fs/promises");
const { createRequire } = require("node:module");
const path = require("node:path");

const MACH_O_64 = 0xfeedfacf;
const FAT_MACH_O = 0xcafebabe;
const FAT_MACH_O_64 = 0xcafebabf;
const LC_UUID = 0x1b;

function architectures(image) {
  const format = image.readUInt32BE(0);
  if (format !== FAT_MACH_O && format !== FAT_MACH_O_64) return [[0, image.length]];
  const wide = format === FAT_MACH_O_64;
  const count = image.readUInt32BE(4);
  const entrySize = wide ? 32 : 20;
  if (count === 0 || 8 + count * entrySize > image.length) throw Error("Invalid universal Mach-O header");
  const read = wide ? (at) => Number(image.readBigUInt64BE(at)) : (at) => image.readUInt32BE(at);
  return Array.from({ length: count }, (_, index) => {
    const entry = 8 + index * entrySize;
    return [read(entry + 8), read(entry + (wide ? 16 : 12))];
  });
}

function stampLauncher(image, identity) {
  for (const [start, length] of architectures(image)) {
    if (length < 32 || start + length > image.length || image.readUInt32LE(start) !== MACH_O_64) {
      throw Error("Invalid 64-bit Mach-O launcher");
    }
    const end = start + 32 + image.readUInt32LE(start + 20);
    if (end > start + length) throw Error("Invalid Mach-O load commands");
    const count = image.readUInt32LE(start + 16);
    let uuidOffset;
    let command = start + 32;
    for (let index = 0; index < count; index++) {
      if (command + 8 > end) throw Error("Truncated Mach-O load command");
      const size = image.readUInt32LE(command + 4);
      if (size < 8 || command + size > end) throw Error("Invalid Mach-O load command size");
      if (image.readUInt32LE(command) === LC_UUID) {
        if (size !== 24 || uuidOffset !== undefined) throw Error("Invalid Mach-O UUID command");
        uuidOffset = command + 8;
      }
      command += size;
    }
    if (uuidOffset === undefined) throw Error("Mach-O launcher is missing its UUID");
    const original = image.subarray(uuidOffset, uuidOffset + 16);
    const uuid = createHash("sha256").update(identity).update(original).digest().subarray(0, 16);
    uuid[6] = (uuid[6] & 0x0f) | 0x80;
    uuid[8] = (uuid[8] & 0x3f) | 0x80;
    uuid.copy(image, uuidOffset);
  }
}

async function macLauncherIdentity({ electronPlatformName, appOutDir, packager }) {
  if (process.platform !== "darwin" || !["darwin", "mas"].includes(electronPlatformName)) return;
  const { id, productFilename } = packager.appInfo;
  const app = path.join(appOutDir, productFilename + ".app");
  const resources = path.join(app, "Contents", "Resources");
  const fingerprint = createHash("sha256");
  for (const file of ["app.asar", "dist/index.html", "yobo-server"]) {
    fingerprint.update(await fs.readFile(path.join(resources, file)));
  }
  await sealLaunchers(app, productFilename, id, fingerprint.digest("hex"));
}

async function sealLaunchers(app, productFilename, id, build) {
  const frameworks = path.join(app, "Contents", "Frameworks");
  const helpers = (await fs.readdir(frameworks)).filter(name => name.startsWith(productFilename + " Helper") && name.endsWith(".app"));
  const bundles = [...helpers.map(name => path.join(frameworks, name)), app];

  // Electron ships the same launcher for different apps. macOS uses that
  // launcher's UUID when attributing Local Network access (Apple TN3178).
  for (const bundle of bundles) {
    const name = bundle === app ? productFilename : path.basename(bundle, ".app");
    const executable = path.join(bundle, "Contents", "MacOS", name);
    const image = await fs.readFile(executable);
    stampLauncher(image, JSON.stringify([id, build, name]));
    const temporary = executable + ".yobo-uuid";
    const { mode } = await fs.stat(executable);
    await fs.writeFile(temporary, image, { flag: "wx", mode: mode & 0o777 });
    await fs.rename(temporary, executable);
  }

  // Use Electron's signer to seal local builds, including the bundled frameworks.
  // Electron Builder still applies the configured release identity afterwards.
  const requireFromBuilder = createRequire(require.resolve("app-builder-lib/package.json"));
  const { signAsync } = requireFromBuilder("@electron/osx-sign");
  await signAsync({ app, identity: "-", identityValidation: false, platform: "darwin", preAutoEntitlements: false, preEmbedProvisioningProfile: false,
    optionsForFile: () => ({ hardenedRuntime: false, timestamp: "none" }) });
}

module.exports = macLauncherIdentity;
module.exports.stampLauncher = stampLauncher;
module.exports.sealLaunchers = sealLaunchers;
