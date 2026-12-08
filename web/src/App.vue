<script setup lang="ts">
import { ResponseError } from "@/api/transport";
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useRouter } from "vue-router";

import { Button } from "@/components/ui/button";
import AppHeader from "./components/layout/AppHeader.vue";
import AppSidebar from "./components/layout/AppSidebar.vue";
import { consumeLoginReturnPath } from "./shared/session";
import { clearSession, getWorkspace, workspace } from "./api/workspace";
import { useReadinessStore } from "./shared/readiness";
import { usePlatformEvents } from "./shared/platform-events";
import { useNodeOperations } from "./features/operations/node-operation";
import { reloadableNavigation } from "./shared/routes";

import { createForegroundRefresh } from "./shared/foreground-refresh";

const readiness = useReadinessStore();
const router = useRouter();
const platform = usePlatformEvents();
const operations = useNodeOperations();
const isLogin = computed(() => router.currentRoute.value.name === "login");
const workspaceId = computed(() => workspace.value?.id);
// Do not flash the console before checking the session.
const authenticated = ref(false);
watch(
  [isLogin, workspaceId, authenticated],
  ([login, id, signedIn]) => {
    platform.reset();
    operations.reset();
    if (!login && signedIn) platform.start(Boolean(id));
  },
  { immediate: true, flush: "sync" },
);
const foregroundRefresh = createForegroundRefresh(
  () => readiness.refresh(),
  () => (readiness.isReady ? 60_000 : 15_000),
);
let stopLoginWatch: (() => void) | undefined;

onMounted(async () => {
  await router.isReady();
  stopLoginWatch = watch(
    isLogin,
    async (login, _, onCleanup) => {
      foregroundRefresh.stop();
      if (login) {
        clearSession();
        authenticated.value = false;
        return;
      }
      const lifecycle = new AbortController();
      onCleanup(() => {
        lifecycle.abort();
      });
      foregroundRefresh.start();
      try {
        await getWorkspace();
        if (lifecycle.signal.aborted) return;
        authenticated.value = true;
        const returnTo = consumeLoginReturnPath();
        if (returnTo && returnTo !== router.currentRoute.value.fullPath) {
          await router.replace(returnTo);
        }
      } catch (cause) {
        // The centralized API handler opens the unified login page on 401;
        // other failures still show the shell so pages report their errors.
        if (
          !lifecycle.signal.aborted &&
          !(cause instanceof ResponseError && cause.response.status === 401)
        )
          authenticated.value = true;
      }
    },
    { immediate: true, flush: "sync" },
  );
});
onBeforeUnmount(() => {
  stopLoginWatch?.();
  platform.reset();
  operations.reset();
  foregroundRefresh.stop();
});

// An explicit choice: loading from the server discards unsaved input.
function reloadNavigation(): void {
  if (reloadableNavigation.value)
    window.location.assign(reloadableNavigation.value);
}

const mainContent = ref<HTMLElement>();
function focusMainContent(): void {
  mainContent.value?.focus();
}
</script>

<template>
  <div
    v-if="reloadableNavigation"
    role="alert"
    class="glass border-border fixed inset-x-4 bottom-4 z-50 flex flex-wrap items-center gap-2 rounded-xl border p-3 text-sm shadow-lg md:left-auto md:max-w-md"
    data-testid="navigation-reload"
  >
    <p class="m-0 min-w-0 flex-1">{{ $t("pageLoadFailed") }}</p>
    <Button type="button" size="sm" @click="reloadNavigation">{{
      $t("reloadPage")
    }}</Button>
    <Button
      type="button"
      size="sm"
      variant="ghost"
      @click="reloadableNavigation = undefined"
      >{{ $t("dismiss") }}</Button
    >
  </div>
  <RouterView v-if="isLogin" />
  <div
    v-else-if="authenticated"
    :key="workspaceId"
    class="bg-sidebar min-h-screen md:grid md:grid-cols-[4rem_minmax(0,1fr)] xl:grid-cols-[14rem_minmax(0,1fr)]"
  >
    <a
      href="#main-content"
      class="bg-primary text-primary-foreground focus-visible:outline-ring sr-only z-50 rounded-md px-4 py-2 text-sm font-medium focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus-visible:outline-2 focus-visible:outline-offset-2"
      @click.prevent="focusMainContent"
      >{{ $t("skipToContent") }}</a
    >
    <aside class="sticky top-0 hidden h-dvh p-1 md:block xl:p-2">
      <div class="glass border-border h-full rounded-xl border shadow-xs">
        <AppSidebar />
      </div>
    </aside>
    <div
      class="bg-card min-h-screen min-w-0 md:m-2 md:ml-0 md:min-h-[calc(100vh-1rem)] md:rounded-xl md:border md:border-border md:shadow-xs"
    >
      <AppHeader
        :workspace="workspace"
        :readiness="readiness.state"
        @navigated="focusMainContent"
      />
      <div
        id="main-content"
        ref="mainContent"
        tabindex="-1"
        class="px-4 py-4 focus:outline-none md:px-6 md:py-6"
      >
        <RouterView />
      </div>
    </div>
  </div>
</template>
