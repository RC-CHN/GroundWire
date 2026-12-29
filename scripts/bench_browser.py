"""Opt-in live test of the local Linux bundle. Emits JSONL without credentials or page bodies."""

import argparse
import concurrent.futures
import contextlib
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
BUNDLE = ROOT / "bin/groundwire-browser-linux-amd64"
sys.path.insert(0, str(ROOT / "packaging/browser"))
from service import API, RejectRedirect, browser_proxy, env_file, stop  # noqa: E402

# Each paired request explicitly selects its renderer and bypasses GroundWire's page cache.
PAGES = [
    ("python", "https://docs.python.org/3/", "library reference"),
    ("k8s-zh", "https://kubernetes.io/zh-cn/docs/concepts/workloads/pods/", "容器"),
    ("go", "https://go.dev/doc/effective_go", "formatting"),
    (
        "mdn",
        "https://developer.mozilla.org/zh-CN/docs/Web/JavaScript/Reference/Global_Objects/Promise",
        "promise",
    ),
    ("rfc", "https://www.rfc-editor.org/rfc/rfc9110.html", "semantics"),
    ("vue", "https://cn.vuejs.org/guide/introduction.html", "响应式"),
    ("docker", "https://docs.docker.com/get-started/docker-overview/", "container"),
    ("un", "https://www.un.org/zh/about-us", "联合国"),
    ("react", "https://react.dev/learn", "component"),
    ("rust", "https://doc.rust-lang.org/book/ch01-00-getting-started.html", "rust"),
    ("k3s", "https://docs.k3s.io/", "kubernetes"),
    ("js", "https://quotes.toscrape.com/js/", "einstein"),
]
DIVERSE = [
    ("nasa", "https://science.nasa.gov/mars/moons/", "phobos"),
    ("museum", "https://www.dpm.org.cn/Visit.html", "午门"),
    ("github", "https://github.com/golang/go", "go programming language"),
    ("runoob", "https://www.runoob.com/go/go-tutorial.html", "go 语言"),
    ("hn", "https://news.ycombinator.com/", "points"),
    ("wiki", "https://en.wikipedia.org/wiki/Mars", "solar system"),
]
QUERIES = [
    (
        "zh-CN",
        "Kubernetes 就绪探针 readinessProbe",
        "balanced",
        "kubernetes.io",
        "readiness|就绪",
    ),
    (
        "en-US",
        "Python asyncio TaskGroup documentation",
        "balanced",
        "python.org",
        "taskgroup",
    ),
    ("zh-CN", "Vue 组合式 API ref 响应式基础", "fast", "vuejs.org", "响应式|reactiv"),
    (
        "en-US",
        "K3s installation requirements",
        "balanced",
        "k3s.io",
        "requirements|hardware",
    ),
    (
        "zh-CN",
        "联合国 可持续发展目标 17个目标",
        "balanced",
        "un.org",
        "可持续发展|sustainable development",
    ),
    ("en-US", "HTTP Semantics RFC 9110", "deep", "rfc-editor.org", "9110"),
]
GENERAL = [
    ("zh-CN", "故宫博物院 午门 参观入口", "balanced", "dpm.org.cn", "午门"),
    (
        "en-US",
        "NASA Mars moons Phobos and Deimos",
        "balanced",
        "nasa.gov",
        "phobos|deimos",
    ),
    (
        "zh-CN",
        "巴黎奥运会 2024 吉祥物 弗里吉",
        "balanced",
        "olympics.com",
        "弗里吉|phryge",
    ),
    (
        "en-US",
        "Van Gogh The Starry Night 1889 MoMA",
        "balanced",
        "moma.org",
        "starry night|星月夜",
    ),
]
BLOCK = re.compile(
    r"403 forbidden|security defense enabled|verify you are human|请进行安全验证|访问验证|just a moment\.\.\.",
    re.I,
)


_output = threading.Lock()


def emit(stage, **values):
    with _output:
        print(json.dumps({"stage": stage, **values}, ensure_ascii=False), flush=True)


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def wait_for(proc, ready):
    for _ in range(240):
        if proc.poll() is not None:
            raise RuntimeError(f"service exited with code {proc.returncode}")
        if ready():
            return
        time.sleep(0.2)
    raise TimeoutError("service startup timed out")


