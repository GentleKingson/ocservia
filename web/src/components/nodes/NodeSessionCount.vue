<script setup lang="ts">
import type { NodeObservedState } from "@/api/models";
import { computed } from "vue";
import { observationState } from "@/shared/metrics";
import { formatTimestamp } from "@/shared/timestamp";

const props = defineProps<{ node: NodeObservedState; stale: boolean }>();
const state = computed(() => observationState(props.node, props.stale));
</script>

<template>
  <span v-if="state === 'never'" class="text-muted-foreground">{{
    $t("notObserved")
  }}</span>
  <template v-else>
    <span class="tabular-nums">{{ node.session_count }}</span>
    <span v-if="state !== 'fresh'" class="text-muted-foreground block text-xs">
      {{ $t("lastKnown") }} · {{ $t(state) }}
      <time
        v-if="node.observed_at"
        class="block"
        :datetime="node.observed_at"
        >{{ formatTimestamp(node.observed_at) }}</time
      >
    </span>
  </template>
</template>
