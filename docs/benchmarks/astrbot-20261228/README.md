# GroundWire 对照 AstrBot 的 DS 搜索历史

## 数据边界与判分

2026-12-28 从原生 AstrBot 实例的 SQLite 轨迹库只读统计了 69 条轨迹中的 203 次 `web_search_deepseek` 调用，最早记录在 12 月 24 日。203 条查询各不相同，其中 56 条带 `OR`，7 条带 `site:`。聚合截止时间为 2026-12-28 03:53:18 UTC。未修改远端数据库或运行中的服务。

[20 道公开题目](cases.json)由公开词表命中的主题重写而来。原始搜索内容可能包含个人信息，因此本次只对公开主题进行联网回放。DS 端在原机计算[分题统计](ds.json)，保留匹配次数、命中次数及证据数。仓库不收录原始对话、用户标识、DS 结果正文、私有服务地址和令牌。

1. 每题预先写出需要同时出现的概念，允许正则中的同义表达。DS 历史查询命中同一组概念才纳入该题。先取调试集，再从验收集排除调试集使用过的整条轨迹。不同题目有可能涉及相近主题。
2. 两边均检查前五条，每条须有 HTTP(S) 链接。将证据空白规整后只看前 650 字符，至少 40 字符，同一段中包含所有概念，并排除常见验证页。标题不计分。DS 取历史工具的 `snippet`，GroundWire 取 `evidence`，另算仅 `http` 或 `moltskin` 正文的命中数。
3. 每题只记一次。DS 在该题有多次相关查询时，其中任一次命中就计为该题命中。GroundWire 每题只查一次。没有 DS 参考的题排除。主指标为 **两边共同命中题数 ÷ DS 命中题数**，GroundWire 额外答到的题不抵扣漏掉的题。阈值为 80%。
4. 固定 6 道调试题，14 道验收题。第 15 题排除调试轨迹后没有参考，故有效验收题为 13 道。DS 命中 9 道，GroundWire 要在其中命中至少 8 道。题目文件 SHA-256 为 `49bcf35230de780f17194659a524be0989a56db0a2009c7b935d5186311e86b0`。

这项测试衡量同一公开主题下能否找到相关证据。历史原词和实时请求不同，主题压缩可能丢失长尾限制，DS 原始问题有时更难。不同时间、不同查询次数、词面匹配、少量参考题都会影响结果。即使关键词同时出现，页面也可能过时、无关或只包含导航。不能从本次结果推出完整 DS 原题复现率、答案正确率或整个工作负载的成功率。

## 调试过程

所有轮次使用相同直连出口和两个全新 Moltskin 临时 profile。GroundWire 启用内网 embedding 和 rerank，不开本地持久索引。每题 `balanced`、`limit=5`，源超时 8 秒，文档预算 12 秒，每题结束后间隔 7 秒。排序代码和运行参数在验收前固定。

| 轮次 | 有证据的题 | 首条命中 | 匹配证据 | 其中正文 | Bing 参与的题 | 耗时中位数 |
|---|---:|---:|---:|---:|---:|---:|
| [旧版](dev0.jsonl) | 6/6 | 6/6 | 19 | 14 | 0/6 | 10.70 s |
| [浏览器适配](dev1.jsonl) | 6/6 | 6/6 | 24 | 17 | 6/6 | 10.59 s |
| [增加抓取前排序和摘要保留](dev2.jsonl) | 6/6 | 5/6 | 25 | 19 | 6/6 | 10.76 s |

- 原本只接受 www.bing.com，直连会落在 cn.bing.com。实测一次公开景点查询，中国站从第 2 秒没有结果到第 6 秒出现 10 条。修复仅放行该 HTTPS 主机的 `/search` 路径，校验区域跳转链接，延长同一标签页的等待上限，受现有超时限制。360 读取更多自然结果标题样式。遇到错误页或验证页即停止。
- 一个正常的 GitHub 仓库页面曾只取到 15 字符。浏览器遇到内容很少、无链接的页面先短暂等待。自动模式下必要时尝试普通 HTTP，仍遵守 robots.txt 和访问限制。强制浏览器模式不切换。
- 抓取前轻度提升标题和摘要匹配查询的候选。取到正文后，如果正文无关且原摘要有较多匹配，就保留摘要并标注 `snippet`。这轮让用户可读的正文增加，第一名表现有回落。三次调试均有 360 来源参与，不能排除站点波动的贡献。

## 留出题验收

[运行记录](final.jsonl)和[汇总](summary.json)中，13 道可比题有 11 道第一条即匹配，前五条共 52 段匹配，包含 21 段浏览器正文、13 段 HTTP 正文、18 条搜索摘要。中位耗时 13.91 秒。360 的浏览器结果出现在全部 13 题，Bing 的浏览器结果出现在 12 题。搜狗和 DuckDuckGo 本轮没有贡献最终候选。验收会话 110 次标签页打开和关闭均有记录。

