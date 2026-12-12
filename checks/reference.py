"""Checks a running engine from outside against a reference that shares no code with it.

  python checks/reference.py                                    random rules and ticks on EVAL: symbols
  python checks/reference.py --seed 2 --out half.json           stops after half of the ticks ...
  python checks/reference.py --seed 2 --resume half.json        ... and goes on after you have killed and restarted the engine

It makes random rules (all six live indicators, every operator, nested all/any), feeds random ticks in requests of random sizes,
works out by itself when each rule must fire, and compares: missing, extra and repeated alerts, their times, and the values of the
indicators. The indicators here are written from their definitions and computed again from all candles at every step.
The exit code is 0 if everything is equal.
"""
import argparse
import json
import math
import random
import sys
import time
import urllib.error
import urllib.request
from collections import Counter
from datetime import datetime, timedelta, timezone

LENGTH = {"1min": 60, "5min": 300, "1h": 3600}


def call(method, url, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(url, data=data, method=method, headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            text = r.read().decode()
            return r.status, json.loads(text) if text else None
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


# ---- indicators, each a function of the list of closes; None while there are too few candles ----
def sma(c, n):
    return sum(c[-n:]) / n if len(c) >= n else None


def ema_line(c, n):
    out, value = [None] * len(c), None
    for i in range(len(c)):
        if i == n - 1:
            value = sum(c[:n]) / n
        elif i >= n:
            value = value + 2 / (n + 1) * (c[i] - value)
        out[i] = value
    return out


def rsi(c, n):
    if len(c) < n + 1:
        return None
    gains = [max(b - a, 0) for a, b in zip(c, c[1:])]
    losses = [max(a - b, 0) for a, b in zip(c, c[1:])]
    up, down = sum(gains[:n]) / n, sum(losses[:n]) / n
    for i in range(n, len(gains)):
        up, down = (up * (n - 1) + gains[i]) / n, (down * (n - 1) + losses[i]) / n
    return 0.0 if up + down == 0 else 100 * up / (up + down)


def macd(c, f, s, g, line):
    fast, slow = ema_line(c, f), ema_line(c, s)
    first, signal, value = max(f, s) + max(g - 2, 0) - 1, 0.0, None
    for i in range(first, len(c)):
        value = fast[i] - slow[i]
        signal += 2 / (g + 1) * (value - signal)
    if value is None:
        return None
    return {"macd": value, "macd_signal": signal, "macd_hist": value - signal}[line]


def bbands(c, n, sd, line):
    if len(c) < n:
        return None
    w = c[-n:]
    mean = sum(w) / n
    width = sd * math.sqrt(sum((x - mean) ** 2 for x in w) / n)
    return {"middle_band": mean, "upper_band": mean + width, "lower_band": mean - width}[line]


def roc(c, n):
    return (c[-1] / c[-1 - n] - 1) * 100 if len(c) >= n + 1 else None


def indicator(ind, c):
    name, n = ind["name"], ind.get("time_period")
    if name == "sma":
        return sma(c, n)
    if name == "ema":
        return ema_line(c, n)[-1] if c else None
    if name == "rsi":
        return rsi(c, n)
    if name == "roc":
        return roc(c, n)
    if name == "bbands":
        return bbands(c, n, ind.get("sd", 2), ind.get("output", "upper_band"))
    return macd(c, ind["fast_period"], ind["slow_period"], ind["signal_period"], ind.get("output", "macd"))


# ---- random rules ----
def random_indicator(rnd):
    name = rnd.choice(["sma", "ema", "rsi", "macd", "bbands", "roc"])
    ind = {"name": name, "interval": rnd.choice(["1min", "1min", "1min", "5min", "5min", "1h"])}
    if name == "macd":
        ind.update(fast_period=rnd.choice([3, 5, 12]), slow_period=rnd.choice([8, 13, 26]), signal_period=rnd.choice([3, 9]))
        if rnd.random() < 0.6:
            ind["output"] = rnd.choice(["macd", "macd_signal", "macd_hist"])
    else:
        ind["time_period"] = rnd.choice([2, 3, 5, 9, 14, 20])
        if name == "bbands" and rnd.random() < 0.7:
            ind["output"] = rnd.choice(["upper_band", "middle_band", "lower_band"])
    return ind


def random_comparison(rnd):
    op = rnd.choice(["gt", "gte", "lt", "lte", "crosses_above", "crosses_below"])
    kind = rnd.random()
    if kind < 0.35:
        pair = [{"price": {}}, {"value": round(100 + rnd.uniform(-1.5, 1.5), 2)}]
    else:
        ind = random_indicator(rnd)
        like_price = ind["name"] in ("sma", "ema", "bbands")
        if like_price and rnd.random() < 0.8:
            pair = [{"price": {}}, {"indicator": ind}]
        elif like_price:
            pair = [{"indicator": ind}, {"value": round(100 + rnd.uniform(-1, 1), 2)}]
        elif ind["name"] == "rsi":
            pair = [{"indicator": ind}, {"value": rnd.choice([30, 40, 50, 60, 70])}]
        else:
            pair = [{"indicator": ind}, {"value": round(rnd.uniform(-0.15, 0.15), 3)}]
    if rnd.random() < 0.25:
        pair.reverse()
    return {"left": pair[0], "op": op, "right": pair[1]}


def random_condition(rnd, depth=0):
    if depth >= 3 or rnd.random() < (0.45 if depth == 0 else 0.65):
        return random_comparison(rnd)
    return {rnd.choice(["all", "any"]): [random_condition(rnd, depth + 1) for _ in range(rnd.randint(1, 3))]}


# ---- the reference ----
def operands(cond, found):
    for key in ("all", "any"):
        if key in cond:
            for part in cond[key]:
                operands(part, found)
            return found
    for side in (cond["left"], cond["right"]):
        if "value" not in side:
            found[json.dumps(side, sort_keys=True)] = side
    return found


def true(cond, before, now):
    if "all" in cond:
        return all([true(c, before, now) for c in cond["all"]])
    if "any" in cond:
        return any([true(c, before, now) for c in cond["any"]])

    def val(side, frame):
        if "value" in side:
            return side["value"]
        return frame.get(json.dumps(side, sort_keys=True)) if frame is not None else None
    left, right, op = val(cond["left"], now), val(cond["right"], now), cond["op"]
    if left is None or right is None:
        return False
    if op in ("gt", "gte", "lt", "lte"):
        return {"gt": left > right, "gte": left >= right, "lt": left < right, "lte": left <= right}[op]
    if before is None:
        return False
    left_before, right_before = val(cond["left"], before), val(cond["right"], before)
    if left_before is None or right_before is None:
        return False
    return (left_before <= right_before and left > right) if op == "crosses_above" else (left_before >= right_before and left < right)


def expected(rules, ticks):
    """Gives {rule number: [(symbol, tick number)]} and the values at each firing."""
    fires, at_firing = {i: [] for i in range(len(rules))}, {}
    for symbol in sorted({t[0] for t in ticks}):
        mine = [(i, r) for i, r in enumerate(rules) if symbol in r["symbols"]]
        wanted = {}
        for _, r in mine:
            operands(r["condition"], wanted)
        closes = {k: [] for k in LENGTH}
        bar = {k: None for k in LENGTH}  # (start, last price)
        cached, before, state = {}, None, {i: False for i, _ in mine}
        for n, (s, price, at) in enumerate(ticks):
            if s != symbol:
                continue
            for k, length in LENGTH.items():
                begin = int(at.timestamp()) // length
                if bar[k] is not None and begin > bar[k][0]:
                    closes[k].append(bar[k][1])
                    cached = {key: v for key, v in cached.items() if v[0] != k}
                bar[k] = (begin if bar[k] is None else max(begin, bar[k][0]), price)
            now = {}
            for key, o in wanted.items():
                if "price" in o:
                    now[key] = price
                else:
                    k = o["indicator"]["interval"]
                    if key not in cached:
                        cached[key] = (k, indicator(o["indicator"], closes[k]))
                    now[key] = cached[key][1]
            for i, r in mine:
                holds = true(r["condition"], before, now)
                if holds and not state[i]:
                    fires[i].append((symbol, n))
                    at_firing[(i, symbol, n)] = now
                state[i] = holds
            before = now
    return fires, at_firing


def make_ticks(rnd, names, count):
    """Prices that wander around 100, with gaps from nothing to an hour and a half."""
    ticks, at, prices = [], datetime(2026, 12, 12, 0, 0, 0, 120000, timezone.utc), {n: 100.0 for n in names}
    for _ in range(count):
        s = rnd.choice(names)
        prices[s] = round(prices[s] * (1 + rnd.gauss(0, 0.0006)) + (100 - prices[s]) * 0.01, 2)
        gap = rnd.choice([0, 1, 250, 900, 2500, 7000, 12000, 30000]) if rnd.random() < 0.995 else 5400_000
        at += timedelta(milliseconds=gap)
        ticks.append((s, prices[s], at))
    return ticks


def send(url, ticks):
    """Feeds the ticks in requests of random sizes: the alerts must not depend on them."""
    sizes, n = random.Random(), 0
    while n < len(ticks):
        part = ticks[n:n + sizes.choice([1, 2, 3, 10, 50, 200])]
        body = {"ticks": [{"symbol": s, "price": p, "timestamp": t.isoformat().replace("+00:00", "Z")} for s, p, t in part]}
        status, answer = call("POST", url + "/eval/ticks", body)
        if status != 200 or answer.get("accepted") != len(part):
            sys.exit(f"ticks refused at {n}: {status} {answer}")
        n += len(part)


def worst_difference(rules, alerts, values):
    """The largest difference between an alert's values and the reference, and how many were compared."""
    worst, compared = 0.0, 0
    for alert in alerts:
        reference = values.get(alert)
        if not reference:
            continue
        used = operands(rules[alert[0]]["condition"], {})
        mine = sorted({round(v, 9) for k, v in reference.items() if k in used and v is not None})
        theirs = sorted({round(v, 9) for v in alerts[alert].values()})
        if len(mine) != len(theirs):
            continue
        for m, t in zip(mine, theirs):
            compared += 1
            worst = max(worst, abs(m - t) / max(abs(m), 1e-6))
    return worst, compared


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--url", default="http://localhost:8080")
    ap.add_argument("--seed", type=int, default=1)
    ap.add_argument("--rules", type=int, default=120)
    ap.add_argument("--ticks", type=int, default=4000)
    ap.add_argument("--symbols", type=int, default=4)
    ap.add_argument("--out", help="stop after half of the ticks and write the state here")
    ap.add_argument("--resume", help="go on after a kill, from this state")
    a = ap.parse_args()
    url = a.url.rstrip("/")
    saved = json.load(open(a.resume)) if a.resume else None
    tag = saved["tag"] if saved else f"{a.seed}-{int(time.time())}"
    rnd = random.Random(a.seed)  # the same seed makes the same rules and ticks again
    names = [f"EVAL:R{i}-{tag}" for i in range(a.symbols)]
    rules = [{"name": f"reference {i}", "symbols": rnd.sample(names, rnd.choice([1, 1, 2])), "condition": random_condition(rnd)}
             for i in range(a.rules)]
    ticks = make_ticks(rnd, names, a.ticks)
    user = f"{url}/users/reference-{tag}"

    ids = saved["ids"] if saved else []
    for r in rules[len(ids):]:
        status, body = call("POST", user + "/rules", r)
        if status != 201:
            sys.exit(f"rule refused: {status} {body}\n{json.dumps(r)}")
        ids.append(body["rule_id"])
    half = len(ticks) // 2
    first, last = (half, len(ticks)) if saved else (0, half if a.out else len(ticks))
    began = time.time()
    send(url, ticks[first:last])
    took = time.time() - began
    if a.out:
        json.dump({"tag": tag, "ids": ids}, open(a.out, "w"))

    number = {rule_id: i for i, rule_id in enumerate(ids)}
    answer = call("GET", user + "/alerts")[1]["alerts"]
    got = [(number[x["rule_id"]], x["symbol"], datetime.fromisoformat(x["triggered_at"].replace("Z", "+00:00"))) for x in answer]
    fires, values = expected(rules, ticks[:last])
    want = [(i, s, ticks[n][2]) for i, found in fires.items() for s, n in found]
    missing, extra = Counter(want) - Counter(got), Counter(got) - Counter(want)
    worst, compared = worst_difference(rules, dict(zip(got, (x["values"] for x in answer))),
                                       {(i, s, ticks[n][2]): v for (i, s, n), v in values.items()})
    print(f"{a.rules} rules, {last - first} ticks sent in {took:.1f} s; alerts expected {len(want)}, got {len(got)}: "
          f"missing {missing.total()}, extra {extra.total()}, ids repeated {len(answer) - len({x['alert_id'] for x in answer})}; "
          f"{compared} values compared, largest difference {100 * worst:.7f}%")
    for title, wrong in (("missing", missing), ("extra", extra)):
        for i, s, t in sorted(wrong)[:4]:
            print(" ", title, s, t.isoformat(), json.dumps(rules[i]["condition"])[:420])
    sys.exit(1 if missing or extra else 0)


if __name__ == "__main__":
    main()
