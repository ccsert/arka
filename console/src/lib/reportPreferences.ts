export type ReportPreferences = { home: string; favorites: string[] };
export const maxFavorites = 20;

export function parsePreferences(data: string | null): ReportPreferences {
  const empty = { home: '', favorites: [] };
  if (!data) return empty;
  try {
    const value = JSON.parse(data) as Partial<ReportPreferences> | null;
    const paths = Array.isArray(value?.favorites) ? value.favorites.filter((p) => typeof p === 'string' && p) : [];
    return {
      home: typeof value?.home === 'string' ? value.home : '',
      favorites: Array.from(new Set(paths)).slice(0, maxFavorites),
    };
  } catch {
    return empty;
  }
}

// Only recognize explicit build directories or a numeric parent, never
// timestamps embedded in a filename or version components such as "v2.1".
export function reportBuild(path: string) {
  const parts = path.split('/');
  for (let i = parts.length - 2; i >= 0; i--) {
    const part = parts[i] ?? '';
    const match = /^(build[-_]?|#)?(\d+)$/i.exec(part);
    if (!match || (!match[1] && i !== parts.length - 2 && !/^builds?$/i.test(parts[i - 1] ?? ''))) continue;
    return {
      number: match[2]!,
      pathFor: (number: string) => parts.map((p, n) => n === i ? (match[1] ?? '') + number : p).join('/'),
    };
  }
}

// Keep old local entries that the server could not accept, including a
// conflicting home. Importing on another device must not replace its home.
export function remainingPreferences(local: ReportPreferences, saved: { home?: string; favorites: string[] }): ReportPreferences {
  return {
    home: local.home === saved.home ? '' : local.home,
    favorites: local.favorites.filter((path) => !saved.favorites.includes(path)),
  };
}
