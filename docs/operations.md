# 运行手册

## 从本机开始

先按 [README](../README.md) 创建权限为 `0600` 的 `.env`。服务只在启动时读取配置。修改后用相同的 Compose 文件组合重新执行 `up -d`。使用现代 Docker Compose v2，需要支持可选 `env_file`。二进制直接运行时，将相应变量导出到进程环境。

```sh
docker compose -f compose.yaml -f compose.index.yaml up -d --build
export GW_API_KEY="$(sed -n 's/^GW_API_KEY=//p' .env)"
export GW_BASE_URL=http://127.0.0.1:8080
make smoke
docker compose -f compose.yaml -f compose.index.yaml logs --tail=30 groundwire
```

已构建好镜像可使用 `--no-build`。`GW_PORT` 只调整主机映射，修改后同步更新 `GW_BASE_URL`。停止时使用相同的文件组合执行 `down`，默认保留数据卷。单机无需索引时省略 `-f compose.index.yaml`，并移除环境里的 `GW_DATABASE_URL`。

构建网络需要代理时，可让 Docker 使用本机已配置的代理环境变量。通过 `GOPROXY` 调整 Go 模块镜像顺序。

```sh
docker build --build-arg https_proxy --build-arg http_proxy --build-arg no_proxy \
  --build-arg GOPROXY=https://proxy.golang.org,https://goproxy.cn,direct \
  -t groundwire:0.1.0-dev .
```

运行时抓取正文的 Go 客户端直接出网，忽略系统 HTTP 代理。请在部署网络中允许 DNS、HTTP 和 HTTPS 出站。

## 服务配置

复制所需变量自 [.env.example](../.env.example)。保持凭据在本机配置或集群 Secret 中。Compose 的 `config` 输出包含展开后的敏感值，检查语法使用 `config -q`。

| 变量 | 用法 |
|---|---|
| `GW_LISTEN`、`GW_API_KEY` | 二进制默认监听 `127.0.0.1:8080`。监听非回环地址时必须配置密钥。容器内监听 `0.0.0.0:8080`。 |
| `GW_ENGINES` | 逗号分隔的名称与权重，如 `bing:1,so360:1,sogou:1,duckduckgo:0.8`。移除名称即可关闭该来源。 |
| `GW_BING_FORMAT` | Bing 的 Go 适配器可选 `rss`（默认）或 `html`。直连 HTML 允许一次跳到 `https://cn.bing.com/search`。Moltskin 始终读取网页。需要直接使用 HTTP 网页时，在 `GW_BROWSER_ENGINES` 的显式列表中去掉 `bing`。 |
| `GW_USER_AGENT` | 面向公开站点的标识，建议包含运维联系方式。 |
| `GW_LANGUAGE` | 全局语言偏好，默认 `zh-CN`。填写单个 BCP 47 标签，如 `en-US` 或 `ja-JP`。 |
| `GW_TIMEOUT`、`GW_SOURCE_TIMEOUT`、`GW_FETCH_TIMEOUT`、`GW_MODEL_TIMEOUT` | 请求、每个来源、正文抓取、每轮模型的限时，默认 `28s`、`4s`、`8s`、`4s`。增加请求限时时同步检查容器停止宽限期和网关超时。 |
| `GW_SOURCE_GRACE` | `balanced` 模式下，来源已有至少三条候选且其中一条有足够词面匹配的摘要时，默认再等其他来源 `1200ms`。设置为不小于每源限时即可等满来源预算。 |
| `GW_QUERY_REFINEMENT` | 默认 `true`，允许对弱相关的普通多关键词查询做一次有预算的补查。 |
| `GW_BALANCED_FETCH_TIMEOUT` | `balanced` 正文阶段默认最多 `4500ms`，仍受 `GW_FETCH_TIMEOUT` 约束。`deep` 使用完整抓取预算。 |
| `GW_FETCH_GRACE` | `balanced` 在相关正文足够时给其他页面的等待时间，默认 `850ms`。设为 `0` 关闭提前结束，不影响正文超时和片段向量并行。 |
| `GW_MAX_REQUESTS`、`GW_FETCH_CONCURRENCY` | 进程同时处理的业务请求数和抓取任务数，默认 12 和 6。 |
| `GW_ADAPTIVE_SOURCES`、`GW_DIVERSITY` | 默认 true，分别控制自适应调度与内容多样性。详见[检索参数](search.md)。 |
| `GW_DOCUMENT_PROXY` | 可选的 Go 正文、订阅和 robots 专用 HTTP CONNECT 出口，默认直连。 |
| `GW_FRESH_CACHE_TTL` | 指定 freshness 时缓存年龄上限，默认 60s。 |
| `GW_FEEDS_FILE`、`GW_FEED_RETENTION` | [Worker](feeds.md) 的 JSON 文件与采集内容保留期，默认 720h。 |
| `GW_CACHE_ENTRIES`、`GW_CACHE_TTL` | 内存缓存默认 128 页。内存及持久页面默认有效期 6 小时。 |
| `GW_DATABASE_URL` | 可选的专用 PostgreSQL 连接串。使用内置数据库时由 Compose 根据 `GW_PG_PASSWORD` 构造。 |

