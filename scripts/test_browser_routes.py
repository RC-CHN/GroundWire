"""Origin routing is shared between the Go binary and browser bundle."""

import unittest
from bench_browser import bindings
from service import document_proxy, engine_routes


class BrowserRoutesTest(unittest.TestCase):
    def test_dedicated_profiles(self):
        settings = dict(
            GW_ENGINES="bing:1,google:1,duckduckgo",
            GW_ENGINE_PROXIES="bing=direct, google=https://proxy.test:8443,duckduckgo=direct",
        )
        profiles = engine_routes(settings)
        self.assertEqual(set(profiles), {"bing", "google"})
        self.assertIsNone(profiles["bing"])
        self.assertEqual(profiles["google"]["port"], 8443)
        settings["GW_BROWSER_ENGINES"] = "none"
        self.assertEqual(engine_routes(settings), {})
        settings["GW_BROWSER_ENGINES"] = "duckduckgo"
        self.assertEqual(engine_routes(settings), {"duckduckgo": None})
        self.assertEqual(
            bindings({"GW_MOLTSKIN_ENGINE_PROFILES": "bing=a,google=b"}),
            {"bing": "a", "google": "b"},
        )

    def test_reject_ambiguous_or_unsafe_routes(self):
        for text in [
            "bing=direct,bing=direct",
            "google=direct",
            "bing=",
            "bing=http://user@host:80",
            "bing=socks5://host:8080",
            "bing=http://host:8888/?token=xx",
        ]:
            with self.subTest(text), self.assertRaises(ValueError):
                engine_routes({"GW_ENGINE_PROXIES": text})

    def test_document_pool(self):
        cfg = dict(
            GW_DOCUMENT_ROUTES="cn=direct,example.org=auto",
            GW_DOCUMENT_FALLBACK_PROXY="http://proxy.test:8080",
        )
        self.assertIsNone(document_proxy({}))
        self.assertEqual(document_proxy(cfg)["port"], 8080)
        for overrides in [
            {"GW_BROWSER_PROXY": "http://proxy.test:8000"},
            {"GW_DOCUMENT_PROXY": "http://proxy.test:8000"},
            {"GW_DOCUMENT_ROUTES": ""},
            {"GW_DOCUMENT_FALLBACK_PROXY": "socks5://proxy.test:8000"},
        ]:
            with self.assertRaises(ValueError):
                document_proxy({**cfg, **overrides})
