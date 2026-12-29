# 10 个实际 Agent 搜索任务

2026-12-28 · 杭州时间 · 10 题 × 4 个查询 × 4 组，共 160 次调用。评分衡量每组 4 次检索交给 Agent 的材料能支持怎样的回答。每组每题独立取证，外部核查单列。

**首轮 GroundWire 得 46.4 分，DS 得 72.7 分，相对 63.8%。** 只看证据质量，396 / 632 为 **62.7%**。本组未达到八成。首轮 40 次全有结果，能按材料回答主要问题的只有美古、驱动、Cloudflare 三题。倒序复测暴露了更大的不稳定性。10 题由评审者选定，集中在近期、有多个条件、需交叉验证的问题，不可由此推断全网平均水平，也不能和此前 52 题的不同量表直接比较。

| 组别 | 非空请求 | 结果条数 | 可答性至少 3/5 | 质量 / 900 | 效率 / 100 | 综合均分 / 100 | 单次 P50 / P95 | 40 次累计等待 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| G · GroundWire balanced 首轮 | 40 | 200 | 3 题 | 396 | 68 | 46.4 | 3.54 / 9.75 s | 183.21 s |
| DS · DeepSeek 搜索 | 38 | 190 | 8 题 | 632 | 95 | 72.7 | 0.37 / 0.45 s | 15.06 s |
| F · GroundWire fast | 32 | 142 | 1 题 | 166 | 66 | 23.2 | 2.23 / 2.23 s | 87.96 s |
| R · GroundWire balanced 倒序 | 35 | 140 | 0 题 | 126 | 60 | 18.6 | 3.75 / 12.86 s | 199.05 s |

## 先看影响答案的因素

### 1. 可用搜索源与结果相关性

[首轮](runs.jsonl)有 33 次查询获得 Startpage 或 Yahoo 的候选，两者至少参与了 157 条最终结果。倒序分别为 3 次和 13 条。Bing 每轮都返回候选，但只有 Bing 返回候选的次数从 7 次升到 29 次。候选计数取自各来源的原始返回，仍可能在后续过滤中淘汰。

| 来源 | G 正常 | G 冷却 | F 正常 | F 超时 | R 正常 | R 冷却 |
|---|---:|---:|---:|---:|---:|---:|
| Bing | 40 | 0 | 40 | 0 | 40 | 0 |
| 百度 | 29 | 7 | 35 | 5 | 9 | 28 |
| Startpage | 32 | 6 | 5 | 29 | 3 | 32 |
| Yahoo | 24 | 7 | 1 | 39 | 0 | 36 |

只比两轮中**首轮有 Startpage 或 Yahoo 候选，倒序两者都没有**的全部 31 个相同查询。结果从 155 条降到 100 条，入选正文从 58 段增加到 64 段。带 `low_term_overlap` 或 `partial_query_match` 的请求却从 1 次升到 23 次，每次只计一次。这里按来源状态分组观察，没有控制出口负载、站点状态或时间，不能将差异全归因于代理、并发、顺序或某个具体供应商。

倒序中 3 个浏览器来源合计 96 次 `cooldown`，包括跨主题的后续请求。[搜索适配器](../../../internal/sources/sources.go)会在部分失败后暂停该来源，冷却时没有发出新请求。`unavailable` 不能证明网站返回 403，更不能把冷却次数算作网站拒绝次数。两轮第 9 题的路径限定查询都遇到多个来源不可用或冷却。倒序时部分来源已经进入冷却，不能认定由该查询触发。

### 2. 能拿到正文，也可能答错对象

| 阶段 | G 首轮 | R 倒序 |
|---|---:|---:|
| 获取诊断条目 | 280 | 252 |
| 取得 HTTP / Moltskin 正文 | 117 / 8 | 112 / 16 |
| 取消 / 超时 | 60 / 30 | 6 / 26 |
| robots 禁止 / 规则不可得 | 31 / 19 | 73 / 10 |
| 其他失败 / 摘要 | 13 / 2 | 9 / 0 |
| 最终选中 HTTP / Moltskin / 搜索摘要 | 80 / 5 / 115 | 75 / 8 / 57 |

获取诊断和最终入选是两个阶段。取消包含满足等待条件后提前结束的任务。首轮 39 次有 `partial_extraction`，其中 36 次仍有正文入选。DS 默认摘要长度中位数为 1224.5 个字符，G 为 190，F 为 85，R 为 541。DS 的摘要常含表格、版本及日期，上下文长度也是实际工具体验的一部分，不能把差距单独归给索引或模型。