### 语种

全局偏好会用于搜索和正文 HTTP 请求的 `Accept-Language`。搜索时还会设置 Bing 的界面语言与地区、支持的 DuckDuckGo 地区参数，并在候选接近同分时优先考虑偏好的文字系统。单次 `search` 可传入 `language` 覆盖搜索源和候选排序偏好。正文缓存仍按 URL 共享，HTTP 正文沿用全局设置，浏览器沿用各自 profile 的语言。语言参数不会翻译查询或正文。

### 搜索范围和耗时

`balanced` 默认至少等两段来自不同候选的相关正文，若只要一条结果则需要一段。每段至少 80 字符，词项覆盖率不低于 25%，其中至少一段达到 40%。筛选使用每页词面匹配最好的片段，重复片段按规整空白后的内容去重。搜索摘要、验证页和超出 `site:` 范围的跳转不计入。

达到条件后，仍给未完成任务 `GW_FETCH_GRACE` 的时间。如果需要取消任务，最早在正文阶段开始后两倍等待时间执行，默认 1.7 秒。所有页面先完成时立即继续。证据不足时沿用原超时。关闭提前结束或将等待时间设置为正文预算一半以上时，只使用超时。慢页面可能仅返回已有的摘要。若更看重正文覆盖，使用 `deep`，它按完整抓取预算等待。

`timing.documents[]` 按抓取前排名列出结果和相对正文阶段开始的耗时，包含排队时间。`http` 和 `moltskin` 表示采用了正文，`snippet` 表示已获取的页面不如原摘要。`canceled` 与 `timeout` 分别表示主动取消和达到限时。可结合 `fetch_cut_short` 区分是否因已有可用正文而结束等待。片段向量计算可能与正文抓取重叠，`embed_overlap_ms` 同时包含在 `fetch_ms` 和 `passage_embed_ms` 中。

- 独立的 `site:example.org` 限制候选和引用的正文所在域名，包含子域名。指定多个站点时取并集。网页本身仍可能跳转到站外，站外正文不会替换原站摘要。这是结果过滤规则，不能用于网络隔离。
- 所有来源先接收原查询。Bing 使用 `mkt` 指定地区，Google 使用 `hl` 和 `gl`。如果普通查询有至少 5 个词项，融合后至少有 3 条候选，但任一标题及摘要的词项覆盖率都不到 30%，可在原来源时限内用引号突出一个标识符或较长词组，并保留最多四个其他词。只向一个已成功返回至少三条的来源补查，最长 3.5 秒。操作符查询和 `fast` 不做补查。覆盖率仍低时有 `low_term_overlap` 警告。
- `timing.sources` 按配置顺序给出每个外部来源首次请求的耗时、候选数和状态，成功且有结果时给出 `via`。计数在站点过滤和跨源去重之前。`canceled` 可能来自提前结束等待，不能直接认定为站点封禁。`refine_ms` 单独记录补查耗时，包含在 `discovery_ms` 内。
- 站点操作符和独立的 `OR` 不参与模型输入。引号内词组在抓取前获得排序加分。配置 rerank 后，候选超过抓取预算时先对有限数量的标题和摘要预排序，最长等待 1.1 秒且不超过模型限时。模型失败会给出 `pre_rank_unavailable`，继续使用多源融合和关键词排序。正文和摘要仍会参与最终排序。
- 浏览器优先的自动模式在所有 profile 忙时直接使用普通 HTTP。搜索结果页和显式 `render=browser` 仍等待浏览器。遇到站点拒绝或验证页不进行重放。
- `timing` 中 `discovery_ms` 包含查询向量计算和本地召回，`query_embed_ms` 为其中的向量耗时。`pre_rank_ms`、`fetch_ms`、`passage_embed_ms` 和 `rerank_ms` 分别记录预排序、正文阶段、片段向量与最后一轮排序。`candidates` 和 `fetched` 为去重后的候选数和参与排序的正文数。端到端耗时以 `elapsed_ms` 为准。

