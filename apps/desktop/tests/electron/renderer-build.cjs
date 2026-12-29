const { build } = require("esbuild");
const { readFile } = require("node:fs/promises");
const { resolve } = require("node:path");

// The renderer uses Vite's ?url imports for assets that are read on demand.
function buildRenderer(options) {
  return build({
    ...options,
    loader: { ".png": "dataurl", ".webp": "dataurl", ".woff2": "dataurl" },
    plugins: [{
      name: "renderer-asset-urls",
      setup(builder) {
        builder.onResolve({ filter: /\?url$/ }, (args) => ({
          path: resolve(args.resolveDir, args.path.slice(0, -4)),
          namespace: "renderer-asset-url",
        }));
        builder.onLoad({ filter: /.*/, namespace: "renderer-asset-url" }, async (args) => ({
          contents: await readFile(args.path),
          loader: "file",
        }));
      },
    }],
  });
}
module.exports = { buildRenderer };
