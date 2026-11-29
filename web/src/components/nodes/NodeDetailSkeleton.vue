<script setup lang="ts">
import NodeDetailNav from "./NodeDetailNav.vue";
</script>

<template>
  <div role="status" aria-busy="true" :aria-label="$t('nodeLoading')">
    <NodeDetailNav placeholder />
    <div
      class="bg-card border-border grid gap-4 rounded-xl border p-5 shadow-xs"
      aria-hidden="true"
    >
      <div
        v-for="line in 6"
        :key="line"
        class="bg-muted h-3 rounded-sm motion-safe:animate-pulse"
        :class="line % 3 === 0 ? 'w-1/2' : 'w-3/4'"
      ></div>
    </div>
  </div>
</template>
