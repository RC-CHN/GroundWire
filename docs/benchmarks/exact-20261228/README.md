# 原始查询对照与浏览器候选测量

2026-12-28。推荐先试 Bing 直连 HTTP 网页、百度直连 Moltskin、Startpage 和 Yahoo 各用独立代理 profile。这个组合在 12 道固定题中有 11 道前五条命中，10 道命中网页正文，首条命中 8 道。实际情况受站点、出口和时间影响。[按源网页对照](sources.md)另列 34 个公开入口的初筛和 11 个引擎的 HTTP、Moltskin 实测。

## 样本与评分

- 只读查看 AstrBot 留存的 203 次 `web_search_deepseek` 调用。选取 18 条可公开检索的查询，分别来自 18 条独立轨迹。1–6 用于调试，7–18 用于对照。按 UTF-8 原文的 SHA-256 精确匹配，每条只匹配一次。相比[上一轮的主题改写](../astrbot-20261228/README.md)，这里保留原始查询的措辞、引号和站点操作符。只对筛选后的公开题调用搜索和模型，未修改 AstrBot。
- [题目清单](cases.json)保存摘要指纹、语言和匹配规则。[DS 记录](ds.json)只保存源机算出的统计。没有导出对话、账号、原始工具返回或查询全文。指纹对低熵查询不能保证匿名，公开发布前仍应复核。
- [评分函数](../../../scripts/evidence.py)不使用标题。前五条中的任一条具有 HTTP(S) 地址，在限定站点内，规整空白后前 650 字符至少有 40 字且同时匹配该题所有概念，并排除常见验证页，则该题计一次。DS 取历史摘要，GroundWire 取返回的证据。仅正文命中要求来源为 `http` 或 `moltskin`。MRR@5 为首个命中名次倒数的均值，未命中计零。
- 主指标为 DS 阳性题中 GroundWire 同时命中的比例。12 题的 DS 均阳性，达到 80% 需命中至少 10 题。概念共现有误判，无法衡量事实真伪、时效性或回答是否完整。多轮复测已看过留出题，后续轮次属于回归比较，不能作为新的独立盲测。单题会改变 8.3 个百分点。
- 各组均按顺序执行 `balanced`、`limit=5`，题间隔 3 秒，打开 embedding 和 rerank，无持久索引。每组从新浏览器会话启动，计时包含 API 调用，排除进程启动和题间等待。P95 使用最近秩，在 12 个样本时等于最大值。DS 的历史耗时大量为零，不用来比较速度。

## 同题结果

| 组合 | 首条 | 前五 | 正文题数 | 命中片段 / 其中正文 | MRR@5 | P50 秒 | P95 秒 |
|---|---:|---:|---:|---:|---:|---:|---:|
| [DS 历史](ds.json) | 10 | 12 | — | 39 / — | 0.889 | — | — |
| [原四源可用时的旧版](base-test.jsonl) | 9 | 11 | 11 | 41 / 34 | 0.813 | 12.43 | 18.34 |
| [旧版三源直连](control-test.jsonl) | 7 | 8 | 8 | 29 / 26 | 0.625 | 10.52 | 13.13 |
| [新版三源直连](direct-test.jsonl) | 7 | 8 | 8 | 30 / 24 | 0.625 | 6.55 | 9.49 |
| [相同版本仅 Bing 走代理](proxy-test.jsonl) | 0 | 0 | 0 | 0 / 0 | 0 | — | — |
| [校验后四源 Moltskin](verified-test.jsonl) | 8 | 10 | 10 | 38 / 28 | 0.736 | 6.75 | 8.70 |
| [四源仅 Bing 切换成 HTTP 网页](hybrid-test.jsonl) | 8 | 11 | 10 | 37 / 24 | 0.753 | 6.51 | 8.90 |

**同源同出口比较**使用 Bing、搜狗、DuckDuckGo。三源新版与旧版的命中题数相同，P50 降低约 38%，新版有 1 题所有源失败。只把 Bing 改走此次授权代理，第一题未拿到可用来源，后来大部分时间处在冷却期。12 题全部失败，快速错误不计作性能提升。更早的四源基线还包含 360，后来出现验证页就停用了它。旧版在 360 可用时的正文命中数更高。

