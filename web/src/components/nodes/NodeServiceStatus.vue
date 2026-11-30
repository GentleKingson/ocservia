<script setup lang="ts">
import type { NodeObservedState } from "@/api/models";
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import StatusBadge from "@/components/common/StatusBadge.vue";
import { observationState } from "@/shared/metrics";
import { formatTimestamp } from "@/shared/timestamp";

const props = defineProps<{ node: NodeObservedState; stale: boolean }>();
const i18n = useI18n();
const state = computed(() => observationState(props.node, props.stale));
const badge = computed(() => {
  const active = props.node.ocserv?.service?.active_state;
  if (state.value === "never" || !active) return;
  const key = active === "unknown" ? "unknown" : `serviceState_${active}`;
  return {
    label: i18n.te(key) ? i18n.t(key) : active,
    tone:
      state.value !== "fresh" || active === "unknown"
        ? "neutral"
        : active === "active"
          ? "success"
          : active === "failed"
            ? "danger"
            : "warning",
  } as const;
});
</script>

<template>
  <template v-if="badge">
    <StatusBadge v-bind="badge" />
    <span
      v-if="
        node.ocserv?.service?.sub_state &&
        node.ocserv.service.active_state !== 'unknown' &&
        node.ocserv.service.sub_state !== 'unknown'
      "
      class="text-muted-foreground ml-1 text-xs"
      >{{ node.ocserv.service.sub_state }}</span
    >
    <span v-if="state !== 'fresh'" class="text-muted-foreground block text-xs">
      {{ $t("lastKnown") }} · {{ $t(state) }}
    </span>
    <time
      v-if="node.observed_at"
      :datetime="node.observed_at"
      class="text-muted-foreground block text-xs"
    >
      {{ $t("observedAt") }}: {{ formatTimestamp(node.observed_at) }}
    </time>
  </template>
  <span v-else class="text-muted-foreground">{{ $t("notObserved") }}</span>
</template>
