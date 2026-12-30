"""Parallax guest: summarise access log lines, a few hundred per checkpoint."""
import re

LINES_PER_STEP = 250
LATENCY_BOUNDS = [10, 25, 50, 100, 250, 500, 1000, 2500, 5000]
LINE = re.compile(r'^\S+ \S+ \S+ \[[^\]]+\] "[A-Z]+ (\S+) [^"]*" (\d{3}) \S+ (\d+)$')


def step(state, input):
    lines = input["lines"]
    state = state or {
        "cursor": 0,
        "malformed": 0,
        "statuses": {},
        "paths": {},
        "latency": [0] * (len(LATENCY_BOUNDS) + 1),
    }
    end = min(state["cursor"] + LINES_PER_STEP, len(lines))
    for line in lines[state["cursor"]:end]:
        match = LINE.match(line)
        if match is None:
            state["malformed"] += 1
            continue
        path, status, millis = match.group(1).split("?")[0], match.group(2), int(match.group(3))
        state["statuses"][status] = state["statuses"].get(status, 0) + 1
        entry = state["paths"].setdefault(path, {"hits": 0, "errors": 0})
        entry["hits"] += 1
        entry["errors"] += status.startswith("5")
        bucket = next((i for i, bound in enumerate(LATENCY_BOUNDS) if millis <= bound), len(LATENCY_BOUNDS))
        state["latency"][bucket] += 1
    state["cursor"] = end
    done = end == len(lines)
    return {"state": state, "done": done, "result": report(state) if done else None}


def report(state):
    requests = sum(state["latency"])
    errors = sum(path["errors"] for path in state["paths"].values())
    ranked = [{"path": path, **counts} for path, counts in state["paths"].items()]
    return {
        "requests": requests,
        "malformed": state["malformed"],
        "error_rate": errors / requests if requests else 0,
        "p95_ms": percentile(state["latency"], 0.95),
        "statuses": state["statuses"],
        "busiest": sorted(ranked, key=lambda p: (-p["hits"], p["path"]))[:5],
        "failing": sorted((p for p in ranked if p["errors"]), key=lambda p: (-p["errors"], p["path"]))[:5],
    }


def percentile(buckets, fraction):
    """Upper bound of the bucket holding the percentile, or None above the last bound."""
    seen, wanted = 0, fraction * sum(buckets)
    for bound, count in zip(LATENCY_BOUNDS, buckets):
        seen += count
        if seen >= wanted:
            return bound
    return None
