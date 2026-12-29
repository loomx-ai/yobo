import { createContext, useContext } from "react";
import simplified from "../../shared/locales/zh-CN.json" with { type: "json" };
import traditional from "../../shared/locales/zh-TW.json" with { type: "json" };
import type { TranslationKey } from "../../shared/locales/translation-key";
import { translateError } from "yobo-apps/errors";
import { createSearchMatcher } from "./search.ts";
export { translateError } from "yobo-apps/errors";

export type Locale = "zh-CN" | "zh-TW" | "en";
export const LocaleContext = createContext<Locale>("zh-CN");

export function resolveLanguage(language = "system", systemLanguage = "zh-CN"): Locale {
  if (language !== "system") return language === "en" || language === "zh-TW" ? language : "zh-CN";
  if (!systemLanguage.toLowerCase().startsWith("zh")) return "en";
  return /(?:hant|tw|hk|mo)/i.test(systemLanguage) ? "zh-TW" : "zh-CN";
}

export function translator(locale: Locale) {
  const translations: Record<string, string> = locale === "zh-CN" ? simplified : locale === "zh-TW" ? traditional : {};
  return (key: TranslationKey, values: Record<string, string | number> = {}) =>
    (translations[key] ?? key)
      .replace(/\{(\w+)\}/g, (match, name: string) => String(values[name] ?? match));
}

export function useT() {
  return translator(useContext(LocaleContext));
}

export function useSearchMatcher(query: string) {
  return createSearchMatcher(query, useContext(LocaleContext) !== "en");
}

export function useErrorT() {
  const locale = useContext(LocaleContext);
  return (message: string) => translateError(message, locale);
}
