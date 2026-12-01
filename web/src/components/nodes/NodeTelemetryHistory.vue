<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import type { Schemas } from "@/api/models";
import { bytes, metricValue } from "@/shared/metrics";
import { listNodeTelemetry } from "@/api/nodes";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/native-select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { formatTimestamp } from "@/shared/timestamp";
import { createForegroundRefresh } from "@/shared/foreground-refresh";
import { createReadRequest } from "@/shared/read-request";

const props = defineProps<{ nodeId: string }>();
type Resolution = Schemas["TelemetryPointPage"]["resolution"];
const selectedResolution = ref<Resolution | "auto">("auto");
const minutes = ref(10);
const from = ref("");
const before = ref("");
const fixed = shallowRef<{ since: string; until: string }>();
const invalidRange = ref(false);
const ranges = [10, 60, 360, 1440, 7200, 10080, 43200];
const queryNow = ref(Date.now());
const queryRange = computed(() =>
  minutes.value === 0
    ? fixed.value
    : {
        since: new Date(queryNow.value - minutes.value * 60_000).toISOString(),
        until: new Date(queryNow.value).toISOString(),
      },
);
const recommendation = computed(() => {
  const range = queryRange.value;
  if (!range) return { resolution: "raw" as Resolution };
  const start = Date.parse(range.since);
  const end = Date.parse(range.until);
  const span = end - start;
  // Match calendar-month retention, clamping month-end like PostgreSQL.
  const oldest = new Date(queryNow.value);
  const day = oldest.getUTCDate();
  oldest.setUTCDate(1);
  oldest.setUTCMonth(oldest.getUTCMonth() - 13);
  const lastDay = new Date(
    Date.UTC(oldest.getUTCFullYear(), oldest.getUTCMonth() + 1, 0),
  ).getUTCDate();
  oldest.setUTCDate(Math.min(day, lastDay));
  const candidates: {
    resolution: Resolution;
    cutoff: number;
    interval: number;
  }[] = [
    {
      resolution: "raw",
      cutoff: queryNow.value - 14 * 86_400_000,
      interval: 30_000,
    },
    {
      resolution: "5m",
      cutoff: queryNow.value - 90 * 86_400_000,
      interval: 300_000,
    },
    { resolution: "1h", cutoff: oldest.getTime(), interval: 3_600_000 },
  ];
  for (const candidate of candidates) {
    const points =
      candidate.resolution === "raw"
        ? Math.ceil(span / candidate.interval)
        : Math.ceil(end / candidate.interval) -
          Math.ceil(start / candidate.interval);
    if (start >= candidate.cutoff && points <= 2000)
      return { resolution: candidate.resolution };
  }
  return {
    resolution: "1h" as Resolution,
    warning:
      start < oldest.getTime()
        ? "telemetryRetentionExceeded"
        : "telemetryRangeTooLarge",
  };
});
const recommendedResolution = computed(() => recommendation.value.resolution);
const resolution = computed(() =>
  selectedResolution.value === "auto"
    ? recommendedResolution.value
    : selectedResolution.value,
);
const metrics = [
  "cpu_usage_ratio",
  "memory_used_bytes",
  "network_rx_bytes",
  "network_tx_bytes",
  "connection_rtt_ms",
  "session_count",
] as const;
const metric = ref<Schemas["TelemetryMetric"]>("cpu_usage_ratio");
const open = ref(false);
const samples = shallowRef<Schemas["TelemetryPoint"][]>([]);
const updatedAt = ref<string>();
const failed = ref(false);

function setMetric(value: unknown): void {
  if (
    typeof value === "string" &&
    (metrics as readonly string[]).includes(value)
  ) {
    metric.value = value as Schemas["TelemetryMetric"];
  }
}

const reads = createReadRequest();
async function readHistory() {
  queryNow.value = Date.now();
  const range = queryRange.value;
  if (!range) return;
  const request = reads.begin();
  try {
    const page = await listNodeTelemetry(
      props.nodeId,
      metric.value,
      resolution.value,
      range.since,
      range.until,
      request.signal,
    );
    if (!request.current()) return;
    samples.value = page.items;
    updatedAt.value = new Date().toISOString();
    failed.value = false;
  } catch {
    if (request.current()) failed.value = true;
  } finally {
    request.finish();
  }
}
const refresh = createForegroundRefresh(readHistory, 30_000, reads.cancel);
watch([open, () => props.nodeId, metric, resolution, minutes, fixed], () => {
  reads.cancel();
  samples.value = [];
  updatedAt.value = undefined;
  failed.value = false;
  if (open.value && minutes.value !== 0) {
    refresh.start(false);
    refresh.request();
  } else {
    refresh.stop();
    if (open.value && fixed.value) void readHistory();
  }
});
onBeforeUnmount(() => {
  refresh.stop();
  reads.cancel();
});