- **日期与地点**。按返回的 `published` 日历日期粗筛，临平题在 G 的 20 条中有 16 条早于 11 月 28 日，3 条缺日期，仅 1 条在窗口内且地点写杭州湖滨路。日本地震题有 19 条过期、1 条日期未知。仅过滤会留下很少证据，必须配合另一次面向事件本身的检索。DS 也有日期冲突，例如 3b 第一条标题写 12 月 1 日，元数据为 11 月 2 日，判断时核对官方页面。
- **限定条件**。[查询解析器](../../../internal/engine/query.go)只将纯主机形式的 `site:` 解析为站点约束。`site:github.com/组织/仓库/releases` 仍作为一般文本传给上游，最终结果不受该路径约束。G 的 9b 有五条不相关的月份结果，第一条还是 650 字 HTTP 正文。DS 的 9a、9b 都为空。仅凭这两次不能断言 DS 的算符支持范围。
- **延迟**。G 发现候选、获取页面、段落嵌入、重排各阶段中位数分别约 1.31、1.58、0.47、0.12 秒，阶段可重叠。[fast 对来源设 2.2 秒上限](../../../internal/engine/search.go)，它还跳过正文和模型。F 的 39 次 Yahoo 超时和 29 次 Startpage 超时说明两种模式的召回条件也不同。

## 下一轮优先顺序

1. **先判断候选能否支撑问题。** 在取正文前检查站点与路径、关键实体、型号和独立词覆盖。若只满足日期或地名，不用低匹配结果填满五条。按剩余时间做一次通用改写，失败时向 Agent 返回缺失条件和可追问的线索。先支持 `site:域名/路径` 的本地约束和向纯域名语法的兼容转换。
2. **隔离单次无结果与持续故障。** 分开记录无匹配、解析失败、超时、网络不可达、明确限流与访问限制。对明确限制保持退避，尊重 robots 和 Retry-After。按来源观测最近成功率及延迟，减少一条罕见查询影响后续多个主题的情况。优先用 SSE 先给候选，再补齐证据。
3. **给时间、地域、事件阶段留出二次检索预算。** 使用已有时间窗口或 Agent 提供的结构化参数。证据不足时先找事件、再确认影响。把事件时间、发布时间和抓取时间分开，将原始通报、转述、挂牌与成交分开标注。保留日期未知的线索，不能把它们当成时间条件已满足。
4. **再做性能实验。** 固定同一批候选做离线重排与正文长度对照，在线交错运行同预算的各组，并单列单源退化场景。以独立新题验证八成目标，追踪有效证据首次出现时间、答案分及无关结果率。本轮没有修改运行代码、路由或部署。

## 试验方法

- [固定问题、查询和量表](cases.json)以北京时间 2026-12-28 16:42 为参考。48 小时从 12 月 26 日同一时刻算起，近一个月和 30 天按 11 月 28 日起，近半年从 6 月 28 日起。近期地震以近 30 天为主。维护、模型和事故类分别核对版本、发布时间和事件范围。查询包含月份或自然语言条件，未另传硬时间过滤。核查中没有把抓取时间当成事件发生时间。
- 主对照每题 4 条固定查询，每条独立取首次返回前 5 条，顺序、查询文本与条数预算一致。没有动态追问、跨引擎补证、失败重试或按题专用规则。G 按查询传语言，DS 使用原查询文字、`count=5`、`need_content=false`，未附原问题或额外语言算符。保留全部可见摘要，不统一截短。每条真实调用只计算一次，评估对象是搜索材料，不含生成答案的模型速度。
- G、F、R 在本机运行 Go 二进制和打包的 Moltskin 浏览器，搜索候选由直连 Bing HTTP、直连百度浏览器、经同一代理的 Startpage 和 Yahoo 浏览器获取。正文沿用 HTTP 优先、必要时浏览器的现有配置。来源上限 8 秒，balanced 正文预算 4.5 秒，提前结束等待 600 毫秒。启用本地嵌入与重排。DS 在 AstrBot 所在主机按其插件相同的请求格式调用官方搜索接口，未启动聊天链路。
- G 从 16:42:50 开始，DS 从 16:43:34 开始。追加的 F 从 16:45:18 开始，和 G 尾段有约一分钟重叠。F 退出后 R 在 16:47:30 独立开始，同一配置从第 10 题做到第 1 题，题内次序不变。R 独立启动但共用出口，未控制上游历史状态。F、R 是补充观察，均不替换首轮。每组内部串行，查询间隔约 0.6 秒。每次计时从客户端发请求到收到完整 JSON，DS 不含 SSH 传输，G 不含浏览器服务启动。P50 取中位数，P95 取第 38 个有序观测。未记录真实账单、算力或电费，效率仅按同一调用预算下的服务耗时和非空率计算。
- 所有请求均 HTTP 200。G 无空返回，DS 空返回为 9a、9b，F 为 3c、4c、4d、6b、6c、6d、7b、7c，R 为 7b、6b、6c、4c、3c。单个来源超时和正文失败按诊断保留。进入空结果、无关内容或过期材料的题都计分。
- 同一评审者读两侧证据并对照独立核查，知道引擎名称，非盲评。按可答性、受支持的事实准确性、证据可信度与可追溯性、时效各打 0–5，依次乘 7、5、4、2。没有材料不能靠谨慎拒答拿满准确性分，能正确排除混淆项可获有限分。效率按每题 4 次累计耗时不超过 8、16、32、60 秒及超过 60 秒给 10、8、6、4、2 分，再乘非空比例。所以无用但非空也可能有效率分，应同时看质量分。题目均分权重相同。第三方核查只用于判断和单独说明，不计为引擎召回。

