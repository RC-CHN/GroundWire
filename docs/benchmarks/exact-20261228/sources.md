# 搜索结果页对照

2026-12-28 在同一台 Linux 机器上测试，从本地 SearXNG 的配置中挑选通用网页引擎。参考版本为 `34c191342322802232b0769e07c3bf5c48e22a93`。GroundWire 直接访问公开搜索表单，无需运行 SearXNG，也无需购买搜索 API。实际测试用的是 Moltskin 1.0.20 和 Chromium 159.0.8154.59。

## 从 34 家网页初筛

用固定公开检索词 `Python asyncio TaskGroup`，每个入口一次正常导航，分别在 1.5、4、8 秒内检查可见链接。找到相关链接、明显的拒绝状态或验证页就停止观察。各源提前分配一个出口，没有对验证页轮换出口。360 在之前的直连测试中已进入验证页，本轮未再请求。未覆盖需要密钥的 API、专门的图片、新闻和学术搜索等来源。

| 出口 | 出现不同主机的相关文字链接 | 其他观察 |
|---|---|---|
| [直连 6 家](survey-direct.jsonl) | Bing、夸克、Naver | 搜狗和 Yandex 疑似验证页。百度的目标网址存放在结果属性，通用链接检测漏掉。夸克后续测试进入验证页，停止使用。 |
| [授权代理 28 家](survey-other.jsonl) | Brave、Yahoo、Startpage、PrivacyWall、ABC Nyheter、SearchMySite、Reloado | Google 的中转链接最初未被统计。DuckDuckGo 为 202。Yep、Fireball、Fastbot、Yioop、Xonaly、Zapmeta 为 403。Mojeek 疑似验证页。其余页面状态及零匹配记录见原表。 |

这些数字只表示初筛时在站外链接的文字里见到 Python、asyncio 或 TaskGroup。广告、站内子域、跳转链接会高估数量，异步页面和链接包装会低估数量。具体可用性需要按引擎解析和检查目标。

## Go HTTP 网页和 Moltskin 同题对照

每对请求使用相同出口、公开表单、参数、CSS 选择器和 8 秒上限。Go 读取初始 HTML，Moltskin 读取实际 DOM。这里只算通过地址校验的去重链接，未抓正文、未调用模型。Bing HTTP 用 HTML。直连允许一次精确匹配的中国站跳转。其余 HTTP 测试不跟随重定向。浏览器有不同的网络栈、跳转和脚本执行行为，因此差异不能都解释成 JavaScript 渲染。

第一题为 `Python asyncio TaskGroup documentation`，第二题为 `故宫博物院 午门 参观入口`。第一题没有可用候选的一侧停止，第二题对应的横线表示未测。官网按 `python.org` 和 `dpm.org.cn` 含子域计数。表内数字依次为英文题和中文题。

| 搜索源 | 出口 | HTTP 候选 | Moltskin 候选 | Moltskin 命中官网 | 观察 |
|---|---|---:|---:|---:|---|
| [Bing](matrix-extra.jsonl) | 直连 | 10 / 10 | 10 / 10 | 2/2 | HTTP 分别耗时 403 毫秒和 272 毫秒，浏览器 1766、2676 毫秒。两边都未命中具体关键词，官网自身不足以证明相关性。 |
| [百度](matrix-direct.jsonl) | 直连 | 0 / — | 8 / 7 | 2/2 | 两题分别有 4、3 条命中关键词。中文摘要偏短。 |
| [Startpage](matrix-other.jsonl) | 代理 | 0 / — | 10 / 10 | 2/2 | 两题有 9、8 条命中关键词，均有 10 条至少 40 字的摘要。 |
| [Yahoo](matrix-verified.jsonl) | 代理 | 0 / — | 7 / 7 | 2/2 | 排除无法还原目标的中转域。HTTP 对照未拿到响应，早期测试为 307。 |
| [Google](google-refresh.jsonl) | 代理 | 0 / — | 1 / 1 | 0/2 | 两题分别只有一次 302 给出目标，其余中转返回 200，无法确认最终地址。 |
| [ABC Nyheter](matrix-extra.jsonl) | 代理 | 10 / 10 | 10 / 10 | 2/2 | 两种方法均命中官网。只在公开题测试。 |
| [SearchMySite](matrix-extra.jsonl) | 代理 | 1 / 3 | 1 / 3 | 0/2 | 两边都没有命中关键词。 |
| [Reloado](matrix-other.jsonl) | 代理 | 2 / 1 | 2 / 1 | 0/2 | 两边都没有命中关键词。 |
| [Naver](matrix-direct.jsonl) | 直连 | 0 / — | 0 / — | 0/1 | 初筛能看到链接，当前选择器未稳定提取。 |
| [Brave](matrix-other.jsonl) | 代理 | 0 / — | 0 / — | 0/1 | 可见标题含不可直接引用的站内中转。 |
| [PrivacyWall](matrix-other.jsonl) | 代理 | 0 / — | 0 / — | 0/1 | HTTP 返回 429，停止后续题。 |

保留了调试前后的记录。Bing [未处理地区跳转时](matrix-direct.jsonl) HTTP 返回 302。Yahoo [最初的测量](matrix-other.jsonl)计入部分跟踪链接，表中采用修正后的独立复测。Google 依次检查了[本机域名校验](google-resolved.jsonl)、[专用 profile](google-profile.jsonl)、[中转定位](matrix-verified.jsonl)、[等待目标填充](matrix-google.jsonl)和[标准即时刷新](google-refresh.jsonl)。没有执行中转页脚本。计分表仅采用明确目标的结果。网页可能随时间、地区和会话而变化。

## 四源组合中各源的实际贡献

下表基于[校验后的 Moltskin 组](verified-test.jsonl) 12 道题。成功表示首次请求返回候选，其他 4 次为达到等待上限后取消。网页结果按规范化 URL 跨源合并，所以同一条证据可能归于多个来源。

| 来源 | 成功题数 | 原始候选合计 | 成功时中位毫秒 | 进入前五的题数 | 贡献命中证据的题数 | 贡献正文命中的题数 |
|---|---:|---:|---:|---:|---:|---:|
| Bing | 11 | 110 | 637 | 10 | 8 | 8 |
| 百度 | 12 | 102 | 905 | 5 | 5 | 5 |
| Startpage | 10 | 99 | 1014.5 | 9 | 8 | 7 |
| Yahoo | 11 | 75 | 1645 | 10 | 8 | 7 |

## 重测

在仓库根目录准备好本地浏览器包。下面的示例只使用公开题，替换代理地址后按需执行。站点出现限制时停止对该源的测试。不要用初筛脚本存放私有检索词。

```sh
make sourcecheck
python3 -B scripts/survey_sources.py direct --only bing,baidu
GW_BENCH_PROXY=http://proxy.example.test:1087 python3 -B scripts/survey_sources.py other --only google,startpage
GW_BENCH_ENGINE_PROXIES=startpage=http://proxy.example.test:1087,yahoo=http://proxy.example.test:1087 \
  python3 -B scripts/bench_browser.py --sections candidates --engines bing,baidu,startpage,yahoo
```

实际代理地址只从环境读取。两侧都不接受客户端提供的任意网址。参见[原词回放及正文效果](README.md)和[按来源配置](../../operations.md)。
