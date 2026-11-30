<script setup lang="ts">
import { Button } from "@/components/ui/button";

defineProps<{ previous: boolean; next?: boolean; busy?: boolean }>();
const emit = defineEmits<{ move: [direction: -1 | 1] }>();
</script>

<template>
  <div v-if="previous || next" class="flex flex-wrap justify-end gap-2">
    <Button
      type="button"
      variant="outline"
      size="sm"
      :disabled="busy || !previous"
      @click="emit('move', -1)"
    >
      {{ $t("previousPage") }}
    </Button>
    <Button
      type="button"
      variant="outline"
      size="sm"
      :disabled="busy || !next"
      @click="emit('move', 1)"
    >
      {{ $t("nextPage") }}
    </Button>
  </div>
</template>
