"""Recompute the metrics from the public run manifest and the manual judgements."""

import json
import statistics
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parent
GROUPS = ("G", "DS", "F", "R")
WEIGHTS = (7, 5, 4, 2)


def score_task(task, group, runs):
    task_id = str(task["id"])
    subset = [runs[task_id + c] for c in "abcd"]
    review = task[group]
    for ref in review["evidence"]:
        assert ref[:-2] == task_id
        assert 1 <= int(ref[-1]) <= len(runs[ref[:-1]]["results"])
    grades = review["quality"]
    assert all(0 <= grade <= 5 for grade in grades)
    quality = sum(g * w for g, w in zip(grades, WEIGHTS, strict=True))
    ms = sum(row["ms"] for row in subset)
    replies = sum(bool(row["results"]) for row in subset)
    points = 10 - 2 * sum(ms > t for t in (8000, 16000, 32000, 60000))
    speed = points * replies / 4
    return dict(
        id=task["id"], ms=ms, quality=quality, speed=speed, total=quality + speed
    )


def summarize(group, records, reviews, ids):
    rows = [r for r in records if r["group"] == group]
    runs = {r["query_id"]: r for r in rows}
    assert len(rows) == len(ids) and set(runs) == ids
    assert all(0 <= len(r["results"]) <= 5 for r in rows)
    scores = [score_task(task, group, runs) for task in reviews]
    durations = sorted(r["ms"] for r in rows)
    results = [z for r in rows for z in r["results"]]
    stats = dict(
        scores=scores,
        quality=sum(x["quality"] for x in scores),
        total=sum(x["total"] for x in scores),
        calls=len(rows),
        status=Counter(r["status"] for r in rows),
        empty=[r["query_id"] for r in rows if not r["results"]],
        results=len(results),
        median_chars=statistics.median(z["chars"] for z in results),
        kinds=Counter(z["kind"] for z in results),
        sum_ms=sum(durations),
        p50_ms=statistics.median(durations),
        p95_ms=durations[(95 * len(durations) - 1) // 100],
    )
    if group == "DS":
        return stats
    sources = [s for r in rows for s in r["sources"]]
    ok = [{s["name"] for s in r["sources"] if s["status"] == "ok"} for r in rows]
    stats.update(
        sources={
            name: Counter(s["status"] for s in sources if s["name"] == name)
            for name in sorted({s["name"] for s in sources})
        },
        bing_only=sum(names == {"bing"} for names in ok),
        startpage_or_yahoo=sum(bool(names & {"startpage", "yahoo"}) for names in ok),
        results_startpage_or_yahoo=sum(
            bool(set(z.get("sources", [])) & {"startpage:moltskin", "yahoo:moltskin"})
            for z in results
        ),
        warnings=Counter(w for r in rows for w in (r.get("warnings") or [])),
        documents=sum((Counter(r["documents"]) for r in rows), Counter()),
        p50_stages_ms={
            key: statistics.median(r["stages"].get(key, 0) for r in rows)
            for key in sorted(
                {k for r in rows for k in r["stages"] if k.endswith("_ms")}
            )
        },
    )
    return stats


def paired_source_change(records):
    """Compare identical queries losing both Startpage and Yahoo coverage."""
    index = {(row["group"], row["query_id"]): row for row in records}

    def covered(row):
        return any(
            s["name"] in {"startpage", "yahoo"} and s["status"] == "ok"
            for s in row["sources"]
        )

    ids = [
        q
        for group, q in index
        if group == "G" and covered(index["G", q]) and not covered(index["R", q])
    ]
    stats = {"query_ids": ids}
    for group in ("G", "R"):
        rows = [index[group, q] for q in ids]
        results = [v for row in rows for v in row["results"]]
        warnings = {"low_term_overlap", "partial_query_match"}
        stats[group] = dict(
            results=len(results),
            bodies=sum(v["kind"] in {"http", "moltskin"} for v in results),
            low_match_calls=sum(
                bool(warnings.intersection(row["warnings"] or [])) for row in rows
            ),
        )
    return stats


def main():
    cases = json.loads((ROOT / "cases.json").read_text(encoding="utf-8"))["cases"]
    reviews = json.loads((ROOT / "review.json").read_text(encoding="utf-8"))
    ids = {q["id"] for case in cases for q in case["queries"]}
    records = [
        json.loads(r)
        for r in (ROOT / "runs.jsonl").read_text(encoding="utf-8").splitlines()
    ]
    assert [r["id"] for r in reviews] == [r["id"] for r in cases] == list(range(1, 11))
    assert len(records) == len(ids) * len(GROUPS) == 160
    data = {group: summarize(group, records, reviews, ids) for group in GROUPS}
    data["paired_source_change"] = paired_source_change(records)
    print(json.dumps(data, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
