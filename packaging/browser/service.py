"""Run the upstream Moltskin API and short-lived, dedicated GroundWire profiles."""

import argparse
import contextlib
import hmac
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

ROOT = Path(__file__).resolve().parent


class RejectRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class API:
    def __init__(self, port):
        self.url = f"http://127.0.0.1:{port}"
        self.client = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), RejectRedirect()
        )

    def request(self, path, token="", data=None, method=None, timeout=40):
        headers = {"Content-Type": "application/json"}
        if token:
            headers["Authorization"] = "Bearer " + token
        req = urllib.request.Request(
            self.url + "/api/v1/" + path,
            data=None if data is None else json.dumps(data).encode(),
            method=method,
            headers=headers,
        )
        try:
            with self.client.open(req, timeout=timeout) as r:
                body = json.load(r)
                return body.get("data", body)
        except urllib.error.HTTPError as exc:
            with exc:
                detail = exc.read(1024)
            try:
                reason = json.loads(detail).get("detail")
                code = reason.get("code", "") if isinstance(reason, dict) else ""
            except (ValueError, AttributeError):
                code = ""
            raise RuntimeError(
                f"Moltskin {req.get_method()} {path} failed with HTTP {exc.code} {code}"
            ) from None

    def ready(self, proc, directory):
        # Prove the listener owns our newly created state before sending a key.
        challenge = secrets.token_hex(16)
        for _ in range(150):
            if proc.poll() is not None:
                raise RuntimeError(f"Moltskin exited with status {proc.returncode}")
            try:
                info = self.request("health?panel_challenge=" + challenge, timeout=1)
                key = (directory / "api.token").read_text().strip()
            except (OSError, urllib.error.URLError):
                time.sleep(0.2)
                continue
            proof = hmac.digest(
                key.encode(), b"moltskin-panel-v1\x00" + challenge.encode(), "sha256"
            ).hex()
            if not hmac.compare_digest(proof, info.get("panel_proof", "")):
                raise RuntimeError("Moltskin service identity mismatch")
            print("Moltskin", info["version"], self.url)
            return key
        raise RuntimeError("Moltskin did not become ready")


def env_file(path):
    # Only simple GW_NAME=value lines. Never execute shell content.
    values = {}
    if path:
        for n, line in enumerate(path.read_text().splitlines(), 1):
            line = line.strip()
            if not line or line.startswith("#"):
                continue
            name, sep, value = line.partition("=")
            if not sep or not name.startswith("GW_") or not name.isidentifier():
                raise RuntimeError(f"Invalid GroundWire variable at {path}:{n}")
            if name not in {"GW_PG_PASSWORD", "GW_PORT"}:
                values[name] = value
    return values


def stop(proc):
    if proc is None or proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=32)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait()


def check_pages(api, profile, token):
    path = "profiles/" + profile + "/pages"
    tab = api.request(path, token, {"url": "about:blank", "background": True})[
        "target_id"
    ]
    try:
        api.request(path + "/snapshot", token, {"target_id": tab, "include_text": True})
        result = api.request(
            path + "/evaluate",
            token,
            {
                "target_id": tab,
                "expression": "location.href",
                "isolated": True,
            },
        )
        if result["result"] != "about:blank":
            raise RuntimeError("Unexpected initial document")
    finally:
        api.request(path + "/" + tab, token, method="DELETE")


def browser_proxy(raw):
    if not raw:
        return None
    try:
        url = urllib.parse.urlsplit(raw)
        port = url.port
    except ValueError:
        raise ValueError("Invalid GW_BROWSER_PROXY") from None
    if (
        url.scheme not in {"http", "https", "socks5"}
        or not url.hostname
        or not port
        or url.username is not None
        or url.path not in {"", "/"}
        or url.query
        or url.fragment
        or any(c.isspace() for c in url.hostname)
    ):
        raise ValueError(
            "GW_BROWSER_PROXY expects scheme://host:port without credentials"
        )
    return {
        "name": "GroundWire temporary proxy",
        "protocol": url.scheme,
        "host": url.hostname,
        "port": port,
    }


