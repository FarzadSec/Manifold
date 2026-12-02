export type Direction = 'ltr' | 'rtl';

// Base languages written right to left; of the panel's 14 locales that is fa-IR and ar-EG.
const RTL_BASE_LANGUAGES = new Set(['ar', 'fa', 'he', 'ur', 'ps', 'ckb', 'sd', 'yi', 'dv']);

export function languageDirection(language: string | undefined): Direction {
  const base = (language ?? '').split('-')[0].toLowerCase();
  return RTL_BASE_LANGUAGES.has(base) ? 'rtl' : 'ltr';
}

// Screen readers pick their voice from lang (s-ui#1293); dir lays the page out for the script.
export function applyDocumentLanguage(language: string): void {
  const root = document.documentElement;
  root.lang = language;
  root.dir = languageDirection(language);
}