class Client:
    def __init__(self, port, token):
        self.url = f"http://127.0.0.1:{port}"
        self.headers = {
            "Content-Type": "application/json",
            "Authorization": "Bearer " + token,
        }

    def request(self, path, body=None):
        start = time.monotonic()
        req = urllib.request.Request(
            self.url + path,
            data=None if body is None else json.dumps(body).encode(),
            headers=self.headers,
        )
        op = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), RejectRedirect()
        )
        try:
            with op.open(req, timeout=40) as resp:
                data = json.load(resp)
                status = resp.status
        except urllib.error.HTTPError as e:
            with e:
                data = json.load(e)
                status = e.code
        except (TimeoutError, OSError) as e:
            data = {"error": type(e).__name__}
            status = 0
        return data, {
            "ms": round((time.monotonic() - start) * 1000),
            "status": status,
            "error": data.get("error"),
        }

    def page(self, case, mode):
        name, url, key = case
        doc, stats = self.request("/v1/extract", {"url": url, "render": mode})
        text = doc.get("text", "")
        title = doc.get("title", "")
        marked = bool(BLOCK.search(title + " " + text[:500]))
        via = doc.get("via")
        return dict(
            name=name,
            mode=mode,
            via=via,
            chars=len(text),
            title=title[:90],
            links=len(doc.get("links", [])),
            truncated=doc.get("truncated", False),
            blocked=marked,
            trace=doc.get("fetch_trace"),
            hit=key.casefold() in text.casefold()
            and not marked
            and via == {"browser": "moltskin", "http": "http"}.get(mode, via),
            **stats,
        )

    def search(self, case, log):
        lang, query, mode, domain, pattern = case
        cursor = log.stat().st_size
        data, stats = self.request(
            "/v1/search", dict(query=query, mode=mode, language=lang, limit=3)
        )
        rows = []
        for row in data.get("results", []):
            host = urllib.parse.urlsplit(row["url"]).hostname or ""
            body = row["evidence"]
            rows.append(
                dict(
                    host=host,
                    kind=row["kind"],
                    sources=row["sources"],
                    chars=len(body),
                    title=row["title"][:85],
                    expected_host=(host == domain or host.endswith("." + domain)),
                    marker=bool(re.search(pattern, body, re.I)),
                    blocked=bool(BLOCK.search(body)),
                )
            )
        with log.open("rb") as stream:
            stream.seek(cursor)
            trace = stream.read()
        emit(
            "search",
            dom_reads=trace.count(b'/pages/evaluate HTTP/1.1" 200'),
            snapshots=trace.count(b'/pages/snapshot HTTP/1.1" 200'),
            query=query,
            lang=lang,
            returned_language=data.get("language"),
            mode=mode,
            results=rows,
            warnings=data.get("warnings", []),
            **stats,
        )


def synthetic(api, token, profile, index):
    # No external site is involved. A fresh blank tab renders a distinct 9k-character document.
    path = f"profiles/{profile}/pages"
    tab = api.request(path, token, {"url": "about:blank", "background": True})[
        "target_id"
    ]
    try:
        marker = f"GW-{index:03d}"
        text = marker + "起点" + ("abc中文1234" * 1000) + "终点" + marker
        expr = (
            "document.body.textContent="
            + json.dumps(text, ensure_ascii=False)
            + "; document.body.textContent.length"
        )
        api.request(
            path + "/evaluate",
            token,
            {"target_id": tab, "expression": expr, "isolated": True},
        )
        parts = []
        offset = 0
        for _ in range(5):
            s = api.request(
                path + "/snapshot",
                token,
                {"target_id": tab, "include_text": True, "text_offset": offset},
            )
            parts.append(s["text"])
            offset = s.get("next_text_offset")
            if offset is None:
                break
        return {"exact": "".join(parts) == text, "parts": len(parts)}
    finally:
        api.request(path + "/" + tab, token, method="DELETE")


