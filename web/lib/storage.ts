// Browser storage keys were renamed from the legacy `bettagate_` prefix when
// the project moved to the Cobweb name. Reads fall back to the legacy key so
// existing browser sessions keep their org selection, language, and runtime
// API key across the rename; writes always target the new key and clear the
// legacy one.

const PREFIX = "cobweb_";
const LEGACY_PREFIX = "bettagate_";

export type StoreKind = "local" | "session";

export const STORAGE_NAMES = {
  orgId: "org_id",
  lang: "lang",
  runtimeApiKey: "runtime_api_key",
} as const;

function getStore(kind: StoreKind): Storage | null {
  if (typeof window === "undefined") return null;
  try {
    return kind === "local" ? window.localStorage : window.sessionStorage;
  } catch {
    return null;
  }
}

/** Read a preference, falling back to the legacy `bettagate_*` key. */
export function readPreference(kind: StoreKind, name: string): string | null {
  const store = getStore(kind);
  if (!store) return null;
  try {
    const current = store.getItem(PREFIX + name);
    if (current !== null) return current;
    return store.getItem(LEGACY_PREFIX + name);
  } catch {
    return null;
  }
}

/** Persist a preference under the new key and drop the legacy one. */
export function writePreference(kind: StoreKind, name: string, value: string): void {
  const store = getStore(kind);
  if (!store) return;
  try {
    store.setItem(PREFIX + name, value);
    store.removeItem(LEGACY_PREFIX + name);
  } catch {
    // Storage can be unavailable (private mode, quota). Preferences are best-effort.
  }
}
