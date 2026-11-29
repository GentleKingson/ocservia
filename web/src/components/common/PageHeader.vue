<script setup lang="ts">
defineProps<{ title: string }>();
</script>

<template>
  <div
    class="mb-4 flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-2"
  >
    <h1
      class="text-foreground m-0 min-w-0 text-2xl leading-tight font-semibold tracking-tight wrap-anywhere"
    >
      {{ title }}
    </h1>
    <div
      v-if="$slots.actions"
      class="flex min-w-0 flex-wrap items-center gap-2"
    >
      <slot name="actions" />
    </div>
  </div>
</template>
