# 2026-12-28 分域路由及正文提取对照

同一天、同一台机器、同一本地 Moltskin 1.0.20 和 Chromium 159。旧版为本轮开始前的工作区二进制。目标是提高 Agent 拿到可用正文的比例，保留独立的国内直连浏览器配置。所有代理地址只在本机传入。

## 18 个固定页面

沿用[上轮样本](../moltskin-egress-20261228/README.md)，文档、社区、新闻和动态示例等共 18 页。每轮从全新的服务进程和浏览器池开始，按清单逆序每批 6 页调用 `/v1/extract`，单页 6 秒，2 个通用 profile。模式为 auto。成功要求正文含预置标记且通过拦截页检查。每种策略各两轮，同一页面重复测量，不代表 36 个独立站点。

| 版本 | 第 1 轮 | 第 2 轮 | 命中 | 比例 | 命中耗时中位数 ms | 来自浏览器 | 命中且尝试过换出口 |
|---|---:|---:|---:|---:|---:|---:|---:|
| 旧版 | 11 | 13 | 24/36 | 66.7% | 3256.5 | 7 | — |
| browser-first | 11 | 11 | 22/36 | 61.1% | 2739 | 9 | 3 |
| adaptive | 15 | 15 | 30/36 | 83.3% | 3430 | 4 | 7 |
| http-first | 15 | 15 | 30/36 | 83.3% | 1561.5 | 0 | 4 |

新版的两个批次按 browser-first、http-first、adaptive 和 http-first、adaptive、browser-first 顺序运行。旧版两次分别在调优前和新版两组之间执行。命中耗时仅覆盖成功取得目标标记的样本。`switched` 计入规则请求的切换，无法证明该页仅靠换出口才能得到。旧版没有这项诊断。

- HTTP 优先的 30 次命中均来自 HTTP。两轮均没有命中 JS 演示页。需要浏览器内容的调用方仍可要求 `render=browser`。若更看重 Moltskin 正文占比，可选 adaptive。
- 旧版和最终版本之外还有五轮开发中间测试。首次加入分域切换后，browser-first 命中 11 页，adaptive 命中 10 页。IPv4 优先后尚未加入双栈并行建连时，adaptive、browser-first、http-first 分别命中 15、15、17 页。全量 [234 条提取记录](pages.jsonl) 的批次名依次使用 base、repeat-base、routed、tuned、v2、v3a 和 v3b。v3a 和 v3b 为最终版本。
- 连接诊断单独读取了 15 个境外站点的 robots.txt。旧版 1087 路径使用本地 DNS 返回的第一个地址，9 个 IPv6 首选目标均收到 CONNECT 502，5 个 IPv4 首选目标成功，另 1 个没通过解析或地址检查。改为优先已校验的 IPv4 后，14 个目标取得 HTTP 响应，其中 12 个 200、2 个 404。该组测的是规则端点可达性。
- HTTP 路由按目标主机匹配，普通池直连。为国内站点指定 direct。测试集中的海外站点允许 auto。没有按问题、关键词或页面标记修改服务端行为。

## 四条联网查询

使用[同样四个公开问题](../stream-20261228/README.md)，按 Go 发布说明、双语数据库发布、地震报告、限定日期的开源发布顺序执行。第 3 项为 fast，按设计不抓取正文。每组只运行一轮。Bing HTML 和百度直连，Startpage 及 Yahoo 用 1087。百度单独绑定直连 Moltskin。开启本地 embedding 与 rerank。各版本统一使用 4500 ms 的 balanced 正文预算。检索和模型耗时另计。

| 版本 | 四次最终展示的正文数 | 合计 | 其中浏览器正文 | 首预览中位数 ms | 完成中位数 ms | 仅 balanced 完成中位数 ms |
|---|---|---:|---:|---:|---:|---:|
| 旧版 | 1、2、0、1 | 4 | 1 | 690.5 | 6340.5 | 6636 |
| browser-first | 3、3、0、2 | 8 | 1 | 972 | 5534.5 | 7400 |
| adaptive | 3、3、0、1 | 7 | 1 | 871.5 | 5598 | 6612 |
| http-first | 4、3、0、2 | 9 | 0 | 672.5 | 4356.5 | 5776 |

[原始计时与诊断](stream.jsonl) 包含每个来源和每次正文抓取的记录。检索顺序为 adaptive、旧版、http-first、browser-first。旧版使用原有 browser-first 和直连正文。不能将多项改动、外网时变、同时运行的提取实验及候选变化拆分归因。正文条数不能代替回答正确率。`http-first` 组的双语问题仍用时 8273 ms。额外用本地配置启动服务做冒烟测试，认证搜索成功返回 5 条结果，其中仅 1 条正文，4 条摘要。故宫参观页走直连 HTTP，返回 7554 字符。

## 复测当前版本

在仓库根目录准备好新浏览器包、当前 Go 二进制、模型配置及环境变量 `P`。`P` 应是允许使用的 HTTP 代理 URI。`GW_BENCH_` 前缀只给测试程序使用。线上参数说明见[正文分域路由](../../search.md#正文分域路由)。

```sh
make build
export GW_BENCH_PROXY= GW_BENCH_DOCUMENT_PROXY=
export GW_BENCH_DOCUMENT_FALLBACK_PROXY="$P"
export GW_BENCH_DOCUMENT_ROUTES='cn=direct,runoob.com=direct,cn.vuejs.org=direct,python.org=auto,kubernetes.io=auto,go.dev=auto,mozilla.org=auto,rfc-editor.org=auto,docker.com=auto,un.org=auto,react.dev=auto,rust-lang.org=auto,k3s.io=auto,toscrape.com=auto,nasa.gov=auto,github.com=auto,ycombinator.com=auto,wikipedia.org=auto'
for policy in browser-first http-first adaptive; do
  GW_BENCH_ENGINE_PROXIES= python3 -B scripts/bench_browser.py --sections documents \
    --profiles 2 --fetch-timeout 6s --render-policy "$policy"
done

export GW_BENCH_DOCUMENT_ROUTES='cn=direct,baidu.com=direct,sogou.com=direct,so.com=direct,runoob.com=direct,cn.vuejs.org=direct,*=auto'
GW_BENCH_ENGINE_PROXIES="baidu=direct,startpage=$P,yahoo=$P" \
python3 -B scripts/bench_browser.py --profiles 2 --env-file .env --sections stream \
  --engines bing,baidu,startpage,yahoo --browser-engines baidu,startpage,yahoo \
  --bing-format html --source-grace 700ms --render-policy http-first \
  --fetch-grace 600ms --balanced-fetch 4500ms
```
