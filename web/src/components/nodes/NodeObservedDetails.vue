<script setup lang="ts">
import type { NodeObservedState } from "@/api/models";
import { computed } from "vue";

import CopyButton from "@/components/common/CopyButton.vue";
import StatusBadge from "@/components/common/StatusBadge.vue";
import NodeServiceStatus from "./NodeServiceStatus.vue";
import NodeSessionCount from "./NodeSessionCount.vue";
import { agentVersionBadge } from "@/shared/agent-version";
import { formatTimestamp } from "@/shared/timestamp";
import { metricValue, observationState, pathLatency } from "@/shared/metrics";

const props = defineProps<{ node: NodeObservedState; stale: boolean }>();
const state = computed(() => observationState(props.node, props.stale));
const system = computed(() =>
  state.value === "never" ? undefined : props.node.system,
);

const pathMode = computed(() =>
  props.node.path?.mode === "relay" || props.node.path?.mode === "direct"
    ? props.node.path.mode
    : "unknown",
);
const identities = computed(() =>
  (
    [
      ["bootId", props.node.boot_id],
      ["agentInstanceId", props.node.agent_instance_id],
    ] as const
  ).map(([label, value]) => ({ label, value })),
);

const row =
  "border-border grid gap-1 border-b py-2.5 last:border-b-0 @min-[32rem]:grid-cols-[12rem_minmax(0,1fr)] @min-[32rem]:gap-4";
const term = "text-muted-foreground text-sm";
const detail = "m-0 min-w-0 text-sm break-words";
</script>

<template>
  <section
    class="bg-card border-border @container mb-6 min-w-0 scroll-mt-4 rounded-xl border p-4 shadow-xs md:p-5"
    aria-labelledby="node-overview-title"
  >
    <h2 id="node-overview-title" class="mb-3 text-base font-semibold">
      {{ $t("nodeOverview") }}
    </h2>
    <slot />
    <div class="grid min-w-0 grid-cols-1 gap-x-8 @min-[56rem]:grid-cols-2">
      <dl class="m-0">
        <div :class="row">
          <dt :class="term">{{ $t("trust") }}</dt>
          <dd :class="detail">{{ $t(node.trust_status) }}</dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("connection") }}</dt>
          <dd :class="detail">{{ $t(node.connection_state) }}</dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("freshness") }}</dt>
          <dd :class="detail">{{ $t(node.freshness) }}</dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("path") }}</dt>
          <dd :class="detail">
            {{ $t(pathMode) }}
            <template v-if="node.path">
              · {{ pathLatency(node.path) }}
            </template>
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("ocservVersion") }}</dt>
          <dd :class="detail">
            {{ node.ocserv_version ?? $t("notAvailable") }}
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("ocservService") }}</dt>
          <dd :class="detail">
            <NodeServiceStatus :node="node" :stale="stale" />
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("sessions") }}</dt>
          <dd :class="detail">
            <NodeSessionCount :node="node" :stale="stale" />
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("agent") }}</dt>
          <dd :class="detail" class="flex flex-wrap items-center gap-2">
            {{ node.agent_version ?? $t("notAvailable") }}
            <StatusBadge
              v-bind="agentVersionBadge(node, $t)"
              data-testid="agent-version-state"
            />
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("recommendedAgentVersion") }}</dt>
          <dd :class="detail">
            {{
              node.recommended_agent_version ||
              $t("recommendationNotConfigured")
            }}
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("osRelease") }}</dt>
          <dd :class="detail">{{ node.os_release ?? $t("notAvailable") }}</dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("architecture") }}</dt>
          <dd :class="detail">{{ node.architecture || $t("unknown") }}</dd>
        </div>
      </dl>
      <dl class="m-0">
        <div :class="row">
          <dt :class="term">{{ $t("lastHeartbeat") }}</dt>
          <dd :class="detail">
            {{
              node.last_heartbeat_at
                ? formatTimestamp(node.last_heartbeat_at)
                : $t("notObserved")
            }}
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("resourceObservation") }}</dt>
          <dd :class="detail">
            <template v-if="state === 'never'">{{
              $t("notObserved")
            }}</template>
            <template v-else>
              <template v-if="state !== 'fresh'"
                >{{ $t("lastKnown") }} ·
              </template>
              {{ $t(state) }}
              <template
                v-if="state === 'offline' && node.freshness === 'stale'"
              >
                · {{ $t("stale") }}
              </template>
              <time
                v-if="node.observed_at"
                :datetime="node.observed_at"
                class="text-muted-foreground block text-xs"
                >{{ $t("observedAt") }}:
                {{ formatTimestamp(node.observed_at) }}</time
              >
            </template>
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">
            {{ $t("cpu_usage_ratio") }} / {{ $t("memory_used_bytes") }}
          </dt>
          <dd :class="detail">
            {{ metricValue("cpu_usage_ratio", system?.cpu_usage_ratio) }} /
            {{ metricValue("memory_used_bytes", system?.memory_used_bytes) }}
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("hostTrafficCounters") }}</dt>
          <dd :class="detail">
            {{ metricValue("network_rx_bytes", system?.network_rx_bytes) }}
            /
            {{ metricValue("network_tx_bytes", system?.network_tx_bytes) }}
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("droppedTelemetry") }}</dt>
          <dd :class="detail">
            <template v-if="state !== 'never'"
              ><span
                v-for="(count, priority) in node.dropped"
                :key="priority"
                class="mr-2 inline-block"
                >{{ priority }}: {{ count }}</span
              ></template
            ><template v-else>—</template>
          </dd>
        </div>
        <div :class="row">
          <dt :class="term">{{ $t("configRevision") }}</dt>
          <dd :class="detail">
            {{ node.config_revision ?? $t("notAvailable") }}
          </dd>
        </div>
        <div v-for="identity in identities" :key="identity.label" :class="row">
          <dt :class="term">{{ $t(identity.label) }}</dt>
          <dd :class="detail" class="flex items-start gap-1">
            <template v-if="identity.value">
              <code class="min-w-0 py-1 text-xs break-all">{{
                identity.value
              }}</code>
              <CopyButton :value="identity.value" :label="$t(identity.label)" />
            </template>
            <template v-else>{{ $t("notAvailable") }}</template>
          </dd>
        </div>
      </dl>
    </div>
  </section>
</template>
