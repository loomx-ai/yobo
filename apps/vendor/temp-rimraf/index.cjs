const { rm, rmSync } = require("node:fs");

// Only temp uses this adapter: literal paths, maxBusyTries, callbacks and sync.
const optionsFor = (options) => ({
  recursive: true,
  force: true,
  maxRetries: options.maxBusyTries ?? 0,
});

function remove(path, options, callback) {
  rm(path, optionsFor(options), callback);
}

remove.sync = (path, options) => rmSync(path, optionsFor(options));

module.exports = remove;
