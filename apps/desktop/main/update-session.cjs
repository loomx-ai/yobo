const { randomUUID } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");

function save(storage, directory, version, context) {
  const { botId, address, draft } = context;
  if (![botId, address, draft].every(value => typeof value === "string") ||
      botId.length > 256 || address.length > 512 || draft.length > 1024 * 1024)
    throw Error("Invalid update session.");
  const encrypted = draft ? storage.encryptString(JSON.stringify({ address, draft })).toString("base64") : undefined;
  fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
  const temporary = path.join(directory, randomUUID());
  try {
    fs.writeFileSync(temporary, JSON.stringify({ version, botId, encrypted }), { flag: "wx", mode: 0o600 });
    fs.renameSync(temporary, path.join(directory, "update-session.json"));
  } finally {
    fs.rmSync(temporary, { force: true });
  }
}

async function resume(app, storage, directory) {
  const file = path.join(directory, "update-session.json");
  try {
    const { version, botId, encrypted } = JSON.parse(fs.readFileSync(file, "utf8"));
    if (version !== app.getVersion()) return;
    let saved;
    if (encrypted) {
      const { result } = await storage.decryptStringAsync(Buffer.from(encrypted, "base64"));
      saved = JSON.parse(result);
    }
    fs.unlinkSync(file);
    return { version, botId, address: saved?.address, draft: saved?.draft };
  } catch {
    return undefined;
  }
}

module.exports = { save, resume };