def landing(api, token, profile, name, url):
    """Observe a single normal search page without clicking or retrying."""
    path = f"profiles/{profile}/pages"
    started = time.monotonic()
    tab = api.request(path, token, {"url": url, "background": True})["target_id"]
    # Run exactly the bundled project selectors. Report aggregate facts only.
    selectors = (
        (ROOT / "internal/web/results.js")
        .read_text()
        .replace("/*definitions*/", (ROOT / "internal/web/results.json").read_text())
    )
    expression = """(() => {
        const rows = (%s);
        return {host: location.hostname, status:performance.getEntriesByType('navigation')[0]?.responseStatus,
          ready:document.readyState, matches:rows.items.length, title:document.title.slice(0,80),
          expectedPath:rows.path === '/s' || rows.path === '/search'};
        })()""" % selectors.strip()
    try:
        for delay in (1, 5, 8):
            time.sleep(max(0, started + delay - time.monotonic()))
            try:
                r = api.request(
                    path + "/evaluate",
                    token,
                    {"target_id": tab, "expression": expression, "isolated": True},
                    timeout=5,
                )["result"]
            except (OSError, RuntimeError) as exc:
                emit("landing", name=name, at=delay, error=type(exc).__name__)
                break
            emit("landing", name=name, at=delay, **r)
            if (
                r.get("matches")
                or r.get("status", 0) >= 400
                or BLOCK.search(r.get("title", ""))
            ):
                break
    finally:
        api.request(path + "/" + tab, token, method="DELETE")


def stream_cases(client, gap):
    """Fixed public queries. Only emit timings, acquisition method and language lanes."""
    cases = [
        dict(query="Go release notes 1.26", mode="balanced", language="en-US"),
        dict(
            query="开源 数据库 发布",
            language="zh-CN",
            mode="balanced",
            search_languages=["zh-CN", "en-US"],
            translations={"en-US": "open source database release news"},
            freshness="7d",
            timezone="Asia/Shanghai",
        ),
        dict(query="earthquake report", mode="fast", language="en-US", freshness="48h"),
        dict(
            query="open source releases",
            mode="balanced",
            language="en-US",
            after="2026-01-01",
        ),
    ]
    op = urllib.request.build_opener(urllib.request.ProxyHandler({}), RejectRedirect())
    for i, case in enumerate(cases, 1):
        if i > 1:
            time.sleep(gap)
        req = urllib.request.Request(
            client.url + "/v1/search/stream",
            headers=client.headers,
            data=json.dumps(dict(case, limit=5)).encode(),
        )
        t = time.monotonic()
        final = False
        try:
            with op.open(req, timeout=40) as resp:
                for line in resp:
                    if not line.startswith(b"data: "):
                        continue
                    data = json.loads(line[6:])
                    final = "timing" in data
                    rows = data.get("results", [])
                    emit(
                        "stream",
                        case=i,
                        event="final" if final else "preview",
                        ms=round(1000 * (time.monotonic() - t)),
                        language=data.get("language"),
                        counts=len(rows),
                        bodies=sum(r["kind"] != "snippet" for r in rows),
                        browser_bodies=sum(r["kind"] == "moltskin" for r in rows),
                        dates=sum(bool(r.get("published")) for r in rows),
                        lanes=sorted(
                            {
                                lang
                                for r in rows
                                for lang in r.get("matched_languages", [])
                            }
                        ),
                        warnings=data.get("warnings", []),
                        timing=data.get("timing"),
                    )
        except (OSError, ValueError) as exc:
            emit("stream_error", case=i, error=type(exc).__name__)
        if not final:
            emit("stream_missing_final", case=i)


