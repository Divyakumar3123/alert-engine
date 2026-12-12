import { el } from "./dom.js";
import { fields } from "./rules.js";

export function piece(path, ...contents) {
  const box = el("span", "piece");
  box.dataset.path = path;
  box.append(...contents);
  return box;
}

export function select(label, items, value, commit) {
  const menu = el("select");
  menu.setAttribute("aria-label", label);
  let group = menu;
  for (const [id, name, hint] of items) {
    if (id == null) {
      group = el("optgroup");
      group.label = name;
      menu.append(group);
      continue;
    }
    const opt = new Option(name, id);
    if (hint) opt.title = hint;
    group.append(opt);
  }
  menu.value = value;
  if (!menu.selectedOptions.length) menu.add(new Option(value, value, true, true));
  menu.title = menu.selectedOptions[0].title || label;
  menu.onchange = () => commit(menu.value);
  return menu;
}

function input(label, target, key, numeric, changed, limits = {}) {
  const field = el("input");
  field.type = numeric ? "number" : "text";
  if (numeric) {
    field.step = limits.type === "int" ? "1" : "any";
    if (limits.min != null) field.min = limits.min;
    if (limits.max != null) field.max = limits.max;
  }
  field.setAttribute("aria-label", label);
  field.title = label;
  field.value = key in target ? (target[key] ?? "") : (limits.default ?? "");
  field.oninput = () => {
    target[key] = numeric ? (Number.isFinite(field.valueAsNumber) ? field.valueAsNumber : null) : field.value;
    changed();
  };
  return field;
}

const plain = name => name.replaceAll("_", " ");
const lineName = name => plain(name).replace(/^macd /, "").replace(/^macd$/, "MACD");
const knownFields = Object.entries(fields);

function indicatorSettings(ind, meta, path, catalog, update) {
  const controls = el("span", "settings");
  const intervals = meta.live ? catalog.intervals : ["1day"];
  controls.append(piece(path + ".interval", select("Interval", intervals.map(i => [i, i]), ind.interval, v => {
    ind.interval = v;
    update();
  })));
  const more = el("details", "more");
  more.append(el("summary", "", "Settings"));
  for (const p of meta.params ?? []) {
    const common = p.name === "time_period";
    const label = common ? "period" : plain(p.name);
    const choices = p.choices ?? [];
    const control = choices.length
      ? select(label, choices.map(c => [c, c]), ind[p.name] ?? p.default, v => {
          ind[p.name] = typeof p.default === "number" ? Number(v) : v;
          update();
        })
      : input(label, ind, p.name, p.type !== "string", update, p);
    const box = piece(path + "." + p.name, el("span", "param", label), control);
    (common ? controls : more).append(box);
  }
  if (meta.outputs?.length > 1) {
    const choices = meta.outputs.map(o => [o, lineName(o)]);
    controls.append(piece(path + ".output", select("Indicator line", choices, ind.output ?? choices[0][0], v => {
      ind.output = v;
      update();
    })));
  }
  if (more.children.length > 1) controls.append(more);
  return controls;
}

// One selector switches both the operand type and the specific metric.
export function operand(node, side, path, catalog, update, rebuild) {
  const value = node[side];
  const ind = value.indicator;
  const kind = ind ? "i:" + ind.name : value.field != null
    ? (fields[value.field] ? "f:" + value.field : "custom") : Object.keys(value)[0];
  const choices = [["price", "price"], ["value", "number"], ["news", "news arrives"],
    [null, "Indicators"], ...catalog.indicators.map(m => ["i:" + m.name, m.name.toUpperCase(), m.title]),
    [null, "Company numbers"], ...knownFields.map(([p, label]) => ["f:" + p, label]), ["custom", "Field path…"]];
  const metric = select(side === "left" ? "Measure" : "Compare with", choices, kind, key => {
    if (key.startsWith("i:")) {
      const meta = catalog.indicators.find(m => m.name === key.slice(2));
      const other = node[side === "left" ? "right" : "left"];
      const interval = meta.live ? (ind?.interval ?? other.indicator?.interval ?? "1day") : "1day";
      node[side] = { indicator: { name: meta.name, interval } };
    } else if (key.startsWith("f:")) node[side] = { field: key.slice(2) };
    else if (key === "custom") node[side] = { field: "" };
    else if (key === "value") node[side] = { value: 0 };
    else if (key === "news") {
      Object.assign(node, { left: { news: {} }, op: "gt", right: { value: 0 } });
    } else node[side] = { price: {} };
    rebuild(path + (key === "value" ? ".value" : key === "custom" ? ".field" : ""));
  });
  const box = piece(path);
  box.classList.add("operand");
  if (ind) {
    const meta = catalog.indicators.find(m => m.name === ind.name) ?? { live: true };
    const base = path + ".indicator";
    box.append(piece(base, piece(base + ".name", metric), indicatorSettings(ind, meta, base, catalog, update)));
  } else if (kind === "custom") {
    const field = input("Company field path", value, "field", false, update);
    field.placeholder = "statistics.valuations_metrics.trailing_pe";
    field.setAttribute("list", "endpoints");
    field.spellcheck = false;
    box.append(metric, piece(path + ".field", field));
  } else if (kind === "value") {
    box.classList.add("numeric");
    metric.title = "Compare with a different measure";
    box.append(piece(path + ".value", input("Number", value, "value", true, update)), metric);
  } else box.append(piece(path + "." + (kind.startsWith("f:") ? "field" : kind), metric));
  return box;
}