### 搜索代理

按源设置 `GW_ENGINE_PROXIES` 可以同时控制 Go HTTP 和本地 Moltskin 浏览器检索。规则优先级高于旧的全局设置。默认无代理。以下值是示例，使用前请替换代理域名。

```dotenv
GW_ENGINES=bing,baidu,startpage,yahoo
GW_ENGINE_PROXIES=startpage=http://proxy.example.test:1087,yahoo=http://proxy.example.test:1087
GW_BROWSER_ENGINES=auto
GW_SOURCE_TIMEOUT=8s
GW_SOURCE_GRACE=2400ms
```

每个来源只能出现一次，必须已启用，取值为 `direct` 或无认证的 `http(s)://host:port`。显式路由的浏览器来源各自占用一个独立 profile，正文、模型和数据库不使用这些 profile。失败不会换出口重试。使用[浏览器包](browser.md)时由启动器分配并验证。使用外部 Moltskin 或 k3s 时须预先按同一网络设置启动专用 profile，并配置例如 `GW_MOLTSKIN_ENGINE_PROFILES=startpage=pf_a,yahoo=pf_b`。ID 不能与默认池或其他来源复用。Go 会拒绝缺失或冲突的映射，外部 profile 的实际出口由管理员保证。代理负责解析对应的固定检索域名。专用代理 profile 拒绝正文请求和其他检索入口，浏览器子资源及后续导航仍依赖部署侧网络隔离。

旧版配置继续适用于没有单独指定路由的 Go HTTP 检索。可按搜索源分配 HTTP 或 HTTPS 代理。例如，保留 360 和搜狗直连，Bing 和 DuckDuckGo 使用同一个代理。

```dotenv
GW_SEARCH_PROXY=http://your-proxy:1086
GW_PROXY_ENGINES=bing,duckduckgo
```

仅设置 `GW_SEARCH_PROXY` 时所有启用的搜索源使用代理。`GW_PROXY_ENGINES` 必须是已启用来源的子集。代理连接失败时该来源报告不可用，不会改为直连重试。代理的出口地区可能改变语言和排名。

代理只处理 Go 客户端访问这些搜索源的固定 HTTPS 入口。Go 读取网页正文、robots、模型、数据库和 Moltskin 控制请求均不使用此代理。浏览器的网络出口由外部 profile 决定。使用[本地浏览器启动器](browser.md)时可以设置 `GW_BROWSER_PROXY` 为临时 profile 绑定代理。某个来源必须走代理时，请同步配置浏览器的出口，或从浏览器搜索源中移除它。关闭 Go 搜索代理时同时移除 `GW_SEARCH_PROXY` 和 `GW_PROXY_ENGINES`，再重启服务。

### 模型与索引

Embedding 与 rerank 可单独启用。各自填写完整的 POST 地址、服务实际暴露的模型名和可选的 Bearer 密钥。示例中的服务名需替换为容器网络能访问的地址。

```dotenv
GW_EMBED_URL=http://embedding:8000/v1/embeddings
GW_EMBED_MODEL=your-embedding-alias
GW_EMBED_REVISION=weights-v1
GW_RERANK_URL=http://rerank:8000/v1/rerank
GW_RERANK_MODEL=your-reranker-alias
```

