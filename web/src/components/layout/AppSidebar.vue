<script setup lang="ts">
import { Activity } from "@lucide/vue";
import { computed } from "vue";
import { useRoute } from "vue-router";

import { isCurrentSection, navigationLinks } from "./navigation";

const emit = defineEmits<{ navigate: [] }>();
const route = useRoute();

const mainLinks = computed(() =>
  navigationLinks.filter((link) => link.to !== "/settings"),
);
const footerLinks = computed(() =>
  navigationLinks.filter((link) => link.to === "/settings"),
);
</script>

<template>
  <div
    class="text-sidebar-foreground flex h-full flex-col gap-3 overflow-y-auto p-3 md:max-xl:p-1.5"
  >
    <div
      class="flex h-12 shrink-0 items-center gap-2.5 px-2 text-sm font-semibold md:max-xl:justify-center md:max-xl:px-0"
    >
      <span
        class="from-primary/80 to-primary text-primary-foreground flex size-8 items-center justify-center rounded-[9px] bg-linear-to-b shadow-xs"
      >
        <Activity class="size-4" stroke-width="2.4" aria-hidden="true" />
      </span>
      <span class="truncate text-base md:max-xl:sr-only">{{
        $t("brand")
      }}</span>
    </div>
    <nav :aria-label="$t('navigation')" class="flex flex-1 flex-col">
      <ul
        v-for="(group, index) in [mainLinks, footerLinks]"
        :key="index"
        class="m-0 flex list-none flex-col gap-1 p-0"
        :class="{ 'mt-auto': index === 1 }"
      >
        <li v-for="link in group" :key="link.to">
          <RouterLink v-slot="{ href, navigate }" :to="link.to" custom>
            <a
              :href="href"
              :title="$t(link.label)"
              :aria-current="
                isCurrentSection(link.to, route.path) ? 'page' : undefined
              "
              class="hover:bg-foreground/5 focus-visible:outline-ring aria-[current=page]:bg-sidebar-accent aria-[current=page]:text-sidebar-accent-foreground flex h-9 items-center gap-3 rounded-lg px-3 text-sm focus-visible:outline-2 focus-visible:outline-offset-1 aria-[current=page]:font-semibold motion-safe:transition-colors md:max-xl:justify-center md:max-xl:px-0"
              @click="
                navigate($event);
                emit('navigate');
              "
            >
              <component
                :is="link.icon"
                class="text-primary size-4"
                aria-hidden="true"
              />
              <span class="md:max-xl:sr-only">{{ $t(link.label) }}</span>
            </a>
          </RouterLink>
        </li>
      </ul>
    </nav>
  </div>
</template>
