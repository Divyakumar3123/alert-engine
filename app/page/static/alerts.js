import { rounded } from "./dom.js";
import { valueName } from "./rules.js";

// The cursor is inclusive. Keep the server's full timestamp precision even
// when several alerts arrive during the same millisecond.
export function mergeAlerts(known, batch) {
  const fresh = [];
  for (const alert of batch) {
    if (known.has(alert.alert_id)) continue;
    known.set(alert.alert_id, alert);
    fresh.push(alert);
  }
  return fresh.reverse();
}

export function shortValues(values, ...without) {
  return Object.entries(values ?? {}).filter(([key]) => key !== "news" && !without.includes(key))
    .map(([key, value]) => valueName(key) + " " + rounded(value)).join(" · ");
}
