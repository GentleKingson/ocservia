<script setup lang="ts">
import { ArrowLeft } from "@lucide/vue";

import CopyButton from "@/components/common/CopyButton.vue";
import PageHeader from "@/components/common/PageHeader.vue";

defineProps<{
  title: string;
  nodeId: string | undefined;
}>();

// Return to the list view the user came from, keeping its filters, when the
// previous history entry is the Nodes list.
const state: unknown =
  typeof window === "undefined" ? undefined : window.history.state;
const back =
  typeof state === "object" && state !== null && "back" in state
    ? state.back
    : undefined;
const backTo =
  typeof back === "string" && /^\/nodes(?:\?|$)/.test(back) ? back : "/nodes";
</script>

<template>
  <header class="mb-4 grid min-w-0 grid-cols-1 gap-2">
    <RouterLink
      :to="backTo"
      class="text-primary focus-visible:outline-ring inline-flex w-fit items-center gap-1.5 rounded-sm text-sm font-medium hover:underline focus-visible:outline-2 focus-visible:outline-offset-2"
    >
      <ArrowLeft class="size-4" aria-hidden="true" />
      {{ $t("backToNodes") }}
    </RouterLink>
    <PageHeader :title="title" class="mb-0" />
    <p
      v-if="nodeId"
      class="text-muted-foreground m-0 mt-1 flex min-w-0 items-center gap-1 text-xs"
    >
      <span class="shrink-0">{{ $t("nodeId") }}</span>
      <code class="min-w-0 break-all">{{ nodeId }}</code>
      <CopyButton :value="nodeId" :label="$t('nodeId')" />
    </p>
  </header>
</template>
