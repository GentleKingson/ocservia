<script setup lang="ts">
import { computed, ref, watchEffect } from "vue";
import type { Schemas } from "@/api/models";
import { bytes, metricValue } from "@/shared/metrics";
import { listNodeTelemetry } from "@/api/nodes";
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

const props = defineProps<{ nodeId: string }>();
const resolution = ref<Schemas["TelemetryPointPage"]["resolution"]>("raw");
const minutes = ref(10);
const ranges: Record<typeof resolution.value, [number, ...number[]]> = {
  raw: [10, 60, 360],
  "5m": [60, 1440, 7200],
  "1h": [1440, 10080, 43200],
};
const windowMinutes = computed(() =>
  ranges[resolution.value].includes(minutes.value)
    ? minutes.value
    : ranges[resolution.value][0],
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
const samples = ref<Schemas["TelemetryPoint"][]>([]);
const status = ref<"loading" | "unavailable" | "telemetryEmpty" | null>(null);

function setMetric(value: unknown): void {
  if (
    typeof value === "string" &&
    (metrics as readonly string[]).includes(value)
  ) {
    metric.value = value as Schemas["TelemetryMetric"];
  }
}

watchEffect((cleanup) => {
  if (!open.value) return;
  const controller = new AbortController();
  cleanup(() => {
    controller.abort();
  });
  const since = new Date(
    Date.now() - windowMinutes.value * 60_000,
  ).toISOString();
  samples.value = [];
  status.value = "loading";
  listNodeTelemetry(
    props.nodeId,
    metric.value,
    resolution.value,
    since,
    controller.signal,
  )
    .then((page) => {
      if (controller.signal.aborted) return;
      samples.value = page.items.slice().reverse();
      status.value = samples.value.length ? null : "telemetryEmpty";
    })
    .catch(() => {
      if (!controller.signal.aborted) status.value = "unavailable";
    });
});
const showRate = computed(
  () =>
    resolution.value === "raw" &&
    ["network_rx_bytes", "network_tx_bytes"].includes(metric.value),
);
function intervalRate(
  point: Schemas["TelemetryPoint"],
  prior?: Schemas["TelemetryPoint"],
) {
  if (!prior) return "—";
  const elapsed = (Date.parse(point.at) - Date.parse(prior.at)) / 1000;
  const delta = point.average - prior.average;
  // Agent samples every 30 s. Do not bridge a missed heartbeat or counter reset.
  return elapsed > 0 && elapsed < 45 && delta >= 0
    ? `${bytes(delta / elapsed)}/s`
    : "—";
}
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
        >Resolution<NativeSelect v-model="resolution"
          ><option v-for="(_, r) in ranges" :key="r" :value="r">
            {{ r }}
          </option></NativeSelect
        ></label
      >
      <label
        >Time range<NativeSelect
          :model-value="windowMinutes"
          @update:model-value="minutes = Number($event)"
          ><option v-for="m in ranges[resolution]" :key="m" :value="m">
            {{
              m < 60 ? `${m} min` : m < 1440 ? `${m / 60} h` : `${m / 1440} d`
            }}
          </option></NativeSelect
        ></label
      >
    </div>
    <p v-if="status" role="status">{{ $t(status) }}</p>
    <div v-else class="max-h-64 overflow-auto">
      <Table class="tabular-nums">
        <TableHeader>
          <TableRow class="hover:bg-transparent">
            <TableHead scope="col">{{ $t("telemetryTime") }}</TableHead>
            <TableHead scope="col"
              >{{ $t(metric)
              }}{{ resolution === "raw" ? "" : " · mean" }}</TableHead
            >
            <TableHead v-if="resolution !== 'raw'"
              >Min / max · samples</TableHead
            ><TableHead v-if="showRate">Interval rate</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-for="(sample, i) in samples" :key="sample.at">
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
            ><TableCell v-if="showRate">{{
              intervalRate(sample, samples[i + 1])
            }}</TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>
  </details>
</template>
