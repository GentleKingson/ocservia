<script setup lang="ts">
import type { NodeObservedState } from "@/api/models";

defineProps<{ node: NodeObservedState; relative: string | undefined }>();
</script>

<template>
  <div class="text-muted-foreground text-xs leading-snug">
    <time v-if="relative" :datetime="node.last_heartbeat_at"
      >{{ relative }} ·
    </time>
    <span :class="{ 'text-amber-800': node.freshness === 'stale' }">{{
      $t(node.freshness)
    }}</span>
  </div>
</template>
