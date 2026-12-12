import { byId, day, dateOnly, el, shortDate, time } from "./dom.js";
import { mergeAlerts, shortValues } from "./alerts.js";
import { notifications } from "./notify.js";
import { title } from "./rules.js";

export function fired(api, findRule, reveal) {
  const alerts = byId("alerts"), notify = notifications();
  const known = new Map(), last = new Map(), groups = new Map();
  const unseen = new Set(), visible = new Set();
  let since = "1970-01-01T00:00:00Z", loaded = false, timer;

  function count() {
    byId("unseen").textContent = unseen.size || "";
    document.title = (unseen.size ? "(" + unseen.size + ") " : "") + "Market alerts";
  }
  function markSeen() {
    if (document.hidden) return;
    for (const row of visible) {
      row.classList.remove("new");
      observer.unobserve(row);
      unseen.delete(row);
    }
    visible.clear();
    count();
  }
  const observer = new IntersectionObserver(entries => {
    for (const item of entries) {
      if (item.intersectionRatio >= 0.5) visible.add(item.target);
      else visible.delete(item.target);
    }
    clearTimeout(timer);
    timer = setTimeout(markSeen, 1600);
  }, { threshold: 0.5 });
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) timer = setTimeout(markSeen, 1600);
  });

  function group(date) {
    const key = new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime();
    if (!groups.has(key)) {
      const box = el("div", "day");
      const heading = shortDate(date) + (date.getFullYear() === new Date().getFullYear() ? "" : " " + date.getFullYear());
      box.append(el("h3", "", heading));
      const nearest = Math.max(...[...groups.keys()].filter(d => d < key));
      alerts.insertBefore(box, groups.get(nearest) ?? null);
      groups.set(key, box);
    }
    return groups.get(key);
  }

  function add(a) {
    const rule = findRule(a.rule_id);
    const daily = !a.headline && (dateOnly(a.triggered_at) || rule?.kind === "daily");
    const box = group(daily ? day(a.triggered_at) : new Date(a.triggered_at));
    const row = el("button", "alert");
    row.type = "button";
    row.append(el("b", "", a.symbol), time(a.triggered_at, daily),
      el("span", "rule-name", rule ? title(rule) : a.rule_name),
      el("span", a.headline ? "headline" : "values", a.headline ?? shortValues(a.values)));
    row.title = "Show rule · " + Object.entries(a.values ?? {}).map(([k,v]) => k + ": " + v).join(", ");
    row.onclick = () => reveal(a.rule_id);
    box.firstChild.after(row);
    if (loaded) {
      row.classList.add("new");
      unseen.add(row);
      observer.observe(row);
    }
    if (!last.has(a.rule_id)) last.set(a.rule_id, new Map());
    last.get(a.rule_id).set(a.symbol, a);
  }

  async function read(signal) {
    const data = await api.mine("/alerts?since=" + encodeURIComponent(since), { signal });
    if (signal.aborted) return;
    const batch = data.alerts ?? [];
    const fresh = mergeAlerts(known, batch);
    // Prepend oldest to newest, then notify only once for the whole batch.
    for (let i = fresh.length - 1; i >= 0; i--) add(fresh[i]);
    if (batch.length) since = batch.at(-1).detected_at;
    byId("fired-empty").hidden = known.size > 0;
    byId("alert-count").textContent = known.size;
    count();
    if (loaded) notify(fresh);
    loaded = true;
  }
  return { read, latest: (id, symbol) => last.get(id)?.get(symbol) };
}
