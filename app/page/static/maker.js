import { byId, button, el, message } from "./dom.js";
import { example, starters, sentence, condition, describe, ownName, timing } from "./rules.js";
import { clearErrors, markError, renderEditor } from "./editor.js";
import { previewer } from "./history.js";
import { symbolPicker } from "./symbols.js";

// Keep the basic price editor usable while the catalog loads.
const initial = {
  operators: ["gt", "gte", "lt", "lte", "crosses_above", "crosses_below"].map(name => ({ name })),
  indicators: ["rsi", "sma", "macd", "roc"].map(name => ({
    name, live: true, params: name === "macd" ? [] : [{ name: "time_period", type: "int", default: 14 }],
    outputs: name === "macd" ? ["macd", "macd_signal", "macd_hist"] : []
  })),
  intervals: ["1min", "5min", "15min", "30min", "1h", "1day"]
};

export function maker(api, getPrice, refreshRules) {
  const form = byId("draft"), name = byId("name"), save = byId("save");
  const preview = previewer(api, markError);
  let catalog = initial, root, version = 0;
  let suggest = true, seededFor;
  const symbols = symbolPicker((q, signal) => api.get("/symbols?q=" + encodeURIComponent(q), { signal }), () => {
    if (suggest && seededFor !== symbols.get()[0]) seed(false);
    else changed();
  });
  const level = () => example("level", getPrice(symbols.get()[0]));
  const draft = () => ({ ...(name.value.trim() && { name: name.value.trim() }),
    symbols: symbols.get(), condition: condition(root) });

  function changed() {
    version++;
    clearErrors();
    preview(draft(), root);
  }

  function edit(node, focus = true) {
    root = node;
    draw(focus ? (suggest ? "condition.right.value" : "condition") : "");
    changed();
    if (focus) byId("maker").scrollIntoView({ block: "start" });
  }

  function draw(focus) {
    renderEditor(root, catalog, () => {
      suggest = false;
      changed();
    }, level, focus);
  }

  function seed(focus) {
    const symbol = symbols.get()[0];
    seededFor = getPrice(symbol) ? symbol : undefined;
    edit(level(), focus);
  }

  function start(key) {
    suggest = key === "level";
    if (!symbols.get().length) symbols.set(["AAPL"]);
    name.value = "";
    if (suggest) seed(true);
    else edit(example(key));
  }

  for (const [key, label] of Object.entries(starters)) {
    const starter = button(label, () => start(key));
    starter.append(el("span", "", "↗"));
    byId("starters").append(starter);
  }
  document.querySelectorAll("[data-example]").forEach(b => b.onclick = () => start(b.dataset.example));
  byId("reset").onclick = () => {
    suggest = true;
    symbols.set([]);
    name.value = "";
    seed(false);
    byId("ticker").focus();
  };
  name.oninput = () => {
    version++;
    clearErrors();
  };
  form.onsubmit = async e => {
    e.preventDefault();
    if (save.disabled) return;
    if (!api.user()) {
      byId("problem").textContent = "Choose your name above to start watching.";
      byId("user").focus();
      return;
    }
    clearErrors();
    const rule = draft();
    if (!rule.symbols.length) return markError("symbols: Add at least one symbol.", true);
    if (timing(root) === "mixed") return markError("condition: Use separate rules for intraday and daily data.", true);
    const empty = [...form.querySelectorAll("input[type=number]")].find(input => !input.value);
    if (empty) return markError(empty.closest("[data-path]").dataset.path + ": Enter a number.", true);
    const submitted = version;
    save.disabled = true;
    save.textContent = "Saving…";
    try {
      await api.mine("/rules", { body: { name: describe(root), ...rule } });
      refreshRules();
      message("Rule saved for " + rule.symbols.join(", ") + ".");
      if (submitted === version) {
        suggest = false;
        name.value = "";
      }
    } catch (error) {
      if (submitted === version) markError(error.message, true);
      else message(error.message);
    } finally {
      save.disabled = false;
      save.textContent = "Save rule";
    }
  };

  symbols.set(["AAPL"]);
  edit(level(), false);
  return {
    changed,
    suggestPrice() {
      const symbol = symbols.get()[0];
      if (!suggest || symbol === seededFor || !getPrice(symbol) || byId("condition").contains(document.activeElement)) return;
      // A live price can seed the level once, but should never move the target.
      seed(false);
    },
    copy(rule) {
      suggest = false;
      symbols.set(rule.symbols);
      name.value = ownName(rule);
      edit(sentence(rule.condition));
      message("Copied into the editor. Saving creates a new rule.");
    },
    setCatalog(data) {
      catalog = data;
      const list = el("datalist");
      list.id = "endpoints";
      for (const field of data.fields ?? []) list.append(new Option(field, field + "."));
      form.append(list);
      draw();
    }
  };
}
