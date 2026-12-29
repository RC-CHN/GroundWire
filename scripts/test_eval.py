"""Offline regression tests for the search evaluation. No production data required."""

from contextlib import closing
import json
import hashlib
from pathlib import Path
import sqlite3
import tempfile
import unittest

from compare_history import comparison, paired, source_stats
from evidence import matches
from eval_search import evaluate, report, read_cases, performance
from score_astrbot import event_scores, exact_scores, records, summarize
from semantic_report import summarize as semantic_scores

WORDS = ["linux", "kernel|内核"]
URL = "https://example.org/reference"
TEXT = "Linux kernel reference. This is long enough to count as a passage."


class EvalTest(unittest.TestCase):
    def test_frozen_evidence_scores_and_reference(self):
        root = Path(__file__).resolve().parents[1] / "docs" / "benchmarks"
        cases = read_cases(root / "history-20261228" / "cases.json", "test")
        directory = root / "semantic-20261228"
        reference = None
        for version in ("baseline", "expanded", "same"):
            reviews = json.loads((directory / f"{version}-review.json").read_text())
            rows = list(
                map(
                    json.loads,
                    (directory / f"{version}.jsonl").read_text().splitlines(),
                )
            )
            expected = json.loads((directory / f"{version}-summary.json").read_text())
            self.assertEqual(semantic_scores(cases, reviews, rows), expected)
            scores = {r["case"]: (r["ds"], r["ds_note"]) for r in reviews}
            if reference is None:
                reference = scores
            self.assertEqual(reference, scores)

    def test_semantic_scores_do_not_filter_disagreements(self):
        cases = [dict(id=i, group=g) for i, g in enumerate(("a", "a", "b"))]
        reviews = [
            dict(case=i, gw=x, ds=y, gw_note="one", ds_note="two")
            for i, (x, y) in enumerate(((3, 0), (0, 2), (1, 3)))
        ]
        result = semantic_scores(cases, reviews)
        self.assertEqual(result["points_ratio"], 0.8)
        self.assertEqual(result["gw"]["topic_mean"], 1.25)
        self.assertEqual(result["paired"], dict(win=1, tie=0, loss=2))
        for bad in [reviews[:-1], reviews + reviews, [reviews[1], *reviews[1:]]]:
            with self.assertRaises(ValueError):
                semantic_scores(cases, bad)
        reviews[0]["gw"] = 4
        with self.assertRaises(ValueError):
            semantic_scores(cases, reviews)

    def test_semantic_report_rejects_misaligned_and_empty_runs(self):
        cases = [dict(id=1, group="example")]
        reviews = [dict(case=1, gw=2, ds=1, gw_note="detail", ds_note="hint")]
        row = dict(
            stage="eval", case=1, results=[], status=200, ms=5, timing={}, warnings=[]
        )
        run = [
            row,
            dict(stage="tabs", unchanged=True),
            dict(stage="shutdown", gw_exit=0, browser_exit=0, opened=1, closed=1),
        ]
        with self.assertRaises(ValueError):
            semantic_scores(cases, reviews, run)
        reviews[0]["gw"] = 0
        self.assertEqual(semantic_scores(cases, reviews, run)["run"]["nonempty"], 0)
        with self.assertRaises(ValueError):
            semantic_scores(cases, reviews, [row] + run)
        with self.assertRaises(ValueError):
            semantic_scores(cases, reviews, run[:-1])

    def test_history_summary_reproduces_without_private_text(self):
        root = Path(__file__).resolve().parents[1] / "docs" / "benchmarks"
        run = root / "history-20261228"
        prior = json.loads((root / "exact-20261228" / "cases.json").read_text())
        cases = read_cases(run / "cases.json", "test")
        digests = {c["query_sha256"] for c in cases}
        self.assertEqual(len(digests), len(cases))
        self.assertTrue(digests.isdisjoint(c["query_sha256"] for c in prior))
        self.assertFalse(any("query" in c for c in cases))
        self.assertEqual(
            comparison(run), json.loads((run / "summary.json").read_text())
        )

    def test_compare_same_sources_and_shared_credit(self):
        def observation(ms, status, providers):
            return dict(
                timing=dict(
                    sources=[
                        dict(name="a", status="ok", ms=20, candidates=3),
                        dict(name="b", status=status, ms=40, candidates=2),
                    ]
                ),
                results=[dict(hit=bool(providers), sources=providers)],
                status=200,
                hit=bool(providers),
                body=False,
                ms=ms,
            )

        early = {
            1: observation(50, "ok", ["a", "b:moltskin"]),
            2: observation(10, "cooldown", ["a"]),
        }
        full = {1: observation(60, "ok", ["b"]), 2: observation(90, "ok", [])}
        result = paired(early, full)
        self.assertEqual(result["saved_p50_ms"], 45)
        self.assertEqual(result["same_available_saved_p50_ms"], 10)
        self.assertEqual(result["hit"]["early_only"], [2])
        stats = source_stats(early.values())
        self.assertEqual(stats["a"]["hit_cases"], 2)
        self.assertEqual(stats["a"]["exclusive_hit_cases"], 1)
        self.assertEqual(stats["b"]["exclusive_hit_cases"], 0)
        self.assertEqual(stats["b"]["ok_candidates"], 2)
        with self.assertRaises(ValueError):
            paired(early, {1: full[1]})

    def test_event_pairing_is_local_and_distinguishes_missing_from_empty(self):
        def call(i):
            return dict(
                id=str(i),
                function=dict(
                    name="web_search_deepseek",
                    arguments=json.dumps(dict(query=f"private query {i}")),
                ),
            )

        def reply(i, items):
            return dict(
                role="tool",
                tool_call_id=str(i),
                content=json.dumps(dict(results=items)),
            )

        cases = [
            dict(
                id=i,
                query_sha256=hashlib.sha256(f"private query {i}".encode()).hexdigest(),
                split="test",
                patterns=WORDS,
            )
            for i in range(1, 5)
        ]
        hits = [dict(url=URL, snippet=TEXT)] * 6
        with tempfile.TemporaryDirectory() as tmp:
            db = Path(tmp) / "events.db"
            with closing(sqlite3.connect(db)) as conn, conn:
                conn.execute(
                    "CREATE TABLE conversation_events(conversation_ref, seq, payload)"
                )
                for ref, seq, message in [
                    (
                        "a",
                        1,
                        dict(
                            role="assistant", tool_calls=[call(i) for i in range(1, 6)]
                        ),
                    ),
                    ("b", 2, reply(2, hits)),
                    ("a", 2, reply(3, [{}] * 5 + hits)),
                    ("a", 3, reply(2, [])),
                    ("a", 4, reply(1, hits)),
                    ("a", 5, dict(role="user")),
                    ("a", 6, reply(4, hits)),
                ]:
                    conn.execute(
                        "INSERT INTO conversation_events VALUES (?,?,?)",
                        (ref, seq, json.dumps(dict(message=message))),
                    )
                conn.execute(
                    "INSERT INTO conversation_events VALUES ('a',7,'web_search_deepseek')"
                )
            before = db.read_bytes()
            scores = event_scores(db, cases)
            self.assertEqual(db.read_bytes(), before)
            self.assertEqual(scores["total"], 5)
            self.assertEqual(scores["steps"], 1)
            self.assertEqual(scores["matched"], 4)
            self.assertEqual(
                [(r["n"], r["passages"]) for r in scores["tasks"]],
                [(1, 5), (1, 0), (1, 0), (0, 0)],
            )
            self.assertNotIn("private query", json.dumps(scores))
            self.assertNotIn(URL, json.dumps(scores))
            with self.assertRaises(ValueError):
                event_scores(db, cases + cases)
            cases[0]["split"] = "dev"
            with self.assertRaises(ValueError):
                event_scores(db, cases)

    def test_phase_medians_exclude_per_source_details(self):
        timing = {"candidates": 10, "sources": [{"name": "source", "ms": 12}]}
        row = {"ms": 25, "status": 200, "results": [{"hit": True}], "timing": timing}
        self.assertEqual(performance([row, row])["phase_medians"], {"candidates": 10})

    def test_fetch_statuses_do_not_distort_latencies(self):
        timing = {
            "documents": [
                {"status": "http", "ms": 100},
                {"status": "canceled", "ms": 120},
            ],
            "fetch_cut_short": True,
            "fetch_ms": 120,
        }
        result = performance(
            [{"ms": 150, "status": 200, "results": [{"hit": True}], "timing": timing}]
        )
        self.assertEqual(result["phase_medians"], {"fetch_ms": 120})
        self.assertEqual(result["documents"], {"http": 1, "canceled": 1})
        self.assertEqual(result["early_finishes"], 1)

    def test_review_is_separate_and_exclusive(self):
        class Client:
            def request(self, path, body):
                return {
                    "results": [
                        dict(
                            url=URL,
                            title="Article",
                            evidence=TEXT,
                            kind="http",
                            sources=["demo"],
                        )
                    ]
                }, {"status": 200}

        case = dict(id=1, query="Linux kernel", language="en-US", patterns=WORDS)
        result = []
        with tempfile.TemporaryDirectory() as tmp:
            review = Path(tmp) / "review.jsonl"
            evaluate(
                Client(),
                [case],
                1,
                lambda stage, **kwargs: result.append(kwargs),
                review,
            )
            self.assertEqual(review.stat().st_mode & 0o077, 0)
            self.assertEqual(json.loads(review.read_text())["evidence"], TEXT)
            self.assertNotIn(TEXT, json.dumps(result))
            self.assertTrue(result[0]["body"])
            with self.assertRaises(FileExistsError):
                evaluate(Client(), [case], 1, None, review)

    def test_evidence_not_just_titles(self):
        self.assertTrue(matches(WORDS, URL, TEXT))
        for text in [
            "Linux kernel",
            "Linux " * 10,
            "403 Forbidden " + TEXT,
            "x" * 660 + TEXT,
        ]:
            self.assertFalse(matches(WORDS, URL, text))
        self.assertFalse(matches(WORDS, "file:///etc/example", TEXT))
        self.assertTrue(
            matches(WORDS, "https://m.example.org/doc", TEXT, "example.org")
        )
        self.assertFalse(
            matches(WORDS, "https://notexample.org/doc", TEXT, "example.org")
        )

    def test_original_query_matching(self):
        def case(i, query, split):
            return dict(
                id=i,
                query_sha256=hashlib.sha256(query.encode()).hexdigest(),
                split=split,
                patterns=WORDS,
            )

        calls = [
            (
                "t",
                "Linux kernel",
                [{"snippet": "", "url": URL}, {"snippet": TEXT, "url": URL}],
                235,
            ),
            ("t", "other", [], 0),
        ]
        exact = case(1, "Linux kernel", "test")
        scores = exact_scores([exact], calls)
        self.assertEqual(
            scores["tasks"], [dict(case=1, n=1, hits=1, passages=1, first=2, ms=235)]
        )
        with self.assertRaises(ValueError):
            exact_scores([case(1, "Linux  kernel", "test")], calls)
        with self.assertRaises(ValueError):
            exact_scores([exact, case(2, "other", "dev")], calls)
        with self.assertRaises(ValueError):
            exact_scores([exact], calls + calls)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "cases").write_text(json.dumps([exact]))
            (root / "queries").write_text(json.dumps(["other", "Linux kernel"]))
            (found,) = read_cases(root / "cases", "test", root / "queries")
            self.assertEqual(found["query"], "Linux kernel")

    def test_failures_count_towards_latency_and_rank(self):
        rows = [
            dict(ms=100, status=200, results=[dict(hit=False), dict(hit=True)]),
            dict(ms=600, status=503, results=[]),
        ]
        stats = performance(rows)
        self.assertEqual(stats["p50_ms"], 350)
        self.assertEqual(stats["p95_ms"], 600)
        self.assertEqual(stats["mrr_at_5"], 0.25)

    def test_remote_aggregation(self):
        with tempfile.TemporaryDirectory() as tmp:
            db = Path(tmp) / "traces.db"
            with closing(sqlite3.connect(db)) as conn, conn:
                conn.execute("CREATE TABLE spans(trace_id TEXT, data TEXT)")
                for name, ts in [
                    ("web_search_deepseek", 10),
                    ("unrelated", 10),
                    ("web_search_deepseek", 20),
                ]:
                    values = {
                        "attributes": {
                            "astrbot.tool_name": json.dumps(
                                {
                                    "name": name,
                                    "args": {"query": "Linux kernel"},
                                    "ts": ts,
                                }
                            ),
                            "astrbot.tool_result": json.dumps(
                                {"results": [{"url": URL, "snippet": TEXT}] * 6}
                            ),
                        }
                    }
                    conn.execute(
                        "insert into spans values(?,?)",
                        ("private trace", json.dumps(values)),
                    )
            calls = list(records(db, 20))
        self.assertEqual(len(calls), 1)
        self.assertEqual(len(calls[0][2]), 5)
        cases = [
            {"id": i, "patterns": WORDS, "split": s}
            for i, s in enumerate(("dev", "test"))
        ]
        summary = summarize(cases, calls)
        self.assertEqual(
            summary["tasks"],
            [
                dict(case=0, n=1, hits=1, passages=5),
                dict(case=1, n=0, hits=0, passages=0),
            ],
        )
        for private in ("private trace", "Linux", URL):
            self.assertNotIn(private, json.dumps(summary))

    def test_no_extra_credit_and_no_missing_cases(self):
        cases = [dict(id=i) for i in range(7)]
        baseline = dict(
            tasks=[
                dict(case=i, n=int(i < 6), hits=int(i < 5), passages=2 * int(i < 5))
                for i in range(7)
            ]
        )
        shutdown = dict(stage="shutdown", gw_exit=0, browser_exit=0)
        rows = [
            dict(
                stage="eval",
                status=200,
                ms=1,
                case=i,
                hit=i != 2,
                body=False,
                results=[dict(hit=i != 2, kind="snippet")],
            )
            for i in range(7)
        ] + [shutdown]
        check = report(cases, baseline, rows)
        self.assertEqual(check["relative_coverage"], 0.8)
        self.assertEqual(check["ds_mean_passages_on_positive"], 2)
        self.assertEqual(check["gw_mean_passages_on_positive"], 0.8)
        self.assertEqual(check["no_reference"], [6])
        self.assertTrue(check["passes_80_percent"])
        rows[0]["hit"] = False
        self.assertFalse(report(cases, baseline, rows)["passes_80_percent"])
        for broken in [rows[1:], rows[:-1], [rows[0]] + rows]:
            with self.assertRaises(ValueError):
                report(cases, baseline, broken)


if __name__ == "__main__":
    unittest.main()
