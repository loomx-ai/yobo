import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { createRequire } from "node:module";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { tmpdir } from "node:os";

const mode = process.argv[2];
if (!["preview", "release"].includes(mode) || process.platform !== "darwin" || process.arch !== "arm64") {
  throw Error("Use make preview or make release-mac on Apple silicon.");
}
const official = mode === "release";
const token = process.env.YOBO_POSTHOG_PROJECT_TOKEN;
delete process.env.YOBO_POSTHOG_PROJECT_TOKEN;
if (official && (process.env.CI || !/^phc_[A-Za-z0-9_-]{20,128}$/.test(token || ""))) {
  throw Error("Stable packaging requires a local build with a PostHog project token.");
}
const apps = resolve(import.meta.dirname, "..");
const profile = process.env.YOBO_NOTARY_PROFILE;
const repository = process.env.YOBO_UPDATE_REPOSITORY;
if (official && process.env.GITHUB_BASE_REF) throw Error("Do not sign or notarize from a pull request.");
if (official && (!profile || !process.env.CSC_NAME)) throw Error("Set CSC_NAME and YOBO_NOTARY_PROFILE to sign and notarize a release.");
if (official && !/^[a-z0-9-]+\/[a-z0-9_-][a-z0-9_.-]*$/i.test(repository || "")) {
  throw Error("Set YOBO_UPDATE_REPOSITORY to the public GitHub owner/repository.");
}
if (official && existsSync(join(apps, "desktop/src/features/connectors/icons.webp"))) {
  throw Error("Build releases from the public source distribution with redistributable icons.");
}
function signingIdentity(name) {
  const identities = execFileSync("security", ["find-identity", "-v", "-p", "codesigning"], { encoding: "utf8" });
  const matches = [...identities.matchAll(/\b([A-F0-9]{40}) "([^\n"]+)"/g)]
    .filter(([, hash, label]) => label.startsWith("Developer ID Application: ") && (hash === name.toUpperCase() || label === name));
  if (matches.length !== 1) throw Error("Set CSC_NAME to the full name or fingerprint of one valid Developer ID Application identity.");
  const [, hash, label] = matches[0];
  const team = label.match(/\(([A-Z0-9]{10})\)$/)?.[1];
  if (!team) throw Error("Missing Team ID in Developer ID Application identity.");
  return { hash, label, team };
}
const identity = official ? signingIdentity(process.env.CSC_NAME) : null;
const version = JSON.parse(readFileSync(join(apps, "package.json"), "utf8")).version;
const build = mkdtempSync(join(tmpdir(), "yobo-package-"));
process.on("exit", () => rmSync(build, { recursive: true, force: true }));
const execute = (command, args) => execFileSync(command, args, {
  cwd: apps, stdio: "inherit", env: { ...process.env, CSC_IDENTITY_AUTO_DISCOVERY: "false" },
});
execute(process.execPath, ["scripts/check-ready.mjs", "--desktop"]);
execute(process.execPath, ["scripts/bundle-notices.mjs"]);
execute(join(apps, "node_modules/.bin/electron-builder"), [
  "--mac", "dir", "--arm64", "--publish", "never", `-c.directories.output=${build}`,
  "-c.mac.identity=null", "-c.mac.notarize=false",
  ...(official ? [`-c.extraMetadata.yoboUpdates=${repository}`, "-c.extraMetadata.yoboStatistics=stable"] : []),
]);
const bundle = join(build, "mac-arm64/Yobo.app");
if (official) {
  if (!/^\d+\.\d+\.\d+$/.test(version)) throw Error("Invalid stable version.");
  const pkg = "yobo/server/internal/telemetry";
  const flags = `-X ${pkg}.channel=stable -X ${pkg}.officialVersion=${version} -X ${pkg}.projectToken=${token}`;
  const result = spawnSync("go", ["build", "-trimpath", "-buildvcs=false", "-ldflags", flags,
    "-o", join(bundle, "Contents/Resources/yobo-server"), "./cmd/yobo"], { cwd: resolve(apps, "../server") });
  if (result.status !== 0) throw Error("Stable service build failed.");
}
const check = target => execute("codesign", ["--verify", "--deep", "--strict", target]);
if (official) {
  const requireFromBuilder = createRequire(createRequire(import.meta.url).resolve("app-builder-lib/package.json"));
  const { signAsync } = requireFromBuilder("@electron/osx-sign");
  await signAsync({
    app: bundle, platform: "darwin", type: "distribution", identity: identity.hash, identityValidation: false,
    preAutoEntitlements: false, preEmbedProvisioningProfile: false, optionsForFile: () => ({ hardenedRuntime: true }),
  });
}
check(bundle);
function verifyIdentity(target, runtime) {
  const prefix = join(mkdtempSync(join(build, "certificate-")), "signer");
  const result = spawnSync("codesign", ["--display", "--verbose=4", `--extract-certificates=${prefix}`, target], { encoding: "utf8" });
  if (result.status !== 0) throw Error(`Could not inspect the signature of ${target}`);
  const fingerprint = createHash("sha1").update(readFileSync(prefix + "0")).digest("hex").toUpperCase();
  const fields = result.stderr.split("\n");
  if (fingerprint !== identity.hash || !fields.includes(`Authority=${identity.label}`) ||
      !fields.includes(`TeamIdentifier=${identity.team}`) || (runtime && !/^CodeDirectory .*flags=.*\bruntime\b/m.test(result.stderr))) {
    throw Error(`Unexpected signing identity or runtime flags for ${target}`);
  }
}
const notarize = file => execute("xcrun", ["notarytool", "submit", file, "--keychain-profile", profile, "--wait"]);
const staple = file => {
  execute("xcrun", ["stapler", "staple", file]);
  execute("xcrun", ["stapler", "validate", file]);
};
const archive = target => execute("ditto", ["-c", "-k", "--sequesterRsrc", "--keepParent", bundle, target]);
if (official) {
  // ShipIt needs to update file metadata during installation, even for non-executable resources.
  for (const entry of readdirSync(bundle, { recursive: true, withFileTypes: true })) {
    if (!entry.isFile()) continue;
    const file = join(entry.parentPath, entry.name);
    if (!(statSync(file).mode & 0o200)) throw Error(`Update file is not owner-writable: ${file}`);
  }
  verifyIdentity(bundle, true);
  verifyIdentity(join(bundle, "Contents/Resources/yobo-server"), true);
  const submission = join(build, "submit.zip");
  archive(submission);
  notarize(submission);
  staple(bundle);
  execute("spctl", ["--assess", "--type", "execute", bundle]);
}
const base = `Yobo-${version}-mac-arm64${official ? "" : "-preview"}`;
const staging = mkdtempSync(join(build, "image-"));
execute("ditto", [bundle, join(staging, "Yobo.app")]);
symlinkSync("/Applications", join(staging, "Applications"));
const disk = join(build, `${base}.dmg`);
execute("hdiutil", ["create", "-volname", "Yobo", "-srcfolder", staging, "-format", "UDZO", disk]);
if (official) {
  execute("codesign", ["--timestamp", "--sign", identity.hash, disk]);
  verifyIdentity(disk, false);
  notarize(disk);
  staple(disk);
  check(disk);
  archive(join(build, `${base}.zip`));
}
execute("hdiutil", ["verify", disk]);
const destination = resolve(apps, "../release");
mkdirSync(destination, { recursive: true });
const files = official ? [`${base}.dmg`, `${base}.zip`] : [`${base}.dmg`];
const sums = files.map(name => {
  const source = join(build, name);
  copyFileSync(source, join(destination, name));
  return `${createHash("sha256").update(readFileSync(source)).digest("hex")}  ${name}\n`;
});
writeFileSync(join(destination, `${base}.sha256`), sums.join(""));
console.log(sums.join(""));