def engine_routes(settings):
    """Each explicitly routed browser engine gets its own non-document profile."""
    raw = settings.get("GW_ENGINE_PROXIES", "").strip()
    if not raw:
        return {}
    enabled = {
        item.strip().partition(":")[0]
        for item in settings.get("GW_ENGINES", "bing,so360,sogou,duckduckgo").split(",")
    }
    modes = settings.get("GW_BROWSER_ENGINES", "auto").strip()
    specs = ROOT / "results.json"
    if not specs.is_file():
        specs = ROOT.parents[1] / "internal/web/results.json"
    engines = json.loads(specs.read_text())
    active = (
        {name for name, spec in engines.items() if not spec.get("optIn")}
        if modes in {"", "auto"}
        else {item.strip() for item in modes.split(",")}
    )
    parsed = {}
    for pair in raw.split(","):
        name, _, value = pair.partition("=")
        name, value = name.strip(), value.strip()
        if (
            name not in engines
            or name not in enabled
            or name in parsed
            or not value
            or any(c in value for c in "\r\n?#")
        ):
            raise ValueError(
                "GW_ENGINE_PROXIES expects unique enabled engine=route pairs"
            )
        entry = None if value == "direct" else browser_proxy(value)
        if entry and entry["protocol"] not in {"http", "https"}:
            raise ValueError("GW_ENGINE_PROXIES expects direct or an HTTP(S) proxy")
        parsed[name] = entry
    return {name: route for name, route in parsed.items() if name in active}


def document_proxy(settings):
    raw = settings.get("GW_DOCUMENT_FALLBACK_PROXY", "").strip()
    routes = settings.get("GW_DOCUMENT_ROUTES", "").strip()
    if not routes and not raw:
        return None
    if not raw or not routes or settings.get("GW_BROWSER_PROXY") or settings.get("GW_DOCUMENT_PROXY"):
        raise ValueError("Document routes need a fallback proxy and a direct primary pool")
    fallback = browser_proxy(raw)
    if fallback["protocol"] != "http":
        raise ValueError("GW_DOCUMENT_FALLBACK_PROXY requires an HTTP proxy")
    return fallback


