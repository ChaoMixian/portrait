export type MessageCatalog = Record<string, string>;
export type PluginCatalogs = Record<string, MessageCatalog>;

const FALLBACK_LOCALES = ["en-US", "en"];

function localeChain(locale: string, catalogs: PluginCatalogs) {
  const normalized = locale.trim() || "en-US";
  const lower = normalized.toLowerCase();
  const exact = Object.keys(catalogs).find((key) => key.toLowerCase() === lower);
  const base = normalized.split("-")[0].toLowerCase();
  return [exact, base, ...FALLBACK_LOCALES].filter(
    (value, index, values): value is string => Boolean(value) && values.indexOf(value) === index,
  );
}

export function pluginLocale(locale: string, catalogs: PluginCatalogs) {
  return localeChain(locale, catalogs).find((key) => catalogs[key]) || Object.keys(catalogs)[0] || "en-US";
}

export function createTranslator(locale: string, catalogs: PluginCatalogs) {
  const resolved = pluginLocale(locale, catalogs);
  const chain = localeChain(locale, catalogs).filter((key) => catalogs[key]);
  return (key: string, values: Record<string, string | number> = {}) => {
    let message = key;
    for (const candidate of chain) {
      if (catalogs[candidate][key] !== undefined) {
        message = catalogs[candidate][key];
        break;
      }
    }
    if (!chain.some((candidate) => catalogs[candidate][key] !== undefined)) {
      console.warn(`[portrait-plugin] Missing translation for ${key} in ${resolved}`);
    }
    return message.replace(/\{([a-zA-Z0-9_]+)\}/g, (_match, name: string) => String(values[name] ?? `{${name}}`));
  };
}
