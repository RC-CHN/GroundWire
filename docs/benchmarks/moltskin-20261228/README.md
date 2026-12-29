# Moltskin 与 1087 出口对比

2026-12-28，Linux x86_64，Moltskin 1.0.20，Chromium 159.0.8154.59。下表保留首次实现的基线，后续代码变动会影响复测。每轮新建两个临时 profile。搜索开启内网 embedding 和 rerank，关闭本地索引，8 秒搜索源超时，12 秒正文预算，默认浏览器优先。代理组给浏览器和 Go 搜索适配器设置同一 HTTP 代理。Go 的 robots.txt、HTTP 正文请求和内网服务保持直连。

| 对比项 | 直连 | 1087 |
|---|---:|---:|
| 10 题中前三条有含关键词的正文 | 3 | 7 |
| 前三条有预先指定的参考域名 | 1 | 5 |
| 指定域名的正文也含关键词 | 1 | 3 |
| 成功查询的耗时中位数 | 9.86 s | 12.02 s |
| 18 个页面中强制浏览器提取命中正文标记 | 13 | 13 |
| 两组都命中的 11 页浏览器耗时中位数 | 2.69 s | 3.54 s |
| 总 PSS 采样中位数 / 最大值，MiB | 845 / 1148 | 1001 / 1105 |

10 题顺序相同，每题完成后等待 15 秒，包含 8 条 balanced、1 条 fast、1 条 deep。fast 按设计只取摘要。参考域名和关键词在脚本里预定义，衡量覆盖，无法判断回答是否正确。顺序测试的结果会受冷却、站点内容和网络波动影响。代理组成功查询包括故宫、火星卫星、巴黎奥运吉祥物、Python、K3s、联合国和 RFC 9110，梵高、Kubernetes、Vue 仍无可用结果。

- 代理组 21 条候选中，12 条来自 360 浏览器页，9 条来自 Bing 浏览器页。最终 11 条取到浏览器正文，3 条来自 HTTP 正文，7 条保留搜索摘要。
- 直接观察一次 Python tutorial，直连 Bing 落在 cn.bing.com，代理落在 www.bing.com。两组第 8 秒均返回 HTTP 200 且旧选择器提取 0 条。360 分别在第 1 秒和第 5 秒观察到 3 条。503 表示所有搜索源不可用，包含冷却中的来源，不能据此认定上游返回 403。
- JS 示例页用 HTTP 只得 22 字符，浏览器得到 1499 字符并含目标词。GitHub 示例页相反，浏览器只有 15 字符，HTTP 有 2414 字符。部分测试在直连 robots.txt 检查阶段失败。强制提取绕过正文缓存，两种模式仍受 robots 约束。
- 三轮各 10 个独立标签页，90 次分页快照拼接准确。四并发提取各轮命中 4、3、4 页。Python 文档重复读取耗时均降至 7 ms。两轮 map 分别返回 MDN 41 个、JS 页 3 个不重复同源链接。五轮共打开及关闭 180 个标签页，每轮前后每个 profile 均保留一个空白页。进程退出码均为 0。
- [逐项脱敏记录](runs.jsonl) 的 run 1 是快速探索轮，6 题间隔 1 秒，仅 1 题有结果，未计入对比。run 2、3 是直连与代理主轮，4、5 是额外六页和搜索页观察。dom_reads 统计成功调用 evaluate 的次数。[内存记录](pss.csv) 取主轮中各连续 40 次约 3 秒间隔的进程 PSS，含控制服务、浏览器和 Go，排除远端模型。代理组同时从本地 TCP 连接确认了浏览器与 Go 均使用指定代理。

## 复测

按[本地包说明](../../browser.md)准备浏览器并运行 make build。脚本仅从 .env 加载模型变量。不启用模型时可省略 --env-file。替换示例代理地址。

```sh
python3 -B scripts/bench_browser.py --env-file .env
for proxy in '' 'http://proxy.example.test:1087'; do
  GW_BENCH_PROXY="$proxy" python3 -B scripts/bench_browser.py --env-file .env \
    --reverse --queries all --gap 15 --sections native,pages,search,concurrency,cache,map
  GW_BENCH_PROXY="$proxy" python3 -B scripts/bench_browser.py --sections diverse,landing
done
```