function applyRange() {
  const start = Date.parse(from.value);
  const end = Date.parse(before.value);
  invalidRange.value = !(start < end && end - start <= 366 * 86_400_000);
  if (!invalidRange.value)
    fixed.value = {
      since: new Date(start).toISOString(),
      until: new Date(end).toISOString(),
    };
}

const counter = computed(
  () =>
    metric.value === "network_rx_bytes" || metric.value === "network_tx_bytes",
);
const showRate = computed(() => counter.value && resolution.value === "raw");
const rows = computed(() =>
  samples.value
    .map((sample, i) => ({
      sample,
      rate: showRate.value
        ? intervalRate(sample, samples.value[i - 1])
        : undefined,
    }))
    .reverse(),
);

function intervalRate(
  point: Schemas["TelemetryPoint"],
  prior?: Schemas["TelemetryPoint"],
): number | undefined {
  if (
    !prior ||
    !Number.isFinite(prior.average) ||
    !Number.isFinite(point.average) ||
    prior.average < 0
  )
    return undefined;
  const elapsed = (Date.parse(point.at) - Date.parse(prior.at)) / 1000;
  const delta = point.average - prior.average;
  // Raw samples are nominally 30 s apart; neither gaps nor resets have a rate.
  return elapsed > 0 && elapsed < 45 && delta >= 0
    ? delta / elapsed
    : undefined;
}

const trend = computed(() => {
  const points = rows.value
    .slice()
    .reverse()
    .map(({ sample, rate }) => ({
      at: Date.parse(sample.at),
      value: showRate.value ? rate : sample.average,
    }));
  const known = points.filter(
    (p): p is { at: number; value: number } =>
      Number.isFinite(p.at) &&
      typeof p.value === "number" &&
      Number.isFinite(p.value) &&
      p.value >= 0,
  );
  const first = known[0]?.at;
  const last = known.at(-1)?.at;
  if (!known.length || first === undefined || last === undefined) return;
  const min = Math.min(...known.map((p) => p.value));
  const max = Math.max(...known.map((p) => p.value));
  const maxGap = { raw: 45_000, "5m": 300_000, "1h": 3_600_000 }[
    resolution.value
  ];
  let previousIndex = -2;
  let previousAt = -Infinity;
  const path = points
    .map((p, i) => {
      if (
        p.value === undefined ||
        !Number.isFinite(p.value) ||
        p.value < 0 ||
        !Number.isFinite(p.at)
      )
        return "";
      const x =
        first === last ? 160 : 4 + (312 * (p.at - first)) / (last - first);
      const y = min === max ? 40 : 76 - (72 * (p.value - min)) / (max - min);
      // Rollups can hide resets inside a bucket: show their means without joining them.
      const connected =
        !(counter.value && !showRate.value) &&
        i === previousIndex + 1 &&
        p.at - previousAt <= maxGap;
      previousIndex = i;
      previousAt = p.at;
      return `${connected ? "L" : "M"}${x.toFixed(2)},${y.toFixed(2)}${connected ? "" : "h.01"}`;
    })
    .join(" ");
  return { path, min, max };
});

const trendLabel = computed(() =>
  showRate.value
    ? "telemetryIntervalRate"
    : resolution.value === "raw"
      ? metric.value
      : "telemetryBucketMean",
);
const formatRate = (rate?: number) =>
  rate === undefined ? "—" : `${bytes(rate)}/s`;
const formatTrend = (value: number) =>
  showRate.value ? formatRate(value) : metricValue(metric.value, value);
</script>

