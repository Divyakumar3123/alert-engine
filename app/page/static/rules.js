// A sentence keeps its operands intact. Only groups need an editing shape,
// so switching and/or never rebuilds or loses a child's settings.
export function sentence(condition) {
  const join = condition.all ? "all" : condition.any ? "any" : null;
  if (join) return { join, parts: condition[join].map(sentence) };
  return structuredClone(condition);
}

export function condition(node) {
  if (node.parts) return { [node.join]: node.parts.map(condition) };
  return structuredClone(node);
}

const words = {
  gt: "above", gte: "at or above", lt: "below", lte: "at or below",
  crosses_above: "crosses above", crosses_below: "crosses below"
};
export const operator = op => words[op] ?? op.replaceAll("_", " ");
export const joinWord = join => join === "all" ? "and" : "or";

export const fields = {
  "statistics.valuations_metrics.trailing_pe": "P/E",
  "statistics.valuations_metrics.forward_pe": "Forward P/E",
  "statistics.valuations_metrics.market_capitalization": "Market cap",
  "earnings.earnings.0.surprise_prc": "Last earnings surprise %",
  "earnings.earnings.0.eps_actual": "Reported EPS",
  "earnings.earnings.0.eps_estimate": "Expected EPS",
  "statistics.financials.profit_margin": "Profit margin",
  "statistics.dividends_and_splits.forward_annual_dividend_yield": "Dividend yield"
};

export function isNews(node) {
  return node.left?.news && node.op === "gt" && node.right.value === 0;
}

function operandText(part) {
  if (part.price) return "price";
  if (part.news) return "news";
  if (part.field) return fields[part.field] ?? part.field;
  if (!part.indicator) return String(part.value);
  return indicatorText(part.indicator);
}

function indicatorText({ name, interval, output, time_period, ...settings }) {
  const line = output && output !== name ? output.replace(name + "_", "").replaceAll("_", " ") : "";
  const extras = Object.entries(settings).map(([k, v]) => k.replaceAll("_", " ") + " " + v);
  return [name.toUpperCase(), line, time_period, "(" + [interval, ...extras].join(", ") + ")"].filter(Boolean).join(" ");
}

// The API names an operand by its settings, such as "rsi(5min,time_period=14)".
export function valueName(key) {
  if (fields[key]) return fields[key];
  const [, name, settings, output] = key.match(/^(\w+)\(([^)]*)\)(?:\.(\w+))?$/) ?? [];
  if (!name) return key === "price" ? "Price" : key.split(".").at(-1).replaceAll("_", " ");
  return indicatorText({ name, output, interval: settings.split(",")[0], time_period: settings.match(/time_period=(\d+)/)?.[1] });
}

// A rule that was saved without a name goes by its sentence.
export function ownName(rule) {
  return [rule.text, describe(sentence(rule.condition))].includes(rule.name) ? "" : rule.name;
}
export const title = rule => ownName(rule) || describe(sentence(rule.condition));

export function describe(node) {
  if (node.parts) {
    return node.parts.map(child => child.parts ? "(" + describe(child) + ")" : describe(child))
      .join(" " + joinWord(node.join) + " ");
  }
  if (isNews(node)) return "news arrives";
  return [operandText(node.left), operator(node.op), operandText(node.right)].join(" ");
}

export function timing(node) {
  const modes = new Set();
  function visit(n) {
    if (n.parts) return n.parts.forEach(visit);
    for (const p of [n.left, n.right]) {
      if (p.indicator) modes.add(p.indicator.interval === "1day" ? "daily" : "intraday");
      if (p.field != null) modes.add("daily");
      if (p.news) modes.add("news");
    }
  }
  visit(node);
  if (modes.has("intraday") && modes.has("daily")) return "mixed";
  if (modes.has("news")) return "news";
  return modes.has("intraday") ? "intraday" : "daily";
}

export function levelOf(c) {
  if (c.left?.price) return c.right.value;
  if (c.right?.price) return c.left.value;
}

export const starters = {
  level: "Price crosses a level", rsi: "RSI oversold",
  average: "Crosses 20-day average", macd: "MACD crosses signal",
  move: "Up 1% in an hour", beat: "Earnings beat",
  pe: "P/E below 20", news: "News arrives"
};

export function example(key, price) {
  const indicator = (name, interval, settings) => ({ indicator: { name, interval, ...settings } });
  const compare = (left, op, right) => ({ left, op, right });
  switch (key) {
    case "rsi": return compare(indicator("rsi", "5min", { time_period: 14 }), "lt", { value: 30 });
    case "average": return compare({ price: {} }, "crosses_above", indicator("sma", "1day", { time_period: 20 }));
    case "macd": return compare(indicator("macd", "1h"), "crosses_above", indicator("macd", "1h", { output: "macd_signal" }));
    case "move": return compare(indicator("roc", "5min", { time_period: 12 }), "gte", { value: 1 });
    case "beat": return compare({ field: "earnings.earnings.0.eps_actual" }, "gt", { field: "earnings.earnings.0.eps_estimate" });
    case "pe": return compare({ field: "statistics.valuations_metrics.trailing_pe" }, "lt", { value: 20 });
    case "news": return compare({ news: {} }, "gt", { value: 0 });
    default: return compare({ price: {} }, "crosses_above", { value: price > 0 ? Number((price * 1.01).toPrecision(5)) : 355 });
  }
}

// A validation error may name the indicator and put the parameter in the reason.
export function errorTarget(message, paths) {
  const split = message.indexOf(": ");
  if (split < 0) return { path: "", reason: message };
  let path = message.slice(0, split);
  const reason = message.slice(split + 2);
  if (path.endsWith(".indicator")) {
    const param = path + "." + reason.split(" ")[0];
    if (paths.has(param)) path = param;
  }
  while (path && !paths.has(path)) {
    const end = Math.max(path.lastIndexOf("."), path.lastIndexOf("["));
    path = end < 0 ? "" : path.slice(0, end);
  }
  return { path, reason: path ? reason : message };
}
