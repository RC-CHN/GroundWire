// The same isolated expression shipped in the Go binary. These fixtures use
// inert objects and never load a live page.
import assert from "node:assert/strict"
import {readFileSync} from "node:fs"
import {test} from "node:test"
import {Script} from "node:vm"

const defs = readFileSync(new URL("../internal/web/results.json", import.meta.url), "utf8")
const script = new Script(readFileSync(new URL("../internal/web/results.js", import.meta.url), "utf8").replace("/*definitions*/",defs))

function extract({origin="https://cn.bing.com", pathname="/search", status=200, title="Example"} = {}) {
  const link = {
    href: "https://example.org/page",
    innerText: "Example title",
    getAttribute: key => key === "data-mdurl" ? "https://example.org/target" : null,
  }
  const row = {querySelector(selector) {
    return selector.includes("h2 a") ? link : {innerText: "Example summary"}
  }}
  const is360 = origin === "https://www.so.com"
  const result = script.runInNewContext({
    location: {origin, pathname},
    performance: {getEntriesByType: () => [{responseStatus: status}]},
    document: {title, querySelectorAll(selector) {
      assert.equal(selector, is360 ? "li.res-list" : "li.b_algo")
      return [row, row, ...Array.from({length:30}, (_,i)=>({querySelector(selector){
        const item = row.querySelector(selector)
        return item.href ? {...item, href:item.href+i} : item
      }}))]
    }}
  })
  return result
}

test("normal regional Bing and 360 result pages", () => {
  for (const origin of ["https://www.bing.com", "https://cn.bing.com"]) {
    const hits = extract({origin}).items
    assert.equal(hits.length, 20)
    assert.equal(hits[0].url, "https://example.org/page")
    assert.equal(hits[0].snippet, "Example summary")
  }
  const so = extract({origin:"https://www.so.com",pathname:"/s"})
  assert.equal(so.items[0].url, "https://example.org/target")
})

test("untrusted origins and challenge pages have no results", () => {
  for (const cfg of [{origin:"https://cn.bing.com.invalid"}, {pathname:"/account"}, {status:403}, {status:429}, {title:"请进行安全验证"}]) {
    assert.equal(extract(cfg).items.length, 0)
  }
})

test("registered HTML forms use exact locations and dedicated destination attributes", () => {
  for (const cfg of Object.values(JSON.parse(defs))) {
    const {origin,pathname} = new URL(cfg.url)
    const dest = "https://example.org/post"
    const a = {href: cfg.rowDest || cfg.dest ? origin+"/ad" : dest, innerText:"Title",
      getAttribute(key) {return key===cfg.dest ? dest : null}}
    const row = {
      getAttribute(key) {return key===cfg.rowDest ? dest : null},
      querySelector(key) {return key===cfg.link ? a : {innerText:key===cfg.title?"Title":"Snippet"}}
    }
    const result = script.runInNewContext({
      location:{origin,pathname},
      performance:{getEntriesByType:()=>[{responseStatus:200}]},
      document:{title:"results",querySelectorAll(s){assert.equal(s,cfg.row);return [row,row]}}
    })
    assert.equal(result.items.length,1)
    assert.equal(result.items[0].url,dest)
    assert.equal(result.items[0].title,"Title")
    assert.equal(result.items[0].snippet,"Snippet")
  }
})