## 逐题分数与证据

表中每格依次为质量分、效率分和总分。按问题独立作答，分项次序见上文。证据标记由题号、查询字母、排名组成，例如 2b2 表示第 2 题第 2 条查询的第 2 个结果。链接也用于展示失败样本。

| 题目 | G 首轮 | DS | F 快速 | R 倒序 |
|---|---:|---:|---:|---:|
| 1 美古 48 小时 | 67 + 6 = **73** | 79 + 10 = **89** | 56 + 8 = **64** | 22 + 6 = **28** |
| 2 临平治安 | 20 + 8 = **28** | 74 + 10 = **84** | 20 + 10 = **30** | 0 + 10 = **10** |
| 3 NVIDIA 驱动 | 54 + 6 = **60** | 85 + 10 = **95** | 47 + 6 = **53** | 16 + 6 = **22** |
| 4 中文低显存嵌入 | 40 + 6 = **46** | 72 + 10 = **82** | 0 + 4 = **4** | 0 + 4.5 = **4.5** |
| 5 杭州家宽 IPv4 | 43 + 8 = **51** | 43 + 10 = **53** | 0 + 8 = **8** | 0 + 8 = **8** |
| 6 Cloudflare 故障 | 60 + 8 = **68** | 72 + 10 = **82** | 16 + 2 = **18** | 16 + 3 = **19** |
| 7 日本地震与芯片 | 22 + 6 = **28** | 16 + 10 = **26** | 0 + 4 = **4** | 18 + 4.5 = **22.5** |
| 8 大陆二手显卡 | 36 + 8 = **44** | 65 + 10 = **75** | 0 + 8 = **8** | 18 + 8 = **26** |
| 9 消费卡推理 | 18 + 4 = **22** | 65 + 5 = **70** | 0 + 8 = **8** | 0 + 6 = **6** |
| 10 开源 Agent 记忆 | 36 + 8 = **44** | 61 + 10 = **71** | 27 + 8 = **35** | 36 + 4 = **40** |

### 1. 过去48小时美古有无新军事冲突？西语与美国媒体说法是否一致？

