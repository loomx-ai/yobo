import { match } from "pinyin-pro";

export function createSearchMatcher(query: string, pinyin: boolean) {
  const term = query.trim().toLowerCase();
  const phonetic = pinyin && /[a-zü]/u.test(term) ? term.replace(/['’]/g, " ") : "";
  return (...fields: (string | undefined)[]) => !term || fields.some((field) => {
    if (!field) return false;
    return field.toLowerCase().includes(term)
      || (!!phonetic && /\p{Script=Han}/u.test(field) && !!match(field, phonetic, { continuous: true, v: true }));
  });
}
