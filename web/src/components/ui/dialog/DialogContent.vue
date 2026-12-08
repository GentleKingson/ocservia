<script setup lang="ts">
import type { DialogContentEmits, DialogContentProps } from "reka-ui";
import type { HTMLAttributes } from "vue";
import { X } from "@lucide/vue";
import { reactiveOmit } from "@vueuse/core";
import {
  DialogClose,
  DialogContent,
  DialogOverlay,
  DialogPortal,
  useForwardPropsEmits,
} from "reka-ui";
import { cn } from "@/lib/utils";

defineOptions({
  inheritAttrs: false,
});

const props = withDefaults(
  defineProps<
    DialogContentProps & {
      class?: HTMLAttributes["class"];
      sheet?: boolean;
      showCloseButton?: boolean;
      closeLabel?: string;
    }
  >(),
  {
    as: "div",
    showCloseButton: true,
    closeLabel: "Close",
  },
);
const emits = defineEmits<DialogContentEmits>();

const delegatedProps = reactiveOmit(
  props,
  "class",
  "sheet",
  "showCloseButton",
  "closeLabel",
);

const forwarded = useForwardPropsEmits(delegatedProps, emits);
</script>

<template>
  <DialogPortal>
    <DialogOverlay
      as="div"
      :data-slot="sheet ? 'sheet-overlay' : 'dialog-overlay'"
      class="fixed inset-0 z-50 bg-black/40"
    />
    <DialogContent
      :data-slot="sheet ? 'sheet-content' : 'dialog-content'"
      v-bind="{ ...$attrs, ...forwarded }"
      :class="
        cn(
          sheet
            ? 'bg-card fixed z-50 flex flex-col gap-4 shadow-lg inset-y-0 left-0 h-full w-3/4 border-r sm:max-w-sm'
            : 'bg-card fixed top-[50%] left-[50%] z-50 grid max-h-[calc(100dvh-2rem)] w-full max-w-[calc(100%-2rem)] translate-x-[-50%] translate-y-[-50%] gap-4 overflow-y-auto rounded-xl border p-6 shadow-lg sm:max-w-lg',
          props.class,
        )
      "
    >
      <slot />

      <DialogClose
        v-if="showCloseButton"
        :data-slot="sheet ? 'sheet-close' : 'dialog-close'"
        class="ring-offset-background focus:ring-ring absolute top-3 right-3 inline-flex size-8 items-center justify-center rounded-full opacity-70 transition-opacity hover:bg-muted hover:opacity-100 focus:ring-2 focus:ring-offset-2 focus:outline-hidden disabled:pointer-events-none"
        :class="
          sheet
            ? 'data-[state=open]:bg-secondary'
            : `data-[state=open]:bg-accent data-[state=open]:text-muted-foreground [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4`
        "
      >
        <X :class="sheet ? 'size-4' : undefined" />
        <span class="sr-only">{{ closeLabel }}</span>
      </DialogClose>
    </DialogContent>
  </DialogPortal>
</template>
