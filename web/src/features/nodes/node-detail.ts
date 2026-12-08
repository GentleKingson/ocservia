import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  shallowRef,
  watch,
  type Ref,
} from "vue";
import {
  getNode,
  listNodeIpBans,
  listNodeSessions,
  listNodeUserGroupState,
  type SessionListQuery,
} from "@/api/nodes";
import type { NodeObservedState, Schemas } from "@/api/models";
import { ResponseError } from "@/api/transport";
import { cursorNavigation } from "@/shared/cursor-pages";
import {
  createForegroundRefresh,
  isPageActive,
} from "@/shared/foreground-refresh";
import {
  isConnectionEvent,
  usePlatformEvents,
  watchPlatformRefresh,
} from "@/shared/platform-events";
import { createReadRequest } from "@/shared/read-request";

export type DetailReadState = "loading" | "ready" | "unavailable" | "stale";

function detailSection<T>(
  read: (signal: AbortSignal) => Promise<T>,
  settled: () => void,
) {
  const data = shallowRef<T>();
  const state = ref<DetailReadState>("loading");
  const reads = createReadRequest();
  async function load(): Promise<void> {
    if (reads.pending || !isPageActive()) return;
    const request = reads.begin();
    try {
      const result = await read(request.signal);
      if (!request.current()) return;
      data.value = result;
      state.value = "ready";
    } catch {
      if (request.current())
        state.value = data.value === undefined ? "unavailable" : "stale";
    } finally {
      if (request.finish()) settled();
    }
  }
  function reset(): void {
    reads.cancel();
    data.value = undefined;
    state.value = "loading";
  }
  return { data, state, load, reset, cancel: reads.cancel };
}

function detailPage<T>(
  read: (
    cursor: string | undefined,
    signal: AbortSignal,
  ) => Promise<{ items: T[]; page: Schemas["PageInfo"] }>,
  settled: () => void,
) {
  const nav = cursorNavigation();
  const source = detailSection((signal) => read(nav.cursor(), signal), settled);
  const next = computed(() => source.data.value?.page.next_cursor);
  return {
    ...source,
    items: computed(() => source.data.value?.items ?? []),
    previous: nav.previous,
    next,
    reset() {
      nav.reset();
      source.reset();
    },
    move(direction: -1 | 1) {
      if (!nav.move(direction, next.value)) return;
      source.reset();
      void source.load();
    },
  };
}

export function useNodeDetail(
  nodeId: Readonly<Ref<string>>,
  section: Readonly<Ref<string>>,
) {
  const currentNode = shallowRef<NodeObservedState>();
  const selecting = ref(false);
  const selectionError = ref<"" | "notFound" | "unavailable">("");
  const readReady = computed(
    () => !!currentNode.value && !selecting.value && !selectionError.value,
  );
  const reads = createReadRequest();
  let sessionQuery: SessionListQuery = {};
  let banSearch = "";
  const settled = () => {
    foreground.reschedule();
  };
  const sessions = detailPage(
    (cursor, signal) =>
      listNodeSessions(
        nodeId.value,
        { page_size: 50, ...sessionQuery, ...(cursor && { cursor }) },
        signal,
      ),
    settled,
  );
  const bans = detailPage(
    (cursor, signal) =>
      listNodeIpBans(
        nodeId.value,
        { page_size: 50, q: banSearch, ...(cursor && { cursor }) },
        signal,
      ),
    settled,
  );
  const userGroups = detailSection(
    async (signal) =>
      (await listNodeUserGroupState(nodeId.value, signal)).items,
    settled,
  );
  const sections = [sessions, bans, userGroups];

  function loadSection(): void {
    if (!readReady.value) return;
    if (section.value === "#node-sessions") {
      void sessions.load();
      void bans.load();
    } else if (section.value === "#node-users-groups") void userGroups.load();
  }

  async function refresh(): Promise<void> {
    const id = nodeId.value;
    if (!id || !isPageActive() || reads.pending) return;
    const request = reads.begin();
    selecting.value = true;
    selectionError.value = "";
    try {
      const node = await getNode(id, request.signal);
      if (!request.current()) return;
      if (node.id !== id) throw new Error("Unexpected node response");
      if (currentNode.value && currentNode.value.boot_id !== node.boot_id)
        sessions.reset();
      currentNode.value = node;
    } catch (error) {
      if (!request.current()) return;
      if (error instanceof ResponseError && error.response.status === 404) {
        currentNode.value = undefined;
        for (const source of sections) source.reset();
        selectionError.value = "notFound";
      } else selectionError.value = "unavailable";
    } finally {
      if (request.finish()) {
        selecting.value = false;
        loadSection();
        settled();
      }
    }
  }

  function pause(): void {
    reads.cancel();
    for (const source of sections) source.cancel();
    selecting.value = false;
  }

  const platform = usePlatformEvents();
  const foreground = createForegroundRefresh(
    refresh,
    () =>
      platform.connected &&
      selectionError.value !== "unavailable" &&
      sections.every(
        ({ state }) => state.value !== "stale" && state.value !== "unavailable",
      )
        ? 60_000
        : 15_000,
    pause,
  );
  watchPlatformRefresh(
    foreground,
    (event) =>
      event.node_id === nodeId.value &&
      (isConnectionEvent(event.type) ||
        event.type === "command_result" ||
        event.type === "telemetry"),
  );
  watch(
    nodeId,
    () => {
      pause();
      currentNode.value = undefined;
      for (const source of sections) source.reset();
      sessionQuery = {};
      banSearch = "";
      selectionError.value = "";
      void refresh();
    },
    { flush: "sync" },
  );
  watch(section, () => {
    for (const source of sections) source.cancel();
    loadSection();
  });
  onMounted(() => {
    foreground.start();
  });
  onBeforeUnmount(foreground.stop);

  return {
    currentNode,
    selectionError,
    readReady,
    sessions,
    bans,
    userGroups,
    requestRefresh: foreground.request,
    setSessionQuery: (query: SessionListQuery) => {
      sessionQuery = query;
      sessions.reset();
      if (readReady.value) void sessions.load();
    },
    setBanSearch: (query: string) => {
      banSearch = query;
      bans.reset();
      if (readReady.value) void bans.load();
    },
  };
}
