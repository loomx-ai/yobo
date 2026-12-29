import { useEffect, useRef, useState } from "react";
import { api } from "../../../../../shared/api";
import type { ConnectorApp, State } from "../../../../../shared/schema";
import type { TranslationKey } from "../../../../../shared/locales/translation-key";
import type { Locale, translator } from "../../../i18n";
import { getDesktop } from "../../../platform/desktop";
import { withCatalogSummaries } from "./catalog-copy";
import { macApp } from "./device-access";

const featuredApps: ConnectorApp[] = [
  ["github", "GitHub"], ["gmail", "Gmail"], ["netease_mail", "NetEase Mail"], ["slack", "Slack"],
  ["googlecalendar", "Google Calendar"], ["googledrive", "Google Drive"], ["googledocs", "Google Docs"], ["googlesheets", "Google Sheets"],
].map(([id, name]) => ({ id, name, installed: false, description: "", notice: "", actions: [], catalogDriven: true, connectable: true }));
export const featured = featuredApps.map((app) => app.id);
const mailSummary = "Search, read and send email.";
const fallbackSummaries = new Map<string, TranslationKey>([
  ["github", "Work with repositories, code, issues, and pull requests."],
  ["gmail", mailSummary], ["netease_mail", mailSummary], ["126", mailSummary], ["163", mailSummary],
  ["slack", "Team messages, channels, and conversations."],
  ["googlecalendar", "Manage calendar events and availability."],
  ["googledrive", "Find and manage files and folders."],
  ["googledocs", "Create and edit documents."],
  ["googlesheets", "Read and update spreadsheet data."],
  ["apify", "Run web scraping and automation tasks with Apify Actors and retrieve their results."],
]);

export function catalogDescription(a: ConnectorApp, locale: Locale, t: ReturnType<typeof translator>) {
  if (a.id === macApp.id) return t("Check this Mac’s privacy permissions for Yobo.");
  if (a.id === "yobo-writing") return t("Turn notes into a clear record of decisions and next steps.");
  const fallback = fallbackSummaries.get(a.id);
  return a.summary?.[locale] || (fallback ? t(fallback) : "") || a.description;
}

export function useConnectorCatalog(open: boolean, signedIn: boolean, installs: State["appInstalls"]) {
  const [catalog, setApps] = useState(featuredApps);
  const apps = getDesktop()?.platform === "darwin" ? [...catalog, macApp] : catalog;
  const [catalogLoading, setCatalogLoading] = useState(true);
  const [catalogFailed, setCatalogFailed] = useState(false);
  const [catalogReload, setCatalogReload] = useState(0);
  const catalogRequest = useRef<{ key: string; promise: Promise<ConnectorApp[]>; expires: number } | undefined>(undefined);
  // Workspace snapshots replace arrays even when no app was installed or removed.
  // Keep the same local catalog request across unrelated workspace updates.
  const appInstallVersion = JSON.stringify(installs ?? []);
  useEffect(() => {
    if (!open && !signedIn) return;
    let live = true;
    const load = () => {
      const key = JSON.stringify([appInstallVersion, catalogReload]);
      let request = catalogRequest.current;
      if (request?.key !== key || request.expires <= Date.now()) {
        const promise = api<ConnectorApp[]>("/connector-apps").then(withCatalogSummaries);
        const next = { key, promise, expires: Infinity };
        void promise.then(
          () => { next.expires = Date.now() + 60_000; },
          () => { next.expires = Date.now() + 10_000; },
        );
        request = catalogRequest.current = next;
      }
      setCatalogLoading(true);
      void request.promise.then((items) => {
        if (!live) return;
        setApps(items);
        setCatalogFailed(false);
      }).catch(() => {
        if (live) setCatalogFailed(true);
      }).finally(() => { if (live) setCatalogLoading(false); });
    };
    const timer = window.setTimeout(load, open ? 0 : 300);
    return () => { live = false; clearTimeout(timer); };
  }, [open, signedIn, appInstallVersion, catalogReload]);
  return { apps, catalogLoading, catalogFailed, reloadCatalog: () => setCatalogReload((n) => n + 1) };
}