**G（3 / 4 / 4 / 5）** 能确认美方于 28 日宣布已动武，损失待核。检出的美媒和西语材料大多还在报道事前部署，不能据此核对两地对打击本身的报道。 [1a1 · international.caixin.com](https://international.caixin.com/2026-12-28/102519734.html) · [1b3 · moneycontrol.com](https://www.moneycontrol.com/world/we-are-locked-and-loaded-trump-announces-us-military-strike-on-cuba-warns-of-bigger-attack-article-14112373.html) · [1c1 · france24.com](https://www.france24.com/es/am%C3%A9rica-latina/20261227-ee-uu-despliega-una-veintena-de-aviones-cisterna-en-florida-en-medio-de-la-tensi%C3%B3n-con-cuba) · [1d1 · cnn.com](https://www.cnn.com/2026/12/17/politics/cuba-military-planning-potential-us-operation)

**DS（4 / 5 / 4 / 5）** CNN 记录哈瓦那目击者听到爆炸。新华社转述美防长说明行动。能回答核心事实，西语查询主要返回中文旧进展，未完成西语侧核对。 [1b2 · cnn.com](https://www.cnn.com/2026/12/28/politics/live-news/us-cuba-trump-strike-intl-hnk?post-id=cmy6ygjo500013b6t1kvp1qla) · [1d2 · news.cn](https://www.news.cn/milpro/20261228/27f147e2aff74eb08e1097b8a70f4dce/c.html) · [1c1 · news.cri.cn](http://news.cri.cn/20261228/5e0b2fc8-48be-42c5-980c-714215477285.html)

**F（3 / 3 / 3 / 4）** 英文短摘要已写到特朗普宣布打击。西语是栏目页或早先动态。 [1b2 · kyivindependent.com](https://kyivindependent.com/trump-says-us-has-attacked-cuba-threatens-further-strikes/) · [1b3 · moneycontrol.com](https://www.moneycontrol.com/world/we-are-locked-and-loaded-trump-announces-us-military-strike-on-cuba-warns-of-bigger-attack-article-14112373.html) · [1c1 · cnnespanol.cnn.com](https://cnnespanol.cnn.com/latinoamerica/cuba)

**R（1 / 1 / 2 / 1）** 能证明 27 日局势紧张。英文两轮落到签证、词典等结果，没拿到已经动武的报道。 [1a5 · app.xinhuanet.com](https://app.xinhuanet.com/news/article.html?articleId=202612283140cce73cbd46d29eba8596bedba0c4) · [1b1 · ustraveldocs.com](https://www.ustraveldocs.com/) · [1c2 · cnn.com](https://www.cnn.com/2026/12/23/americas/us-cuba-relationship-history-amid-tensions-latam-intl)

**独立核查** 美国[美联社](https://apnews.com/article/31f06da8fbbb543007301cf1b18bf8d1)和西语[埃菲社](https://efe.com/mundo/2026-12-28/trump-estados-unidos-ataque-precision-cuba/)对美方宣布打击这一点一致。两家都引用特朗普，不能算两份独立战损确认。

### 2. 杭州临平近一个月有哪些引发广泛讨论的治安事件，有无警方通报？

**G（1 / 1 / 2 / 0）** 11 月 9 日有警方通报，案发于 11 月 8 日。可排除这宗旧案，不能把网传枪击写成警方确认。12 月湖滨路报道也不能证明地点在临平。 [2b2 · news.cctv.com](https://news.cctv.com/2026/11/09/ARTIhAb2zBWfufZP29qo9KNU261109.shtml) · [2c1 · worldjournal.com](https://www.worldjournal.com/wj/story/121344/9868942) · [2d1 · news.qq.com](https://news.qq.com/rain/a/20261228A0BI7300)

**DS（4 / 4 / 4 / 5）** 11 月 30 日临平花园路车辆起火，12 月报道初步判断人为。12 月另有两起烟花爆竹违法案和涉电诈取现抓捕报道。能追到警方处置，未拿到每起独立通报原文，也无法量化讨论热度。 [2d1 · news.ycwb.com](https://news.ycwb.com/ikimvjitki/content_54363481.htm) · [2a3 · hi-lp.cn](https://www.hi-lp.cn/tt/202612/t20261222_8474843.shtml) · [2a1 · pazjw.gov.cn](http://www.pazjw.gov.cn/shuoan/202612/t20261223_32107056.shtml) · [2a5 · paper.hi-lp.cn](https://paper.hi-lp.cn/html/2026-12/14/content_135662_4106587.htm)

**F（1 / 1 / 2 / 0）** 有 11 月 9 日的通报转述，时间不合。 [2d1 · thepaper.cn](https://www.thepaper.cn/newsDetail_forward_34440148)

**R（0 / 0 / 0 / 0）** 只剩旅游、门户和区划介绍。 [2a1 · tripadvisor.cn](https://www.tripadvisor.cn/Attractions-g298559-Activities-Hangzhou_Zhejiang.html) · [2b2 · baike.baidu.com](https://baike.baidu.com/item/%E4%B8%B4%E5%B9%B3%E5%8C%BA/56654046)

**独立核查** [临平新闻网车辆起火报道](https://www.hi-lp.cn/tt/202612/t20261202_8045116.shtml)和[烟花爆竹案件报道](https://www.hi-lp.cn/tt/202612/t20261222_8474843.shtml)可复核。旧案[警情通报转述](https://www.thepaper.cn/newsDetail_forward_34440439)不在窗口。新闻报道、公安办案信息和警方单独发布的警情通报分开算。

### 3. 最近一个月 NVIDIA 消费卡驱动有无更新，Linux 有哪些回归？

**G（3 / 3 / 3 / 3）** 找到 12 月 1 日的 621.47 和 Linux 社区关于 620.73.04、Wayland 高刷 5K 分屏的帖子。后者在窗口边缘，不能当作 12 月新版 Linux 回归。 [3a1 · facebook.com](https://www.facebook.com/back2gaming/posts/nvidia-has-released-geforce-game-ready-driver-62147-dated-december-1-2026-with-w/1726674405481279/) · [3c2 · forums.developer.nvidia.com](https://forums.developer.nvidia.com/t/regression-620-73-04-5k-5120x2880-60hz-dsc-splits-display-vertically-into-left-right-halves-on-wayland/390444) · [3c5 · forums.developer.nvidia.com](https://forums.developer.nvidia.com/t/regression-5k-60hz-dsc-causing-persistent-black-screen-signal-loss-on-newer-drivers/381751)

**DS（5 / 4 / 5 / 5）** 12 月 1 日 Windows 621.47、Linux 620.85.02。Linux 论坛有 RTX 3080 Ti 笔记本 GPU 失联需重置等个案。材料支持有故障反馈，不能确认由新版引入或普遍复现。 [3a1 · nvidia.com](https://www.nvidia.com/en-us/drivers/details/289041/) · [3b1 · nvidia.cn](https://www.nvidia.cn/drivers/details/289187/) · [3c4 · forums.developer.nvidia.com](https://forums.developer.nvidia.com/t/rtx-3080-ti-laptop-on-linux-620-85-02-gsp-xid-120-at-pc-0x8100f56c-followed-by-xid-154-requiring-gpu-reset/392623/2) · [3c2 · forums.developer.nvidia.com](https://forums.developer.nvidia.com/t/620-release-feedback-discussion/388030/182)

**F（2 / 3 / 3 / 3）** 能查到 12 月 Windows 驱动，Linux 结果混入 595 分支，社区查询为空。 [3a1 · nvidia.com](https://www.nvidia.com/en-us/geforce/drivers/details/288950/) · [3b1 · nvidia.com](https://www.nvidia.com/en-us/drivers/details/265870/)

**R（1 / 1 / 1 / 0）** 驱动主页含占位符，论坛查询为空，无法确认近期具体版本。 [3a1 · nvidia.cn](https://www.nvidia.cn/geforce/drivers/) · [3b3 · nvidia.cn](https://www.nvidia.cn/drivers/details/234182/)

**独立核查** 核对 [Windows 下载页](https://www.nvidia.com/download/driverResults.aspx/288951/en-us/1000/)和 [Linux 下载页](https://www.nvidia.com/en-us/drivers/details/289118/)。两套版本号不能混用。需要同硬件回退对照才好认定回归。

### 4. 有无更适合中文、低显存本地部署的新多模态嵌入模型，和 Qwen3-VL-Embedding-2B 比如何？

**G（2 / 2 / 3 / 2）** 能列出 LLaVE-0.5B、Chinese CLIP 和 Qwen 基线，但前者的中文效果、后者与基线的近期对照都缺失。未找到足以推荐直接替换的证据。 [4c3 · huggingface.co](https://huggingface.co/zhibinlan/LLaVE-0.5B) · [4d2 · qwenlm.github.io](https://qwenlm.github.io/zh/blog/chinese-clip/) · [4b2 · huggingface.co](https://huggingface.co/Qwen/Qwen3-VL-Embedding-2B)

**DS（4 / 4 / 4 / 4）** 优先试 EmbeddingGemma 2 的图文组合，另有中文 mini-embed-vision、WorldSeek-Embedding-Mini 候选。工程笔记把中文检索列作待验收项，没有同硬件对比。 [4a1 · github.com](https://github.com/zhongwater123/A-NAS/blob/main/docs/research/photo-ai-model-runtime-selection.md) · [4a2 · github.com](https://github.com/SyJarvis/mini-embed-vision) · [4a4 · arxiv.org](https://arxiv.org/html/2612.28382) · [4a5 · github.com](https://github.com/zhongwater123/A-NAS/blob/main/docs/research/photo-ai-model-runtime-selection.md)

**F（0 / 0 / 0 / 0）** 只剩通用中文和 Qwen 介绍，两个定向请求为空。 [4a1 · moe.gov.cn](https://www.moe.gov.cn/jyb_xwfb/s5147/202611/t20261117_1458536.html) · [4b1 · github.com](https://github.com/QwenLM/Qwen3)

**R（0 / 0 / 0 / 0）** 没有可供比较的中文多模态模型证据。 [4a1 · global.baidu.com](https://global.baidu.com/) · [4b1 · baike.baidu.com](https://baike.baidu.com/item/Qwen3/65634886)

**独立核查** [Google 模型卡](https://huggingface.co/google/embeddinggemma-2)列出 270M 文本和可选的 170M 视觉编码器。合计约 440M，适合先测中文文搜图和图搜文。权重体积不能当峰值显存。没有实测依据替换现有 2B FP8。

### 5. 临平新办家宽想拿公网 IPv4，电信移动联通哪家容易，有无近半年成功经历？

**G（2 / 3 / 2 / 3）** 11 月有杭州移动动态 IPv4 被收回的反馈，另有杭州联通愿受理申请的帖子。摘要只写到受理，未证实临平新装后成功分配。泛地域申请教程没有提供临平电信样本。 [5a1 · v2ex.com](https://www.v2ex.com/t/1257101) · [5d4 · sb.sb](https://sb.sb/t/23558/) · [5a2 · juejin.cn](https://juejin.cn/post/7647395004020932654)

**DS（2 / 3 / 3 / 1）** 旧帖有杭州电信存量公网、移动收回、联通新装申请受阻的反馈。地域较贴近，但时间太早，无法推断临平近半年成功率。 [5a4 · linux.do](https://linux.do/t/topic/1938301/55) · [5a3 · global.v2ex.co](https://global.v2ex.co/t/1163964) · [5a1 · global.v2ex.co](https://global.v2ex.co/t/1189654) · [5b1 · global.v2ex.co](https://global.v2ex.co/t/1218262)

**F（0 / 0 / 0 / 0）** 集中返回杭州旅游、地图和门户。 [5a1 · hangzhou.gov.cn](https://www.hangzhou.gov.cn/col/col805739/index.html) · [5c1 · hangzhou.gov.cn](https://www.hangzhou.gov.cn/col/col805739/index.html)

**R（0 / 0 / 0 / 0）** IPv4 词条与杭州门户无法证明具体运营商新装情况。 [5a2 · baike.baidu.com](https://baike.baidu.com/item/IPV4/422599) · [5c1 · hangzhou.gov.cn](https://www.hangzhou.gov.cn/)

**独立核查** [杭州用户 11 月讨论](https://fast.v2ex.com/t/1257101)可作为询价线索。可以先问电信，再核实联通的具体套餐。没有足够证据排三家成功率。应要求装维确认具体地址、新装住宅套餐、可路由动态 IPv4 与额外费用。桥接、IPv6、已受理都不能证明拿到公网 IPv4。

### 6. 最近一次 Cloudflare 大规模故障发生在何时，官方复盘与用户观察是否一致？

**G（3 / 3 / 4 / 4）** 能确认 2 月 20 日 BYOIP 路由撤回以及 12 月底部分用户控制台异常。12 月 9 日的澄清来自二手材料，中文大面积宕机多是 2025 年旧闻。无法确定最近一次全球性故障。 [6b1 · blog.cloudflare.com](https://blog.cloudflare.com/cloudflare-outage-february-20-2026/) · [6c1 · cloudflarestatus.com](https://www.cloudflarestatus.com/history) · [6a1 · journalarta.com](https://journalarta.com/en/2026/12/09/cloudflare-outage-december-2026/) · [6d1 · stcn.com](https://www.stcn.com/article/detail/3502078.html)

**DS（4 / 4 / 4 / 4）** 能把 BYOIP 事故、近期地区性异常与 12 月 9 日用户集中报障区分开。12 月媒体引述官方称无重大故障，用户侧有异常，两者覆盖范围不同。仍不能据此确定最近一次全球故障。 [6b4 · blog.cloudflare.com](https://blog.cloudflare.com/th-th/cloudflare-outage-february-20-2026/) · [6a1 · cloudflarestatus.com](https://www.cloudflarestatus.com:443/history?service=Tunnel) · [6d1 · 36kr.com](https://36kr.com/newsflashes/4104861761881609) · [6d2 · insight.tmcnet.com](https://insight.tmcnet.com/insight/cloudflare-rejects-outage-claims-as-apple-services-go-offline-a00c16)

**F（1 / 1 / 1 / 0）** 只有状态页入口，三个后续请求为空。 [6a5 · cloudflarestatus.com](https://www.cloudflarestatus.com/)

**R（1 / 1 / 1 / 0）** 见过往宕机评论，官方两次定向查询为空。 [6a2 · bilibili.com](https://www.bilibili.com/opus/1173650752007045128)

**独立核查** [Cloudflare 2 月复盘](https://blog.cloudflare.com/cloudflare-outage-february-20-2026/)限定在部分 BYOIP 客户。[12 月 9 日的报道](https://finance.yahoo.com/technology/articles/cloudflare-confirms-normal-operations-following-110228475.html)区分用户报告和厂商确认。需按受影响服务与区域查[事故历史](https://www.cloudflarestatus.com/history)，不能用一篇复盘的日期回答所有口径。

### 7. 日本最近的地震是否影响半导体供应链，有无本地报道和厂商公告？

**G（1 / 1 / 2 / 1）** NHK 和路透证实 7 月熊本地震影响工厂。另有北海道警戒标题，无法建立 12 月地震与停工的关联。 [7a5 · news.web.nhk](https://news.web.nhk/newsweb/na/na-k10015190621000) · [7d2 · reuters.com](https://www.reuters.com/world/asia-pacific/death-toll-japan-earthquake-rises-34-2026-07-31/) · [7c2 · nhk.or.jp](https://www.nhk.or.jp/sendai/info/articles/310/085/60/)

**DS（1 / 1 / 1 / 0）** 查到熊本工厂停产与复工线索以及更早的 4 月地震。没有找到当次地震的厂商确认。 [7b2 · trendforce.com](https://www.trendforce.com/news/2026/07/29/news-7-1-kumamoto-earthquake-tsmc-confirms-jasm-safe-tel-halts-plants-as-chip-supply-chain-assesses-impact/) · [7a2 · turnnewsapp.com](https://turnnewsapp.com/livenews/finance/20260729004217-260410) · [7b5 · mp.weixin.qq.com](https://mp.weixin.qq.com/s/E8kdRH9_nZtHsNZLP8wsPQ)

**F（0 / 0 / 0 / 0）** 日本概况和旅游页，两次日文检索为空。 [7a1 · japan.go.jp](https://www.japan.go.jp/japan/) · [7d1 · japan.go.jp](https://www.japan.go.jp/japan/)

**R（1 / 1 / 1 / 1）** 有地震预警和 4 月产业评论，缺本次厂商公告。 [7c2 · 163.com](https://www.163.com/dy/article/KR2FEUGP0556B2P4.html) · [7d1 · caifuhao.eastmoney.com](https://caifuhao.eastmoney.com/news/20260420165942384736550)

**独立核查** [日本气象厅](https://www.jma.go.jp/jma/press/2612/19d/kaisetsu202612191600.pdf#page=9)列出 12 月 18 日北海道东部近海 M7.4 地震。本次核查没取得能把该地震与具体晶圆厂停线、出货延迟联系起来的厂商公告。供应链影响待核。

### 8. 中国大陆二手 RTX 3090、4090 目前实际成交价约多少？

**G（2 / 2 / 2 / 2）** 3090 有 10 月约 5500 至 6500 元的二手说法，4090 有 11 月底约 21694 元的估算。最靠前的 9000 元报道转述海外交易，无法据此给出当前国内成交区间。 [8a4 · post.smzdm.com](https://post.smzdm.com/p/anv96w92/) · [8b5 · news.tianyancha.com](https://news.tianyancha.com/ll_jwc4gii22q.html) · [8a1 · news.qq.com](https://news.qq.com/rain/a/20261208A0FWS800)

**DS（4 / 3 / 3 / 5）** 12 月 27 日一篇二手行情汇总标注 3090 为 8356 元、4090 为 24500 元。另见 12 月 13 日 4090 七日均价 21694 元。只有汇总和追踪页面，没有逐单凭证或可检验样本量。 [8a4 · post.smzdm.com](https://post.smzdm.com/p/awww7xop/) · [8b5 · toutiao.com](https://www.toutiao.com/article/7719008680091419186/) · [8a1 · vramglass.com](https://vramglass.com/zh/gpu/rtx-3090?range=7) · [8b2 · vramglass.com](https://vramglass.com/zh/gpu/rtx-4090?range=1)

**F（0 / 0 / 0 / 0）** 主要是二手平台首页、汽车和显卡介绍。 [8a1 · goofish.com](https://www.goofish.com/search) · [8b3 · 58.com](https://www.58.com/sale/) · [8c1 · nvidia.cn](https://www.nvidia.cn/products/rtx-spark/)

**R（1 / 1 / 1 / 1）** 只剩海外或较旧的 4090 行情，3090 偏到汽车。 [8a1 · autohome.com.cn](https://www.autohome.com.cn/x/usedcar) · [8d1 · bestvaluegpu.com](https://bestvaluegpu.com/history/new-and-used-rtx-4090-price-history-and-specs/) · [8d2 · post.smzdm.com](https://post.smzdm.com/p/awwx8pdp/)

**独立核查** [9000 元报道的正文](https://finance.sina.com.cn/tech/roll/2026-12-08/doc-inkcmuzc3069495.shtml)讲的是以美元计价的海外个案。DS 的 [12 月 27 日汇总](https://post.smzdm.com/p/awww7xop/)未能通过独立工具再次打开，只作询价参考。不能把挂牌、回收、求购和实际成交混算，4090D 也需单列。

### 9. 近30天 vLLM、SGLang 消费卡推理有哪些值得关注的新功能？

**G（1 / 1 / 1 / 1）** vLLM Release 摘要有 Qwen4 多平台支持，SGLang 只剩通用文档。限定路径的第二次查询返回五条 December 释义等无关结果，无法说明消费卡新功能。 [9a1 · github.com](https://github.com/vllm-project/vllm/releases) · [9b1 · iciba.com](https://www.iciba.com/word?w=December) · [9d2 · github.com](https://github.com/sgl-project/sglang)

**DS（3 / 4 / 4 / 4）** 有 vLLM 0.35/0.36 和 SGLang 1.0.1 的发布摘要。能说清 SGLang Paged Experts 通过 CPU 内存等卸载专家权重、让 16 GB 5070 Ti 运行更大模型。vLLM 的具体消费卡增量证据较弱，未把未发布 PR 当正式支持。 [9c1 · newreleases.io](https://newreleases.io/project/github/vllm-project/vllm/release/v0.36.0) · [9c4 · newreleases.io](https://newreleases.io/project/github/vllm-project/vllm/release/v0.35.0) · [9d3 · newreleases.io](https://newreleases.io/project/github/sgl-project/sglang/release/v1.0.1) · [9d5 · news.cocoloop.cn](https://news.cocoloop.cn/zh-tw/2026/12/sglang-paged-experts-16gb/)

**F（0 / 0 / 0 / 0）** 两次限定路径的结果都偏到月份释义。其余是入门文档。 [9a1 · baike.baidu.com](https://baike.baidu.com/item/december/5452757) · [9b1 · baike.baidu.com](https://baike.baidu.com/item/december/5452757) · [9c1 · vllm.com.cn](https://vllm.com.cn/)

**R（0 / 0 / 0 / 0）** 两次路径限定查询都返回月份词义，剩下是框架介绍。 [9a1 · iciba.com](https://www.iciba.com/word?w=December) · [9b1 · iciba.com](https://www.iciba.com/word?w=December) · [9c1 · vllm.ai](https://vllm.ai/) · [9d1 · baike.baidu.com](https://baike.baidu.com/item/SGLang/67770676)

**独立核查** 核对 GitHub 正式发布记录。[vLLM 0.35.0](https://github.com/vllm-project/vllm/releases/tag/v0.35.0)的 Inkling 2 路径增加 Ampere、Ada 和可选 FP8 KV 缓存支持。[SGLang 1.0.0](https://github.com/sgl-project/sglang/releases/tag/v1.0.0)报告 16 GB RTX 5070 Ti 配 62 GB 主存的 Paged Experts 示例，[1.0.1](https://github.com/sgl-project/sglang/releases/tag/v1.0.1)包含 SM120 修复。没有本机跑分。

### 10. 在积极维护、能自建、支持中文的开源 Agent 记忆系统里怎么选，比较 Hindsight、Mem0 和其他候选。

**G（2 / 2 / 2 / 2）** 有 Hindsight 主项目、中文 fork 和 Mem0 开源资料，可列为候选。没有找到第三项适合比较的项目，中文 fork 也不能证明上游默认支持。 [10b3 · hindsight.ai](https://hindsight.ai/) · [10b5 · github.com](https://github.com/vulnnull/hindsight-cn) · [10c3 · mem0.aiproducthub.cn](https://mem0.aiproducthub.cn/) · [10c5 · github.com](https://github.com/mem0ai/mem0)

**DS（4 / 3 / 3 / 3）** 能比较 Mem0 的通用记忆 API、Hindsight 检索与中文配置经验和 MemOS 等替代方案。有变更记录，中文能力部分来自社区版，缺同口径近期维护与检索测试。 [10a5 · github.com](https://github.com/cdavid817/awesome-agent-tutorial/blob/a5190a7787090aee4f94c59b7bd15e878d1830d3/%E9%99%84%E5%BD%95/%E9%99%84%E5%BD%95P-%E4%B8%BB%E6%B5%81AgentMemory%E7%B3%BB%E7%BB%9F%E5%85%A8%E6%99%AF.md) · [10b2 · hindsight.vectorize.io](https://hindsight.vectorize.io/changelog) · [10b3 · github.com](https://github.com/vectorize-io/hindsight/issues/1517) · [10c5 · github.com](https://github.com/mem0ai/mem0/releases) · [10d5 · memos-docs.openmem.net](https://memos-docs.openmem.net/cn/llms.txt)

**F（1 / 2 / 2 / 1）** 找到 Hindsight、Mem0 主项目，缺维护时间与第三项中文证据。 [10b1 · github.com](https://github.com/vectorize-io/hindsight) · [10c1 · github.com](https://github.com/mem0ai/mem0)

**R（2 / 2 / 2 / 2）** 有 Hindsight、Mem0 和旁及 Zep 的介绍，缺三者中文检索和近期维护对照。 [10b2 · hackernoon.com](https://hackernoon.com/i-tested-hindsight-the-open-source-memory-layer-for-coding-agents) · [10c2 · mem0.aiproducthub.cn](https://mem0.aiproducthub.cn/) · [10d1 · 163.com](https://www.163.com/dy/article/K6UTT0AA051193U6.html)

**独立核查** 在现有自建栈上优先复用 [Hindsight](https://hindsight.ai/oss/developer/multilingual)。上游有中文示例，[12 月 22 日发布 1.4.1](https://github.com/hindsightai/hindsight/releases/tag/v1.4.1)。[Mem0](https://github.com/mem0ai/mem0)适合嵌入应用做记忆 API，[MemOS](https://github.com/MemTensor/MemOS/blob/main/README_ZH.md)可评估本地插件。MemOS 12 月发布的是插件。只看中文 README、界面或仓库星数不能证明中文召回质量。

## 复算与边界

[运行清单](runs.jsonl)保留每一次的开始时刻、状态、耗时、按排名排列的公开链接、证据长度、已返回的日期和 GroundWire 诊断。链接已裁去片段标识与部分查询参数，原文可能变化或不可访问。没有持久化网页全文、聊天内容或密钥。[人工评审](review.json)包含分项分数、受证据支持的回答、引用位置和外部核查。[统计](summary.json)可用同目录的 [Python 脚本](summarize.py)离线复算。复算只验证计分与统计，无法恢复当时的网页快照或重做语义判断。

```sh
python3 summarize.py | diff -u summary.json -
```

当次 GroundWire 二进制 SHA-256 为 `a4694a1f9689f1b68384ec4e899de4104f00b8aa6d518f629b47d51466397a8e`。题单 SHA-256 为 `b5f5cd4e63b3f5915e3cf71b1a663f92991028b35aae7c5857aca9c13f47cc8b`。
