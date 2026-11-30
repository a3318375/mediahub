# MediaHub 网盘整理、STRM 与业务记录评审

评审基线为 `fe1ada2`。下表记录源码的触发条件和影响。没有在 NAS 上执行转存、移动文件或生成 STRM。

## 本次工作区修改

下载器优先使用已配置的 115 默认下载目录，留空时沿用整理规则的来源目录。直接搜索在发起转存时查询作品和分类；再次手动转存可形成新的下载记录。旧的 `mediahub-*` 目录由整理器按普通网盘目录扫描。

整理和 STRM 各自遍历配置的网盘目录。新版本替换同一部电影或同一季集后，整理日志保存双方文件名、网盘 ID 和大小。退订保留原下载及其事件。下面 28 项是原版本的评审快照，源码链接固定到当时的提交。前端归档、漫画刷新拆分等独立建议仍列在评审中。

## 各功能的输入

| 功能 | 输入与职责 |
| --- | --- |
| 下载器 | 把用户选中的资源放进配置的网盘下载目录，记录此次下载结果。 |
| 整理器 | 遍历网盘下载目录的全部内容，无论文件由谁放入。对支持的媒体先读刮削缓存，未命中再向 TMDB 等已配置渠道识别，按整理规则移入整理后目录。 |
| STRM | 独立扫描网盘整理后目录，为其中符合条件的视频按相对路径生成本地播放文件。手动放进该目录的视频也在范围内。 |

下载记录和订阅用于查询历史、管理下载和追更。清除历史、换源或退订都不应改变网盘扫描范围。整理和 STRM 各有自己的手动或定时入口。上一版评审建议用整理成功事件驱动 STRM，我撤回这条建议。

实际偏离集中在第 2、3、6、9、11 项。第 4 项是追剧功能内部的限制，需单独判断。

## 优先处理的业务限制

