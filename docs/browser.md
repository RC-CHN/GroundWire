# GroundWire 本地浏览器包

这是 Linux x86_64 自用的非官方打包。使用 Moltskin 的真实控制服务、原生 Linux Chromium 和独立 Python 运行环境。当前组合为 Moltskin 服务 1.0.20、[上游 Linux v1.0.8 便携包](https://github.com/yushui2022/Moltskin-Browser/releases/tag/v1.0.8) 内的 Chromium 159.0.8154.59 及 CPython 3.12。实际来源和版本见包内 `BUILD.txt`。浏览器内核采用已发布的二进制文件，没有在本机重编 Chromium。上游授权及声明保留在 `app/LICENSE`、`app/NOTICE`、`app/TRADEMARK.md`。

## 从压缩包启动

把压缩包和同名的 `.sha256` 文件放在同一目录。使用普通用户，运行环境需要兼容的 glibc、Chromium 动态库、CA 证书和可用的 Chromium 沙箱。中文渲染建议安装 CJK 字体。无需系统 Python、Node 或单独下载浏览器。

```sh
sha256sum -c groundwire-browser-linux-amd64.tar.gz.sha256
tar -xzf groundwire-browser-linux-amd64.tar.gz
./groundwire-browser-linux-amd64/start --check
./groundwire-browser-linux-amd64/start
```

自检会启动真实服务及两个临时 profile，创建空白页，用限制到这些 profile 的令牌验证页面快照和隔离上下文读取，然后关页并退出。常规启动时服务只监听 `127.0.0.1:8765`，可使用 `--port 18765` 和 `--profiles 1` 调整。终端显示的临时 `browser.env` 仅供同机可信程序使用，含控制凭据，请勿分享。使用 Ctrl+C 正常关闭。临时目录会随之清理，强制断电或 SIGKILL 可能留下数据。

## 与 GroundWire 一起使用

在 GroundWire 项目目录使用以下命令。Go 服务独立构建，压缩包内不包含 Go 二进制或用户的 `.env`。如果使用之前已构建的工作区，可省略 `make build`。

```sh
make build
./bin/groundwire-browser-linux-amd64/start --groundwire ./bin/groundwire --env-file .env
```

启动器为 Go 进程注入实际的浏览器地址、已启动的 profile ID 和受限令牌，无需手工粘贴密钥。浏览器和 Go 服务默认分别占用本机的 8765 和 8080 端口。若需要空出 8080，可在调用前设置 `GW_LISTEN=127.0.0.1:18080`。启动器会为浏览器检索、正文读取分别预留 8 秒和 12 秒的默认超时，可用 `GW_SOURCE_TIMEOUT` 和 `GW_FETCH_TIMEOUT` 覆盖。

`--env-file` 只读取简单的 `GW_NAME=value` 行，支持空行和整行注释。值按原文读取，不要加引号或使用 shell 变量展开。文件设置优先于同名环境变量。`GW_PG_PASSWORD` 和 `GW_PORT` 属于 Compose 参数，在本机联动模式忽略。需要持久索引时另设 `GW_DATABASE_URL`。没有配置文件时省略 `--env-file .env`。

在另一个终端强制用浏览器读取公开文档。如果没有配置密钥，可以省略鉴权请求头。

```sh
export GW_API_KEY="$(sed -n 's/^GW_API_KEY=//p' .env)"
curl -fsS http://127.0.0.1:8080/v1/extract \
  -H "Authorization: Bearer $GW_API_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"url":"https://kubernetes.io/docs/home/","render":"browser"}'
```

`via` 为 `moltskin` 表示正文来自真实浏览器。搜索候选来源 `so360:moltskin` 或 `bing:moltskin` 表示结果页也由浏览器读取。站点的访问限制、验证码和网络超时仍可能影响结果。

## 可选代理

默认直连。推荐先为少数检索源指定出口，保留正文池直连。以下示例使用占位地址，启动前换成自己的代理。若 `.env` 里已经设置同名变量，请直接编辑该文件。

```sh
GW_ENGINES=bing,baidu,startpage,yahoo \
GW_ENGINE_PROXIES=startpage=http://proxy.example.test:1087,yahoo=http://proxy.example.test:1087 \
GW_SOURCE_GRACE=2400ms \
./bin/groundwire-browser-linux-amd64/start --groundwire ./bin/groundwire --env-file .env
```

这套组合启动两个默认 profile 和两个检索专用 profile。启动器会核验每个专用 profile 的代理绑定，然后注入 `GW_MOLTSKIN_ENGINE_PROFILES`。各自的浏览器搜索和 Go 搜索适配器使用同一条显式路由。普通池只承担未单独配置的检索和正文。对 HTTP 专用源配置代理不会启动额外窗口。已配置全局代理时可以通过 `bing=direct` 单独恢复直连。各项用逗号分隔，代理要求无凭据的 HTTP(S) 地址和显式端口。没有配置的引擎不会被自动开启。

如需单独改用 Go HTTP 获取 Bing 网页，保持上述四源和代理设置，再加 `GW_BROWSER_ENGINES=baidu,startpage,yahoo` 和 `GW_BING_FORMAT=html`。其余三个来源及正文的浏览器策略不变。检索的实际来源可查看 `timing.sources`，正文来源看 `results[].kind`。

启动器可以多次指定 `--env-file`。后面文件的同名变量覆盖前面文件的值。可把模型和认证配置保存在 `.env`，另用 `.env.routing` 存放只对当前网络有效的路由。例如 `bin/groundwire-browser-linux-amd64/start --groundwire bin/groundwire --env-file .env --env-file .env.routing`。两个文件仅按 `GW_NAME=value` 解析，不执行 shell 代码。

### 直连主池和备用池

需要按正文域名选择出口时，保留 `GW_BROWSER_PROXY` 和 `GW_DOCUMENT_PROXY` 为空。指定 `GW_DOCUMENT_ROUTES` 和 `GW_DOCUMENT_FALLBACK_PROXY` 后，本地启动器会另建一个备用正文 profile 并检查绑定，与常规池、搜索专用 profile 分离。未明确设置的域名仍直连。外接 Moltskin 需要自行准备备用 profile，将它单独填入 `GW_MOLTSKIN_FALLBACK_PROFILE`。没有备用浏览器时，代理路由可用 Go HTTP，强制浏览器提取会返回不可用。

规则按初始导航的域名选浏览器。浏览器内部跳转和子资源仍受该 profile 的网络环境控制，域名规则不能替代网络层隔离。详细说明见[正文分域路由](search.md#正文分域路由)。

### 全局代理

`GW_BROWSER_PROXY` 只由本地浏览器启动器读取。设置后，启动器通过 Moltskin 的代理接口为本次会话注册一个代理，并在启动前验证默认池的绑定。格式为 `http://host:port`、`https://host:port` 或 `socks5://host:port`，仅支持无认证地址。端口、协议或绑定无效会中止启动。要让 Go 的搜索请求也走同一 HTTP 代理，可以在启动时设置以下变量。示例地址需要换成实际代理。

```sh
GW_BROWSER_PROXY=http://proxy.example.test:1087 \
GW_SEARCH_PROXY=http://proxy.example.test:1087 \
./bin/groundwire-browser-linux-amd64/start --groundwire ./bin/groundwire --env-file .env
```

这两项配置彼此独立。`GW_PROXY_ENGINES` 只限制 Go HTTP 搜索适配器。Go 对正文、robots、数据库、模型和 Moltskin 控制接口的请求都不使用上述代理。单独运行 Go 二进制时，浏览器出口取决于外部服务已有的 profile。

## 运行边界

- 默认新建无登录态、无代理的临时窗口。浏览器进程只继承启动器构造的精简环境，不继承用户的 API 密钥或代理变量。它使用宿主机网络，浏览器子资源和重定向不经过 GroundWire 的 HTTP 拨号检查。
- 在独立用户、隔离网络中运行。对不可信网页，应从网络层限制访问内网、云元数据与控制面。不要对外开放 8765、临时调试端口或浏览器面板。保留 Chromium 沙箱。
- 没有常驻安装、系统级配置改动或集群部署。使用宿主机上的 Go 进程与浏览器联动。容器中的 `127.0.0.1` 属于容器自身。
- 如果启动报告缺少动态库，可在解压目录运行 `ldd browser/chrome | grep 'not found'` 检查。内核不支持用户命名空间或操作系统安全策略禁止 Chromium 沙箱时，应改用支持沙箱的运行环境。

## 从源码重新打包

构建工具包括 Bash、GNU tar、gzip、Git、curl、sha256sum 和 uv。使用本地 `references/Moltskin-Browser` 仓库的 HEAD 提交，不带入未提交文件。若仓库不存在，可在 GroundWire 根目录执行以下两条命令复现当前源码版本。

```sh
git clone https://github.com/yushui2022/Moltskin-Browser.git references/Moltskin-Browser
git -C references/Moltskin-Browser checkout --detach a6269efbbcaf9c8b3e2e048e32cad39edd825051
```

```sh
make browser
make browser-check
```

构建脚本校验上游压缩包 SHA-256，从中提取原生浏览器和 Python，再根据本地提交的 `uv.lock` 安装带哈希校验的依赖。可通过 `MOLTSKIN_ARCHIVE` 指向已下载的 `Moltskin-1.0.8-Linux-x64.tar.gz`。设置 `BROWSER_OUT` 可把新版本写入另一个空目录。更新浏览器时应同时核对发布包的校验值、控制服务兼容性和沙箱状态。
