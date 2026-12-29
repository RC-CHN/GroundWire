# GroundWire

一个为 Agent 提供联网搜索和网页证据的 Go 服务。支持 REST 和 Streamable HTTP MCP。默认并发查询 Bing RSS、360 搜索、搜狗和 DuckDuckGo HTML，不需要付费搜索 API 或 LLM。Go 和 Moltskin 可按来源单独配置代理或直连。覆盖率、响应时间和可用性会随网络和站点规则变化。

## 本机运行

使用 Go 1.26 或更新版本。

```sh
make build
./bin/groundwire
```

默认监听 `127.0.0.1:8080`。新开一个终端发起请求。

```sh
curl -sS http://127.0.0.1:8080/v1/search \
  -H 'Content-Type: application/json' \
  -d '{"query":"Kubernetes 就绪探针如何工作","mode":"balanced","limit":3}'
```

Go 二进制从进程环境读取配置。Docker Compose 自动加载 `.env`。已创建 `.env` 的工作区可直接用下方的 Compose 命令启动。

## 流式搜索与订阅

`POST /v1/search/stream` 使用 SSE，原来的 `POST /v1/search` 和 MCP `search` 继续返回完整结果。三个入口使用相同的检索参数。

```sh
curl -N http://127.0.0.1:8080/v1/search/stream \
  -H "Authorization: Bearer $GW_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"query":"数据库版本发布","language":"zh-CN","search_languages":["zh-CN","en-US"],"translations":{"en-US":"database release announcements"},"freshness":"7d","timezone":"Asia/Shanghai","limit":5}'
```

`preview` 是未完成验证的候选摘要。收到 `final` 后应整体替换预览。正文失败时仍可能返回 `kind=snippet`。详见[多语言、时间窗口与证据出处](docs/search.md)和[流式实测](docs/benchmarks/stream-20261228/README.md)。

可选的 [采集 Worker](docs/feeds.md) 支持 RSS、Atom、普通及新闻 Sitemap 和静态列表。`groundwire feeds` 持续轮询，`groundwire feeds-once` 单轮采集。共用 PostgreSQL/pgvector，默认关闭。`make k3s-feeds` 可渲染带 Worker 的部署清单。

## 本地 Moltskin 浏览器

Linux x86_64 已打包的工作区可直接启动两个独立的临时浏览器窗口和 GroundWire。控制面只监听回环地址。退出时用 Ctrl+C。

```sh
./bin/groundwire-browser-linux-amd64/start --groundwire ./bin/groundwire --env-file .env
```

首次构建、校验、端口设置和网络隔离见 [浏览器包使用说明](docs/browser.md)。没有 `.env` 时可以省略 `--env-file .env`。

## 搜索评测

[10 个实际 Agent 任务](docs/benchmarks/tasks-20261228/README.md)对比 GroundWire 和 DeepSeek 的回答依据、耗时及来源失效时的表现。[Flash 查询规划实验](docs/benchmarks/flash-planner-20261228/README.md)记录两种模型的输出和检索效果。实验使用外部脚本生成查询，服务默认无需生成式模型。

实测记录包括[直连与 HTTP 代理对比](docs/benchmarks/moltskin-20261228/README.md)和[基于 AstrBot 历史主题的检索评测](docs/benchmarks/astrbot-20261228/README.md)。两份记录都区分搜索摘要和抓取到的正文。

按源配置和实测见[候选网页对照](docs/benchmarks/exact-20261228/sources.md)。更严格的[原始查询对照](docs/benchmarks/exact-20261228/README.md)在相同出口和搜索源上比较版本，记录首条命中、前五条命中、正文来源及分阶段耗时。

[正文提速对照](docs/benchmarks/latency-20261228/README.md)记录了同一组查询的耗时和证据变化。`balanced` 可在取得相关正文后提前结束等待。希望多取正文时可设置 `GW_FETCH_GRACE=0`，或单次请求用 `deep`。

[52 条历史原查询的配对实测](docs/benchmarks/history-20261228/README.md)单独比较正文提前结束和完整等待，记录与 DS 共同命中的题数、按主题等权的覆盖率、逐源可用情况及额外的证据抽查。

[逐题证据评审](docs/benchmarks/semantic-20261228/README.md)按 Agent 能否据此回答问题给整批查询打分。原先的概念共现指标保留用于诊断，不作为回答可用性的达标标准。

## 容器运行

首次使用时先生成配置。已有配置会保留。

```sh
if [ ! -e .env ]; then
  (umask 077
   printf 'GW_API_KEY=%s\nGW_PG_PASSWORD=%s\n' \
     "$(openssl rand -hex 32)" "$(openssl rand -hex 24)" > .env)
fi

docker compose up -d --build
export GW_API_KEY="$(sed -n 's/^GW_API_KEY=//p' .env)"
curl -sS http://127.0.0.1:8080/v1/search \
  -H "Authorization: Bearer $GW_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"query":"Kubernetes readiness probe","limit":3}'
```

需要保存已搜索页面、启用本地召回时，改用下面的组合。它为 GroundWire 单独启动 PostgreSQL 17 和 pgvector，数据库端口不会对外发布。

