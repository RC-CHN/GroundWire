"""Recompute a paired two-block browser benchmark from the public JSONL files."""

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
from statistics import mean, median

from eval_search import read_cases, report


def sources(row):
    return row.get("timing", {}).get("sources", [])


def source_stats(rows):
    attributed = [
        {
            src.split(":")[0]
            for hit in r["results"]
            if hit["hit"]
            for src in hit["sources"]
        }
        for r in rows
    ]
    stats = {}
    for name in sorted({s["name"] for row in rows for s in sources(row)}):
        observations = [s for row in rows for s in sources(row) if s["name"] == name]
        ok = [s for s in observations if s["status"] == "ok"]
        stats[name] = dict(
            statuses=dict(Counter(s["status"] for s in observations)),
            ok_p50_ms=median(s["ms"] for s in ok) if ok else None,
            ok_candidates=sum(s["candidates"] for s in ok),
            hit_cases=sum(name in a for a in attributed),
            exclusive_hit_cases=sum(a == {name} for a in attributed),
        )
    return stats


def paired(early, full):
    """Treat each question as one pair. Positive deltas mean less waiting."""
    if not early or early.keys() != full.keys():
        raise ValueError("Unpaired runs")

    def available(row):
        return {s["name"] for s in sources(row) if s["status"] == "ok"}

    successful = {
        i
        for i in early
        if all(a[i]["status"] == 200 and a[i]["results"] for a in (early, full))
    }
    delta = {i: full[i]["ms"] - early[i]["ms"] for i in early}
    differences = {}
    for metric in ("hit", "body"):
        differences[metric] = dict(
            early_only=sorted(
                i for i in early if early[i][metric] and not full[i][metric]
            ),
            full_only=sorted(
                i for i in early if full[i][metric] and not early[i][metric]
            ),
            neither=sorted(
                i for i in early if not (early[i][metric] or full[i][metric])
            ),
        )
    stable = [delta[i] for i in successful if available(early[i]) == available(full[i])]
    stopped = {i for i in successful if early[i]["timing"].get("fetch_cut_short")}
    return dict(
        **differences,
        faster=sum(t > 0 for t in delta.values()),
        saved_p50_ms=median(delta.values()),
        both_successful=len(successful),
        same_available_successful=len(stable),
        same_available_saved_p50_ms=median(stable) if stable else None,
        stopped_saved_p50_ms=median(delta[i] for i in stopped) if stopped else None,
        stopped_body_losses=sorted(
            stopped.intersection(differences["body"]["full_only"])
        ),
    )


def comparison(root):
    cases = read_cases(root / "cases.json", "test")
    ds = json.loads((root / "ds.json").read_text())["tasks"]
    ids = {c["id"] for c in cases}
    if (
        len(ds) != len(ids)
        or {t["case"] for t in ds} != ids
        or any(t["n"] != 1 for t in ds)
    ):
        raise ValueError("Expected exactly one paired DS response per case")
    positive = {t["case"] for t in ds if t["hits"]}
    topics = defaultdict(list)
    for case in cases:
        if case["id"] in positive:
            topics[case["group"]].append(case["id"])
    result = dict(
        topics=len({c["group"] for c in cases}),
        positive_topics=len(topics),
        ds_top1=sum(t["first"] == 1 for t in ds),
        ds_mrr_at_5=round(mean(1 / t["first"] if t["first"] else 0 for t in ds), 4),
    )
    settings = None
    runs = {}
    for arm in ("early", "full"):
        rows = []
        opened = closed = 0
        for block in (1, 2):
            lines = (root / f"{arm}-{block}.jsonl").read_text().splitlines()
            batch = [json.loads(line) for line in lines]
            first, last = batch[0], batch[-1]
            config = {k: v for k, v in first.items() if k not in ("ms", "fetch_grace")}
            if settings is None:
                settings = config
            if (
                config != settings
                or first["stage"] != "startup"
                or first["fetch_grace"] != ("850ms" if arm == "early" else "0")
            ):
                raise ValueError("Unexpected run configuration")
            if last["stage"] != "shutdown" or last["gw_exit"] or last["browser_exit"]:
                raise ValueError("Incomplete block")
            if (
                batch[-2].get("unchanged") is not True
                or last["opened"] != last["closed"]
            ):
                raise ValueError("Browser cleanup mismatch")
            opened += last["opened"]
            closed += last["closed"]
            order = [r["case"] for r in batch if r["stage"] == "eval"]
            if order != [c["id"] for c in cases if c["id"] % 2 == block % 2]:
                raise ValueError("Unexpected block membership or ordering")
            rows.extend(batch)
        arm_report = report(cases, dict(tasks=ds), rows)
        runs[arm] = measured = {r["case"]: r for r in rows if r["stage"] == "eval"}
        rates = [
            mean(measured[i]["hit"] for i in members) for members in topics.values()
        ]
        result[arm] = dict(
            **arm_report,
            topic_macro_coverage=round(mean(rates), 4),
            gw_only=sorted(i for i in ids - positive if measured[i]["hit"]),
            sources=source_stats(measured.values()),
            warnings=dict(Counter(w for r in measured.values() for w in r["warnings"])),
            opened=opened,
            closed=closed,
        )
    result["paired"] = paired(**runs)
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    args = parser.parse_args()
    print(json.dumps(comparison(args.directory), indent=2, sort_keys=True))
