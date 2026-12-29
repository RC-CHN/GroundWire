// Fixed expression executed in an isolated world. Never click links or
// evaluate anything from a search result.
((definitions) => {
  const {origin, pathname} = location;
  const result = { origin, path: pathname, items: [] };
  const page = (origin === "https://cn.bing.com" ? "https://www.bing.com" : origin) + pathname;
  const spec = Object.values(definitions).find(x => x.url === page);
  if (!spec) return result;
  const status = performance.getEntriesByType("navigation")[0]?.responseStatus;
  if (status >= 400 || /^(403 Forbidden|Access Denied|请进行安全验证|人机验证|访问验证|百度安全验证|CAPTCHA Verification|Just a moment\.\.\.)/i.test(document.title)) {
    result.blocked = true;
    return result;
  }
  const seen = new Set();
  const text = node => (node?.innerText || node?.textContent || "").trim();
  for (const row of document.querySelectorAll(spec.row)) {
    const link = row.querySelector(spec.link);
    const a = link?.href ? link : link?.closest?.("a");
    if (!a) continue;
    const url = spec.rowDest ? row.getAttribute(spec.rowDest) :
      spec.dest ? a.getAttribute(spec.dest) : a.href;
    if (!url || seen.has(url) || url.length > 16384) continue;
    const title = text(spec.title ? row.querySelector(spec.title) : a) || a.getAttribute("aria-label");
    if (!title) continue;
    seen.add(url);
    result.items.push({url, title: title.slice(0,320), snippet: text(row.querySelector(spec.snippet)).slice(0,700)});
    if (result.items.length === 20) break;
  }
  return result;
})(/*definitions*/)
