"""Summarize an entire paired, human-readable evidence assessment."""

from collections import Counter, defaultdict
import json
from statistics import mean

from eval_search import performance


def summarize(cases, reviews, run=None):
    topics = {c["id"]: c["group"] for c in cases}
    ids = [row["case"] for row in reviews]
    if not topics or len(topics) != len(cases) or sorted(ids) != sorted(topics):
        raise ValueError("One review is required for every case")
    result = dict(cases=len(ids), topics=len(set(topics.values())))
    for name in ("gw", "ds"):
        by_topic = defaultdict(list)
        scores = []
        for row in reviews:
            score = row[name]
            if type(score) is not int or not 0 <= score <= 3:
                raise ValueError("Expected integer 0 to 3")
            if not row[name + "_note"].strip():
                raise ValueError("Missing rationale")
            scores.append(score)
            by_topic[topics[row["case"]]].append(score)
        result[name] = dict(
            points=sum(scores),
            distribution=[scores.count(i) for i in range(4)],
            answerable=sum(s >= 2 for s in scores),
            topic_mean=mean(mean(v) for v in by_topic.values()),
        )
    outcomes = Counter(
        "win" if r["gw"] > r["ds"] else "tie" if r["gw"] == r["ds"] else "loss"
        for r in reviews
    )
    result["paired"] = {k: outcomes[k] for k in ("win", "tie", "loss")}
    for field in ("points", "topic_mean"):
        base = result["ds"][field]
        result[field + "_ratio"] = result["gw"][field] / base if base else None
    if run is not None:
        result["run"] = run_stats(cases, reviews, run)
    return result


def run_stats(cases, reviews, run):
    rows = [row for row in run if row["stage"] == "eval"]
    if [row["case"] for row in rows] != [c["id"] for c in cases]:
        raise ValueError("Run must include each case once in the original order")
    last = run[-1]
    if last["stage"] != "shutdown" or last["browser_exit"] or last["gw_exit"]:
        raise ValueError("Incomplete run")
    scored = {r["case"]: r["gw"] for r in reviews}
    if any(not row["results"] and scored[row["case"]] for row in rows):
        raise ValueError("Empty result cannot earn credit")
    times = performance(rows)
    states = defaultdict(Counter)
    for row in rows:
        for source in row["timing"].get("sources", []):
            states[source["name"]][source["status"]] += 1
    return dict(
        nonempty=times["successful"],
        p50_ms=times["p50_ms"],
        p95_ms=times["p95_ms"],
        sources=states,
        filtered=sum("partial_query_match" in row["warnings"] for row in rows),
        tabs_restored=run[-2].get("unchanged"),
        opened=last["opened"],
        closed=last["closed"],
    )


if __name__ == "__main__":
    import argparse
    from pathlib import Path

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("cases", type=Path)
    parser.add_argument("reviews", type=Path)
    parser.add_argument("--run", type=Path)
    args = parser.parse_args()
    print(
        json.dumps(
            summarize(
                json.loads(args.cases.read_text()),
                json.loads(args.reviews.read_text()),
                list(map(json.loads, args.run.read_text().splitlines()))
                if args.run
                else None,
            ),
            indent=2,
        )
    )