- `GW_EMBED_KEY` 与 `GW_RERANK_KEY` 分别用于两个模型。向量接口接受 `model` 和 `input` 文本数组，返回 `data[].index` 和 `data[].embedding`。重排接口接受 `model`、`query` 和 `documents`，返回 `results[].index` 和 `results[].relevance_score`。
- 使用外部数据库时建议启用 TLS。需要 pgvector 及初始化 `groundwire` schema 和表的权限。首次启动会尝试创建 `vector` 扩展，也可由管理员预先创建。服务启动依赖所配置的数据库，运行时数据库不可用会使就绪检查失败。
- 同时启用数据库和 embedding 时必须设置 `GW_EMBED_REVISION`。更换同名模型的权重、预处理或输出维度时更新版本，避免不同向量空间混用。仅更换 rerank 无需重算向量。
- 先让所有实例切换到相同版本，再运行一次重建。每次最多处理 8 页，仅更新仍在有效期内且向量缺失或版本不符的记录。重建失败可重复运行。该命令只处理 GroundWire 自己的表。

```sh
docker compose -f compose.yaml -f compose.index.yaml up -d --no-build
docker compose -f compose.yaml -f compose.index.yaml run --rm --no-deps groundwire reindex
```

### Moltskin

浏览器可选，需单独部署和启动专用 profile。使用 `GW_MOLTSKIN_URL` 设置服务根地址，`GW_MOLTSKIN_PROFILES` 填写逗号分隔的 profile ID，按需设置 `GW_MOLTSKIN_KEY`。每个 profile 在一个服务进程中同时处理一个标签页。多副本请分配独立的 profile 池。

下面的配置适用于已启动两个独立 profile 的实例。将服务地址、ID 和访问密钥替换为实际值。

```dotenv
GW_MOLTSKIN_URL=http://moltskin:8765
GW_MOLTSKIN_PROFILES=pf_example1,pf_example2
GW_BROWSER_ENGINES=auto
GW_RENDER_POLICY=browser-first
GW_SOURCE_TIMEOUT=8s
GW_FETCH_TIMEOUT=12s
```

搜索结果页和网页正文分开控制。

- `GW_BROWSER_ENGINES=auto` 对已启用的 `bing`、`so360`、`baidu`、`google`、`brave`、`yahoo`、`startpage`、`privacywall`、`naver`、`abcnyheter`、`searchmysite` 和 `reloado` 优先使用 Moltskin。默认 `GW_ENGINES` 列表保持不变。`sogou` 和 `duckduckgo` 默认使用 HTTP。也可配置启用来源中的逗号分隔子集，或用 `none` 只渲染正文。搜索页使用 Moltskin 的 `/pages/evaluate` 权限，在隔离上下文执行[固定脚本](../internal/web/results.js)。[注册表](../internal/web/results.json)提供固定页面、查询参数和 CSS 选择器。部分来源仍在试验，支持解析不保证站点当时能返回可引用链接。
- 仅对 Google 网页搜索的 `/goto` 中转，最多处理前五个不同链接，并发上限 3，共享 2.3 秒预算。通过该源 Go 客户端的传输层读取一跳 Location 或立即刷新地址，不携带浏览器 Cookie，不跟随重定向。不能取得合法目标的链接被丢弃。请为该源显式配置匹配的出口，避免全局浏览器代理与 Go 的出口不同。
- 结果中的 `bing:moltskin` 和 `so360:moltskin` 分别代表对应浏览器来源。浏览器控制服务不可用时，在剩余预算内尝试 HTTP。遇到验证页或空页面时该来源失败。一个 profile 会串行处理浏览器任务，建议至少准备两个以并发获取搜索结果。即使是 `fast` 模式也可能需要浏览器读取搜索结果页。
- Bing 允许跳到中国站 `https://cn.bing.com/search`，其他域名和异常路径继续拒绝。浏览器搜索页没有可用结果时会触发该搜索源的冷却，部分查询可能快速返回 503。可用 `python3 -B scripts/bench_browser.py --sections landing` 观察一次公开测试查询的页面状态和链接计数。
- 浏览器优先的自动模式遇到无链接、有标题且正文不足 32 字符的页面，会尝试普通 HTTP 提取。显式 `render=browser` 保留强制浏览器行为。搜索阶段如果原网页只有导航文字，而搜索摘要包含相关信息，结果会保留 `kind=snippet`，不标为已取得原文。
- 正文读取会检查 robots 规则。`render=auto` 命中缓存时直接返回。缓存未命中且 `GW_RENDER_POLICY=browser-first` 时，优先开新标签页读取快照，预留部分时间给 HTTP 回退。`http-first` 先取 HTML，正文少于 100 个字符时可以尝试浏览器。`render=browser` 和 `render=http` 可强制指定单次读取方式。`crawl` 始终使用 HTTP。
- GroundWire 通过 `/api/v1/profiles/{id}/pages` 新建独立标签页，读取完成后尝试关闭。已识别的拒绝页、验证页不进入索引。用 `GW_SMOKE_BROWSER=1 GW_SMOKE_BROWSER_SEARCH=1 make smoke` 验证正文和搜索两条浏览器路径。需要至少一个浏览器候选进入前三名。

