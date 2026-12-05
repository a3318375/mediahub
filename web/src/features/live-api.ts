import { mediaContextFromRecord } from '@/lib/download-api';
import { lookupResourceMedia } from './lib/resource-media';
import {presentTitle, formatRegion} from '@/lib/media-presentation';
import type { MediaDetail, MediaPage, MediaProvidersResponse, MediaSummary } from '@/lib/media-contract';
import type { AnimeDraft, AnimePreview, MikanGroup, MikanItem, SavedAnimeSubscription } from '@/lib/anime-api';
import type { SettingsResponse, SettingsSection, SettingValue } from '@/lib/settings-api';
import type { AnimeDownloadCandidate, AnimeDownloadRule, DownloadFile, DownloadRequest, DownloadTask } from '@/lib/download-api';
import type { APIKeyInfo } from '@/lib/api-keys-api';
import type { OutputConfig, OutputJob, OutputKind } from './lib/media-output-api';
import type { ResourceSearchMeta } from '@/lib/resource-search';
import type { Resource, Resources, TV, TVDraft } from './lib/media-service';
import type { OrganizeMediaItem } from '@/lib/organize-api';
import type { Media } from './model';

export type LiveUser = { account: string; name: string };
export type ResourceHealth = { url: string; disk_type?: string; state: string; summary?: string; expires_at?: number };
export type TVEpisodeFile = { file: DownloadFile; season: number; episode: number; organized: boolean };
export type TVReplacement = { id: string; season: number; episode: number; taskId: string; state: string; error?: string; organized: boolean; resource: TV['resources'][number] };
export type TVFiles = { files: TVEpisodeFile[]; replacements: TVReplacement[] | null };
export type LiveSession = { accessToken: string; user: LiveUser };
export type Platform = { id: number; name: string; logo?: string };
export type ServerLog = { id: number; time: string; source: string; level: string; message: string };
export type LibraryPage<T> = { items: T[]; page: number; pageSize: number; total: number };
export type MusicSong = { id: string; title: string; artist: string; album: string; duration?: number; coverArt?: string };
export type ComicGallery = {
  id: string; token: string; site: string; title: string; japaneseTitle: string; cover: string;
  category: string; uploader: string; posted: string; language: string; rating: string; pages: number; tags?: Record<string, string[]>;
};
export type LibraryItem = { id: string; title: string; path: string; format: string; size: number; modifiedAt: string; importedAt: string; available: boolean };
export type Comic = LibraryItem & { metadata?: ComicGallery };
type ComicShelfStatus = { configured: boolean; running: boolean; error: string; directoryError: string; completedAt: string; found: number };
type ComicMetadataStatus = { running: boolean; total: number; done: number; updated: number; skipped: number; failed: number; error: string; completedAt: string };
type ComicCredentials = { configured: boolean; maskedCookie?: string };
export type MusicPlaylist = { id: string; name: string; songCount: number; entry?: MusicSong[] };
const comicShelfPath = '/api/v1/reading/comics';
const novelShelfPath = '/api/v1/reading/novels';
const comicSourcePath = '/api/v1/comics/ehentai';
export const localComicPath = (id: string) => comicShelfPath + '/' + encodeURIComponent(id);
export const comicGalleryPath = ({ id, token }: ComicGallery) => `${comicSourcePath}/gallery/${encodeURIComponent(id)}/${encodeURIComponent(token)}`;
export const comicCoverPath = (url: string) => comicSourcePath + '/cover?' + new URLSearchParams({ url });
export type OrganizeConfig = { sourceId: string; targetId: string; cron: string; enabled: boolean; scheduleError?: string };
export type LiveMedia = Pick<MediaSummary, 'source' | 'sourceId' | 'mediaType'>;
export type EmbyLibrary = { id: string; title: string; url: string; count: number };
export type EmbyItem = { id: string; title: string; url: string; kind: string; year: number; rating: string };
export type EmbyResumeItem = EmbyItem & { progress: number; resumeLabel: string; remaining: string };
export type EmbyDashboardData = {
  updatedAt: string;
  stats: Record<string, { movies: number; series: number; episodes: number; plays: number; viewers: number; hours: number }>;
  warnings: string[];
  libraries: EmbyLibrary[];
  recentlyAdded: EmbyItem[];
  continueWatching: EmbyResumeItem[];
};

