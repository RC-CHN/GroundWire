"""Score public queries against a locally launched GroundWire with real browser profiles."""

from collections import Counter
import hashlib
import json
import math
import statistics
import os
import time
from pathlib import Path
import urllib.parse

from evidence import coverage, matches


def evaluate(client, cases, gap, emit, review=None):
    if review is not None:
        with open(
            review, "x", opener=lambda path, flags: os.open(path, flags, 0o600)
        ) as stream:
            return _run(client, cases, gap, emit, stream)
    return _run(client, cases, gap, emit, None)


def _run(client, cases, gap, emit, stream):
    for i, case in enumerate(cases):
        if i:
            time.sleep(gap)
        query = case["query"]
        patterns = case["patterns"]
        data, stats = client.request(
            "/v1/search",
            dict(query=query, mode="balanced", limit=5, language=case["language"]),
        )
        results = []
        for item in data.get("results", []):
            url, text = item["url"], item["evidence"]
            if stream is not None:
                note = dict(
                    case=case["id"],
                    title=item["title"],
                    host=urllib.parse.urlsplit(url).hostname,
                    evidence=text,
                )
                print(json.dumps(note, ensure_ascii=False), file=stream, flush=True)
            results.append(
                dict(
                    host=urllib.parse.urlsplit(url).hostname,
                    sources=item["sources"],
                    kind=item["kind"],
                    chars=len(text),
                    terms=coverage(patterns, text),
                    hit=matches(patterns, url, text, case.get("site")),
                )
            )
        hit = any(r["hit"] for r in results)
        body = any(r["hit"] and r["kind"] in {"moltskin", "http"} for r in results)
        emit(
            "eval",
            case=case["id"],
            hit=hit,
            body=body,
            results=results,
            warnings=data.get("warnings", []),
            timing=data.get("timing", {}),
            **stats,
        )


def read_cases(file, split, private_queries=None):
    cases = json.loads(Path(file).read_text())
    selected = [c for c in cases if c["split"] == split]
    if not selected:
        raise ValueError("Empty split")
    if private_queries is not None:
        queries = json.loads(Path(private_queries).read_text())
        if not isinstance(queries, list) or not all(
            isinstance(q, str) for q in queries
        ):
            raise ValueError("Expected an array of approved query strings")
        lookup = {hashlib.sha256(q.encode()).hexdigest(): q for q in queries}
        for c in selected:
            c["query"] = lookup[c["query_sha256"]]
    return selected


def performance(measured):
    ranks = []
    for r in measured:
        ranks.append(next((i for i, x in enumerate(r["results"], 1) if x["hit"]), 0))
    latencies = sorted(r["ms"] for r in measured)
    successful = [r for r in measured if r["status"] == 200 and r["results"]]
    phases = sorted(
        {
            k
            for r in successful
            for k, v in r.get("timing", {}).items()
            if type(v) in (int, float)
        }
    )
    stats = dict(
        top1=ranks.count(1),
        first_match=ranks,
        mrr_at_5=round(statistics.mean(1 / i if i else 0 for i in ranks), 4),
        successful=len(successful),
        p50_ms=statistics.median(latencies),
        p95_ms=latencies[math.ceil(0.95 * len(latencies)) - 1],
        phase_medians={
            k: statistics.median(
                r["timing"][k] for r in successful if k in r.get("timing", {})
            )
            for k in phases
        },
    )

    timed = [r["timing"] for r in successful if r.get("timing", {}).get("documents")]
    if timed:
        stats["early_finishes"] = sum(bool(t.get("fetch_cut_short")) for t in timed)
        stats["documents"] = dict(
            Counter(d["status"] for t in timed for d in t["documents"])
        )
    return stats


def report(cases, reference, rows):
    """Compare task coverage without giving repetitive search traces extra weight."""
    ids = {c["id"] for c in cases}
    measured = {r["case"]: r for r in rows if r["stage"] == "eval"}
    if (
        len(measured) != sum(r["stage"] == "eval" for r in rows)
        or set(measured) != ids
        or len(cases) != len(ids)
    ):
        raise ValueError("Missing, extra or duplicate cases")
    if (
        rows[-1]["stage"] != "shutdown"
        or rows[-1]["gw_exit"]
        or rows[-1]["browser_exit"]
    ):
        raise ValueError("Incomplete run")
    baseline = {t["case"]: t for t in reference["tasks"]}
    comparable = {i for i in ids if baseline[i]["n"]}
    positive = {i for i in comparable if baseline[i]["hits"]}
    hits = {i for i in ids if measured[i]["hit"]}
    bodies = {i for i in ids if measured[i]["body"]}
    if not positive:
        raise ValueError("No positive reference tasks")
    # Count each positive topic once even when the history includes several
    # reformulations. This is a secondary diagnostic, not the pass criterion.
    ds_mean = sum(baseline[i]["passages"] / baseline[i]["n"] for i in positive) / len(
        positive
    )
    gw_mean = sum(x["hit"] for i in positive for x in measured[i]["results"]) / len(
        positive
    )
    return dict(
        measured=len(ids),
        comparable=len(comparable),
        ds_positive=len(positive),
        hits=len(comparable & hits),
        bodies=len(comparable & bodies),
        jointly_positive=len(hits & positive),
        jointly_positive_bodies=len(bodies & positive),
        missed_positive=sorted(positive - hits),
        no_reference=sorted(ids - comparable),
        relative_coverage=len(hits & positive) / len(positive),
        passes_80_percent=5 * len(hits & positive) >= 4 * len(positive),
        ds_mean_passages_on_positive=ds_mean,
        gw_mean_passages_on_positive=gw_mean,
        performance=performance(
            [measured[c["id"]] for c in cases if c["id"] in comparable]
        ),
        passages=sum(r["hit"] for i in comparable for r in measured[i]["results"]),
        body_passages=sum(
            r["hit"] and r["kind"] in ("moltskin", "http")
            for i in comparable
            for r in measured[i]["results"]
        ),
    )


if __name__ == "__main__":
    import argparse

    parser = argparse.ArgumentParser(
        description="Check an evaluation JSONL file against aggregate DS counts."
    )
    parser.add_argument("cases", type=Path)
    parser.add_argument("reference", type=Path)
    parser.add_argument("run", type=Path)
    parser.add_argument("--split", choices=["dev", "test"], default="test")
    opts = parser.parse_args()
    print(
        json.dumps(
            report(
                read_cases(opts.cases, opts.split),
                json.loads(opts.reference.read_text()),
                [json.loads(s) for s in opts.run.read_text().splitlines()],
            ),
            indent=2,
        )
    )
