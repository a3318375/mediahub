# 影视与资源

以下路径均使用 API Key。参数、请求字段区分大小写。响应除特别说明外为直接对象。

## 探索与详情

- `GET /api/v1/media/providers` → `{providers:[...]}`：先读取可用来源、媒体类型和筛选能力。
- `GET /api/v1/media/discover?source=tmdb&mediaType=tv&page=1&pageSize=20&query=作品名` → `{items,hasMore,page,pageSize,total,...}`。按 hasMore 翻页并去重。搜索时不要随意附加筛选；只使用来源支持的 genre、region、year、month、season、status、sort、locale。未知参数会报错。
- `GET /api/v1/media/{source}/{sourceId}?mediaType=movie|tv|anime` → 详情。使用卡片真实来源和 ID，读取年份、简介、季集等确认作品。
- `GET /api/v1/media/rankings?source=tmdb&name=movie_day` → `{rankings:[...]}`；检查 supported、available 和 result。
- `GET /api/v1/media/rankings/platforms?mediaType=tv&region=US` → `{items}`。

浏览器入口：`/#/discover`、`/#/rankings`。

## PanSou

- `GET /api/v1/resources/meta` → `{data:{plugins,channels,cloudTypes,defaults,selection,...}}`。仅在需要了解可用搜索来源时调用，无需给手动优先来源做自动补全。
- `POST /api/v1/resources/search`：

```json
{"query":"作品名","source":"all","cloudTypes":["115"],"mode":"results","refresh":false}
```

返回 `{data:{total,items,linksByCloud}}`；items 包含 title、channel 和 links，links 包含 url、cloud、password、source 等。
可选 `plugins:["xiaokupan"]`、`channels:["channel_name"]`。省略沿用系统选择，显式空数组会关闭该类来源。不要把 `plugin:`、`tg:` 前缀放进这些搜索选择器。
异步来源未完成时可隔 1–3 秒重复相同搜索，保持 refresh=false，最多三次，按链接和来源去重。不要每次强制刷新。

用户要求手动更新电视剧时，从电影和电视剧两个 TMDB 搜索结果核对片名、原名和年份。如有多个同名作品，请用户选择。确认资源后使用普通转存流程，传递作品身份。两种网盘共用如下 reference 结构。

```json
{"source":"media_search","sourceId":"tmdb:tv:123","media":{"type":"tv","provider":"tmdb","providerId":"123","title":"作品名"}}
```

115 转存和磁力下载用 `POST /api/v1/downloads`。夸克分享用 `POST /api/v1/quark/transfers`，请求包含 `url`、`password` 和 `reference`。成功后同一 TMDB 剧集在追剧日历中登记一次。再次明确转存同一夸克分享时传 `repeat: true`。整理阶段会补入缺集，同一季集的新版本就位后再淘汰旧版。

## 追剧日历

- `GET /api/v1/subscriptions/tv` 读取日历记录。按 `tmdbId` 确认作品，新记录的 `recordedAt` 是首次成功转存的时间。旧版记录也可在这里找到。
- `POST /api/v1/subscriptions/tv/{id}/refresh` 手动读取 TMDB 播出日期。用户要找新集时，按上面的盘搜和转存流程处理。
- 浏览器入口为 `/discover/calendar`。