<template>
  <details
    class="bg-card border-border mb-4 rounded-xl border px-4 py-3 text-sm"
    @toggle="open = ($event.currentTarget as HTMLDetailsElement).open"
  >
    <summary class="cursor-pointer font-semibold">
      {{ $t("telemetryHistory") }}
    </summary>
    <div class="my-3 flex flex-wrap items-end gap-3">
      <label
        >{{ $t("telemetryMetric") }}
        <NativeSelect :model-value="metric" @update:model-value="setMetric">
          <option v-for="name in metrics" :key="name" :value="name">
            {{ $t(name) }}
          </option>
        </NativeSelect>
      </label>
      <label
        >{{ $t("telemetryResolution")
        }}<NativeSelect v-model="selectedResolution"
          ><option value="auto">
            {{ $t("telemetryAuto", { resolution: recommendedResolution }) }}
          </option>
          <option v-for="r in ['raw', '5m', '1h']" :key="r" :value="r">
            {{ r === "raw" ? $t("telemetryRaw") : r }}
          </option></NativeSelect
        ></label
      >
      <label
        >{{ $t("telemetryRange")
        }}<NativeSelect
          :model-value="minutes"
          @update:model-value="minutes = Number($event)"
          ><option v-for="m in ranges" :key="m" :value="m">
            {{
              m < 60
                ? $t("telemetryRangeMinutes", { n: m })
                : m < 1440
                  ? $t("telemetryRangeHours", { n: m / 60 })
                  : $t("telemetryRangeDays", { n: m / 1440 })
            }}
          </option>
          <option :value="0">
            {{ $t("telemetryCustomRange") }}
          </option></NativeSelect
        ></label
      >
    </div>
    <form
      v-if="minutes === 0"
      class="mb-3 flex flex-wrap items-end gap-3"
      @submit.prevent="applyRange"
    >
      <label
        >{{ $t("vpnAuditFrom")
        }}<Input v-model="from" required type="datetime-local"
      /></label>
      <label
        >{{ $t("vpnAuditBefore")
        }}<Input v-model="before" required type="datetime-local"
      /></label>
      <Button type="submit" variant="outline">{{
        $t("vpnAuditSearch")
      }}</Button>
      <p v-if="invalidRange" role="alert" class="text-destructive m-0 w-full">
        {{ $t("telemetryInvalidRange") }}
      </p>
    </form>
    <p
      v-if="!recommendation.warning"
      class="text-muted-foreground mb-2 text-xs"
    >
      {{ $t("telemetryRecommended", { resolution: recommendedResolution }) }}
    </p>
    <p
      v-if="recommendation.warning"
      role="status"
      class="text-destructive mb-2 text-xs"
    >
      {{ $t(recommendation.warning) }}
    </p>
    <p
      v-if="samples.length"
      class="text-muted-foreground mb-2 text-xs"
      role="status"
    >
      {{
        $t("telemetryCoverage", {
          from: formatTimestamp(samples[0]?.at),
          until: formatTimestamp(samples.at(-1)?.at),
          count: samples.length,
        })
      }}
      {{
        $t(
          samples.length === 2000
            ? "telemetryPointLimit"
            : "telemetryNotLimited",
        )
      }}
    </p>
    <p v-if="resolution !== 'raw'" class="text-muted-foreground mb-2 text-xs">
      {{ $t("telemetryBucketRange") }}
    </p>
    <p
      v-if="updatedAt"
      class="text-muted-foreground mb-2 text-xs"
      role="status"
    >
      {{ $t("telemetryUpdatedAt", { time: formatTimestamp(updatedAt) }) }}
    </p>
    <p v-if="failed" role="status" class="text-destructive mb-2">
      {{ $t(updatedAt ? "telemetryRefreshFailed" : "unavailable") }}
    </p>
    <p
      v-else-if="(minutes !== 0 || fixed) && (!updatedAt || !samples.length)"
      role="status"
    >
      {{ $t(updatedAt ? "telemetryEmpty" : "loading") }}
    </p>
    <figure v-if="trend" class="m-0 mb-3">
      <figcaption
        class="text-muted-foreground flex flex-wrap justify-between gap-x-2 text-xs"
      >
        <span>{{ $t("telemetryTrend") }} · {{ $t(trendLabel) }}</span>
        <span>{{ formatTrend(trend.min) }} – {{ formatTrend(trend.max) }}</span>
      </figcaption>
      <svg
        viewBox="0 0 320 80"
        preserveAspectRatio="none"
        class="bg-muted/50 text-primary mt-1 h-20 w-full rounded-md"
        aria-hidden="true"
      >
        <path
          :d="trend.path"
          fill="none"
          stroke="currentColor"
          stroke-width="2"
          stroke-linecap="round"
          stroke-linejoin="round"
          vector-effect="non-scaling-stroke"
        />
      </svg>
    </figure>
    <div v-if="samples.length" class="max-h-64 overflow-auto">
      <Table class="tabular-nums">
        <TableHeader>
          <TableRow class="hover:bg-transparent">
            <TableHead scope="col">{{ $t("telemetryTime") }}</TableHead>
            <TableHead scope="col"
              >{{ $t(metric)
              }}<template v-if="resolution !== 'raw'">
                · {{ $t("telemetryBucketMean") }}</template
              ></TableHead
            >
            <TableHead v-if="resolution !== 'raw'">{{
              $t("telemetrySampleSummary")
            }}</TableHead
            ><TableHead v-if="showRate">{{
              $t("telemetryIntervalRate")
            }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-for="{ sample, rate } in rows" :key="sample.at">
            <TableCell>
              <time :datetime="sample.at">{{
                formatTimestamp(sample.at)
              }}</time>
            </TableCell>
            <TableCell>
              {{ metricValue(metric, sample.average) }}
            </TableCell>
            <TableCell v-if="resolution !== 'raw'"
              >{{ metricValue(metric, sample.minimum) }} /
              {{ metricValue(metric, sample.maximum) }} ·
              {{ sample.count }}</TableCell
            ><TableCell v-if="showRate">{{ formatRate(rate) }}</TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>
  </details>
</template>
