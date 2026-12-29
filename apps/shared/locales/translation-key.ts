import type simplified from "./zh-CN.json";
import type traditional from "./zh-TW.json";

export type TranslationKey = keyof typeof simplified & keyof typeof traditional;
