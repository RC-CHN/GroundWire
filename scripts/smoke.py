"""Opt-in live checks. GW_BASE_URL must point to your own running instance."""
import json
import os
import time
import urllib.error
import urllib.request


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


base = os.getenv("GW_BASE_URL", "http://127.0.0.1:8080").rstrip("/")
client = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
headers = {"Content-Type": "application/json"}
if token := os.getenv("GW_API_KEY"):
    headers["Authorization"] = "Bearer " + token


def request(route, data=None, extra_headers=None):
    body = None if data is None else json.dumps(data).encode()
    started = time.monotonic()
    req = urllib.request.Request(base + route, data=body, headers={**headers, **(extra_headers or {})})
    try:
        with client.open(req, timeout=45) as resp:
            result = {} if resp.status == 202 else json.load(resp)
            print(route, resp.status, round(time.monotonic() - started, 2), "s",
                  result.get("warnings", []), flush=True)
            return result
    except urllib.error.HTTPError as exc:
        try:
            detail = json.loads(exc.read(1024)).get("error", "")
        except (ValueError, AttributeError):
            detail = ""
        raise SystemExit(f"{route} returned HTTP {exc.code} {detail}") from None


def check_mcp(target):
    mcp_headers = {"Accept": "application/json, text/event-stream"}

    def rpc(method, params, seq=None):
        body = {"jsonrpc": "2.0", "method": method, "params": params}
        if seq is not None:
            body["id"] = seq
        response = request("/mcp", body, mcp_headers)
        if seq is None:
            return
        assert response["id"] == seq and "result" in response, method
        return response["result"]

    info = rpc("initialize", {
        "protocolVersion": "2025-06-18", "capabilities": {},
        "clientInfo": {"name": "groundwire-smoke", "version": "1"},
    }, 1)
    mcp_headers["MCP-Protocol-Version"] = info["protocolVersion"]
    rpc("notifications/initialized", {})
    tools = rpc("tools/list", {}, 2)["tools"]
    assert {tool["name"] for tool in tools} >= {"search", "map", "extract", "crawl"}
    output = rpc("tools/call", {"name": "extract", "arguments": target}, 3)
    assert not output.get("isError") and output["structuredContent"]["text"]
    print("MCP", info["protocolVersion"], "tools", sorted(t["name"] for t in tools))


if __name__ == "__main__":
    assert request("/readyz")["status"] == "ready"
    data = request("/v1/search", {"query": "Kubernetes readiness probe", "limit": 3})
    assert data["results"] and data["language"], "No results from upstream providers"
    if os.getenv("GW_SMOKE_BROWSER_SEARCH"):
        assert any(source.endswith(":moltskin") for item in data["results"]
                   for source in item["sources"]), "No ranked results from browser discovery"
    for item in data["results"]:
        assert item["url"].startswith(("https://", "http://"))
        assert item["evidence"].strip() and item["sources"]
        print(item["kind"], item["sources"], len(item["evidence"]), "characters")
    target = {"url": os.getenv("GW_SMOKE_URL", "https://docs.python.org/3/")}
    page = request("/v1/extract", target)
    assert page["text"] and page["via"] in ("http", "moltskin")
    assert request("/v1/map", target)["links"]
    check_mcp(target)
    crawl = request("/v1/crawl", {**target, "limit": 2})
    assert 1 <= len(crawl["pages"]) <= 2
    if os.getenv("GW_SMOKE_BROWSER"):
        rendered = request("/v1/extract", {**target, "render": "browser"})
        assert rendered["via"] == "moltskin" and rendered["text"]
