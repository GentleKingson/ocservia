<script setup lang="ts">
import type { Component } from "vue";
import { RouterLink, type RouteLocationRaw } from "vue-router";

defineProps<{
  title: string;
  to: RouteLocationRaw;
  value: string;
  valueTestid: string;
  icon: Component;
  source: string;
  warning?: string | undefined;
}>();
</script>

<template>
  <RouterLink
    :to="to"
    :aria-label="title"
    class="bg-card border-border text-card-foreground hover:border-primary/50 focus-visible:ring-ring grid min-w-0 grid-rows-[auto_auto_1fr_auto] gap-3 rounded-xl border p-5 wrap-anywhere no-underline shadow-xs motion-safe:transition-[border-color,box-shadow] hover:shadow-sm focus-visible:ring-2 focus-visible:ring-offset-2 focus-visible:outline-none supports-[grid-template-rows:subgrid]:row-span-4 supports-[grid-template-rows:subgrid]:grid-rows-subgrid"
  >
    <div class="flex items-start justify-between gap-3">
      <h2 class="text-muted-foreground m-0 min-w-0 text-sm font-medium">
        {{ title }}
      </h2>
      <span
        class="bg-accent text-primary flex size-8 shrink-0 items-center justify-center rounded-lg"
      >
        <component :is="icon" class="size-4" aria-hidden="true" />
      </span>
    </div>
    <strong
      class="text-foreground text-4xl leading-tight font-semibold tracking-tight tabular-nums"
      :data-testid="valueTestid"
      >{{ value }}</strong
    >
    <div class="grid min-h-5 content-start gap-1">
      <p v-if="$slots.default" class="text-foreground m-0 text-sm">
        <slot />
      </p>
      <p v-if="warning" class="m-0 text-xs text-amber-800">{{ warning }}</p>
    </div>
    <p class="text-muted-foreground border-border m-0 border-t pt-3 text-xs">
      {{ source }}
    </p>
  </RouterLink>
</template>