def sample(api, settings, client, sections, args, log):
    profiles = settings["GW_MOLTSKIN_PROFILES"].split(",")
    dedicated = list(bindings(settings).values())
    if settings.get("GW_MOLTSKIN_FALLBACK_PROFILE"):
        dedicated.append(settings["GW_MOLTSKIN_FALLBACK_PROFILE"])
    token = settings["GW_MOLTSKIN_KEY"]

    def tabs():
        return [
            len(api.request(f"profiles/{p}/pages", token)["pages"])
            for p in profiles + dedicated
        ]

    before = tabs()
    emit("tabs", when="start", counts=before)
    if "documents" in sections:
        cases = list(reversed(PAGES + DIVERSE))
        with concurrent.futures.ThreadPoolExecutor(6) as pool:
            for i in range(0, len(cases), 6):
                jobs = [
                    pool.submit(client.page, case, "auto") for case in cases[i : i + 6]
                ]
                for job in jobs:
                    result = job.result()
                    result.pop("title")
                    emit("document", **result)
    if "stream" in sections:
        stream_cases(client, args.gap)
    if "eval" in sections:
        from eval_search import evaluate, read_cases

        cases = read_cases(args.cases, args.split, args.private_queries)
        if not all(c.get("query") for c in cases):
            raise ValueError("A digest-only benchmark needs --private-queries")
        evaluate(client, cases, args.gap, emit, args.review)
    if "native" in sections:
        t = time.monotonic()
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            jobs = [
                pool.submit(synthetic, api, token, p, i)
                for i, p in enumerate(profiles * 5)
            ]
            checks = [j.result() for j in jobs]
        emit(
            "native",
            total=len(checks),
            exact=sum(c["exact"] for c in checks),
            snapshots=sum(c["parts"] for c in checks),
            ms=round(1000 * (time.monotonic() - t)),
            tabs=tabs(),
        )
    for group, cases in [("pages", PAGES), ("diverse", DIVERSE)]:
        if group not in sections:
            continue
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            for idx in range(0, len(cases), 2):
                for turn in range(2):
                    jobs = [
                        pool.submit(
                            client.page,
                            case,
                            ("browser", "http")[(j + turn + args.reverse) % 2],
                        )
                        for j, case in enumerate(cases[idx : idx + 2])
                    ]
                    for job in jobs:
                        emit("page", **job.result())
    if "landing" in sections:
        selected = {
            v.strip().split(":")[0] for v in (args.engines or "bing,so360").split(",")
        }
        paths = {
            "bing": "https://www.bing.com/search?mkt=zh-CN&q=Python+tutorial&setlang=zh-CN",
            "so360": "https://www.so.com/s?q=Python+tutorial",
        }
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            jobs = [
                pool.submit(
                    landing,
                    api,
                    token,
                    bindings(settings).get(name, profiles[i]),
                    name,
                    target,
                )
                for i, (name, target) in enumerate(paths.items())
                if name in selected
            ]
            for job in jobs:
                job.result()
    if "recovery" in sections:
        # One hydrated page and one page previously seen as a navigation shell.
        for case in (PAGES[-1], DIVERSE[2]):
            emit("recovery", **client.page(case, "auto"))
    if "search" in sections:
        queries = {"core": QUERIES, "general": GENERAL, "all": GENERAL + QUERIES}[
            args.queries
        ]
        for i, q in enumerate(queries):
            if i:
                time.sleep(args.gap)
            client.search(q, log)
    if "concurrency" in sections:
        cases = [PAGES[i] for i in (0, 1, 6, 8)]
        t = time.monotonic()
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            batch = list(pool.map(lambda case: client.page(case, "browser"), cases))
        emit(
            "concurrency",
            ms=round(1000 * (time.monotonic() - t)),
            requests=batch,
            tabs=tabs(),
        )
    if "cache" in sections:
        for _ in range(2):
            emit("cache", **client.page(PAGES[0], "auto"))
    if "map" in sections:
        for name, url, _ in (PAGES[3], PAGES[-1]):
            doc, stats = client.request("/v1/map", {"url": url, "render": "browser"})
            links = doc.get("links", [])
            origin = urllib.parse.urlsplit(doc.get("url", url))[:2]
            emit(
                "map",
                name=name,
                links=len(links),
                unique=len(set(links)),
                same_origin=all(urllib.parse.urlsplit(s)[:2] == origin for s in links),
                **stats,
            )
    time.sleep(0.5)
    after = tabs()
    emit("tabs", when="end", counts=after, unchanged=before == after)


