import test from "node:test";
import assert from "node:assert/strict";
import { condition, describe, errorTarget, example, ownName, sentence, starters, timing, title } from "./rules.js";
import { mergeAlerts, shortValues } from "./alerts.js";

test("editable sentences round-trip nested conditions and all starting points", () => {
  for (const key of Object.keys(starters)) {
    const rule = example(key, 100);
    assert.deepEqual(condition(sentence(rule)), rule);
  }
  const tree = { all: [example("level", 100), { any: [example("pe"), example("news")] }] };
  const draft = sentence(tree);
  assert.equal(describe(draft), "price crosses above 101 and (P/E below 20 or news arrives)");
  assert.deepEqual(condition(draft), tree);
  draft.parts[1].parts[1] = example("rsi");
  assert.equal(timing(draft), "mixed");
  assert.deepEqual(tree.all[1].any[1], example("news"));
});

test("server errors select exact fields or the nearest available parent", () => {
  const path = "condition.all[1].left.indicator";
  const paths = new Set([path, path + ".time_period", "symbols"]);
  assert.equal(errorTarget(path + ".time_period: too small", paths).path, path + ".time_period");
  assert.equal(errorTarget(path + ": time_period must be positive", paths).path, path + ".time_period");
  assert.equal(errorTarget(path + ".other: unknown", paths).path, path);
  assert.equal(errorTarget("symbols[2]: required", paths).path, "symbols");
});

test("inclusive cursor preserves distinct alerts with the same timestamp, newest first", () => {
  const known = new Map();
  const [a,b,c] = ["a","b","c"].map(alert_id => ({ alert_id, detected_at: "2026-12-12T00:00:00Z" }));
  assert.deepEqual(mergeAlerts(known, [a]), [a]);
  assert.deepEqual(mergeAlerts(known, [a,b,b,c]), [c,b]);
  assert.deepEqual(mergeAlerts(known, [b,c]), []);
});

test("values and rules without a name are shown in a trader's words", () => {
  const values = {
    "price": 47693.31, "rsi(5min,time_period=14)": 28.412345678, "news": 1,
    "macd(1h,fast_period=12,signal_period=9,slow_period=26).macd_signal": -0.0123456789,
    "statistics.valuations_metrics.market_capitalization": 4921323288978, "balance_sheet.balance_sheet.0.assets.total_assets": 12
  };
  assert.equal(shortValues(values, "price"), "RSI 14 (5min) 28.4123 · MACD signal (1h) -0.0123457 · Market cap 4.92T · total assets 12");
  const condition = example("rsi"), sentenceOfRule = "RSI 14 (5min) below 30";
  assert.equal(title({ name: "Dip", text: "rsi(5min,time_period=14) lt 30", condition }), "Dip");
  for (const name of ["rsi(5min,time_period=14) lt 30", sentenceOfRule]) {
    const rule = { name, text: "rsi(5min,time_period=14) lt 30", condition };
    assert.equal(title(rule), sentenceOfRule);
    assert.equal(ownName(rule), "");
  }
});