def run(args, state):
    gw_settings = {}
    for path in args.env_file or []:
        gw_settings.update(env_file(path))
    options = {**os.environ, **gw_settings}
    routes = engine_routes(options)
    fallback = document_proxy(options)
    proxy = browser_proxy(
        gw_settings.get("GW_BROWSER_PROXY", os.getenv("GW_BROWSER_PROXY"))
    )
    api = API(args.port)
    with socket.socket() as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind(("127.0.0.1", args.port))
    data = state / "data"
    # No ambient proxies, personal browser settings or GroundWire credentials in the browser.
    browser_env = {
        "PATH": os.defpath,
        "HOME": str(state),
        "LANG": "C.UTF-8",
        "TMPDIR": str(state),
        "MOLTSKIN_CHROMIUM_BINARY": str(ROOT / "browser/chrome"),
        "MOLTSKIN_HOST": "127.0.0.1",
        "MOLTSKIN_PORT": str(args.port),
        "MOLTSKIN_DATA_DIR": str(data),
        "MOLTSKIN_OPEN_MANAGER": "0",
        "MOLTSKIN_HEADLESS": "1",
        "MOLTSKIN_KEY_BACKEND": "file",
    }
    engine = subprocess.check_output(
        [browser_env["MOLTSKIN_CHROMIUM_BINARY"], "--version"],
        env=browser_env,
        text=True,
    ).strip()
    print(engine)
    profiles = []
    dedicated = {}
    admin = ""
    gw = None
    server = subprocess.Popen(
        [sys.executable, "-IBu", str(ROOT / "app/run.py")],
        env=browser_env,
        cwd=ROOT / "app",
        start_new_session=True,
    )
    try:
        admin = api.ready(server, data)
        proxy_id = api.request("proxies", admin, proxy)["id"] if proxy else None
        plans = [(None, proxy_id)] * args.profiles
        for name, route in routes.items():
            route_id = None
            if route:
                route_id = api.request(
                    "proxies", admin, {**route, "name": f"GroundWire {name}"}
                )["id"]
            plans.append((name, route_id))
        if fallback:
            alternate = api.request(
                "proxies", admin, {**fallback, "name": "GroundWire documents"}
            )["id"]
            plans.append((None, alternate))
        for i, (source, profile_proxy) in enumerate(plans):
            p = api.request(
                "profiles",
                admin,
                {
                    "name": f"GroundWire {i + 1}",
                    "headless": True,
                    "startup_page": "blank",
                    "proxy_id": profile_proxy,
                },
            )
            pid = p["id"]
            profiles.append(pid)
            if source:
                dedicated[source] = pid
            if (p.get("proxy") or {}).get("id") != profile_proxy:
                raise RuntimeError("Browser profile did not bind the configured proxy")
            api.request(f"profiles/{pid}/launch", admin, {"background": True})
        issued = api.request(
            "auth/tokens",
            admin,
            {
                "name": "GroundWire local",
                "scopes": ["browser-control", "evaluate"],
                "profile_ids": profiles,
            },
        )
        token = issued["token"]
        for pid in profiles:
            check_pages(api, pid, token)
        print(
            f"Verified {len(profiles)} profiles with scoped tab, snapshot and evaluate access."
        )
        if args.check:
            return 0
        settings = {
            "GW_MOLTSKIN_URL": api.url,
            "GW_MOLTSKIN_KEY": token,
            "GW_MOLTSKIN_PROFILES": ",".join(profiles[: args.profiles]),
            "GW_MOLTSKIN_ENGINE_PROFILES": ",".join(
                f"{name}={pid}" for name, pid in dedicated.items()
            ),
        }
        if fallback:
            settings["GW_MOLTSKIN_FALLBACK_PROFILE"] = profiles[-1]
            settings["GW_DOCUMENT_FALLBACK_PROXY"] = options["GW_DOCUMENT_FALLBACK_PROXY"]
            settings["GW_DOCUMENT_ROUTES"] = options["GW_DOCUMENT_ROUTES"]
        if options.get("GW_ENGINE_PROXIES"):
            settings["GW_ENGINE_PROXIES"] = options["GW_ENGINE_PROXIES"]
        if args.groundwire:
            env = {**os.environ, **gw_settings, **settings}
            env.setdefault("GW_SOURCE_TIMEOUT", "8s")
            env.setdefault("GW_FETCH_TIMEOUT", "12s")
            gw = subprocess.Popen(
                [str(args.groundwire.resolve()), "serve"],
                env=env,
                start_new_session=True,
            )
        else:
            cfg = state / "browser.env"
            cfg.write_text("".join(f"{key}={v}\n" for key, v in settings.items()))
            print("Temporary GroundWire settings:", cfg)
        while server.poll() is None:
            if gw and gw.poll() is not None:
                return gw.returncode
            time.sleep(0.3)
        raise RuntimeError("Moltskin stopped unexpectedly")
    finally:
        stop(gw)
        for pid in profiles:
            with contextlib.suppress(OSError, RuntimeError):
                api.request(f"profiles/{pid}/stop", admin, {}, timeout=6)
        stop(server)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=8765)
    parser.add_argument("--profiles", type=int, choices=range(1, 9), default=2)
    parser.add_argument(
        "--groundwire", type=Path, help="start this local GroundWire binary too"
    )
    parser.add_argument(
        "--env-file", type=Path, action="append",
        help="GroundWire GW_NAME=value file. Repeat to override earlier values"
    )
    parser.add_argument(
        "--check", action="store_true", help="check browser profiles and exit"
    )
    args = parser.parse_args()
    if os.geteuid() == 0:
        parser.error("Run as a non-root user with the Chromium sandbox enabled")
    if not 1024 <= args.port <= 65535:
        parser.error("port must be between 1024 and 65535")
    if args.env_file and not args.groundwire:
        parser.error("--env-file requires --groundwire")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    with tempfile.TemporaryDirectory(
        prefix="gw-browser-", ignore_cleanup_errors=True
    ) as tmp:
        return run(args, Path(tmp))


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        pass
    except (OSError, RuntimeError, ValueError) as error:
        sys.exit(str(error))
