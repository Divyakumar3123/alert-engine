import { byId } from "./dom.js";
import { client, poll } from "./api.js";
import { maker } from "./maker.js";
import { watchList } from "./watch.js";
import { fired } from "./fired.js";

const identity = byId("identity"), input = byId("user"), trader = byId("trader"), feed = byId("feed");
const url = new URL(location.href);
let user = url.searchParams.get("user")?.trim();
try { user ||= localStorage.getItem("trader"); } catch { /* URL still works. */ }
const valid = name => name && !/[/?#\\]/.test(name) && !/^\.{1,2}$/.test(name);
if (!valid(user)) user = "";

const api = client(() => user);
const watch = watchList(api, rule => draft.copy(rule), refresh, (id, s) => stream.latest(id, s));
const draft = maker(api, watch.price, refresh);
const stream = fired(api, watch.rule, watch.reveal);
let refreshRules, refreshOverview;

function refresh() {
  refreshRules();
  refreshOverview();
}

function offline() {
  feed.textContent = "Offline";
  feed.classList.remove("live");
}
let catalogLoaded = false;
poll(5000, async signal => {
  if (catalogLoaded) return;
  const data = await api.get("/catalog", { signal });
  if (signal.aborted) return;
  draft.setCatalog(data);
  catalogLoaded = true;
}, offline);
poll(5000, async signal => {
  const data = await api.get("/status", { signal });
  if (signal.aborted) return;
  const { connected, symbols, waiting } = data.feed;
  feed.textContent = connected ? "Live, " + symbols + (symbols === 1 ? " symbol" : " symbols") : "Reconnecting";
  feed.classList.toggle("live", connected);
  feed.title = (waiting ? waiting + " symbols waiting for a live feed slot. " : "") +
    "Half of all prices are checked and saved within " + data.speed.p50_ms + " ms, 99% within " + data.speed.p99_ms + " ms.";
}, offline);

function displayUser() {
  identity.hidden = true;
  trader.hidden = false;
  trader.textContent = user + " · Change";
  trader.setAttribute("aria-label", "Change trader, currently " + user);
}

function begin() {
  url.searchParams.set("user", user);
  history.replaceState(null, "", url);
  try { localStorage.setItem("trader", user); } catch { /* Storage may be blocked. */ }
  displayUser();
  draft.changed();
  let alertsStarted = false;
  refreshRules = poll(30000, async signal => {
    try {
      const data = await api.mine("/rules", { signal });
      if (!signal.aborted) watch.updateRules(data.rules ?? []);
    } finally {
      // Prefer knowing which rules are daily, but don't hold back alerts
      // when just the rules endpoint is unavailable.
      if (!alertsStarted && !signal.aborted) {
        alertsStarted = true;
        poll(2000, stream.read, offline);
      }
    }
  }, offline);
  refreshOverview = poll(2000, async signal => {
    const data = await api.mine("/overview", { signal });
    if (!signal.aborted) {
      watch.updateOverview(data.rules ?? []);
      draft.suggestPrice();
    }
  }, offline);
}

trader.onclick = () => {
  trader.hidden = true;
  identity.hidden = false;
  byId("cancel").hidden = false;
  byId("start").textContent = "Switch";
  input.value = user;
  input.select();
};
byId("cancel").onclick = displayUser;
input.oninput = () => input.setCustomValidity("");
input.onkeydown = e => { if (e.key === "Escape" && user) displayUser(); };
identity.onsubmit = e => {
  e.preventDefault();
  const next = input.value.trim();
  if (!valid(next)) {
    input.setCustomValidity("Enter a name without slashes, ? or #.");
    input.reportValidity();
    return;
  }
  if (next === user) return displayUser();
  if (user) {
    // A new workspace gets new cursors, timers and notification permission state.
    url.searchParams.set("user", next);
    location.assign(url);
    return;
  }
  user = next;
  begin();
};

if (user) begin();
else {
  input.value = "Trader-" + Math.floor(1000 + Math.random() * 9000);
  input.select();
}
