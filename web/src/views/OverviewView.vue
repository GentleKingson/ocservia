<script setup lang="ts">
import { ListChecks, Users, Workflow } from "@lucide/vue";
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from "vue";
import { getFleetSummary } from "@/api/nodes";
import { operationSummary } from "@/api/operations";
import PageHeader from "@/components/common/PageHeader.vue";
import MetricCard from "@/components/overview/MetricCard.vue";
import { sourceState, sourceValue } from "@/features/overview/source-state";
import { createReadRequest } from "@/shared/read-request";
import { createForegroundRefresh } from "@/shared/foreground-refresh";
import {
  isConnectionEvent,
  usePlatformEvents,
  watchPlatformRefresh,
} from "@/shared/platform-events";

function overviewSource<T>(read: (signal: AbortSignal) => Promise<T>) {
  const reads = createReadRequest();
  const data = shallowRef<T>();
  const at = ref<Date>();
  const failed = ref(false);
  async function refresh(): Promise<void> {
    const request = reads.begin();
    try {
      const value = await read(request.signal);
      if (!request.current()) return;
      data.value = value;
      at.value = new Date();
      failed.value = false;
    } catch {
      if (request.current()) failed.value = true;
    } finally {
      request.finish();
    }
  }
  return { data, at, failed, refresh, cancel: reads.cancel };
}
const fleet = overviewSource(getFleetSummary);
const operations = overviewSource(operationSummary);
const { data: stats, at: snapshotAt, failed: fleetFailed } = fleet;
const { data: summary, at: summaryAt, failed } = operations;
const nodeCount = computed(
  () => (stats.value?.online ?? 0) + (stats.value?.offline ?? 0),
);
const operationsState = computed(() =>
  sourceState(!!summary.value, failed.value),
);
const fleetState = computed(() =>
  sourceState(!!stats.value, fleetFailed.value),
);
const platform = usePlatformEvents();
const foreground = createForegroundRefresh(
  () => Promise.all([fleet.refresh(), operations.refresh()]),
  () =>
    platform.connected && !fleetFailed.value && !failed.value ? 60_000 : 15_000,
  () => {
    fleet.cancel();
    operations.cancel();
  },
);
watchPlatformRefresh(
  foreground,
  (event) => isConnectionEvent(event.type) || event.type === "command_result",
);
onMounted(() => {
  foreground.start();
});
onBeforeUnmount(foreground.stop);
</script>

<template>
  <main class="@container/overview">
    <PageHeader :title="$t('overview')">
      <template v-if="snapshotAt" #actions>
        <time
          class="text-muted-foreground text-xs"
          :datetime="snapshotAt.toISOString()"
          >{{
            $t("fleetUpdatedAt", {
              time: snapshotAt.toISOString().slice(11, 19) + " UTC",
            })
          }}</time
        >
      </template>
    </PageHeader>
    <p v-if="fleetFailed" class="mb-3 text-sm text-amber-800" role="status">
      {{ $t(stats ? "fleetRefreshFailed" : "fleetLoadFailed") }}
    </p>
    <div class="metric-grid grid grid-cols-1 gap-4">
      <MetricCard
        :title="$t('nodes')"
        to="/nodes"
        :icon="Workflow"
        value-testid="overview-nodes"
        :value="sourceValue(fleetState, nodeCount)"
        :source="$t('overviewSourceNodes')"
      >
        <template v-if="stats"
          >{{ stats.online }} {{ $t("online") }} · {{ stats.offline }}
          {{ $t("offline") }}</template
        >
      </MetricCard>
      <MetricCard
        :title="$t('observedSessions')"
        to="/nodes?connection=online&freshness=fresh"
        :icon="Users"
        value-testid="overview-sessions"
        :value="
          stats && nodeCount && !stats.observed
            ? '—'
            : sourceValue(fleetState, stats?.session_count ?? 0)
        "
        :source="$t('overviewSourceSessions')"
        ><template v-if="stats?.last_known !== undefined"
          >{{ $t("lastKnownSessions") }}: {{ stats.last_known }}</template
        ></MetricCard
      >
      <MetricCard
        :title="$t('overviewActiveOperations')"
        to="/operations?scope=active"
        :icon="ListChecks"
        value-testid="overview-operations"
        :value="sourceValue(operationsState, summary?.active ?? 0)"
        :source="
          summaryAt
            ? `${$t('overviewSourceOperations')} · ${summaryAt.toISOString().slice(11, 19)} UTC`
            : $t('overviewSourceOperations')
        "
        :warning="
          failed
            ? $t(summary ? 'overviewStaleSource' : 'operationsUnavailable')
            : undefined
        "
      >
        <template v-if="summary"
          >{{ summary.unknown }} {{ $t("unknown") }}</template
        >
      </MetricCard>
    </div>
  </main>
</template>

<style scoped>
@container overview (min-width: 36rem) {
  .metric-grid {
    grid-template-columns: repeat(6, minmax(0, 1fr));
  }
  .metric-grid > * {
    grid-column: span 3;
  }
  .metric-grid > :where(:last-child:nth-child(odd)) {
    grid-column: 1 / -1;
  }
}

@container overview (min-width: 54.5rem) {
  .metric-grid > * {
    grid-column: span 2;
  }
  /* A remainder of one borrows the preceding trio to form two pairs. */
  .metric-grid:has(> :last-child:nth-child(3n + 4)) > :nth-last-child(-n + 4),
  .metric-grid:has(> :last-child:nth-child(3n + 2)) > :nth-last-child(-n + 2) {
    grid-column: span 3;
  }
  .metric-grid > :only-child {
    grid-column: 1 / -1;
  }
}
</style>
