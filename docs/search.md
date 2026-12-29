# 搜索请求与证据

`POST /v1/search`、MCP `search` 及 `POST /v1/search/stream` 共用请求结构和最终排序。默认不需要外部模型或数据库。一个同时查询两个语种且指定时间的请求如下。

```json
{
  "query": "天文台 观测 数据",
  "language": "zh-CN",
  "search_languages": ["zh-CN", "en-US"],
  "translations": {"en-US": "observatory measurement data"},
  "timezone": "Asia/Shanghai",
  "freshness": "12h",
  "after": "2026-01-01",
  "before": "2027-01-01",
  "mode": "balanced",
  "limit": 5
}
```

## 如何选参数

- `language` 是阅读偏好。`search_languages` 可指定最多三个不同的 BCP 47 区域，省略时只搜索偏好区域。每个区域向已配置搜索源发出一组请求，会增加外部请求数，浏览器并发受 profile 数量限制。
- `translations` 由 Agent 提供。键要包含在实际搜索区域中，值最长 512 个字符。缺少译文时复用原句。服务不会自动翻译。原查询中的 `site:` 限制同样约束译文和最终 URL。若译文已指定站点，须与原站点限制一致。
- `freshness` 控制发布时间的软偏好，如 `90m`、`24h`、`7d`。范围为 1 分钟到 3650 天。越新越靠前，日期未知和较旧结果仍可返回。用于检索突发消息时，还可以设置明确的左闭右开时间区间。
- `after` 含起点，`before` 不含终点。可单独使用，格式为 `YYYY-MM-DD` 或 RFC3339。日期不明的结果无法通过硬时间窗口。`timezone` 使用 IANA 时区名，默认 UTC，用于日期和没有偏移量的发布时间。要查当地整个自然日，应把终点设为次日零时。
- 只在设置 `freshness` 时限制自动复用正文的年龄，取常规缓存有效期、`GW_FRESH_CACHE_TTL` 和偏好窗口中更小的值。不会把抓取时间填作新闻时间。局部时间如果没有时区仍可能推断不准，尤其是跨国转载。
- `fast` 不取正文或调用模型。`balanced` 和 `deep` 在多语种合并后共用一次正文和模型预算。原问题用于查询向量和重排，每条候选使用对应检索语句匹配原文。仅第一路本地查找还会用到查询向量，其他路使用关键词。

## SSE

使用 `curl -N` 或支持 POST 流式响应的客户端。鉴权、请求体上限和并发配额与普通搜索相同。反向代理需关闭响应缓冲。浏览器原生 `EventSource` 不支持该 POST 请求。

```sh
curl -N http://127.0.0.1:8080/v1/search/stream \
  -H "Authorization: Bearer $GW_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"query":"open data portal","mode":"balanced","limit":3}'
```

| 事件 | 处理方式 |
|---|---|
| `preview` | 收到可用候选后立即发送。每个区域最多一批本地和一批外网摘要，每批最多三条且不超过 limit。不同批次有可能重复。 |
| `final` | 完整 SearchResponse，替换所有预览。排序、正文与结果数量均可能变化。 |
| `error` | 流已开始后的终止错误。未收到 final 时不要把预览当成完整答复。 |

如果没有可用预览，可能直接收到 final。开始写入前的错误按普通 HTTP 状态和 JSON 错误返回。断连后取消下游工作。`elapsed_ms` 由服务端计时，外部首包还受代理和网络影响。

## 如何核查信源

`sources` 记录候选来自哪些检索器。`matched_languages` 记录发现该网址的检索区域，同一网址在多个区域出现不会累加投票。两者都不能证明有多个独立报道。`kind=snippet` 表示仅有摘要，`http` 和 `moltskin` 表示证据取自页面。

| 结果字段 | 解读 |
|---|---|
| `published`、`date_source` | 可识别的发布时间转为 RFC3339。`page` 表示页面提供，`index_or_feed` 表示索引或 RSS 提供，`snippet` 和 `text` 分别表示从摘要或正文头部推断。可能只有日期粒度。 |
| `modified`、`event_time`、`fetched_at` | 分别记录更新、结构化事件起始时间和抓取时间。前两项按源保留，不用于替代发布时刻。 |
| `publisher`、`citations` | 元数据中声明的发布者、显式引用或基于的链接，最多八个。引用链接未经真实性校验，不自动访问。 |
| `also_at` | 最多八个重复版本的地址。正文至少 100 字符且规范化全文相同才折叠，摘要和截断页还要求标题一致。 |
| `feed` | 可选的订阅源配置名。 |
| `fetch_status` | `robots` 表示规则拒绝，`robots_unavailable` 表示未能取得可用规则。两种情况都不取正文。`budget` 表示正文预算外的摘要补位。其他状态见 OpenAPI 的 documents。 |

相似的段落、共享引用或相同注册域名会影响展示顺序。近似文本用五字符片段重合率和可用时的向量相似度评估，只降低重复内容的优先级。`score` 仍为相关性分数，最终结果可能不按其严格递减。`GW_DIVERSITY=false` 可停用内容聚合和多样性排序。URL 仍然去重。