| 编号 | 触发条件和用户看到的结果 | 建议改动与保留的行为 |
| --- | --- | --- |
| 1 | **删除动漫订阅会删除历史。** 只被该订阅引用的下载任务会被直接删除，SQL 不区分已完成和未完成。独占任务的事件也随之级联删除。共用任务留下。 [取消订阅事务](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/anime.go#L34) | 退订只停止未来抓取和自动提交。保留已发生的下载、作品名和产物记录。尚未提交的自动任务可单独标记取消。 |
| 2 | **默认整理的输入来自下载记录和手动绑定。** 未开启 `AllowExisting` 且规则未指定绑定时，候选取自已完成下载的产物和文件绑定。直接放入网盘的文件可能从未入选。删掉某个文件唯一的下载任务后，已有测试明确要求它从候选中消失。另有递归扫描实现。 [入口](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/service.go#L77) · [候选查询](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize_pending.go#L13) · [删除测试](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/download_delete_test.go#L41) · [目录扫描](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/planner.go#L183) | 每轮从配置的网盘下载目录发现文件。历史仅供查询；一次下载记录是否存在，不影响文件能否被发现和识别。 |
| 3 | **未完成任务的目标如果是两部剧的共同上级，两部剧都可能被挡住。** 整理在预览和执行时都检查文件的祖先目录是否出现在未完成下载的目标中。目标若只指向 A 的专属子目录，这个判断不会挡住同级 B。 [预览](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/service.go#L114) · [执行](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/service.go#L440) | 去掉按下载任务拦整个目录的判断。移动前按网盘现状核对本文件和目标，遇到变化或同名冲突只影响相关文件。 |
| 4 | **一条失败的单集替换记录会锁住该集和订阅。** 同一集只要存在非 completed 的替换就不能新建；失败只提供重试原任务；退订也要求所有替换 completed。旧链接失效时，换一条分享和退订都可能走不通。 [创建](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/tv/replacement_service.go#L124) · [重试](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/tv/replacement_service.go#L260) · [退订](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/tv.go#L183) | 换源时允许为同一集选新资源。退订时停止后续追更。若此前替换已挪动旧文件，单独保留恢复所需的信息；一次已失败的操作不应锁住订阅。 [移动旧文件](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/tv/replacement_service.go#L422) |
| 5 | **同一资源的旧记录仍会拦截另外两个入口。** 普通手动分享重转已经修好。手动磁力仍按账号和资源永久复用，同目录可返回多年前的完成任务，换目录可返回 409。单集替换还要求下载必须是新建，并使用自己的临时目录，之前同一分享、同一文件选择也可能挡住它。 [本地入队分支](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/download.go#L52) · [替换的创建要求](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/tv/replacement_service.go#L247) | 统一手动操作的语义，每次有意重做都可记录为新尝试。保留自动订阅幂等，以及 115 **确实仍有**同一磁力任务时的远端核验。远端冲突和本地历史应给出不同提示。 [远端核验](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/download/service.go#L326) |
| 6 | **整理识别优先使用任务或绑定信息，历史冲突可以先于识别报错。** 无手动绑定和已有整理映射时，同一文件 ID 匹配到两条下载记录即可报错。整理识别入口接收这些信息，不足时按文件名查 TMDB；这里没有先读已刮削作品结果的独立步骤。 [查找顺序](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize.go#L260) · [识别入口](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/organize_metadata.go#L14) | 对扫描到的媒体先查可匹配的刮削缓存，未命中才查 TMDB 等元数据源。识别结果供下次复用。下载记录的数量和订阅状态不参与这一判断。 |
| 7 | **手动绑定一个文件会让同账号所有整理规则版本加一。** 运行中的计划检测到规则版本不同就暂停。一部剧改错集数，有机会使另一部电影也要重新预览。单改定时表达式同样会增加规则版本。 [绑定更新](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize.go#L251) · [规则保存](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize.go#L116) · [计划暂停](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/service.go#L332) | 将变更影响缩小到相关文件和实际改变目标路径的规则。保留移动前的文件身份、大小、位置和目标冲突检查。 |
| 8 | **保存全局整理设置会顺带停用其他规则。** 每次保存简单规则，后端都会枚举其他已启用的非简单规则并逐个停用。通过仍然开放的规则 API 配置的规则也在范围内。 [保存后的循环](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/organize.go#L121) · [规则 API](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/organize.go#L138) | 普通保存只修改当前配置。如果产品只保留简单模式，旧规则的切换应有明确入口和一次性的迁移语义。 |
| 9 | **可播放的视频会因为季集映射失败而没有 STRM。** 生成器先调用整理命名使用的 `FileMedia`，多集文件或无法推断集号时直接跳过。实际播放地址由文件 ID 和签名组成，生成路径沿用现有目录和文件名。 [季集要求](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/naming.go#L75) · [生成路径](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/generate.go#L117) | 文件可读、身份正确、本地路径安全时先生成 STRM；季集不确定单独标记为待刮削。 |
| 10 | **日志中心查不到流程的尾段。** STRM 和刮削以「媒体处理」写业务日志，追剧以「追剧」写日志，查询即使选“全部”也只接受订阅、刷新、下载、转存、整理五种来源。媒体输出的失败汇总也按 INFO 写入。 [输出写入](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/media_output.go#L19) · [追剧写入](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/tv.go#L114) · [日志查询](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/store.go#L305) | 全部来源默认全部可见，显式筛选时再过滤；按执行结果记录级别。这样一部作品能从转存一直查到 STRM 成功或失败。 |

## 可以减少操作或等待的环节

| 编号 | 发现 | 建议 |
| --- | --- | --- |
| 11 | **STRM 已扫描网盘，但历史查询仍能否决生成。** 生成器递归列出整理后目录。对每个视频再调用整理绑定查询，查询失败或旧记录的大小、哈希与网盘不同就跳过。 [遍历](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/generate.go#L58) · [历史校验](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/generate.go#L92) | 以当前网盘视频、相对路径和播放配置生成 STRM。保留本地同名文件的写入保护。整理与 STRM 继续独立运行。 |
| 12 | **空闲整理仍会遍历并清理来源目录。** 增量执行发现没有候选时仍连接 115 清理空目录。递归模式下范围包括来源下符合条件的空目录，未限定为本轮任务创建的目录；清理失败也可能让已经成功的整理显示有问题。 [空闲路径](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/service.go#L85) · [删除范围](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/cleanup.go#L72) | 默认仅处理本次移动后留下的空目录。收拾整个来源目录可作为单独维护动作，并单独报告结果。 |
| 13 | **大库生成每次从头扫描，过限又要求缩小目录。** 单轮超过 10,000 个条目就中止，遍历目录和普通文件都计数。生成器没有保存续扫位置，重复执行无法保证越过同一边界。 [扫描计数](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/generate.go#L64) | 保留每批工作量上限，按网盘目录分批续扫，让手动放入的文件也能被发现。相同思路适用于大分享，不应简单取消网盘批量限制。 |
| 14 | **生成任务的“已排队”同时存在于数据库和内存队列。** 启动时原先 queued 和 running 一律变 interrupted，提示手动重跑；还未开始的请求也会失去排队位置。 [排队](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/service.go#L50) · [启动恢复](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/service.go#L71) | 已持久化的 queued 请求在重启后继续；运行中断则按已生成文件核对进度。无需让用户记住重启前点过什么。 |
| 15 | **片名识别的“有下一页”直接变成待识别。** 手动搜索转存只查电影和电视剧各第一页，任一结果未完整或总数封顶，即使本页只有一个精确命中也不会采用。整理另有一套按文件名猜类型、再判断精确命中的规则。 [转存识别](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/lib/resource-media.ts#L16) · [采用条件](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-api.ts#L166) · [整理识别](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/organize_metadata.go#L19) | 统一作品身份和歧义判断。保留明确 TMDB ID 优先、点击转存才查缓存及 TMDB 的时机；需要时用年份或有界续页确认，确有歧义再进待识别。 |
| 16 | **一次资源搜索最多会发五次搜索请求。** 同时启用 TG 与插件时，前端预热完整来源、先取首批，再等 2、3、3 秒最多补查三次。这个计数是浏览器到 MediaHub 的请求数，上游实际次数受缓存影响。 [搜索计划](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/lib/resource-search.ts#L161) · [执行循环](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-resource-search.tsx#L67) | 保留快来源先展示、慢来源后补。让后端提供明确的完成状态，前端按状态取增量，到齐即停。 |
| 17 | **115 配置卡住了只读的动漫订阅更新。** 自动日更先检查 115 是否就绪，才会拉 RSS 和刷新元数据。即使只想知道更新了哪集，也会受网盘凭据影响。手动刷新是另一条路径。 [日更入口](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/animesync/updater.go#L191) · [抓取与保存](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/animesync/updater.go#L121) | RSS、元数据和候选照常更新，把 115 条件放在真正要提交下载的阶段。 |
| 18 | **基础设置展示的“默认下载目录”与一键转存使用的设置不同。** 表单可以保存 `115.downloadDirectory`，但自动转存实际从简单整理规则读取 `SourceID`；保存有效的简单规则又需要配置整理目标。用户只想先转存，可能填完默认目录仍被要求配置整理。 [表单](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/lib/settings-schema.ts#L13) · [实际取值](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize.go#L36) · [规则校验](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/organize/model.go#L95) | 用一个明确的网盘收件目录作为转存入口。整理目标仅在启用整理时必填。迁移时沿用现有真正生效的目录，避免把本地路径错当 115 文件夹 ID。 |
| 19 | **部分设置只有保存路径，没有执行者。** 正式设置页展示全局最少做种数、画质偏好、来源优先级，以及任务完成/失败通知。本仓生产搜索、订阅与任务执行路径中未找到消费这些键的代码。独立 Telegram 测试脚本能发测试消息，不等于运行中的任务会发通知。 [字段](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/lib/settings-schema.ts#L35) · [正式页面](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-settings.tsx#L62) · [测试脚本](https://github.com/a3318375/mediahub/blob/fe1ada2/api/scripts/tgtest/main.go#L24) | 隐藏未接线开关或接到唯一执行点；已经在工作的 PanSou 来源选择和订阅自身的匹配规则继续使用。 |
| 20 | **打开基础设置会把互不相关的读取绑在一起。** 同一 `Promise.all` 包含 115、TMDB、Emby、漫画/小说路径等来源。任一失败，首次加载就不会提交其他成功的表单数据。 [数据源](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-settings.tsx#L39) · [合并逻辑](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-settings.tsx#L114) | 各区块独立显示、独立报错。书库暂时不可用时仍能设置转存。 |
| 21 | **播放地址同时有显式设置和登录推断。** 后端在创建或恢复会话时可能按请求来源改写 STRM 的持久化地址，两套现行前端又专门发送字符串 `null` 避开它。来自其他客户端的合法来源仍可触发。已有 STRM 的内容变了时，写入函数会保留旧文件。 [后端](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/router.go#L368) · [前端](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/lib/auth-api.ts#L95) · [写入策略](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/mediaoutput/files.go#L63) | 显式保存的播放地址优先，首次配置可推荐当前地址。地址变更时，仅对确认由系统生成且用户未编辑的 STRM 提供更新。 |
| 22 | **“查历史”实际上只查最近一批。** 下载 API 最多返回 200 笔，下载页在浏览器内过滤这批；整理计划列表上限 100。作品概览另有最近 10 条、14 天内最多 100 条及活动项的保留规则。数据可能仍在库中，搜索却显示没有。 [下载](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/download.go#L224) · [前端过滤](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-processing.tsx#L66) · [计划](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize.go#L174) · [概览保留](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/processing.go#L51) | “最近”继续用短列表；按片名、文件或任务 ID 查历史时让后端查询并分页，两个入口标明范围。 |
| 23 | **漫画刷新兼任索引、导入和清理。** 刷新会扫描、清理缺失书目、导入下载目录中的 CBZ，再扫一遍；成功导入后删除源压缩包。界面有说明，但只是想刷新书架也必须接受整套动作。 [刷新](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/httpapi/reading.go#L124) · [删除源包](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/reading/import.go#L235) | 分开“刷新书架”和“导入下载”。自动导入及成功后清理源包可沿用用户明确选择的策略。 |

## 可以直接收口的实现

| 编号 | 冗余证据 | 收口方式 |
| --- | --- | --- |
| 24 | **shadcn 源码中仍有一整套旧业务页。** 从 `main.tsx` 和仓内前端测试追踪静态导入、动态字面量导入及类型导入，`web/src` 有 31 个 TS/TSX 文件未到达，共 9,363 行。其中 20 个是旧搜索、下载、整理、设置等业务页面或配套组件，按文件共 8,752 行。现行路由走 `features/live-*`。这是源码维护量，并非浏览器下载量。 [路由](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/App.tsx#L62) · [旧搜索页](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/components/resource-search-page.tsx) · [旧整理页](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/components/organize-page.tsx) | 优先归档或删除这 20 个候选。其余 11 个包含通用 UI、工具和样例数据，不能仅凭没有导入就一并删除。 |
| 25 | **两个现役前端重复实现同一业务策略。** 单是作品标签、资源结果合并等就有 8 对同名 TS 文件逐字相同，一侧合计 252 行。片名匹配和提交逻辑还有改动需要同步的近似副本。与此同时 Docker 构建实际打包 Arc；直接删 Arc 会影响发版。 [shadcn 转存](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-api.ts#L166) · [Arc 转存](https://github.com/a3318375/mediahub/blob/fe1ada2/uiarc/src/live-api.ts#L189) · [镜像入口](https://github.com/a3318375/mediahub/blob/fe1ada2/Dockerfile#L2) | 先决定生产入口切换时间。在两端并存期间，只共享业务规则、契约和测试，卡片、表单等视觉组件各自维护。 |
| 26 | **处理概览为展示反复重算全历史，还成了服务启动前置条件。** 常规模式下启动先同步统计，失败直接退出；之后定时或收到变更再遍历订阅、下载、计划和输出，每笔下载另读引用。结果写进一张裁剪过的表，部分字段同时存为列和 JSON。 [启动](https://github.com/a3318375/mediahub/blob/fe1ada2/api/cmd/server/main.go#L67) · [数据读取](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/organize_overview.go#L54) · [写入与裁剪](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/processing.go#L83) | 先让统计失败只影响概览。保留概览价值，按变更作品更新或按需查询；避免无变更也重写。全量重建只用于修复或结构升级。 |
| 27 | **下载阶段事件已有专表，却没有生产读取入口。** `download_events` 在入队和状态变化时插入，详情展示的是当前任务，业务日志另写一套。全仓没有查这张表显示时间线的生产查询。入队还要在同一事务内另写摘要并裁剪公共日志，摘要写入失败会使本次入队回滚。 [事件写入](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/download.go#L285) · [业务摘要](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/store/business_logs.go#L18) · [详情](https://github.com/a3318375/mediahub/blob/fe1ada2/web/src/features/live-processing.tsx#L118) | 这份现成数据恰好能满足“看清楚经过了哪些阶段”。优先让详情读取它。任务和阶段事件保持原子提交，面向展示的摘要和保留策略可独立处理。 |
| 28 | **同一份 PanSou 的本地与发布构建采用不同的准备步骤。** 固定子模块本身没有 `service/subscription_search.go`；Docker 和 PowerShell 会补完整订阅搜索，Linux 的准备脚本只检查前两类补丁。适配层通过运行时接口断言探测能力，因此可能编译成功，到追剧搜索或替换搜索才报不支持。 [Linux](https://github.com/a3318375/mediahub/blob/fe1ada2/api/scripts/prepare-pansou.sh#L9) · [PowerShell](https://github.com/a3318375/mediahub/blob/fe1ada2/api/scripts/prepare-pansou.ps1#L21) · [Docker](https://github.com/a3318375/mediahub/blob/fe1ada2/Dockerfile#L13) · [能力检查](https://github.com/a3318375/mediahub/blob/fe1ada2/api/internal/pansoubridge/tv.go#L36) | 让所有入口消费同一固定版本和补丁清单，并在构建时验证所需能力。保留 PanSou 插件本身的站点适配。 |

## 修复后的验收场景

以下是目标行为，尚未在 NAS 执行验收。

1. 一部剧由 MediaHub 转存，另一部由用户直接放入同一网盘下载目录。两部都出现在整理预览。移除前者的下载历史，两部的预览结果仍相同。
2. A 剧的下载任务指向两部剧的共同父目录。B 剧文件已经完整可读，应能独立整理。若 B 的目标已有同一部电影或同一季集，新文件就位后淘汰旧版，并记录双方文件名和网盘 ID。
3. 对已缓存的作品，元数据服务离线时仍能识别。缓存未命中时再查配置的渠道，并复用确认后的结果。
4. 把视频直接放入整理后目录，从未下载、订阅或执行整理。单独运行 STRM 后，应在对应相对路径生成可播放的文件。清除下载历史或无法判断季集，都不应改变这个结果。
5. 单集替换使用的资源失效后，用户能另选资源，也能退订。若网盘文件曾被移动，核对原文件去向和恢复信息。这条用例只验证追剧操作。

优先修正网盘整理与 STRM 的输入，再处理追剧换源和退订。统计、前端清理与构建问题可各自验收。
