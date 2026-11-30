import type { NodeObservedState, Schemas } from "@/api/models";

const decimal = new Intl.NumberFormat("en", { maximumFractionDigits: 2 });
export function bytes(value: number | undefined): string {
  if (typeof value !== "number" || !Number.isFinite(value) || value < 0)
    return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let n = value,
    i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i++;
  }
  return `${decimal.format(n)} ${units[i] ?? "B"}`;
}

export function duration(seconds: number | undefined): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0)
    return "—";
  const s = Math.floor(seconds);
  if (s < 60) return `${String(s)} s`;
  if (s < 3600) return `${String(Math.floor(s / 60))} min ${String(s % 60)} s`;
  return `${String(Math.floor(s / 3600))} h ${String(Math.floor((s % 3600) / 60))} min`;
}

export function metricValue(
  metric: Schemas["TelemetryMetric"],
  value?: number,
): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  if (metric.endsWith("_bytes")) return bytes(value);
  if (metric === "connection_rtt_ms") return `${decimal.format(value)} ms`;
  if (metric === "cpu_usage_ratio") return `${decimal.format(value * 100)}%`;
  return decimal.format(value);
}

export function pathLatency(path: NodeObservedState["path"]): string {
  return metricValue(
    "connection_rtt_ms",
    path?.rtt_missing || (path?.mode === "unknown" && path.rtt_ms === 0)
      ? undefined
      : path?.rtt_ms,
  );
}

export function observationState(node: NodeObservedState, stale = false) {
  if (node.freshness === "never") return "never";
  if (node.connection_state === "offline") return "offline";
  return stale ? "stale" : node.freshness;
}

export function currentSessions(node: NodeObservedState): boolean {
  return observationState(node) === "fresh";
}
