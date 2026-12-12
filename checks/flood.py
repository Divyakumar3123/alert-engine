"""Load from outside: many users, many rules, many ticks on a fixed clock. Counts the alerts exactly and measures the delay.

  python checks/flood.py [--url http://localhost:8080] [--users 500] [--rules 10000] [--symbols 200] [--rate 2000] [--seconds 20] [--clean]

Every request holds the ticks of one slice of time and is sent on the clock, whether or not the last one was answered. The delay of a
request is the time from its moment on the clock until every rule was checked and every alert was saved, with the network in it.
Over a slow network use --slice 1. --clean deletes the rules afterwards. The exit code is 0 if no alert is missing, extra or repeated.
"""
import argparse
import http.client
import json
import queue
import random
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from urllib.parse import urlparse

local = threading.local()


secure = False


def call(host, method, path, body=None):
    for attempt in (1, 2):
        if getattr(local, "conn", None) is None:
            local.conn = (http.client.HTTPSConnection if secure else http.client.HTTPConnection)(host, timeout=60)
        try:
            local.conn.request(method, path, json.dumps(body) if body is not None else None, {"Content-Type": "application/json"})
            r = local.conn.getresponse()
            return r.status, json.loads(r.read() or b"null")
        except (http.client.HTTPException, OSError):
            local.conn = None
            if attempt == 2:
                raise


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", default="http://localhost:8080")
    ap.add_argument("--users", type=int, default=500)
    ap.add_argument("--rules", type=int, default=10000)
    ap.add_argument("--symbols", type=int, default=200)
    ap.add_argument("--rate", type=int, default=2000)
    ap.add_argument("--seconds", type=int, default=20)
    ap.add_argument("--slice", type=float, default=0.1)
    ap.add_argument("--clean", action="store_true", help="delete the rules afterwards")
    a = ap.parse_args()
    global secure
    secure = a.url.startswith("https")
    host, tag, rnd = urlparse(a.url).netloc, int(time.time()), random.Random(5)
    names = [f"EVAL:F{i}-{tag}" for i in range(a.symbols)]
    rules = []
    for i in range(a.rules):
        op, level = rnd.choice(["gt", "lt", "crosses_above", "crosses_below"]), round(100 + rnd.uniform(-2, 2), 2)
        rules.append((f"f{tag}-{i % a.users}", rnd.choice(names), op, level))
    began = time.time()
    with ThreadPoolExecutor(32) as pool:
        made = list(pool.map(lambda r: call(host, "POST", f"/users/{r[0]}/rules", {
            "symbols": [r[1]], "condition": {"left": {"price": {}}, "op": r[2], "right": {"value": r[3]}}}), rules))
    took = time.time() - began
    ids, made = [m[1].get("rule_id") for m in made], [m[0] for m in made]
    print(f"{made.count(201)} of {a.rules} rules made for {a.users} users in {took:.1f} s ({a.rules / took:.0f} a second)")

    prices, at, slices = {n: 100.0 for n in names}, datetime(2026, 12, 12, 0, 0, tzinfo=timezone.utc), []
    for _ in range(int(a.seconds / a.slice)):
        part = []
        for _ in range(int(a.rate * a.slice)):
            s = rnd.choice(names)
            prices[s] = round(prices[s] + rnd.gauss(0, 0.05) + (100 - prices[s]) * 0.01, 2)
            at += timedelta(microseconds=1000)
            part.append((s, prices[s], at))
        slices.append(part)
    expected, by_symbol = 0, {n: [] for n in names}
    for part in slices:
        for s, p, _ in part:
            by_symbol[s].append(p)
    for _, s, op, level in rules:
        before, held = None, False
        for p in by_symbol[s]:
            holds = {"gt": p > level, "lt": p < level,
                     "crosses_above": before is not None and before <= level < p,
                     "crosses_below": before is not None and before >= level > p}[op]
            expected += holds and not held
            before, held = p, holds

    bodies = [{"ticks": [{"symbol": s, "price": p, "timestamp": t.isoformat().replace("+00:00", "Z")} for s, p, t in part]} for part in slices]
    times, wrong, work, start = [], 0, queue.Queue(), time.time() + 0.2

    def sender():  # one sender keeps the ticks of a symbol in order; waiting requests show up as delay against the clock
        nonlocal wrong
        while (item := work.get()) is not None:
            due, body = item
            time.sleep(max(0, due - time.time()))
            status, _ = call(host, "POST", "/eval/ticks", body)
            times.append(time.time() - due)
            wrong += status != 200
    for i, body in enumerate(bodies):
        work.put((start + i * a.slice, body))
    work.put(None)
    thread = threading.Thread(target=sender)
    thread.start()
    thread.join()
    total = time.time() - start
    with ThreadPoolExecutor(16) as pool:
        found = [x for part in pool.map(lambda u: call(host, "GET", f"/users/f{tag}-{u}/alerts")[1]["alerts"], range(a.users)) for x in part]
    times.sort()
    print(f"{sum(map(len, slices))} ticks on {a.symbols} symbols in {total:.1f} s (asked {a.rate} a second), refused requests {wrong}; "
          f"alerts expected {expected}, got {len(found)}, ids repeated {len(found) - len({x['alert_id'] for x in found})}")
    print(f"delay from sending to saved: half under {times[len(times) // 2] * 1000:.0f} ms, 99% under {times[int(len(times) * .99)] * 1000:.0f} ms, worst {times[-1] * 1000:.0f} ms")
    if a.clean:
        with ThreadPoolExecutor(32) as pool:
            gone = list(pool.map(lambda r: call(host, "DELETE", f"/users/{r[0][0]}/rules/{r[1]}")[0], zip(rules, ids)))
        print(f"{sum(200 <= g < 300 for g in gone)} rules deleted again")
    sys.exit(0 if len(found) == expected == len({x["alert_id"] for x in found}) and not wrong else 1)


if __name__ == "__main__":
    main()
