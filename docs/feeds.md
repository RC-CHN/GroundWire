# 独立采集 Worker

`groundwire feeds` 定时读取操作方选定的公开源，`groundwire feeds-once` 只做一轮。两者共用服务镜像，不开 HTTP 监听。默认部署不启动 Worker。Worker 只用 Go HTTP 客户端读取公开资料，不依赖浏览器、付费 API 或模型。搜索服务与 Worker 使用同一个 PostgreSQL 数据库及 pgvector 扩展。

## 快速验证

已有数据库的环境先设置 `GW_DATABASE_URL`。启动时会在 `groundwire` schema 增加 `feed_state` 和 `pages.feed_until`，建议沿用现有数据库备份和变更流程。以下示例订阅 Go 官方博客，可自行更换。

```sh
make build
export GW_FEEDS_FILE="$PWD/deploy/k3s-feeds/feeds.json"
bin/groundwire feeds-once
bin/groundwire serve
```

另开终端搜索刚入库的标题。`sources` 里的 `local` 表示命中本地索引，`feed` 对应配置名。搜索仍会并行使用配置的外部搜索源。

```sh
curl -N http://127.0.0.1:8080/v1/search/stream \
  -H "Authorization: Bearer $GW_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"query":"Go","mode":"fast","limit":5}'
```

## 容器和 k3s

Compose 需先设置 `GW_API_KEY` 和 `GW_PG_PASSWORD`，使用 README 的随机值生成方式。Worker 通过只读挂载读取订阅文件。默认配置位于 [feeds.json](../deploy/k3s-feeds/feeds.json)。

```sh
docker compose -f compose.yaml -f compose.index.yaml -f compose.feeds.yaml up -d --build
docker compose -f compose.yaml -f compose.index.yaml -f compose.feeds.yaml logs -f feeds
```

k3s 使用 [独立 overlay](../deploy/k3s-feeds)。`make k3s-feeds` 渲染 API、Service、Worker 和带内容哈希的订阅 ConfigMap。`make k3s` 仍只渲染 API 和 Service。两个 Deployment 通过不同标签隔离，Worker 不接受 Service 流量。

1. 准备 `groundwire` 命名空间和可访问的 PostgreSQL/pgvector。调整 overlay 的 images 为节点可用的镜像。
2. API 的 `groundwire-env` Secret 需要 `GW_API_KEY`、`GW_DATABASE_URL`。Worker 的 `groundwire-worker-env` 只需要同一 `GW_DATABASE_URL`。可选 `GW_DOCUMENT_PROXY`、`GW_FEED_RETENTION` 和 `GW_EMBED_*`。需要按域名分配出口时以 `GW_DOCUMENT_ROUTES` 和 `GW_DOCUMENT_FALLBACK_PROXY` 替代全局代理。Worker 仅使用 Go HTTP，配置见[分域路由](search.md#正文分域路由)。避免把 API 密钥或浏览器密钥交给 Worker。
3. 编辑 `deploy/k3s-feeds/feeds.json`，核对 `make k3s-feeds` 输出。部署命令为 `kubectl apply -k deploy/k3s-feeds`。修改订阅文件后重新渲染和应用，ConfigMap 名称变化会触发 Worker 更新。

如果持久化向量，两端的 `GW_EMBED_URL`、`GW_EMBED_MODEL` 和 `GW_EMBED_REVISION` 应匹配。允许先采集关键词索引，再用 `groundwire reindex` 补齐向量。独立运行 Worker 时，服务端每小时做的过期清理不会启动，查询仍有有效期限制。

## 配置

文件为 JSON 数组，最多 100 个源、256 KiB。每个源的名称在同一数据库内唯一。下例使用占位域名。

```json
[
  {"name":"press","kind":"rss","url":"https://media.example.org/rss","origins":["https://news.example.org"]},
  {"name":"release","kind":"atom","url":"https://dev.example.org/feed.atom","interval":"15m","limit":5},
  {"name":"map","kind":"sitemap","url":"https://news.example.org/sitemap.xml","path_prefix":"/articles/"},
  {"name":"bulletins","kind":"list","url":"https://public.example.org/updates/","path_prefix":"/updates/","delay":"2s"}
]
```

| 字段 | 含义 | 默认值 |
|---|---|---|
| `name` | 1 到 64 个 ASCII 字母、数字、下划线或连字符 | 必填 |
| `kind` | RSS 2.0、Atom、普通或新闻 Sitemap、静态 HTML 列表，依次为 `rss`、`atom`、`sitemap`、`list` | 必填 |
| `url` | 公开 HTTP(S) 订阅入口，需匹配最终站点的协议和主机 | 必填 |
| `origins` | 额外允许的文章来源，最多 12 个，要求协议和主机完全匹配 | 仅同源 |
| `path_prefix` | 文章路径前缀。列表建议配置，减少导航噪声 | 不限 |
| `interval` | 最短轮询时间，至少 1 分钟 | 5m |
| `max_interval` | 无新增或上游失败时的退避上限，最长 7 天 | 1h 或更大的 interval |
| `refresh` | 仍在队列中的条目再检查间隔，至少 1 分钟，最多 30 天 | 24h |
| `delay` | 同一轮内每个条目前的间隔，250ms 到 30s | 1s |
| `limit` | 一轮最多尝试的文章及子索引数，1 到 32 | 8 |

## 增量、重启与边界

- 入口和子 Sitemap 使用 ETag 与 Last-Modified 条件请求。304 时保留队列并继续尝试未完成的条目。正文根据 URL、标题、时间、发布者、引用和内容指纹判断变化。重复页面只续保留期，不重复生成向量。已从普通源移除的条目随下一次完整清单退出队列。
- 单个清单读取上限 4 MiB。支持 `.gz` 和一层同源 Sitemap 索引，最多 64 个子表，每源队列总计最多 2048 项。静态列表沿用正文解析器的 160 条链接上限。超大地图应拆分成订阅源。子表合并使用有界队列，溢出可能丢弃旧条目。
- 每个源的租约有效 3 分钟，每轮工作上限 2 分钟。Worker 依次检查各源，到期时间是最早执行时间。崩溃后租约到期可接管，旧持有者不能覆盖新检查点。`feeds-once` 忽略源的下次计划时间，仍遵守租约、单条到期时间和预算。失败会留下重试记录，单次命令退出码非零。日志中 `failures` 以 `manifest`、`sitemap`、`article` 或 `checkpoint` 标识环节，后缀说明失败类别，如 `manifest_http_429`、`article_robots`。日志不包含请求地址或返回内容。
- 状态保存在 `groundwire.feed_state`，包含订阅条目的公开 URL 和标题。更换配置后下次轮询会重建相应队列。移除订阅不会自动删除该源检查点。请勿配置带隐私或访问凭据的链接。
- 已采集正文通过 `GW_FEED_RETENTION` 控制搜索保留期，默认 720h。`GW_CACHE_TTL` 默认 6h，控制是否可以直接复用旧正文。过期的缓存可能仍有本地检索摘要，重新提取失败时会保留该摘要。索引采用精确向量扫描，大规模部署需实测资源消耗。
- 仅配置公开可访问并允许采集的页面。遵循 robots 规则和正文网络限制。订阅入口、子表和每篇正文均限制同源重定向。内容与发布者信息由第三方提供，不能直接据此断言真实性。
