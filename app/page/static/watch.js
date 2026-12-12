import { byId, el, button, message, number, time } from "./dom.js";
import { sentence, describe, levelOf, ownName, title } from "./rules.js";
import { historyView, liveHint } from "./history.js";
import { shortValues } from "./alerts.js";

function stateLine(rule, symbol, state, last) {
  const row = el("div", "state");
  const price = state?.price ?? state?.values?.price;
  const status = state?.status ?? "waiting";
  row.append(el("b", "", symbol));
  if (price != null) {
    const shown = el("span", "price", number(price));
    shown.title = state.price_at ? new Date(state.price_at).toUTCString() : "Close of the latest daily candle";
    row.append(shown);
  }
  const level = levelOf(rule.condition);
  if (level != null && price > 0 && status !== "true") {
    const pct = Math.abs(level - price) / price * 100;
    const distance = pct && pct < 0.01 ? "<0.01" : number(+pct.toFixed(2));
    row.append(el("span", "distance", distance + "% away"));
  }
  const label = status === "true" ? "True now" : status === "watching" ? "Watching" : "Waiting";
  const badge = el("span", status, label);
  if (status === "true") badge.title = "Fires again after the condition becomes false.";
  row.append(badge);
  const fired = state?.fired ? "Fired " + state.fired + (state.fired === 1 ? " time" : " times") : "";
  const detail = el("div", "detail", [state?.reason, shortValues(state?.values, "price"), fired].filter(Boolean).join(" · "));
  if (fired && last) detail.append(", last ", time(last.triggered_at, rule.kind === "daily" && !last.headline, true));
  if (detail.textContent) row.append(detail);
  return row;
}

function historyButton(api, rule, box) {
  let pending;
  const toggle = button("Past 30 days", async () => {
    box.hidden = !box.hidden;
    toggle.setAttribute("aria-expanded", String(!box.hidden));
    pending?.abort();
    if (box.hidden) return;
    const hint = liveHint(sentence(rule.condition));
    if (hint) { box.textContent = hint; return; }
    box.textContent = "Checking the last 30 trading days…";
    const request = pending = new AbortController();
    try {
      const result = await api.mine("/rules/" + encodeURIComponent(rule.rule_id) + "/backtest?days=30", { signal: request.signal });
      if (!request.signal.aborted) historyView(box, rule.symbols, result.alerts ?? []);
    } catch (error) {
      if (!request.signal.aborted) box.textContent = error.message;
    }
  });
  toggle.setAttribute("aria-expanded", "false");
  return toggle;
}

export function watchList(api, copy, refresh, latest) {
  const list = byId("rules"), filter = byId("filter");
  const rows = new Map(), prices = new Map();
  let overview = new Map();

  function filterRows() {
    const query = filter.value.toLowerCase().trim();
    let visible = 0;
    for (const { box, search } of rows.values()) {
      box.hidden = !search.includes(query);
      if (!box.hidden) visible++;
    }
    byId("no-match").hidden = !rows.size || visible > 0;
  }
  filter.oninput = filterRows;

  async function remove(rule, control) {
    control.disabled = true;
    try {
      await api.mine("/rules/" + encodeURIComponent(rule.rule_id), { method: "DELETE" });
      message("Deleted “" + rule.name + "”.", async () => {
        const { name, symbols, condition } = rule;
        await api.mine("/rules", { body: { name, symbols, condition } });
        refresh();
        message("Rule restored. Watching starts again now.");
      });
      refresh();
    } catch (error) {
      control.disabled = false;
      message(error.message);
    }
  }

  function create(rule) {
    const box = el("article");
    box.tabIndex = -1;
    const text = describe(sentence(rule.condition));
    const name = el("h3", "", title(rule));
    const states = el("div", "states");
    const actions = el("div", "actions"), history = el("div", "history");
    history.hidden = true;
    const extra = button("", () => {
      entry.expanded = !entry.expanded;
      paint(entry);
    });
    const entry = { box, rule, states, extra, expanded: false,
      search: [rule.name, text, ...rule.symbols].join(" ").toLowerCase() };
    actions.append(button("Copy", () => copy(rule)), historyButton(api, rule, history),
      button("Delete", e => remove(rule, e.currentTarget)));
    box.append(name);
    if (ownName(rule)) box.append(el("p", "description", text));
    box.append(states, extra, actions, history);
    return entry;
  }

  function paint({ rule, states, extra, expanded }) {
    const symbols = rule.symbols;
    const folded = symbols.length > 3 && !expanded;
    const visible = folded ? symbols.slice(0, 2) : symbols;
    const current = overview.get(rule.rule_id);
    states.replaceChildren(...visible.map(s =>
      stateLine(rule, s, current?.get(s), latest(rule.rule_id, s))));
    extra.hidden = symbols.length <= 3;
    extra.textContent = expanded ? "Show fewer" : "+ " + (symbols.length - 2) + " more symbols";
    extra.setAttribute("aria-expanded", String(expanded));
  }

  function updateRules(rules) {
    const active = new Set(rules.map(r => r.rule_id));
    for (const [id, row] of rows) {
      if (active.has(id)) continue;
      row.box.remove();
      rows.delete(id);
    }
    // Reuse existing rows so polling doesn't collapse history or steal focus.
    const sorted = [...rules].sort((a,b) => b.created_at.localeCompare(a.created_at));
    sorted.forEach((rule, i) => {
      if (!rows.has(rule.rule_id)) rows.set(rule.rule_id, create(rule));
      const row = rows.get(rule.rule_id);
      if (list.children[i] !== row.box) list.insertBefore(row.box, list.children[i] ?? null);
      paint(row);
    });
    byId("watch-empty").hidden = rows.size > 0;
    byId("rule-count").textContent = rows.size;
    filter.hidden = rows.size <= 8;
    if (filter.hidden) filter.value = "";
    filterRows();
  }

  function updateOverview(items) {
    overview = new Map();
    for (const item of items) {
      const states = new Map();
      for (const s of item.states ?? []) {
        states.set(s.symbol, s);
        if (s.price != null && (!prices.has(s.symbol) || s.price_at >= prices.get(s.symbol).price_at)) {
          prices.set(s.symbol, s);
        }
      }
      overview.set(item.rule_id, states);
    }
    rows.forEach(paint);
  }

  function reveal(id) {
    const row = rows.get(id);
    if (!row) return message("This rule is no longer being watched.");
    filter.value = "";
    filterRows();
    row.box.focus({ preventScroll: true });
    row.box.scrollIntoView({ block: "center" });
  }

  return { updateRules, updateOverview, reveal, price: s => prices.get(s)?.price, rule: id => rows.get(id)?.rule };
}
