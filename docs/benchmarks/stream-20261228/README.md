# 2026-12-28 流式搜索和独立采集实测

同一台机器上顺序发出四个公开请求，每轮启动新的 GroundWire 和本地 Moltskin。每个请求最多五条，采用客户端从发出 HTTP 请求到读到完整 SSE 数据行的时间，不含服务启动。本次记录的是可用性、来源、时间和正文获取情况。四个问题无法衡量总体回答质量，也没有和 DS 做盲评。

## 最新一轮

| 用例 | 参数 | 首批 ms | 完成 ms | 返回条数 | 含正文 | 有发布日期 |
|---|---|---:|---:|---:|---:|---:|
| Go release notes 1.26 | balanced，en-US | 493 | 5078 | 5 | 3 | 2 |
| 开源 数据库 发布 | balanced，zh-CN 和 en-US，偏好 7 天 | 737 | 6301 | 3 | 2 | 0 |
| earthquake report | fast，en-US，偏好 48 小时 | 230 | 2222 | 5 | 0 | 4 |
| open source releases | balanced，en-US，发布时间自 2026-01-01 起 | 3515 | 7763 | 3 | 0 | 3 |

双语用例的英文译文为 `open source database release news`，时区为 `Asia/Shanghai`。最后一轮 3/4 次在 1.5 秒内收到预览，1/4 次在 5 秒内完成。只计算需要正文的三次 balanced 搜索，完成时间中位数为 6301 ms。其中两次返回了正文，严格时间窗口的查询仅返回带日期的摘要。fast 不读取正文。

## 各轮记录

每个格子给出首批和完成耗时，单位毫秒。按实际运行顺序排列。文件名 `final.jsonl` 指加入跨语种等待限制之前的版本。

| 轮次 | Go | 数据库 | 地震 | 限定日期 | 首批中位数 | 完成中位数 | 返回正文总条数 |
|---|---:|---:|---:|---:|---:|---:|---:|
| [正文代理，2500 ms](profile.jsonl) | 2311 → 5521 | 887 → 5205 | 239 → 1379 | 1114 → 4234 | 1000.5 | 4719.5 | 0 |
| [正文直连，4500 ms](direct.jsonl) | 2367 → 7580 | 672 → 9941 | 205 → 1774 | 623 → 6458 | 647.5 | 7019 | 5 |
| [直连，3200 ms，日期未知时延长等待并允许摘要补位](final.jsonl) | 475 → 4692 | 658 → 11517 | 253 → 2212 | 6355 → 9227 | 566.5 | 6959.5 | 6 |
| [直连，3200 ms，增加跨语种等待上限](shared.jsonl) | 493 → 5078 | 737 → 6301 | 230 → 2222 | 3515 → 7763 | 615 | 5689.5 | 5 |

- 最后两轮双语用例的候选检索时间分别为 8010、2851 ms。两轮最终都只留下中文检索分支的结果。前两轮最终有中英文两个分支。多语种并发不能保证每个分支都有合格结果。
- 最后一轮严格日期用例的七个正文请求中有五个超时，一次抓取失败，一次未能确认 robots 规则。保留规则校验和日期过滤，正文失败时可能只剩下摘要。`warnings` 中的来源不可用也可能由提前结束触发，应对照 `timing.sources[].status`。
- 各轮公网、正文预算和代码均有变化，不宜将时间差完全归因给任何单项改动。四轮分别保留了全部四个请求及警告。各轮结束时浏览器标签数量恢复初始值。每轮样本数不足以评估长时间运行的来源动态调度，调度、定期探索、并发和取消另有本地回归测试。

## 复测

先准备本机 Moltskin 包及可选模型配置。以下命令从 `.env` 只读取 `GW_EMBED_*` 和 `GW_RERANK_*`。实测启用了两项模型。`BENCH_HTTP_PROXY` 由操作方设为允许使用的 HTTP 代理地址，Bing 用直连 HTTP，百度用直连浏览器，Startpage 和 Yahoo 各用独立代理浏览器配置。Go 正文请求直连。服务测试进程将单个来源超时设为 8 秒。脚本会临时启动服务，并在结束后关闭。

```sh
make build
make browser-check
GW_BENCH_PROXY= GW_BENCH_DOCUMENT_PROXY= \
GW_BENCH_ENGINE_PROXIES="startpage=$BENCH_HTTP_PROXY,yahoo=$BENCH_HTTP_PROXY" \
python3 -B scripts/bench_browser.py --binary bin/groundwire --env-file .env \
  --sections stream --engines bing,baidu,startpage,yahoo --source-grace 700ms \
  --browser-engines baidu,startpage,yahoo --bing-format html \
  --fetch-grace 600ms --balanced-fetch 3200ms
```

不用代理时清空整个 `GW_BENCH_ENGINE_PROXIES`。首轮另设置了 `GW_BENCH_DOCUMENT_PROXY`，影响 Go 的 robots 和正文 HTTP 请求。用例由 [bench_browser.py](../../../scripts/bench_browser.py) 的 `stream_cases` 定义。日志不保存原始搜索结果、地址、查询、凭据或浏览器标识。

## 采集与本地查询

- 临时 PostgreSQL 17 + pgvector，使用[示例 Atom](../../../deploy/k3s-feeds/feeds.json)，每轮最多三篇。初测虽然有本地预览，最终列表被外部候选挤占。调整通用的多词标题精确匹配后，用已采文章标题做 fast 检索，7 ms 收到本地预览，467 ms 完成，最终包含两条本地结果。外部 Bing 同时运行，超时设为 500 ms。仅此一条标题测试，无法推断普通查询延迟。
- 无 API 密钥、无模型的独立只读容器测试中，首次运行第一轮成功、第二轮读取清单失败，当时的日志无法区分原因。增加分阶段错误计数后用新数据库复测，两个新 Worker 容器先后各写入三篇不同文章，数据库累计六篇，检查点版本从 1 增至 2，队列共十项。此前外部失败的具体原因仍未知。
- RSS、新闻和普通 Sitemap、子表、HTML 列表、304 续跑、失败恢复和内容去重使用本地夹具覆盖。没有对所有类型做公网长时间轮询，没有向生产数据库或 k3s 写入。

## 兼容性

同一测试镜像以只读容器运行 API，临时密钥鉴权，使用 Bing HTML、百度和直接网络出口。第一次运行 [smoke.py](../../../scripts/smoke.py) 在读取 Python 文档的 robots 规则时返回 502。重启临时容器后，同样的目标通过了就绪、搜索、正文、链接、MCP 工具发现和调用、同源抓取检查。两次搜索均得到两条 Bing 正文，同时有来源不可用和部分匹配警告。此项只检查接口和证据字段，未评估回答质量。
