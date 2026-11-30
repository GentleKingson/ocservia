<script setup lang="ts">
defineProps<{ placeholder?: boolean; active?: string }>();

const sections = [
  ["node-overview", "nodeOverview"],
  ["node-sessions", "sessions"],
  ["node-users-groups", "usersAndGroups"],
  ["node-management", "nodeManagement"],
] as const;
const item =
  "text-muted-foreground shrink-0 border-b-2 border-transparent px-3 py-2.5 text-sm font-medium";
</script>

<template>
  <div
    v-if="placeholder"
    class="border-border mb-4 flex overflow-x-auto border-b"
    aria-hidden="true"
  >
    <span v-for="[, label] in sections" :key="label" :class="item">{{
      $t(label)
    }}</span>
  </div>
  <nav
    v-else
    class="border-border mb-4 flex overflow-x-auto border-b"
    :aria-label="$t('nodeDetail')"
  >
    <RouterLink
      v-for="[id, label] in sections"
      :key="id"
      :to="{ hash: `#${id}` }"
      :aria-current="active === '#' + id ? 'page' : undefined"
      :class="[item, active === '#' + id && 'border-primary text-foreground']"
      class="hover:text-foreground hover:border-primary focus-visible:outline-ring focus-visible:text-foreground focus-visible:outline-2 focus-visible:-outline-offset-2"
      >{{ $t(label) }}</RouterLink
    >
  </nav>
</template>
