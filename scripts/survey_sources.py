"""One fixed public web search per selected site. No clicks or automatic retries."""

import argparse
import concurrent.futures
import contextlib
import os
from pathlib import Path
import subprocess
import tempfile
import time

from bench_browser import API, BUNDLE, emit, env_file, free_port, stop, wait_for

# Public web forms only, independent of SearXNG's server-side transports.
DIRECT = {
    "bing": "www.bing.com/search?mkt=zh-CN&setlang=zh-CN&q=",
    "baidu": "www.baidu.com/s?wd=",
    "sogou": "www.sogou.com/web?query=",
    "quark": "quark.sm.cn/s?q=",
    "naver": "search.naver.com/search.naver?query=",
    "yandex": "yandex.com/search/?text=",
}
OTHER = {
    "google": "www.google.com/search?q=",
    "duckduckgo": "html.duckduckgo.com/html/?q=",
    "brave": "search.brave.com/search?q=",
    "yahoo": "search.yahoo.com/search?p=",
    "mojeek": "www.mojeek.com/search?q=",
    "startpage": "www.startpage.com/sp/search?query=",
    "qwant": "www.qwant.com/?t=web&q=",
    "yep": "yep.com/web?q=",
    "swisscows": "swisscows.com/en/web?query=",
    "dogpile": "www.dogpile.com/serp?q=",
    "privacywall": "www.privacywall.org/search/secure/?q=",
    "luxxle": "luxxle.com/luxweb?q=",
    "fireball": "fireball.com/search?q=",
    "searchrockit": "searchrockit.com/results/web?q=",
    "resulthunter": "resulthunter.com/search?q=",
    "wiby": "wiby.me/?q=",
    "abcnyheter": "startsiden.abcnyheter.no/sok/?q=",
    "authentic": "authentic.inbeta.cc/?q=",
    "fastbot": "fastbot.de/search?q=",
    "fynd": "fynd.bot/?search=",
    "gabanza": "www.gabanza.com/search?query=",
    "kukei": "kukei.eu/?q=",
    "searchmysite": "searchmysite.net/search/?q=",
    "unobtanium": "unobtanium.rocks/search?search=",
    "reloado": "reloado.com/search?q=",
    "xonaly": "xonaly.com/?query=",
    "yioop": "yioop.com/?q=",
    "zapmeta": "www.zapmeta.com/search?q=",
}
QUERY = "Python+asyncio+TaskGroup"
# This measures discoverability in a rendered page. Text links are not
# necessarily organic hits. Count distinct off-site links and known destinations.
CHECK = r"""(() => {
 const title = document.title || '';
 const blocked = /captcha|verify you are|are you a robot|just a moment|unusual traffic|人机验证|访问验证|安全验证|百度验证|访问受限|access denied|403 forbidden|robot check/i.test(
    title + ' ' + location.pathname + ' ' + (document.body?.innerText || '').slice(0,400));
 const status = performance.getEntriesByType("navigation")[0]?.responseStatus || 0;
 const links = new Set();
 let docs=false, relevant=false;
 if(!blocked && status===200) for (const a of document.querySelectorAll('a[href]')){
   if(!/^https?:$/.test(a.protocol) || a.hostname===location.hostname || !a.innerText.trim())continue;
   if(!/python|asyncio|taskgroup/i.test(a.innerText))continue;
   links.add(a.href);
   if(a.hostname==='docs.python.org')docs=true;
   if(/taskgroup/i.test(a.innerText))relevant=true;
 }
 return {status, blocked, links:links.size, docs, relevant, ready:document.readyState==='complete',
   navigated:location.protocol==='https:'};
})()"""


def measure(api, token, pid, name, form, proxied):
    path = f"profiles/{pid}/pages"
    start = time.monotonic()
    tab = None
    try:
        tab = api.request(
            path,
            token,
            {"url": "https://" + form + QUERY, "background": True},
            timeout=12,
        )["target_id"]
        for delay in (1.5, 4, 8):
            time.sleep(max(0, start + delay - time.monotonic()))
            row = api.request(
                path + "/evaluate",
                token,
                {"target_id": tab, "expression": CHECK, "isolated": True},
                timeout=5,
            )["result"]
            if row.get("links") or row.get("blocked") or row.get("status", 0) >= 400:
                break
    except (RuntimeError, OSError, KeyError, TypeError, AttributeError) as exc:
        row = {"error": type(exc).__name__}
    finally:
        if tab:
            api.request(path + "/" + tab, token, method="DELETE")
    emit(
        "survey",
        name=name,
        proxy=proxied,
        ms=round((time.monotonic() - start) * 1000),
        **row,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("group", choices=["direct", "other"])
    parser.add_argument("--only", help="comma-separated subset")
    args = parser.parse_args()
    forms = DIRECT if args.group == "direct" else OTHER
    if args.only:
        forms = {n: forms[n] for n in args.only.split(",")}
    proxy = os.environ.get("GW_BENCH_PROXY", "")
    with (
        tempfile.TemporaryDirectory(prefix="gw-survey-") as tmp,
        contextlib.ExitStack() as stack,
    ):
        base = Path(tmp)
        port = free_port()
        log = base / "browser.log"
        app = subprocess.Popen(
            [str(BUNDLE / "start"), "--port", str(port), "--profiles", "2"],
            env={"PATH": os.defpath, "TMPDIR": tmp, "GW_BROWSER_PROXY": proxy},
            stdout=stack.enter_context(log.open("w")),
            stderr=subprocess.STDOUT,
        )
        stack.callback(stop, app)
        wait_for(app, lambda: "Temporary GroundWire settings:" in log.read_text())
        cfg = env_file(next(base.glob("gw-browser-*/browser.env")))
        api = API(port)
        token = cfg["GW_MOLTSKIN_KEY"]
        profiles = cfg["GW_MOLTSKIN_PROFILES"].split(",")

        def batch(i):
            pid = profiles[i]
            for name, form in list(forms.items())[i :: len(profiles)]:
                measure(api, token, pid, name, form, bool(proxy))

        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            list(pool.map(batch, range(len(profiles))))


if __name__ == "__main__":
    main()
