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
  fleet.stop();
});
</script>

<template>
  <main>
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
    <div class="grid gap-4 lg:grid-cols-3">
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
        to="/nodes"
        :icon="Users"
        value-testid="overview-sessions"
        :value="sourceValue(fleetState, fleet.stats.sessionCount)"
        :source="$t('overviewSourceSessions')"
        :warning="
          fleet.initialized && fleet.stats.stale
            ? $t('overviewStaleReports', { count: fleet.stats.stale })
            : undefined
        "
      />
      <MetricCard
        :title="$t('overviewActiveOperations')"
        to="/operations"
        :icon="ListChecks"
        value-testid="overview-operations"
        :value="sourceValue(operationsState, summary?.active ?? 0)"
        :source="$t('overviewSourceOperations')"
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
