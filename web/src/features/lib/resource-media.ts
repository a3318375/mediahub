import type { MediaSummary } from '@/lib/media-contract';
import type { LiveApi } from '../live-api';

function normalizedTitle(value: string) {
  return value.normalize('NFKC').trim().replace(/\s+/g, ' ').toLowerCase();
}

export async function lookupResourceMedia(api: Pick<LiveApi, 'discover'>, keyword: string, signal: AbortSignal) {
  const input = keyword.trim();
  const dated = /^(.+?)\s*[（(]((?:19|20)\d{2})[)）]$/.exec(input);
  const title = dated ? dated[1].trim() : input;
  const year = dated?.[2];
  const expected = normalizedTitle(title);
  const results = await Promise.all((['movie', 'tv'] as const).map(async mediaType => {
    const items = new Map<string, MediaSummary>();
    const seen = new Set<string>();
    for (let page = 1; ; page++) {
      const params: Record<string, string> = { source: 'tmdb', mediaType, query: title, page: String(page), pageSize: '20' };
      if (year) params.year = year;
      const result = await api.discover(params, signal);
      const previousSize = seen.size;
      for (const item of result.items) {
        seen.add(item.mediaId);
        if (year && item.year !== Number(year)) continue;
        if ([item.title, item.originalTitle].some(name => name && normalizedTitle(name) === expected)) {
          items.set(item.mediaId, item);
        }
      }
      if (!result.hasMore || items.size > 1) {
        return { items: [...items.values()], complete: !result.totalCapped && (result.total == null || seen.size >= result.total) };
      }
      if (seen.size === previousSize) return { items: [...items.values()], complete: false };
    }
  }));
  return { items: results.flatMap(result => result.items), complete: results.every(result => result.complete) };
}
