<script setup lang="ts">
import { Menu } from "@lucide/vue";
import type { Workspace } from "@/api/models";
import { ref, watch } from "vue";
import { useMediaQuery } from "@vueuse/core";
import { useRoute } from "vue-router";
import {
  DialogDescription,
  DialogRoot,
  DialogTitle,
  DialogTrigger,
} from "reka-ui";

import { Button } from "@/components/ui/button";
import { DialogContent } from "@/components/ui/dialog";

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
    <DialogRoot v-model:open="navigationOpen" data-slot="sheet">
      <DialogTrigger as-child data-slot="sheet-trigger">
        <Button
          type="button"
          variant="ghost"
          size="icon"
          class="-ml-2 size-9 md:hidden"
          :aria-label="$t('openNavigation')"
        >
          <Menu class="size-5" aria-hidden="true" />
        </Button>
      </DialogTrigger>
      <DialogContent
        sheet
        class="bg-card w-72 max-w-[85vw] gap-0 p-0"
        :close-label="$t('closeNavigation')"
        @close-auto-focus="restoreFocus"
      >
        <DialogTitle
          data-slot="sheet-title"
          class="text-foreground font-semibold sr-only"
        >
          {{ $t("navigation") }}
        </DialogTitle>
        <DialogDescription
          data-slot="sheet-description"
          class="text-muted-foreground text-sm sr-only"
        >
          {{ $t("navigationDescription") }}
        </DialogDescription>
        <AppSidebar @navigate="closeForNavigation" />
      </DialogContent>
    </DialogRoot>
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