**浏览器需要独立的网络隔离。** 外部浏览器自行解析 DNS、加载子资源并跟随跳转，Go 的拨号检查不覆盖这些请求。请使用无登录态、无密钥的专用环境，限制访问内网、集群控制面和云元数据地址，仅允许受信服务访问浏览器控制接口。未完成隔离时保持该功能关闭。

## k3s

[清单](../deploy/k3s) 提供一个非 root Deployment 和 ClusterIP Service。默认单副本，数据库、模型服务和浏览器各自独立。先把镜像导入目标节点，或推送到自己的镜像仓库并修改 `deploy/k3s/kustomization.yaml` 的 `images`。每次发布使用一个新标签。

```yaml
images:
  - name: groundwire
    newName: registry.example.org/groundwire
    newTag: 0.1.0-dev
```

准备独立的 `.env.k3s`，至少包含 `GW_API_KEY`。可用下面的命令生成仅含新密钥的初始文件。按需追加集群内可达的模型和数据库地址。集群清单不会解析 Compose 专用的 `GW_PG_PASSWORD` 和 `GW_PORT`。

```sh
if [ ! -e .env.k3s ]; then
  (umask 077; printf 'GW_API_KEY=%s\n' "$(openssl rand -hex 32)" > .env.k3s)
fi
make k3s
kubectl config current-context
kubectl create namespace groundwire --dry-run=client -o yaml | kubectl apply -f -
kubectl -n groundwire create secret generic groundwire-env \
  --from-env-file=.env.k3s --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -k deploy/k3s
kubectl -n groundwire rollout status deployment/groundwire
kubectl -n groundwire port-forward service/groundwire 8080:8080
```

集群内部使用 `http://groundwire.groundwire.svc:8080/mcp`。请按信任范围限制访问，跨网络使用 TLS。更新 Secret 后执行 `kubectl -n groundwire rollout restart deployment/groundwire`。如需重建向量，待新版本完成滚动更新后执行 `kubectl -n groundwire exec deployment/groundwire -- /groundwire reindex`。

## 定位问题

- `/healthz` 检查进程，`/readyz` 额外检查已配置的数据库。两者均不调用模型或公开搜索源。
- `401` 检查 Bearer 密钥。`403` 检查 robots 规则或客户端是否发送了 `Origin`。本服务面向后端 Agent，不接受带浏览器 Origin 的业务请求。
- `429` 按 `Retry-After` 退避。`503` 检查搜索源和本地召回，或检查数据库就绪状态。正文读取失败先用 `render=http` 验证静态页面。
- `warnings` 会标注不可用来源、`partial_extraction`、`embedding_unavailable`、`rerank_unavailable` 或 `partial_index`。检查网络和接口协议后再调整超时。用同一查询比较 `fast` 和 `balanced` 可区分候选获取与正文处理的耗时。
