import catalogCopyURL from "../../../../../../server/assets/connector_copy.json.gz?url";
import type { ConnectorApp, ConnectorSetup } from "../../../../../shared/schema";

type CatalogCopy = {
  description: ConnectorSetup["summary"];
  overview: ConnectorSetup["overview"];
  tools: ConnectorSetup["tools"];
};

let copyRequest: Promise<Record<string, CatalogCopy>> | undefined;

function loadCatalogCopy() {
  if (!copyRequest) {
    copyRequest = fetch(catalogCopyURL).then(async (response) => {
      if (!response.ok || !response.body) throw Error("Couldn't load translated connector details.");
      // Vite serves this asset as encoded JSON; the browser already unzips it.
      if (response.headers.get("content-type")?.startsWith("application/json")) {
        return response.json() as Promise<Record<string, CatalogCopy>>;
      }
      const decoded = response.body.pipeThrough(new DecompressionStream("gzip"));
      return new Response(decoded).json() as Promise<Record<string, CatalogCopy>>;
    }).catch(() => {
      copyRequest = undefined;
      throw Error("Couldn't load translated connector details.");
    });
  }
  return copyRequest;
}

// The renderer and its copy ship together, even if the local service has not restarted.
export async function withCatalogSummaries(apps: ConnectorApp[]): Promise<ConnectorApp[]> {
  if (!Array.isArray(apps)) throw Error("Couldn't load the desktop connector list.");
  const copy = await loadCatalogCopy().catch(() => undefined);
  if (!copy) return apps;
  return apps.map((app) => ({ ...app, summary: { ...app.summary, ...copy[app.id]?.description } }));
}

export async function withCatalogCopy(setup: ConnectorSetup): Promise<ConnectorSetup> {
  const copy = (await loadCatalogCopy())[setup.id];
  if (!copy) return setup;
  const tools = { ...setup.tools };
  const ids = new Set([
    ...Object.keys(setup.tools ?? copy.tools ?? {}),
    ...setup.methods.flatMap((method) => method.actions ?? []),
  ]);
  for (const id of ids) if (copy.tools?.[id]) tools[id] = { ...tools[id], ...copy.tools[id] };
  return { ...setup, summary: { ...setup.summary, ...copy.description }, overview: { ...setup.overview, ...copy.overview }, tools };
}
