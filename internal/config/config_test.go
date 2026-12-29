package config

import "testing"

func TestConfig(t *testing.T) {
	for _, key := range []string{"API_KEY", "DATABASE_URL", "EMBED_URL", "EMBED_KEY", "EMBED_MODEL", "EMBED_REVISION", "RERANK_URL", "RERANK_KEY", "RERANK_MODEL", "MOLTSKIN_URL", "MOLTSKIN_KEY", "MOLTSKIN_PROFILES"} {
		t.Setenv("GW_"+key, "")
	}
	t.Setenv("GW_LISTEN", "0.0.0.0:8080")
	if _, err := Load(); err == nil {
		t.Fatal("external listener should require auth")
	}
	worker, err := LoadWorker()
	if err != nil || worker.Token != "" || worker.Listen != "127.0.0.1:8080" {
		t.Fatal("worker should not require a server key", err)
	}
	t.Setenv("GW_API_KEY", "test")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GW_EMBED_URL", "http://embed:8000/v1/embeddings")
	if _, err := Load(); err == nil {
		t.Fatal("model required")
	}
	t.Setenv("GW_EMBED_MODEL", "example")
	t.Setenv("GW_DATABASE_URL", "postgres://db/gw")
	if _, err := Load(); err == nil {
		t.Fatal("index needs explicit revision")
	}
	t.Setenv("GW_EMBED_REVISION", "v1")
	t.Setenv("GW_MOLTSKIN_URL", "http://browser:8765/")
	t.Setenv("GW_MOLTSKIN_PROFILES", "profile-one,profile-one")
	if _, err := Load(); err == nil {
		t.Fatal("duplicated profiles")
	}
	t.Setenv("GW_MOLTSKIN_PROFILES", "one,two")
	c, e := Load()
	if e != nil || len(c.Profiles) != 2 || c.BrowserURL != "http://browser:8765" {
		t.Fatal(e)
	}
	t.Setenv("GW_FETCH_TIMEOUT", "-2s")
	if _, err := Load(); err == nil {
		t.Fatal("negative timeout")
	}
}

func TestEngineSettings(t *testing.T) {
	t.Setenv("GW_MOLTSKIN_URL", "http://browser:8765")
	t.Setenv("GW_MOLTSKIN_PROFILES", "docs")
	t.Setenv("GW_ENGINE_PROXIES", "bing=direct, google=http://proxy.example.org:8080")
	t.Setenv("GW_MOLTSKIN_ENGINE_PROFILES", "bing=pf_a,google=pf_b")
	cfg, err := Load()
	if err != nil || cfg.EngineProxies["google"] != "http://proxy.example.org:8080" || cfg.EngineProfiles["bing"] != "pf_a" {
		t.Fatal(err)
	}
	for _, bad := range []string{"bing=docs", "bing=pf,google=pf", "bing=x,bing=y", "bing=../docs", "bing=", "bing", "bing=p\nx"} {
		t.Setenv("GW_MOLTSKIN_ENGINE_PROFILES", bad)
		if _, err := Load(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestFetchGrace(t *testing.T) {
	for _, value := range []string{"-1ms", "abc", "0", "850ms"} {
		t.Setenv("GW_FETCH_GRACE", value)
		c, err := Load()
		if (err == nil) != (value == "0" || value == "850ms") || value == "0" && c.FetchGrace != 0 {
			t.Fatal(value, err)
		}
	}
}

func TestDocumentSettings(t *testing.T) {
	t.Setenv("GW_DOCUMENT_ROUTES", "cn=direct,example.org=auto")
	t.Setenv("GW_DOCUMENT_FALLBACK_PROXY", "http://proxy:8080")
	t.Setenv("GW_RENDER_POLICY", "adaptive")
	t.Setenv("GW_MOLTSKIN_URL", "http://browser:8765")
	t.Setenv("GW_MOLTSKIN_PROFILES", "primary")
	t.Setenv("GW_MOLTSKIN_FALLBACK_PROFILE", "backup")
	c, err := Load()
	if err != nil || c.DocumentRoutes["cn"] != "direct" || c.FallbackProfile != "backup" || c.RenderPolicy != "adaptive" {
		t.Fatal(err)
	}
	t.Setenv("GW_MOLTSKIN_FALLBACK_PROFILE", "primary")
	if _, e := Load(); e == nil {
		t.Fatal("shared browser profile")
	}
	t.Setenv("GW_MOLTSKIN_FALLBACK_PROFILE", "backup")
	t.Setenv("GW_BROWSER_PROXY", "http://global:8080")
	if _, e := Load(); e == nil {
		t.Fatal("ambiguous default browser route")
	}
}
