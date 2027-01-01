import { useEffect, useState } from "react";
import type { Settings } from "../../../../shared/schema";
import { resolveLanguage, translator } from "../../i18n";
import { getDesktop } from "../../platform/desktop";

// Apply system preferences once at the workspace root, independently of whether
// the settings dialog is open. Optimistic settings are supplied by the store.
export function usePreferences(preferences: Partial<Settings>) {
  const [systemLanguage, setSystemLanguage] = useState(navigator.language);
  const locale = resolveLanguage(preferences.language, systemLanguage);
  useEffect(() => {
    const changed = () => setSystemLanguage(navigator.language);
    window.addEventListener("languagechange", changed);
    return () => window.removeEventListener("languagechange", changed);
  }, []);
  useEffect(() => {
    document.documentElement.lang = locale;
    void getDesktop()?.setMenuLocale?.(locale).catch(() => {});
    document.title = translator(locale)("Yobo — Your Bot");
  }, [locale]);
  useEffect(() => {
    const theme = preferences.theme || "system";
    const query = matchMedia("(prefers-color-scheme: dark)");
    const apply = () => {
      document.documentElement.dataset.theme =
        theme === "system" ? (query.matches ? "dark" : "light") : theme;
    };
    apply();
    query.addEventListener("change", apply);
    return () => query.removeEventListener("change", apply);
  }, [preferences.theme]);
  return locale;
}