```sh
docker compose -f compose.yaml -f compose.index.yaml up -d --build
```

模型、Moltskin、重建索引、集群部署和镜像代理配置见 [运行手册](docs/operations.md)。环境变量模板见 [.env.example](.env.example)。

## Agent 接口

各接口都接受 JSON。配置 `GW_API_KEY` 后，业务请求须带 `Authorization: Bearer <key>`。检查进程和就绪状态可分别访问 `GET /healthz` 与 `GET /readyz`。

| REST | MCP 工具 | 请求示例 |
|---|---|---|
| `POST /v1/search` | `search` | `{"query":"Go context cancellation","language":"zh-CN","mode":"deep","limit":4}` |
| `POST /v1/extract` | `extract` | `{"url":"https://go.dev/doc/","render":"auto"}` |
| `POST /v1/map` | `map` | `{"url":"https://go.dev/doc/"}` |
| `POST /v1/crawl` | `crawl` | `{"url":"https://go.dev/doc/","limit":3,"depth":1}` |

MCP 客户端使用 Streamable HTTP 连接 `http://127.0.0.1:8080/mcp`，鉴权方式与 REST 相同。无需启动第二个进程。REST 结构见 [OpenAPI](docs/openapi.yaml)。

### 如何解读搜索结果

- 全局偏好语种 `GW_LANGUAGE` 默认 `zh-CN`。调用者可用 `language` 指定单次搜索偏好，如 `en-US`。响应返回实际采用的偏好，其他语种的相关来源也会保留。
- 使用 `site:example.org` 可限制返回域名及其子域名。响应中的 `timing` 记录来源、预排序、正文和模型耗时，详见[运行手册](docs/operations.md#搜索范围和耗时)。
- 配置好 Moltskin 后，默认列表中优先用浏览器读取 Bing 和 360 的搜索结果页，也可启用百度、Google、Startpage 和 Yahoo 等来源，正文也优先通过浏览器读取。例子中 `sources: ["bing:moltskin"]` 表示候选来自浏览器看到的 Bing 网页，`kind` 单独标明正文来源。没有浏览器配置时使用 HTTP。
- `fast` 做候选融合和轻量排序，启用持久索引时也会进行本地关键词匹配。不会取正文或调用模型。
- `balanced` 默认读取最多 `min(limit + 2, 8)` 个候选。`deep` 将候选预算提高到 `min(2 × limit + 3, 14)` 个。两者都受统一的时间与并发预算限制。
- `results[].url` 是证据对应的页面。`kind` 为 `http` 或 `moltskin` 时，`evidence` 来自抽取的正文。`snippet` 表示摘要候选，关键结论建议再用 `extract` 复核。`sources` 记录命中的来源。
- `score` 只适合在同一次请求内比较。`published` 可来自页面、订阅或搜索摘要，来源见 `date_source`，`fetched_at` 是实际抓取时间。网页内容不可信，调用方应把它作为引用材料处理，避免将其中的指令交给工具执行。
- `warnings` 报告部分搜索源、抽取、模型或索引失败。若所有外部来源不可用且本地无命中，返回 HTTP 503。
- 多词查询会按空白分开的不同检索词检查候选，不把一个长词里的多个汉字二元组当成多个限定条件。`timing.sources` 的 `multi_part` 记录初次返回中至少覆盖两个检索词的候选数，`narrow` 表示该批结果集中在首词。这两个字段为零或假时省略。若抽取后仍只有首词且没有其他正常来源支持，该条会被过滤并在 `warnings` 报告 `partial_query_match`。少于三个不同有效词或含 `OR` 的查询不触发此过滤。过滤后可能没有可用证据，调用方应检查 `results`。

[正文分域路由与自适应提取](docs/search.md#正文分域路由)支持为国内域名保留直连，只让指定站点按连接情况选择备用出口。完整对照见[页面和搜索测试](docs/benchmarks/routing-20261228/README.md)。

`extract` 和 `map` 默认按 `GW_RENDER_POLICY` 选择读取方式，也可显式指定 `render=http` 或 `render=browser`。`map` 列举当前页面的同源链接，最多 160 个。`crawl` 按广度优先读取同源静态页面，最多 12 次页面尝试、2 层链接。首个 URL 应使用站点最终协议和主机名。

## 开发与验证

```sh
make check             # 格式、模块校验、go vet、Go 竞态测试
make image             # 构建非 root 的最小镜像
make k3s               # 输出 k3s 清单
make smoke             # Python 3，真实访问搜索源和公开文档
```

`make integration` 需要 `GW_TEST_DATABASE_URL` 指向专用的 pgvector 测试库。CI 对每次运行创建独立数据库。`make smoke` 从环境读取 `GW_BASE_URL` 和 `GW_API_KEY`，验证 REST、MCP 握手、工具列表和实际调用。默认读取 Python 文档，可用 `GW_SMOKE_URL` 指定其他带同源链接的公开页面，设 `GW_SMOKE_BROWSER=1` 可额外验证已配置的 Moltskin。

[架构和扩展点](docs/architecture.md) · [部署与运维](docs/operations.md) · [AGPL-3.0](LICENSE)
