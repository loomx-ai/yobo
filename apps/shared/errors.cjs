const catalog = require("./error-messages.json");

// Error templates are matched as complete messages. Values such as file paths,
// model names and command output are never translated as application copy.
function compile(template) {
  let source = "";
  let offset = 0;
  for (const match of template.matchAll(/%[sdw]/g)) {
    source += template.slice(offset, match.index).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    source += match[0] === "%d" ? "(-?\\d+)" : "([\\s\\S]*?)";
    offset = match.index + match[0].length;
  }
  source += template.slice(offset).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return { pattern: new RegExp("^" + source + "$") };
}

const entries = catalog.flatMap((entry) =>
  [...new Set([entry.code, entry.en, entry.zh, entry.tw])].filter(Boolean).map((source) => ({ ...entry, ...compile(source) })),
);

function translateError(message, locale = "en", depth = 0) {
  if (!message || depth > 8) return message;
  // Electron adds this envelope to rejected IPC calls. Keep the method name
  // intact and translate only the application's error message.
  const remote = message.match(/^(Error invoking remote method '[^']+': (?:Error: )?)([\s\S]*)$/);
  if (remote) return remote[1] + translateError(remote[2], locale, depth + 1);
  for (const entry of entries) {
    const match = entry.pattern.exec(message);
    if (!match) continue;
    let index = 0;
    const template = locale === "zh-CN" ? entry.zh : locale === "zh-TW" ? entry.tw : entry.en;
    return template.replace(/%[sdw]/g, (token) => {
      const value = match[++index];
      return token === "%w" ? translateError(value, locale, depth + 1) : value;
    });
  }
  return message;
}

module.exports = { translateError };