**新的四源组合**使用 Bing、百度、Startpage 和 Yahoo。Bing 和百度直连，另两源各走授权代理，正文保持直连。两组都保持 8 秒来源上限，已有较强候选后最多再等 2.4 秒。全浏览器组和混合组的去重候选中位数分别为 29.5 和 30。混合组中所有来源至少贡献过一条命中证据。通过 Bing HTTP 网页拿到候选的耗时中位数从 637 降至 231 毫秒，整条链路的中位耗时减少 236 毫秒，P95 略升。没有足够样本证明这种差异稳定存在。两组分别打开和关闭了 79 和 67 个标签，退出时无多余标签。

| 混合组阶段 | 中位耗时 |
|---|---:|
| 搜索源和本地发现 | 1808 ms |
| 其中查询向量，与搜索源并行 | 41 ms |
| 标题和摘要预排序 | 157 ms |
| 抓取正文 | 4500 ms |
| 片段向量 | 684 ms |
| 最终重排 | 141 ms |

每阶段分别取中位数，不能相加得到总体中位数。正文抓取中位数达到 `balanced` 限时。更长的等待可能增加可用正文，同时推高尾延迟。这轮没有更改默认引擎列表，也没有把测试出口写入程序。

### 失败与迭代记录

- 第 15 题的材料多在讨论手机通知图标数量和位置，缺少状态栏折叠含义的充分说明。两组均失分。第 13 题的高可用存储资料在浏览器组缺少授权条件，混合组找到符合规则的正文。第 8 题的显存带宽比较在混合组只有摘要符合规则。
- 早期[开发基线](base-dev.jsonl)、[第一轮](v1-dev.jsonl)、[第二轮](v2-dev.jsonl)、[第三轮](new-dev.jsonl)保留在本目录。[中间版三源](new-test.jsonl)为 9/12。开发过程中取消了提前移动最长关键词的尝试，补查仅限弱相关、成功返回结果的来源。
- [四源初测开发组](multi-dev.jsonl)和[初测留出组](multi-test.jsonl)中有 Yahoo 跟踪链接被当成目标，初测 11/12 不能用作最终结果。修复了目标校验、百度图片搜索入口和标题复述后重新测量。最终两组均无已知 Yahoo 中转主机。汇总文件 [summary.json](summary.json) 包含所有完整轮次，保留了失败记录。

## 复核与重跑

可直接从已有的脱敏结果重新计算指标。

```sh
d=docs/benchmarks/exact-20261228
python3 -B scripts/eval_search.py "$d/cases.json" "$d/ds.json" "$d/verified-test.jsonl"
python3 -B scripts/eval_search.py "$d/cases.json" "$d/ds.json" "$d/hybrid-test.jsonl"
```

重新联网测试需要私有 JSON 字符串数组，内容为已获授权的公开原查询。运行器按清单摘要匹配，缺失时停止。浏览器包须提前准备好。`--env-file` 在此评测程序中仅读取两种模型的配置。代理例子为占位域名。省略 `--browser-engines`、`--bing-format` 可复测全浏览器组。

```sh
make build
d=docs/benchmarks/exact-20261228
GW_BENCH_ENGINE_PROXIES=startpage=http://proxy.example.test:1087,yahoo=http://proxy.example.test:1087 \
python3 -B scripts/bench_browser.py --sections eval --env-file .env \
  --engines bing,baidu,startpage,yahoo --source-grace 2400ms \
  --browser-engines baidu,startpage,yahoo --bing-format html \
  --cases "$d/cases.json" --private-queries "$APPROVED_QUERY_ARRAY" \
  --split test --gap 3 > /tmp/groundwire-replay.jsonl
```

若在有权限的源机重新计算参考分，使用原时间窗口的只读快照。`score_astrbot.py` 与 `evidence.py` 需在同一目录。

```sh
python3 -B scripts/score_astrbot.py "$TRACE_DB" "$d/cases.json" --until "$TRACE_CUTOFF" --exact
```