检索服务不能判断两篇报道是否独立采访，也不会判定说法真伪。突发新闻应对照原始声明和现场证据，检查是否为同一消息源的转载。

## 调度与出口

`GW_ADAPTIVE_SOURCES=true` 时在当前服务进程内按来源和语言维护滑动统计。每个来源的出口在启动时固定。样本包括成功、有效候选、响应耗时、独有 URL 和正文获取情况，不保存原始查询。至少五次样本后才调整权重。在有两个表现较好来源时，balanced 可延后较弱来源，每八次探索一次，deep 立即发起全部检索。重启后清空统计。多语言 balanced 检索中，一路出现足够相关的候选后，剩余外网请求最多再等三倍 `GW_SOURCE_GRACE`，同时受原始超时限制。这个等待上限不影响本地检索、正文获取或重排。需要等待每个区域完整检索时可选 deep。`timing.sources` 中的 `quality` 为历史综合值，`delay_ms` 是计划延迟，实际调用耗时另列。延后启动、上游拒绝和提前取消可通过 status 区分。

`GW_DOCUMENT_PROXY` 可选，只接受无凭据的 `http://host:port`。Go 在本地校验目标的公网地址，通过 HTTP CONNECT 连接该 IP，TLS 仍校验原域名。代理需允许按 IP 建立到目标端口的隧道。不兼容时保留直连配置。浏览器出口由 Moltskin profile 单独管理。HTTP 正文、订阅及 robots 使用同一 Go 出口。搜索引擎、模型服务和数据库继续使用各自配置。

参数和测量方法见[实测记录](benchmarks/stream-20261228/README.md)。

## 正文分域路由

默认直连。Go 正文对已通过公网检查的地址优先尝试 IPv4，双栈主机在直连等待 250 ms 后可同时尝试 IPv6，只用胜出的连接发送请求。HTTP CONNECT 代理优先使用 IPv4 字面地址，遇到代理 502 或 504 且有另一地址族时尝试另一族一次。TLS 仍校验目标域名。

在服务环境里可使用以下组合。代理地址为示例。启用的引擎、路由和本地模型均可独立配置。

```dotenv
GW_ENGINES=bing,baidu,startpage,yahoo
GW_BROWSER_ENGINES=baidu,startpage,yahoo
GW_BING_FORMAT=html
GW_ENGINE_PROXIES=baidu=direct,startpage=http://proxy.example.test:1087,yahoo=http://proxy.example.test:1087
GW_RENDER_POLICY=http-first
GW_DOCUMENT_FALLBACK_PROXY=http://proxy.example.test:1087
GW_DOCUMENT_ROUTES=cn=direct,example.org=auto,mirror.example.org=direct
```

- `GW_DOCUMENT_ROUTES` 支持最多 256 项，匹配完整主机和子域名，最长后缀优先。`direct` 固定直连，`proxy` 固定代理，`auto` 首次直连，后续使用近期成功的出口。未列出的站点默认直连。显式设置 `*=auto` 允许其他所有域名在需要时使用备用出口。IP 地址不走通配规则。中文界面、搜索语言和目标站点部署地区之间没有确定对应关系，国内的非 .cn 站点需要按域名指定。
- 分域规则需与 `GW_DOCUMENT_FALLBACK_PROXY` 一起设置，使用无凭据的 HTTP 代理。不能同时设置全局 `GW_DOCUMENT_PROXY` 或 `GW_BROWSER_PROXY`。搜索源与正文路由独立，Go 在每一跳、规则请求和订阅拉取时重新选择出口。Moltskin 只在打开标签页时选池，详情见[浏览器配置](browser.md#直连主池和备用池)。
- `auto` 仅在 GET 尚未取得响应且连接异常或首次等待到期时尝试另一个出口一次。首次等待最多 2500 ms 且不超过剩余时间的 60%，不足一秒不再切换。成功切换后记住该主机 5 分钟，恢复直连后清除。已收到站点 HTTP 状态、遇到 robots 禁止、地址检查或证书校验失败时均不通过换出口重试。允许备用出口意味着目标主机信息可能交给所配置的代理。
- `GW_RENDER_POLICY` 与上述网络策略独立。`browser-first` 保留原先的 Moltskin 优先策略。`http-first` 优先用 HTTP，正文不足 100 字时尝试浏览器。`adaptive` 首次尝试 Moltskin 最长 2 秒且不超过剩余时间的 40%。当浏览器尝试未能取得可用内容，同主机 HTTP 取得至少 160 字时，接下来 10 分钟先尝试 HTTP。浏览器池正忙时直接走 HTTP，若得到短页面可再尝试一次空闲浏览器。显式 `render=http` 和 `render=browser` 不自动切换渲染器。
- 检索的 `timing.documents` 及提取的 `fetch_trace` 提供 `route`、`switched`、`rules_ms` 和 `browser_ms`。分域模式下 route 表示最后选择的出口，switched 表示曾尝试切换，状态和正文来源请另看 status 和 via。未记录、缓存命中或数值为零时可能省略。主机记忆仅保存在当前进程中，各表最多 1024 项。

[对照测试与限制](benchmarks/routing-20261228/README.md)
