import { useContext, useSyncExternalStore } from "react";
import type { TranslationKey } from "../../../../shared/locales/translation-key";
import type { Connection, ConnectorAuthMethod } from "../../../../shared/schema";
import connectorTranslations from "../../../../shared/locales/connector-labels.json" with { type: "json" };
import toolLabelsURL from "../../../../shared/locales/connector-tool-labels.json?url";
import detailLabelsURL from "../../../../shared/locales/connector-detail-labels.json?url";
import { LocaleContext, translator, type Locale } from "../../i18n";

const connectorNames: Record<string, string> = { github: "GitHub", gmail: "Gmail", "126": "126 Mail", "163": "163 Mail" };
export const connectorAppIds = Object.keys(connectorNames);

export function connectorName(t: ReturnType<typeof translator>, id: string, fallback = id) {
  if (id === "126") return t("126 Mail");
  if (id === "163") return t("163 Mail");
  return connectorNames[id] ?? fallback;
}

// Catalog IDs are stable; provider prose is not a translation key.
const glossary = new Map(Object.entries(connectorTranslations.glossary));

const verbs = new Map(Object.entries(connectorTranslations.verbs));
type Localized = Record<string, Partial<Record<Locale, string>>>;
type DetailLabels = { names: Localized; labels: Localized; notes: Localized };

const subscribeWithoutLoading = () => () => {};
function localLabels<T>(url: string) {
  let labels: T | undefined;
  let request: Promise<void> | undefined;
  const listeners = new Set<() => void>();
  return {
    get: () => labels,
    subscribe(onChange: () => void) {
      listeners.add(onChange);
      if (!labels && !request) {
        request = fetch(url).then(async (response) => {
          if (!response.ok) return;
          labels = await response.json() as T;
          for (const notify of listeners) notify();
        }).catch(() => {}).finally(() => { request = undefined; });
      }
      return () => { listeners.delete(onChange); };
    },
  };
}

const toolLabels = localLabels<Record<string, string[]>>(toolLabelsURL);
const detailLabels = localLabels<DetailLabels>(detailLabelsURL);

export const localizedConnectorName = (locale: Locale, id: string) => detailLabels.get()?.names?.[id]?.[locale];

export function useLocalizedConnectorName(id: string) {
  const locale = useContext(LocaleContext);
  const details = useSyncExternalStore(detailLabels.subscribe, detailLabels.get);
  return details?.names?.[id]?.[locale];
}

export function connectorAccountAlias(t: ReturnType<typeof translator>, account: Pick<Connection, "appId" | "alias" | "subject">) {
  if (account.appId === "github" && account.alias === "GitHub OAuth permission verification") {
    return t("GitHub OAuth permission verification");
  }
  return account.alias || account.subject;
}

export function connectorCredentialDescription(locale: Locale, description?: string) {
  if (!description || locale === "en") return description;
  return detailLabels.get()?.notes?.[description]?.[locale];
}

function localizedWords(words: string, locale: Locale): string | undefined {
  const terms = words.toLowerCase().split(/\s+/);
  const result: string[] = [];
  for (let start = 0; start < terms.length;) {
    let end = Math.min(start + 4, terms.length);
    let entry;
    for (; end > start; end--) {
      entry = glossary.get(terms.slice(start, end).join(" "));
      if (entry) break;
    }
    if (!entry) return;
    result.push(entry[locale === "zh-TW" ? 1 : 0]);
    start = end;
  }
  return result.join(" ").replace(/(?<=\p{Script=Han}) (?=\p{Script=Han})/gu, "");
}

const actionLabels = new Map<string, Record<string, string[]>>([
  ["gmail", connectorTranslations.gmailActionLabels],
  ["slack", connectorTranslations.slackActionLabels],
  ["dingtalk_bot", connectorTranslations.dingtalkBotActionLabels],
]);
const specificActionLabels: Record<string, string[]> = connectorTranslations.specificActionLabels;

export function connectorActionLabel(locale: Locale, id: string, legacy?: TranslationKey) {
  if (legacy) return translator(locale)(legacy);
  const [, service, ...action] = id.split(".");
  const key = action.join(".") || id;
  const words = (value: string) => value.replace(/([a-z\d])([A-Z])/g, "$1 $2").replace(/[_-]/g, " ").toLowerCase();
  const path = key.split(".").map(words);
  const fallback = path.join(" · ");
  if (locale === "en") return fallback;
  const language = locale === "zh-TW" ? 1 : 0;
  const label = (specificActionLabels[id] || actionLabels.get(service)?.[key])?.[language];
  if (label) return label;
  const operation = path.pop()!;
  const [verb, ...object] = operation.split(" ");
  const translated = verbs.get(verb)?.[language];
  if (translated && object.length === 0 && path.length === 0) return translated;
  const target = localizedWords([...object, ...path].join(" "), locale);
  return translated && target ? translated + target : toolLabels.get()?.[id]?.[language] || fallback;
}

export function connectorCredentialLabel(locale: Locale, label: string, id: string) {
  if (locale === "en") return label;
  const t = translator(locale);
  const localized = detailLabels.get()?.labels?.[label]?.[locale];
  if (localized) return localized;
  const translated = localizedWords(label.replace(/[()]/g, "").trim(), locale);
  if (translated) return translated;
  if (id === "apiKey") {
    if (/token/i.test(label)) return t("Access token");
    if (/password/i.test(label)) return t("Password");
    if (/secret/i.test(label)) return t("Secret key");
    return t("API Key");
  }
  return localizedWords(id.replace(/([a-z\d])([A-Z])/g, "$1 $2").replaceAll("_", " "), locale) ??
    t("Credential field ({id})", { id });
}

export function connectorMethodLabel(locale: Locale, method: ConnectorAuthMethod) {
  const t = translator(locale);
  if (method.type === "oauth2") return t("OAuth authorization");
  if (method.type === "no_auth") return t("No credentials required");
  if (method.type === "api_key") return connectorCredentialLabel(locale, method.label, "apiKey");
  if (method.type === "custom_credential" && method.label) {
    return locale === "en" ? method.label : detailLabels.get()?.labels?.[method.label]?.[locale] ?? localizedWords(method.label, locale) ?? t("Credentials");
  }
  return t("Credentials");
}

export const connectorCategoryKey = (value: string) => value.toLowerCase().replace(/[ -]/g, "");
const categoryLabels = new Map(Object.entries(connectorTranslations.categoryLabels).map(([name, labels]) => [connectorCategoryKey(name), labels]));

export function connectorCategoryLabel(locale: Locale, category: string) {
  return locale === "en" ? category : categoryLabels.get(connectorCategoryKey(category))?.[locale === "zh-TW" ? 1 : 0] ?? category;
}

export function useConnectorLocale(loadLabels = true) {
  const locale = useContext(LocaleContext);
  const needsLabels = loadLabels && locale !== "en";
  useSyncExternalStore(needsLabels ? detailLabels.subscribe : subscribeWithoutLoading, detailLabels.get);
  useSyncExternalStore(needsLabels ? toolLabels.subscribe : subscribeWithoutLoading, toolLabels.get);
  return locale;
}