def bindings(settings):
    return dict(
        pair.split("=", 1)
        for pair in settings.get("GW_MOLTSKIN_ENGINE_PROFILES", "").split(",")
        if pair
    )


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--profiles", type=int, choices=range(1, 9), default=2)
    ap.add_argument(
        "--render-policy",
        choices=["browser-first", "http-first", "adaptive"],
        default="browser-first",
    )
    ap.add_argument("--fetch-timeout", default="12s")
    ap.add_argument("--engines", help="set the search source list for this run only")
    ap.add_argument("--browser-engines", default="auto")
    ap.add_argument("--bing-format", choices=("html", "rss"), default="rss")
    ap.add_argument(
        "--fetch-grace",
        help="balanced grace after collecting relevant pages, e.g. 850ms or 0",
    )
    ap.add_argument("--balanced-fetch", default="4500ms")
    ap.add_argument("--source-grace", default="1200ms")
    ap.add_argument("--cases", type=Path)
    ap.add_argument(
        "--private-queries",
        type=Path,
        help="approved queries in a local JSON array, matched by digest",
    )
    ap.add_argument(
        "--review",
        type=Path,
        help="new private file for manual review of evaluation evidence",
    )
    ap.add_argument("--split", choices=("dev", "test"), default="dev")
    ap.add_argument("--binary", type=Path, default=ROOT / "bin/groundwire")
    ap.add_argument("--sections", default="native,pages,search,concurrency,cache")
    ap.add_argument(
        "--reverse", action="store_true", help="swap the first renderer in each pair"
    )
    ap.add_argument("--queries", choices=("core", "general", "all"), default="core")
    ap.add_argument(
        "--gap",
        type=int,
        default=1,
        help="seconds between completed search and next query",
    )
    ap.add_argument(
        "--env-file",
        type=Path,
        help="use only GW_EMBED_* and GW_RERANK_* from this file",
    )
    args = ap.parse_args()
    proxy = os.environ.get("GW_BENCH_PROXY", "")
    routes = os.environ.get("GW_BENCH_ENGINE_PROXIES", "")
    if proxy:
        if browser_proxy(proxy)["protocol"] not in {"http", "https"}:
            ap.error("GW_BENCH_PROXY must be an HTTP(S) proxy")
    if args.gap < 1:
        ap.error("gap should be positive")
    sections = set(args.sections.split(","))
    if "candidates" in sections:
        if len(sections) != 1 or not args.engines:
            ap.error("candidates requires --engines and a separate run")
        args.browser_engines = ",".join(
            item.strip().split(":")[0] for item in args.engines.split(",")
        )
    if "eval" in sections and not args.cases:
        ap.error("eval needs --cases")
    if sections - {
        "stream",
        "documents",
        "eval",
        "candidates",
        "recovery",
        "native",
        "pages",
        "search",
        "concurrency",
        "cache",
        "map",
        "diverse",
        "landing",
    }:
        ap.error("unknown section")
    settings = {
        k: v
        for k, v in env_file(args.env_file).items()
        if k.startswith(("GW_EMBED_", "GW_RERANK_"))
    }
    with (
        tempfile.TemporaryDirectory(prefix="gw-bench-") as tmp,
        contextlib.ExitStack() as stack,
    ):
        base = Path(tmp)
        port = free_port()
        log = base / "browser.log"
        out = stack.enter_context(log.open("w"))
        started = time.monotonic()
        fallback = os.environ.get("GW_BENCH_DOCUMENT_FALLBACK_PROXY", "")
        app = subprocess.Popen(
            [
                str(BUNDLE / "start"),
                "--port",
                str(port),
                "--profiles",
                str(args.profiles),
            ],
            env={
                "PATH": os.defpath,
                "TMPDIR": tmp,
                "GW_BROWSER_PROXY": proxy,
                "GW_DOCUMENT_FALLBACK_PROXY": fallback,
                "GW_DOCUMENT_ROUTES": os.environ.get("GW_BENCH_DOCUMENT_ROUTES", ""),
                "GW_ENGINE_PROXIES": routes,
                "GW_BROWSER_ENGINES": args.browser_engines,
                **({"GW_ENGINES": args.engines} if args.engines else {}),
            },
            stdout=out,
            stderr=subprocess.STDOUT,
        )
        stack.callback(stop, app)
        wait_for(app, lambda: "Temporary GroundWire settings:" in log.read_text())
        cfg = env_file(next(base.glob("gw-browser-*/browser.env")))
        api = API(port)
        version = api.request("health")["version"]
        dedicated = bindings(cfg)
        selected = dict(
            (k.strip(), v.strip())
            for k, v in (p.split("=", 1) for p in routes.split(",") if p)
        )
        expected = {pid: bool(proxy) for pid in cfg["GW_MOLTSKIN_PROFILES"].split(",")}
        expected.update({pid: selected[k] != "direct" for k, pid in dedicated.items()})
        if fallback:
            expected[cfg["GW_MOLTSKIN_FALLBACK_PROFILE"]] = True
        for profile, proxied in expected.items():
            info = api.request("profiles/" + profile, cfg["GW_MOLTSKIN_KEY"])
            if bool((info.get("proxy") or {}).get("id")) != proxied:
                raise RuntimeError("unexpected browser profile routing")
        chrome = subprocess.check_output(
            [str(BUNDLE / "browser/chrome"), "--version"], text=True
        ).strip()
        emit(
            "startup",
            version=version,
            engine=chrome,
            ms=round(1000 * (time.monotonic() - started)),
            embed=bool(settings.get("GW_EMBED_URL")),
            rerank=bool(settings.get("GW_RERANK_URL")),
            proxy=bool(proxy),
            engine_proxies=sorted(k for k, v in selected.items() if v != "direct"),
            direct=sorted(k for k, v in selected.items() if v == "direct"),
            engines=args.engines,
            source_grace=args.source_grace,
            balanced_fetch=args.balanced_fetch,
            document_proxy=bool(os.environ.get("GW_BENCH_DOCUMENT_PROXY")),
            document_fallback=bool(fallback),
            profiles=args.profiles,
            fetch_timeout=args.fetch_timeout,
            render_policy=args.render_policy,
            fetch_grace=args.fetch_grace,
            browser_engines=args.browser_engines,
            bing_format=args.bing_format,
        )
        gw_port = free_port()
        key = secrets.token_hex(24)
        client = Client(gw_port, key)
        env = {
            "PATH": os.defpath,
            "GW_LISTEN": f"127.0.0.1:{gw_port}",
            "GW_API_KEY": key,
            "GW_LANGUAGE": "zh-CN",
            "GW_SOURCE_TIMEOUT": "8s",
            "GW_BALANCED_FETCH_TIMEOUT": args.balanced_fetch,
            "GW_DOCUMENT_PROXY": os.environ.get("GW_BENCH_DOCUMENT_PROXY", ""),
            "GW_SOURCE_GRACE": args.source_grace,
            "GW_FETCH_TIMEOUT": args.fetch_timeout,
            "GW_RENDER_POLICY": args.render_policy,
            "GW_BROWSER_ENGINES": args.browser_engines,
            "GW_BING_FORMAT": args.bing_format,
            "GW_SEARCH_PROXY": proxy,
            **settings,
            **cfg,
        }
        if args.fetch_grace is not None:
            env["GW_FETCH_GRACE"] = args.fetch_grace
        if args.engines:
            env["GW_ENGINES"] = args.engines
        if "candidates" in sections:
            subprocess.run([str(ROOT / "bin/sourcecheck")], env=env, check=True)
            stop(app)
            emit("shutdown", browser_exit=app.returncode)
            return
        gw = subprocess.Popen(
            [str(args.binary.resolve())],
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        stack.callback(stop, gw)
        wait_for(gw, lambda: client.request("/readyz")[1]["status"] == 200)
        sample(api, cfg, client, sections, args, log)
        stop(gw)
        stop(app)
        logs = log.read_text()
        opens = len(re.findall(r'POST \S+/pages HTTP/1\.1" 201', logs))
        closes = len(re.findall(r'DELETE \S+/pages/\S+ HTTP/1\.1" 200', logs))
        emit(
            "shutdown",
            opened=opens,
            closed=closes,
            profiles_stopped=logs.count('stop HTTP/1.1" 200'),
            dedicated_tabs={
                k: logs.count(f'/profiles/{pid}/pages HTTP/1.1" 201') - 1
                for k, pid in dedicated.items()
            },
            gw_exit=gw.returncode,
            browser_exit=app.returncode,
        )


if __name__ == "__main__":
    main()
