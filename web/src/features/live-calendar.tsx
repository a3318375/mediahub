import { useEffect, useState } from 'react';
import { CalendarDays, RefreshCw, Trash2, Tv } from 'lucide-react';
import { Card } from '@/components/ui/card';
import { CatalogArtwork } from './catalog';
import { Button, ConfirmDeleteDialog, SearchField } from './controls';
import type { TV } from './lib/media-service';
import { imageUrl, requestError, type LiveApi } from './live-api';
import { beijingToday, dayKey, includes, type Media } from './model';
import { Calendar } from './schedule-calendar';
import { scheduleRequest } from './schedule-request';
import { NoResults, PageHeading } from './ui';

const beijingDate = new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' });

function seriesMedia(item: TV): Media {
  return { id: `tmdb:tv:${item.tmdbId}`, title: item.title, poster: imageUrl(item.poster),
    score: item.rating ?? 0, kind: '剧集', original: '', year: 0, genre: '', region: '', duration: '', summary: '', cast: [] };
}

export function LiveSeriesCalendar({ api, discover, notify, onOpen }: {
  api: LiveApi; discover: () => void; notify: (message: string) => void; onOpen: (item: Media) => void;
}) {
  const [items, setItems] = useState<TV[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);
  const [query, setQuery] = useState('');
  const [showCalendar, setShowCalendar] = useState(false);
  const [today] = useState(beijingToday);
  const [selected, setSelected] = useState(today);
  const [remove, setRemove] = useState<TV>();
  const [removeError, setRemoveError] = useState('');
  const [busy, setBusy] = useState('');

  useEffect(() => scheduleRequest(() => {
    const controller = new AbortController();
    setLoading(true); setError('');
    api.tvSubscriptions(controller.signal).then(result => {
      if (!controller.signal.aborted) setItems(result ?? []);
    }).catch(reason => {
      if (!controller.signal.aborted) setError(requestError(reason));
    }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }), [api, revision]);

  async function action(item: TV, removeItem = false) {
    if (busy || loading) return;
    setBusy(item.id); setError(''); setRemoveError('');
    try {
      if (removeItem) {
        await api.removeTV(item.id);
        setItems(current => current.filter(entry => entry.id !== item.id));
        setRemove(undefined);
        notify(`已从日历移除《${item.title}》。`);
      } else {
        const updated = await api.refreshTV(item.id);
        setItems(current => current.map(entry => entry.id === item.id ? updated : entry));
        notify(`已更新《${item.title}》的播出日期。`);
      }
    } catch (reason) {
      if (removeItem) setRemoveError(requestError(reason));
      else setError(requestError(reason));
    } finally { setBusy(''); }
  }

  const visible = items.filter(item => includes(item.title, query));
  const events = new Map<string, { item: TV; label: string }[]>();
  function addEvent(date: string, item: TV, label: string) {
    const day = events.get(date) ?? [];
    day.push({ item, label });
    events.set(date, day);
  }
  for (const item of visible) {
    if (item.recordedAt) addEvent(beijingDate.format(new Date(item.recordedAt)), item, '首次转存');
    for (const ep of item.episodes ?? []) {
      if (ep.airDate) addEvent(ep.airDate, item, `S${ep.season || item.season || 1}E${ep.number} 播出`);
    }
  }

  return <section className="stack series-library">
    <PageHeading title="追剧日历" description="转存已识别的电视剧后自动记入日历。打开剧集可搜索新资源。" action={<div className="row">
      <Button variant="secondary" aria-pressed={showCalendar} onClick={() => setShowCalendar(value => !value)}><CalendarDays size={16} />{showCalendar ? '收起日历' : '查看日历'}</Button>
      <Button variant="secondary" disabled={loading || Boolean(busy)} onClick={() => setRevision(value => value + 1)}><RefreshCw size={16} />刷新列表</Button>
      <Button onClick={discover}>影视探索</Button>
    </div>} />
    {error && <p role="alert">{error}</p>}
    <SearchField id="series-search" aria-label="搜索追剧" value={query} onValueChange={setQuery} placeholder="搜索片名" />
    {showCalendar && <section className="panel series-calendar">
      <Calendar value={selected} locale="zh-CN" weekStartsOn={1} todayDate={today} showToday onChange={setSelected}
        dayDetails={date => {
          const day = events.get(dayKey(date));
          if (!day?.length) return;
          return { label: day.map(event => event.item.title + ' ' + event.label).join('、'),
            content: day.map(event => <span key={event.item.id + event.label} className="schedule-event"><strong>{event.item.title}</strong><small>{event.label}</small></span>) };
        }} />
      {events.get(dayKey(selected))?.map(event => <Button key={event.item.id + event.label} variant="ghost" onClick={() => onOpen(seriesMedia(event.item))}>{event.item.title} · {event.label}</Button>)}
    </section>}
    {loading ? <p role="status">正在读取追剧记录…</p> : visible.length ? <ul aria-label="追剧记录" className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,21rem),1fr))] gap-4">
      {visible.map(item => <li key={item.id}><Card className="grid h-full grid-cols-[auto_minmax(0,1fr)] gap-3 p-3 shadow-none">
        <div className="grid aspect-[2/3] w-24 place-items-center overflow-hidden rounded-md bg-muted text-muted-foreground">
          <CatalogArtwork src={imageUrl(item.poster)} api={api} lazy className="size-full object-cover" fallback={<Tv />} />
        </div>
        <div className="flex min-w-0 flex-col gap-2">
          <h2><button className="text-left font-semibold hover:underline" onClick={() => onOpen(seriesMedia(item))}>{item.title}</button></h2>
          {item.season > 0 && <small>第 {item.season} 季</small>}
          {item.recordedAt && <small className="muted">首次转存 {beijingDate.format(new Date(item.recordedAt))}</small>}
          <div className="row mt-auto">
            <Button size="sm" variant="secondary" disabled={!!busy} onClick={() => void action(item)}>更新播出日期</Button>
            <Button size="icon-sm" variant="ghost" disabled={!!busy} id={'remove-' + item.id} aria-label={'移除' + item.title} onClick={() => { setRemoveError(''); setRemove(item); }}><Trash2 size={15} /></Button>
          </div>
        </div>
      </Card></li>)}
    </ul> : !error && <NoResults title={items.length ? '没有符合条件的追剧记录' : '还没有追剧记录'} description={items.length ? '试试其他片名。' : '在盘搜中转存一部电视剧后，就能在这里找到它。'} />}
    {remove && <ConfirmDeleteDialog title="移除追剧记录？" label="移除记录" busy={!!busy} error={removeError}
      description={`将《${remove.title}》从追剧日历移除。`}
      finalFocus={() => document.getElementById('remove-' + remove.id) ?? document.getElementById('series-search')}
      onCancel={() => setRemove(undefined)} onConfirm={() => void action(remove, true)} />}
  </section>;
}
