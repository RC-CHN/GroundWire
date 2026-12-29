"""Run on the AstrBot host. Only output counts for a fixed public case file."""

import argparse
from contextlib import closing
import datetime as dt
import hashlib
import json
from pathlib import Path
import sqlite3

from evidence import coverage, matches


def records(db, until, timed=False):
    with closing(sqlite3.connect(db.resolve().as_uri() + "?mode=ro", uri=True)) as conn:
        conn.execute("pragma query_only=on")
        # Extract only the exact tool's query and its search result objects.
        rows = conn.execute(
            """
            SELECT trace_id,
                   json_extract(call, '$.args.query'),
                   json_extract(reply, '$.results'),
                   (json_extract(data, '$.end_time_unix_nano') -
                    json_extract(data, '$.start_time_unix_nano'))/1000000
            FROM (
                SELECT trace_id, data,
                       json_extract(data, '$.attributes."astrbot.tool_name"') AS call,
                       json_extract(data, '$.attributes."astrbot.tool_result"') AS reply
                FROM spans WHERE instr(data, 'web_search_deepseek') > 0
            )
            WHERE CASE WHEN json_valid(call) AND json_valid(reply)
                       THEN json_extract(call, '$.name')='web_search_deepseek'
                       AND json_extract(call,'$.ts') < ? END
        """,
            (until,),
        )
        for trace, query, results, ms in rows:
            if query and results:
                record = (trace, query, json.loads(results)[:5])
                yield (*record, ms) if timed else record


def _object(value):
    if isinstance(value, str):
        try:
            value = json.loads(value)
        except ValueError:
            return {}
    return value if isinstance(value, dict) else {}


def _reply(conn, ref, seq, call_id):
    # Parallel calls can finish in any order. Never borrow a response across
    # conversations or across the next user/assistant message.
    if not isinstance(call_id, str) or not call_id:
        return None
    replies = conn.execute(
        """
        SELECT json_extract(payload, '$.message.role'),
               json_extract(payload, '$.message.tool_call_id'),
               CASE WHEN json_extract(payload, '$.message.role') = 'tool'
                    AND json_extract(payload, '$.message.tool_call_id') = ?
                    THEN json_extract(payload, '$.message.content') END
        FROM conversation_events
        WHERE conversation_ref = ? AND seq > ? AND seq <= ? AND json_valid(payload)
        ORDER BY seq
        """,
        (call_id, ref, seq, seq + 12),
    )
    for role, cid, content in replies:
        if role in ("user", "assistant"):
            break
        if role == "tool" and cid == call_id:
            items = _object(content).get("results")
            if isinstance(items, list) and all(isinstance(r, dict) for r in items[:5]):
                return items[:5]
            break
    return None


def event_scores(db, cases):
    """Read v4 tool events for an approved digest list, without exporting text."""
    wanted = {c["query_sha256"] for c in cases}
    if len(wanted) != len(cases):
        raise ValueError("Duplicate query digest")
    calls = []
    steps = set()
    total = 0
    with closing(sqlite3.connect(db.resolve().as_uri() + "?mode=ro", uri=True)) as conn:
        conn.execute("pragma query_only=on")
        rows = conn.execute(
            """
            SELECT conversation_ref, seq, json_extract(payload, '$.message.tool_calls')
            FROM conversation_events
            WHERE instr(payload, 'web_search_deepseek') > 0
              AND json_valid(payload) AND json_type(payload, '$.message.tool_calls') = 'array'
            """
        )
        for ref, seq, raw in rows:
            for call in json.loads(raw):
                fn = _object(_object(call).get("function"))
                if fn.get("name") != "web_search_deepseek":
                    continue
                query = _object(fn.get("arguments")).get("query")
                if not isinstance(query, str) or not query:
                    continue
                total += 1
                if hashlib.sha256(query.encode()).hexdigest() not in wanted:
                    continue
                steps.add((ref, seq))
                results = _reply(conn, ref, seq, _object(call).get("id"))
                calls.append((ref, query, results, None))
    scores = exact_scores(cases, calls)
    scores["total"] = total
    scores["steps"] = len(steps)
    scores["conversations"] = scores.pop("traces")
    return scores


def exact_scores(cases, calls):
    """Join on the original query without publishing it. Reject trace leakage."""
    by_digest = {}
    for trace, query, results, ms in calls:
        key = hashlib.sha256(query.encode()).hexdigest()
        by_digest.setdefault(key, []).append((trace, results, ms))
    used = {}
    tasks = []
    for case in cases:
        rows = by_digest.get(case["query_sha256"], [])
        if len(rows) != 1:
            raise ValueError(
                f"Expected one exact call for case {case['id']}, found {len(rows)}"
            )
        trace, results, ms = rows[0]
        if used.setdefault(trace, case["split"]) != case["split"]:
            raise ValueError("A trace spans both splits")
        hits = [
            matches(
                case["patterns"],
                r.get("url", ""),
                r.get("snippet") or "",
                case.get("site"),
            )
            for r in results or []
        ]
        tasks.append(
            dict(
                case=case["id"],
                n=int(results is not None),
                hits=int(any(hits)),
                passages=sum(hits),
                first=hits.index(True) + 1 if any(hits) else 0,
                ms=ms,
            )
        )
    return dict(total=len(calls), matched=len(tasks), traces=len(used), tasks=tasks)


def summarize(cases, calls):
    tasks = []
    used = set()
    for c in sorted(cases, key=lambda x: x["split"]):
        p = c["patterns"]
        scores = []
        for tr, query, results in calls:
            if coverage(p, query) != len(p):
                continue
            if c["split"] == "dev":
                used.add(tr)
            elif tr in used:
                continue
            scores.append(
                sum(
                    matches(p, r.get("url", ""), r.get("snippet") or "")
                    for r in results
                )
            )
        tasks.append(
            dict(
                case=c["id"],
                n=len(scores),
                hits=sum(bool(x) for x in scores),
                passages=sum(scores),
            )
        )
    return dict(total=len(calls), traces=len({r[0] for r in calls}), tasks=tasks)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("db", type=Path)
    parser.add_argument("cases", type=Path)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--until", type=dt.datetime.fromisoformat)
    mode.add_argument(
        "--events", action="store_true", help="exact matching on data_v4.db"
    )
    parser.add_argument("--exact", action="store_true")
    args = parser.parse_args()
    cases = json.loads(args.cases.read_text())
    if args.events:
        scores = event_scores(args.db, cases)
    else:
        scores = (exact_scores if args.exact else summarize)(
            cases, list(records(args.db, args.until.timestamp(), timed=args.exact))
        )
    print(json.dumps(scores))