export function liveIdentity(id: string): LiveMedia | undefined {
  const [, source, mediaType, sourceId] = /^(tmdb|douban|bangumi|anilist|emby):(movie|tv|anime|documentary|person):(.+)$/.exec(id) ?? [];
  if (source && mediaType && sourceId) return { source, mediaType, sourceId } as LiveMedia;
}

export function imageUrl(path?: string | null) {
  if (!path) return '';
  if (path.startsWith('/api/')) return path;
  if (/^https?:\/\//i.test(path)) {
    if (/^https?:\/\/img[1239]\.doubanio\.com\//i.test(path)) {
      return '/api/media/image?' + new URLSearchParams({ source: 'douban', url: path });
    }
    return path;
  }
  return path.startsWith('/') && !path.startsWith('//') ? 'https://image.tmdb.org/t/p/w780' + path : '';
}

export function presentLiveMedia(item: MediaDetail): Media {
  const {title,subtitle}=presentTitle(item);
  const rating = item.ratings?.find(value => value.source === item.source) ?? item.ratings?.[0];
  return {
    id: item.mediaId,
    title,
    original: subtitle || item.originalTitle || item.titles?.native || '',
    year: item.year || 0,
    genre: item.genres?.join('、') || '',
    region: formatRegion(item.originCountries, item.region),
    kind: item.mediaType === 'anime' ? '动画' : item.mediaType === 'tv' ? '剧集' : '电影',
    poster: imageUrl(item.posterPath),
    backdrop: imageUrl(item.backdropPath),
    score: rating?.value || 0,
    duration: item.runtimeMinutes ? item.runtimeMinutes + ' 分钟' : '',
    summary: item.overview || '',
    cast: [...new Set(item.credits?.map(credit => credit.name) ?? [])],
    detail: {
      releaseDate: item.releaseDate,
      status: item.status,
      tagline: item.tagline,
      imdb: item.externalIds?.imdb,
      tmdbId: item.externalIds?.tmdb ?? (item.source === 'tmdb' ? item.sourceId : undefined),
      seasons: item.seasons,
      ratings: item.ratings,
      ratingsMessage: item.ratingsMessage,
      credits: item.credits?.map(credit => ({ ...credit, photo: imageUrl(credit.profilePath) })),
    },
  };
}

export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) { super(message); this.status = status; }
}