- **按预先固定的规则，DS 命中的 9 道题中，GroundWire 命中 9 道。** 仅按正文中词面匹配统计也是 9 道。作为辅助观察，在这 9 道题上，先把同一主题的多次 DS 查询取平均，再对主题取平均。DS 每题 4.09 段匹配，GroundWire 每题 3.89 段。这个数量指标没有扣除同域名或相同新闻的不同转载。
- **人工从严检查为 8/9（88.9%）。** 对 DS 命中题逐项检查了 GroundWire 的取文。第 18 题的 “SSD 模型” 有歧义，唯一匹配的正文讲用固态硬盘加载模型，其他四条是目标检测算法的摘要。按后一种意图判分时扣去整题。历史意图没有随主题导出，该项仅作保守检查，未回改规则。
- Android 题的官方正文排第 3，BIOS 题的厂商正文排第 4。汽车改装题有行业文章，缺少权威法规原文。内存价格页含大量导航内容。这里认可可供继续调查的主题证据，未核实其时效和事实真伪。自动计分额外命中的 4 道题有可能因重写后要求更宽而受益，不计入相对覆盖。

| 题号 | 公开题目 | DS 命中调用 / 匹配调用 | 匹配证据 | 其中正文 | 首条匹配的域名 | 耗时（秒） |
|---|---|---:|---:|---:|---|---:|
| 7 | 网络安全 产品 认证 公告 | 1/1 | 2 | 1 | www.163.com | 12.89 |
| 8 | 汽车 改装 规定 | 6/6 | 3 | 3 | www.pcauto.com.cn | 14.25 |
| 9 | ARM system chip design | 1/1 | 4 | 4 | www.arm.com | 16.40 |
| 10 | 钱塘江大桥 | 1/1 | 4 | 2 | www.zjda.gov.cn | 15.22 |
| 11 | DDR4 DDR5 内存 价格 | 1/1 | 3 | 3 | memoryindex.io | 12.56 |
| 12 | Intel Core 处理器 时间 | 0/1 | 5 | 1 | blog.csdn.net | 13.53 |
| 13 | AI 模型 2026 | 0/2 | 5 | 4 | blog.csdn.net | 15.62 |
| 14 | linux windows macOS support | 0/1 | 4 | 2 | kikostool.com | 12.15 |
| 15 | DDR4 RDIMM 服务器内存 价格 | 无参考 | 4 | 4 | server.zol.com.cn | 11.51 |
| 16 | Android 系统 | 3/3 | 4 | 3 | blog.csdn.net | 17.37 |
| 17 | CPU BIOS | 1/1 | 5 | 3 | blog.csdn.net | 17.27 |
| 18 | SSD 模型 | 1/1 | 5 | 1 | www.jikezhiku.com | 7.39 |
| 19 | 杭州 电子 大学 深圳 | 0/1 | 3 | 3 | www.gk100.com | 10.05 |
| 20 | 中国 信息 安全 CPU 公告 | 1/1 | 5 | 4 | xueqiu.com | 13.91 |

## 单页回归

另用两个全新会话运行 `--sections recovery`，不查搜索引擎。原先 GitHub 页面强制走浏览器仅抓到 15 字符。现在自动模式在[直连](recovery.jsonl)和[代理](recovery-proxy.jsonl)均通过 HTTP 取得 2414 字符、91 条链接。JS 示例在代理组取得 1499 字符，直连组遇到公开 URL 检查错误，未取得正文。该测试与部分验收题时间重叠，使用各自的浏览器和进程，宿主机和直连网络共享。

## 复现

从项目根目录执行。预先按[本地包说明](../../browser.md)准备 Linux x86_64 浏览器包和模型配置。调试集和验收集分别在全新会话运行。网络结果会随时间变化，本次的评分与脱敏记录均保留在本目录。

```sh
make build
d=docs/benchmarks/astrbot-20261228
python3 -B scripts/eval_search.py "$d/cases.json" "$d/ds.json" "$d/final.jsonl"
for split in dev test; do
  GW_BENCH_PROXY='' python3 -B scripts/bench_browser.py --sections eval \
    --env-file .env --cases "$d/cases.json" --split "$split" --gap 7 >"$split.jsonl"
  python3 -B scripts/eval_search.py "$d/cases.json" "$d/ds.json" "$split.jsonl" --split "$split"
done
python3 -B scripts/bench_browser.py --sections recovery
```

- 评测脚本只从 `.env` 读取模型变量。使用 `GW_BENCH_PROXY` 可选择 HTTP 代理。需要人工复核时显式指定 `--review` 和全新临时路径，脚本以 0600 权限写入本次公开网页的标题、域名和片段。常规统计文件不含这些片段。
- 本工作区另保留了测量前的 Go 二进制，可用 `--binary ./bin/groundwire-before-20261228` 做同机对照。二进制在 Git 忽略的目录里，其他机器可直接复算归档的 JSONL。
- [历史聚合脚本](../../../scripts/score_astrbot.py)在 AstrBot 主机上通过 SQLite `mode=ro` 和 `query_only` 读取，仅输出计数。在有权限的实例本地执行下方命令。脚本依赖同目录的 `evidence.py` 和题目文件，较旧轨迹可能已轮转。
- 离线单测覆盖相同轨迹隔离、空返回、缺题、重复题、额外题不抵扣、链接和长度门槛、浏览器页面选择及跳转检查。

```sh
python3 -B scripts/score_astrbot.py /path/to/data/logs/traces.db \
  docs/benchmarks/astrbot-20261228/cases.json --until 2026-12-28T03:53:18+00:00
make check
python3 -B -m unittest discover -s scripts -p 'test_*.py'
node --test scripts/results.test.mjs
```
