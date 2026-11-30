<script setup lang="ts">
import { ListChecks, Users, Workflow } from "@lucide/vue";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import type { OperationSummary } from "@/api/models";
import { operationSummary } from "@/api/operations";
import { platformEventsEvent } from "@/api/events";
import PageHeader from "@/components/common/PageHeader.vue";
import MetricCard from "@/components/overview/MetricCard.vue";
import { sourceState, sourceValue } from "@/features/overview/source-state";
import { useFleetStore } from "@/shared/fleet";
import { createForegroundRefresh } from "@/shared/foreground-refresh";
import { createReadRequest } from "@/shared/read-request";

const fleet = useFleetStore();
const summary = ref<OperationSummary>();
const failed = ref(false);
const summaryAt = ref<Date>();
const reads = createReadRequest();
const operationsState = computed(() =>
  sourceState(!!summary.value, failed.value),
);
const fleetState = computed(() =>
  sourceState(fleet.initialized, fleet.unavailable),
);
const refresh = createForegroundRefresh(
  async () => {
    const request = reads.begin();
    try {
      const counts = await operationSummary(request.signal);
      if (!request.current()) return;
      summary.value = counts;
      summaryAt.value = new Date();
      failed.value = false;
    } catch {
      if (request.current()) failed.value = true;
    } finally {
      request.finish();
    }
  },
  () => (fleet.streamConnected && !failed.value ? 60_000 : 15_000),
  reads.cancel,
);
function onEvent() {
  refresh.request(5_000);
}
watch(() => fleet.streamConnected, refresh.reschedule);
onMounted(() => {
  fleet.start();
  refresh.start();
  window.addEventListener(platformEventsEvent, onEvent);
});
onBeforeUnmount(() => {
  window.removeEventListener(platformEventsEvent, onEvent);
  refresh.stop();
});
</script>

<template>
  <main class="@container/overview">
    <PageHeader :title="$t('overview')">
      <template v-if="fleet.snapshotAt" #actions>
        <time
          class="text-muted-foreground text-xs"
          :datetime="fleet.snapshotAt.toISOString()"
          >{{
            $t("fleetUpdatedAt", {
              time: fleet.snapshotAt.toISOString().slice(11, 19) + " UTC",
            })
          }}</time
        >
      </template>
    </PageHeader>
    <p
      v-if="fleet.unavailable"
      class="mb-3 text-sm text-amber-800"
      role="status"
    >
      {{ $t(fleet.initialized ? "fleetRefreshFailed" : "fleetLoadFailed") }}
    </p>
    <div class="metric-grid grid grid-cols-1 gap-4">
      <MetricCard
        :title="$t('nodes')"
        to="/nodes"
        :icon="Workflow"
        value-testid="overview-nodes"
        :value="sourceValue(fleetState, fleet.nodes.length)"
        :source="$t('overviewSourceNodes')"
      >
        <template v-if="fleet.initialized"
          >{{ fleet.stats.online }} {{ $t("online") }} ·
          {{ fleet.stats.offline }} {{ $t("offline") }}</template
        >
      </MetricCard>
      <MetricCard
        :title="$t('observedSessions')"
        to="/nodes?connection=online&freshness=fresh"
        :icon="Users"
        value-testid="overview-sessions"
        :value="
          fleet.initialized && fleet.nodes.length && !fleet.stats.observed
            ? '—'
            : sourceValue(fleetState, fleet.stats.sessionCount)
        "
        :source="$t('overviewSourceSessions')"
        ><template v-if="fleet.stats.lastKnown !== undefined"
          >{{ $t("lastKnownSessions") }}: {{ fleet.stats.lastKnown }}</template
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