async function request<T>(path: string, {
  token, method = 'GET', body, signal, image = false, timeoutMs = 30_000,
}: { token?: string; method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'; body?: unknown; signal?: AbortSignal; image?: boolean; timeoutMs?: number } = {}) {
  const timeout = AbortSignal.timeout(timeoutMs);
  const response = await fetch(path, {
    method,
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
    cache: 'no-store',
    headers: {
      ...(token ? { Authorization: 'Bearer ' + token } : {}),
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (response.status === 204) return undefined as T;
  if (response.ok && image) {
    const blob = await response.blob();
    if (!blob.type.startsWith('image/')) throw new Error('服务没有返回图片。');
    return blob as T;
  }
  const data = await response.json().catch(() => null);
  if (!response.ok) throw new ApiError(response.status, data?.message || data?.error ||
    (response.status === 404 && data === null ? '当前后端未提供此接口，请检查 MediaHub 后端版本。' : '请求失败（' + response.status + '）'));
  if (data === null) throw new Error('MediaHub 服务返回了无效响应。');
  return data as T;
}

export function requestError(error: unknown, fallback = '无法连接 MediaHub 服务。') {
  if (error instanceof ApiError) return error.message;
  if (error instanceof DOMException && error.name === 'TimeoutError') return 'MediaHub 服务响应超时，请重试。';
  if (error instanceof TypeError) return fallback;
  return error instanceof Error ? error.message : fallback;
}

export function createLiveApi(token: string, onExpired: () => void) {
  async function call<T>(path: string, options: NonNullable<Parameters<typeof request<T>>[1]>) {
    try { return await request<T>(path, { ...options, token }); }
    catch (error) {
      if (!options.signal?.aborted && error instanceof ApiError && error.status === 401) onExpired();
      throw error;
    }
  }
  const get = <T>(path: string, signal: AbortSignal) => call<T>(path, { signal });
  const discover = (query: Record<string, string>, signal: AbortSignal) =>
    get<MediaPage<MediaSummary>>('/api/media/discover?' + new URLSearchParams(query), signal);
  return {
    image: (path: string, signal: AbortSignal) => call<Blob>(path, { signal, image: true }),
    embyDashboard: (signal: AbortSignal) => call<EmbyDashboardData>('/api/emby/dashboard', { signal, timeoutMs: 105_000 }),
    tvSubscriptions: (signal: AbortSignal) => get<TV[]>('/api/v1/subscriptions/tv', signal),
    searchReplacementResources: (query: string, signal: AbortSignal) => call<{ data: Resources; warning: string; complete: boolean }>('/api/v1/resources/search-complete', { method: 'POST', body: { query }, signal, timeoutMs: 90_000 }),
    tvFiles: (id: string, signal: AbortSignal) => get<TVFiles>('/api/v1/subscriptions/tv/' + encodeURIComponent(id) + '/files', signal),
    replaceTV: (id: string, body: { season: number; episode: number; resource: { title: string; url: string; password?: string }; download: DownloadRequest }) =>
      call<TVReplacement>('/api/v1/subscriptions/tv/' + encodeURIComponent(id) + '/replacements', { method: 'POST', body, timeoutMs: 95_000 }),
    retryTVReplacement: (id: string, job: string) => call<void>('/api/v1/subscriptions/tv/' + encodeURIComponent(id) + '/replacements/' + encodeURIComponent(job) + '/retry', { method: 'POST' }),
    saveTV: (body: TVDraft, id?: string) => call<TV>('/api/v1/subscriptions/tv' + (id ? '/' + encodeURIComponent(id) : ''),
      { method: id ? 'PUT' : 'POST', body }),
    refreshTV: (id: string) => call<TV>('/api/v1/subscriptions/tv/' + encodeURIComponent(id) + '/refresh', { method: 'POST', timeoutMs: 95_000 }),
    removeTV: (id: string) => call<void>('/api/v1/subscriptions/tv/' + encodeURIComponent(id), { method: 'DELETE' }),
    quarkDirectories: (parentId: string, signal: AbortSignal) =>
      get<{ items: Pick<DownloadFile, 'id' | 'name' | 'directory'>[] }>('/api/v1/quark/directories?' + new URLSearchParams({ parentId }), signal),
    quarkTransfer: (url: string, password: string, checkOnly: boolean, signal: AbortSignal, retryUnknown = false, repeat = false) =>
      call<{ state: 'submitting' | 'running' | 'completed' | 'unknown' | 'failed' | 'paused'; destination?: string }>('/api/v1/quark/transfers',
        { method: 'POST', body: { url, password, checkOnly, retryUnknown, repeat }, signal, timeoutMs: 45_000 }),
    createDownload: async (body: DownloadRequest) => {
      const { media, source } = body.reference;
      if (!body.directoryId && source === 'media_search' && media.title && !(media.provider && media.providerId && media.type)) {
        let match: MediaSummary | undefined;
        try {
          const result = await lookupResourceMedia({ discover }, media.title, AbortSignal.timeout(16_000));
          if (result.complete && result.items.length === 1) match = result.items[0];
        } catch (error) {
          if (error instanceof ApiError && error.status === 401) throw error;
          // Without a confirmed identity the library routes the task to 待识别.
        }
        body = { ...body, reference: { source, sourceId: match?.mediaId, media: match ? mediaContextFromRecord(match) : { title: media.title } } };
      }
      return call<{ task: DownloadTask; created: boolean }>('/api/v1/downloads', { method: 'POST', body });
    },
    changeDownload: (id: string, action: 'cancel' | 'retry' | 'resume') =>
      call<{ message?: string }>('/api/v1/downloads/' + encodeURIComponent(id) + '/' + action, { method: 'POST' }),
    deleteDownload: (id: string) => call<void>('/api/v1/downloads/' + encodeURIComponent(id), { method: 'DELETE' }),
    downloadDirectories: (parentId: string, signal: AbortSignal) =>
      get<{ items: DownloadFile[] }>('/api/v1/115/directories?' + new URLSearchParams({ parentId }), signal),
    shareFiles: (url: string, receiveCode: string, directoryId: string, signal: AbortSignal) =>
      call<{ items: DownloadFile[] }>('/api/v1/115/share/list', { method: 'POST', body: { url, receiveCode, directoryId }, signal }),
    downloadTasks: (signal: AbortSignal) => get<{ items: DownloadTask[] }>('/api/v1/downloads', signal),
    processingItems: (signal: AbortSignal) => get<{ items: OrganizeMediaItem[] }>('/api/v1/organize/items', signal),
    runProcessing: (mode: 'downloads' | 'organize' | OutputKind) => {
      const path = mode === 'downloads' || mode === 'organize' ? mode : 'processing/' + mode;
      // The STRM job uses the playback address saved in its configuration.
      return call<{ message: string }>('/api/v1/' + path + '/run', { method: 'POST' });
    },
    providers: (signal: AbortSignal) => get<MediaProvidersResponse>('/api/media/providers', signal),
    discover,
    detail: ({ source, sourceId, mediaType }: LiveMedia, signal: AbortSignal) =>
      get<MediaDetail>('/api/media/' + source + '/' + encodeURIComponent(sourceId) + '?' + new URLSearchParams({ mediaType }), signal),
    ranking: async (source: string, name: string, signal: AbortSignal) => {
      const result = await get<{ rankings: { available: boolean; supported: boolean; message?: string; result?: MediaPage<MediaSummary> }[] }>(
        '/api/media/rankings?' + new URLSearchParams({ source, name }), signal);
      const chart = result.rankings[0];
      if (!chart?.available || !chart.supported) throw new Error(chart?.message || '当前榜单不可用。');
      return chart.result;
    },
    platforms: async (mediaType: string, region: string, signal: AbortSignal) => {
      const result = await get<{ items: Platform[] }>('/api/media/rankings/platforms?' + new URLSearchParams({ mediaType, region }), signal);
      return result.items;
    },
    logs: async (filters: Record<string, string>, signal: AbortSignal) => {
      const result = await get<{ items: ServerLog[] }>('/api/logs?' + new URLSearchParams(filters), signal);
      return result.items ?? [];
    },
    musicStatus: (signal: AbortSignal) => get<{ scanning: boolean; error: string; completedAt: string }>('/api/v1/music/status', signal),
    scanMusic: (signal: AbortSignal) => call<{ count: number }>('/api/v1/music/scan', { method: 'POST', signal, timeoutMs: 600_000 }),
    musicCatalogue: (signal: AbortSignal) => get<{ songCount: number; albums: { id: string; name: string; artist: string; artistId: string; songCount: number; coverArt?: string }[]; artists: { id: string; name: string; albumCount: number }[] }>('/api/v1/music/catalogue', signal),
    musicSongs: (query: Record<string, string>, signal: AbortSignal) =>
      get<LibraryPage<MusicSong>>('/api/v1/music/songs?' + new URLSearchParams(query), signal),
    musicPlay: (id: string, signal: AbortSignal) =>
      call<{ url: string }>('/api/v1/music/songs/' + encodeURIComponent(id) + '/play', { method: 'POST', signal }),
    musicPlaylists: async (signal: AbortSignal) => (await get<{ playlists: { playlist: MusicPlaylist[] } }>('/api/v1/music/playlists', signal)).playlists.playlist,
    musicPlaylist: (id: string, signal: AbortSignal) => get<{ playlist: MusicPlaylist }>('/api/v1/music/playlists/' + encodeURIComponent(id), signal),
    saveMusicPlaylist: (body: { name: string; songIds: string[] } | { id: string; songIds: string[]; append: true }) =>
      call<{ playlist: MusicPlaylist }>('/api/v1/music/playlists', { method: 'POST', body }),
    comics: (query: Record<string, string>, signal: AbortSignal) =>
      get<LibraryPage<Comic>>(comicShelfPath + '?' + new URLSearchParams(query), signal),
    comicsStatus: (signal: AbortSignal) => get<ComicShelfStatus>(comicShelfPath + '/status', signal),
    comicMetadataStatus: (signal: AbortSignal) => get<ComicMetadataStatus>(comicShelfPath + '/metadata/status', signal),
    refreshComics: () => call<{ running: boolean }>(comicShelfPath + '/refresh', { method: 'POST' }),
    novels: (query: Record<string, string>, signal: AbortSignal) =>
      get<LibraryPage<LibraryItem>>(novelShelfPath + '?' + new URLSearchParams(query), signal),
    novelsStatus: (signal: AbortSignal) => get<ComicShelfStatus & { root?: string }>(novelShelfPath + '/status', signal),
    refreshNovels: () => call<{ running: boolean }>(novelShelfPath + '/refresh', { method: 'POST' }),
    novelBook: (id: string, signal: AbortSignal) =>
      get<{ count: number; chapters: { title: string }[] }>(novelShelfPath + '/' + encodeURIComponent(id) + '/book', signal),
    novelChapter: (id: string, index: number, signal: AbortSignal) =>
      get<{ title: string; paragraphs: string[] }>(novelShelfPath + '/' + encodeURIComponent(id) + '/chapters/' + index, signal),
    refreshComicMetadata: (mode: 'missing' | 'all') => call<{ running: boolean }>(comicShelfPath + '/metadata/refresh', { method: 'POST', body: { mode } }),
    deleteComic: (id: string) => call<{ deleted: boolean }>(localComicPath(id), { method: 'DELETE' }),
    comicBook: (id: string, signal: AbortSignal) => get<{ count: number }>(localComicPath(id) + '/book', signal),
    comicFavorites: (signal: AbortSignal) => get<{ items: ComicGallery[] }>(comicSourcePath + '/favorites', signal),
    comicGalleries: (query: Record<string, string>, signal: AbortSignal) => call<{ items: ComicGallery[]; next: string }>(comicSourcePath + '/search?' + new URLSearchParams(query), { signal, timeoutMs: 60_000 }),
    comicGallery: (gallery: ComicGallery, signal: AbortSignal) => call<ComicGallery>(comicGalleryPath(gallery) + '?' + new URLSearchParams({ site: gallery.site }), { signal, timeoutMs: 60_000 }),
    favoriteComic: (gallery: ComicGallery) => call<{ saved: boolean }>(comicGalleryPath(gallery) + '/favorite?' + new URLSearchParams({ site: gallery.site }), { method: 'POST', timeoutMs: 60_000 }),
    settings: (section: SettingsSection, signal: AbortSignal) => get<SettingsResponse>('/api/settings/' + section, signal),
    saveSettings: (section: SettingsSection, values: Record<string, SettingValue>) =>
      call<SettingsResponse>('/api/settings/' + section, { method: 'PUT', body: { values } }),
    revealSetting: (section: SettingsSection, key: string, signal: AbortSignal) =>
      call<{ value: string }>('/api/settings/' + section + '/secrets/reveal', { method: 'POST', body: { key }, signal }),
    libraryPath: (kind: 'comics' | 'novels', signal: AbortSignal) =>
      get<{ root: string; configured: boolean }>('/api/v1/reading/' + kind + '/status', signal),
    comicCredentials: (signal: AbortSignal) => get<ComicCredentials>('/api/v1/comics/ehentai/settings', signal),
    saveComicCredentials: (cookie: string) =>
      call<ComicCredentials>('/api/v1/comics/ehentai/settings', { method: 'PUT', body: { cookie } }),
    resourceMeta: (signal: AbortSignal) => get<{ data: ResourceSearchMeta }>('/api/v1/resources/meta', signal),
    checkResources: (links: Resource[], signal: AbortSignal) => call<{ results: ResourceHealth[] }>('/api/v1/resources/check', {
      method: 'POST', signal, body: { items: links.map(link => ({ disk_type: link.cloud, url: link.url, password: link.password })) },
    }),
    searchResources: (query: string, source: string, selection: ResourceSearchMeta['selection'], signal: AbortSignal) =>
      call<{ data: Resources }>('/api/v1/resources/search',
        { method: 'POST', body: { ...selection, query, source, mode: 'merge', refresh: false }, signal }),
    quarkOrganizeConfig: (signal: AbortSignal) => get<OrganizeConfig>('/api/v1/quark/organize/config', signal),
    saveQuarkOrganize: (body: Pick<OrganizeConfig,'sourceId'|'targetId'|'cron'>) => call<OrganizeConfig>('/api/v1/quark/organize/config', {method:'PUT', body}),
    quarkOrganizeStatus: (signal: AbortSignal) => get<{configured:boolean; state:string; scanned?:number; completed?:number; error?:string; issues?:string[]}>('/api/v1/quark/organize/status',signal),
    runQuarkOrganize: () => call<{message:string}>('/api/v1/quark/organize/run',{method:'POST'}),
    organizeConfig: (signal: AbortSignal) => get<OrganizeConfig>('/api/v1/organize/config', signal),
    saveOrganizeConfig: (body: Pick<OrganizeConfig, 'sourceId' | 'targetId' | 'cron'>) =>
      call<OrganizeConfig>('/api/v1/organize/config', { method: 'PUT', body }),
    outputConfig: (kind: OutputKind, signal: AbortSignal) => get<OutputJob>('/api/v1/processing/' + kind + '/config', signal),
    saveOutputConfig: (kind: OutputKind, body: OutputConfig) =>
      call<{ config: OutputConfig }>('/api/v1/processing/' + kind + '/config', { method: 'PUT', body }),
    // A rejected current password also returns 401 and leaves the session valid.
    updateAccount: (account: string, currentPassword: string) =>
      request<LiveUser>('/api/auth/account', { token, method: 'PATCH', body: { account, currentPassword } }),
    updatePassword: (newPassword: string, currentPassword: string) =>
      request<LiveSession>('/api/auth/password', { token, method: 'POST', body: { newPassword, currentPassword } }),
    apiKeys: async (signal: AbortSignal) => (await get<{ items: APIKeyInfo[] }>('/api/auth/api-keys', signal)).items,
    createKey: (name: string) => call<{ item: APIKeyInfo; key: string }>('/api/auth/api-keys', { method: 'POST', body: { name } }),
    revokeKey: (id: string) => call<void>('/api/auth/api-keys/' + encodeURIComponent(id), { method: 'DELETE' }),
    animeList: (signal: AbortSignal) => get<SavedAnimeSubscription[]>('/api/v1/subscriptions/anime', signal),
    animeCatalog: (source: Exclude<AnimeDraft['source'], 'other'>, query: string, season: string, refresh: boolean, signal: AbortSignal) => {
      const [year, quarter] = season.split(' ');
      const params = new URLSearchParams({
        query,
        refresh: String(refresh),
        ...(season ? source === 'mikan' ? { year, season: quarter } : { season } : {}),
      });
      return get<{ items: MikanItem[]; seasons: string[] }>('/api/v1/anime/sources/' + source + '/catalog?' + params, signal);
    },
    animeGroups: (source: Exclude<AnimeDraft['source'], 'other'>, id: string, signal: AbortSignal) =>
      get<MikanGroup[]>('/api/v1/anime/sources/' + source + '/' + encodeURIComponent(id) + '/groups', signal),
    animeResolve: (body: AnimeDraft, signal: AbortSignal) =>
      call<AnimeDraft>('/api/v1/subscriptions/anime/resolve', { signal, method: 'POST', body, timeoutMs: 35_000 }),
    animePreview: (body: AnimeDraft, signal: AbortSignal) =>
      call<AnimePreview>('/api/v1/subscriptions/anime/preview', { signal, method: 'POST', body, timeoutMs: 45_000 }),
    animeCreate: (body: AnimeDraft, signal: AbortSignal) =>
      call<SavedAnimeSubscription>('/api/v1/subscriptions/anime', { signal, method: 'POST', body, timeoutMs: 105_000 }),
    animeRefresh: (id: string, signal: AbortSignal) =>
      call<SavedAnimeSubscription>('/api/v1/subscriptions/anime/' + encodeURIComponent(id) + '/refresh', { signal, method: 'POST', timeoutMs: 105_000 }),
    animeEnable: (id: string, enabled: boolean, signal: AbortSignal) =>
      call<SavedAnimeSubscription>('/api/v1/subscriptions/anime/' + encodeURIComponent(id), { signal, method: 'PATCH', body: { enabled } }),
    animeRemove: (id: string) =>
      call<void>('/api/v1/subscriptions/anime/' + encodeURIComponent(id), { method: 'DELETE' }),
    animeDownloads: (id: string, signal: AbortSignal) =>
      get<{ rule: AnimeDownloadRule; items: AnimeDownloadCandidate[] }>('/api/v1/subscriptions/anime/' + encodeURIComponent(id) + '/downloads', signal),
    saveAnimeDownloads: (id: string, body: AnimeDownloadRule) =>
      call<AnimeDownloadRule>('/api/v1/subscriptions/anime/' + encodeURIComponent(id) + '/downloads', { method: 'PUT', body }),
    retryAnimeDownloads: (id: string) =>
      call<{ count: number }>('/api/v1/subscriptions/anime/' + encodeURIComponent(id) + '/downloads/retry', { method: 'POST' }),
  };
}

export type LiveApi = ReturnType<typeof createLiveApi>;
