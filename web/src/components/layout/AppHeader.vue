<script setup lang="ts">
import { Menu } from "@lucide/vue";
import type { Workspace } from "@/api/models";
import { ref, watch } from "vue";
import { useMediaQuery } from "@vueuse/core";
import { useRoute } from "vue-router";

import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet";

import AppSidebar from "./AppSidebar.vue";

defineProps<{
  workspace?: Workspace | undefined;
  readiness: "loading" | "ready" | "unavailable";
}>();
const emit = defineEmits<{
  navigated: [];
}>();

const route = useRoute();
const navigationOpen = ref(false);
watch(useMediaQuery("(min-width: 48rem)"), (desktop) => {
  if (desktop) closeForNavigation();
});
let closedByNavigation = false;

function closeForNavigation(): void {
  if (!navigationOpen.value) return;
  closedByNavigation = true;
  navigationOpen.value = false;
}
// Covers history navigation as well as link activation inside the sheet.
watch(() => route.fullPath, closeForNavigation);

function restoreFocus(event: Event): void {
  if (!closedByNavigation) return;
  closedByNavigation = false;
  event.preventDefault();
  emit("navigated");
}
</script>

<template>
  <header
    class="text-muted-foreground border-border flex min-h-12 items-center gap-3 border-b px-4 text-sm md:px-6"
  >
    <Sheet v-model:open="navigationOpen">
      <SheetTrigger as-child>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          class="-ml-2 size-9 md:hidden"
          :aria-label="$t('openNavigation')"
        >
          <Menu class="size-5" aria-hidden="true" />
        </Button>
      </SheetTrigger>
      <SheetContent
        side="left"
        class="bg-card w-72 max-w-[85vw] gap-0 p-0"
        :close-label="$t('closeNavigation')"
        @close-auto-focus="restoreFocus"
      >
        <SheetTitle class="sr-only">{{ $t("navigation") }}</SheetTitle>
        <SheetDescription class="sr-only">
          {{ $t("navigationDescription") }}
        </SheetDescription>
        <AppSidebar @navigate="closeForNavigation" />
      </SheetContent>
    </Sheet>
    <div data-testid="workspace" class="flex min-w-0 flex-1 items-center gap-2">
      <template v-if="workspace">
        <span class="text-xs font-medium max-sm:sr-only">
          {{ $t("workspace") }}
        </span>
        <span class="text-foreground truncate font-semibold">
          {{ workspace.name }}
        </span>
      </template>
    </div>
    <div
      data-testid="readiness"
      class="bg-muted text-foreground inline-flex h-7 shrink-0 items-center gap-2 rounded-full px-2.5 text-xs font-medium max-sm:ml-auto"
    >
      <span
        class="size-2 rounded-full"
        :class="{
          'bg-muted-foreground ring-muted-foreground/20 ring-3':
            readiness === 'loading',
          'bg-success ring-success/20 ring-3': readiness === 'ready',
          'bg-destructive ring-destructive/20 ring-3':
            readiness === 'unavailable',
        }"
        aria-hidden="true"
      ></span>
      {{ $t(readiness) }}
    </div>
  </header>
</template>
