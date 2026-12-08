import { eventStreamPath } from "@/api/events";
import {
  refreshSession,
  getWorkspace,
  cachedWorkspaceId,
} from "@/api/workspace";
import { defineStore } from "pinia";
import { onScopeDispose, ref, shallowRef, watch } from "vue";
import { createForegroundRefresh } from "./foreground-refresh";

const platformEventRefreshDelay = 5_000;

export function isConnectionEvent(type: string): boolean {
  return (
    type === "connected" || type === "disconnected" || type === "path_changed"
  );
}

export const usePlatformEvents = defineStore("platform-events", () => {
  const connected = ref(false);
  const event = shallowRef<{ type: string; node_id: string }>();
  let source: EventSource | undefined;
  let cursor: string | undefined;

  function close(): void {
    source?.close();
    source = undefined;
    connected.value = false;
  }

  const foreground = createForegroundRefresh(
    async () => {
      if (source) return;
      if (!cachedWorkspaceId()) {
        // The shell can render read errors even when the initial session lookup
        // fails. Once the lookup succeeds, the shell restarts this stream.
        await getWorkspace();
        return;
      }
      const stream = new EventSource(eventStreamPath(cursor));
      source = stream;
      stream.onopen = () => {
        if (source === stream) connected.value = true;
      };
      stream.addEventListener("platform", (message: MessageEvent<string>) => {
        if (source !== stream) return;
        if (message.lastEventId) cursor = message.lastEventId;
        try {
          const data: unknown = JSON.parse(message.data);
          if (
            data &&
            typeof data === "object" &&
            "type" in data &&
            typeof data.type === "string" &&
            "node_id" in data &&
            typeof data.node_id === "string"
          )
            event.value = { type: data.type, node_id: data.node_id };
        } catch {
          // Only valid notifications trigger a REST read.
        }
      });
      stream.onerror = () => {
        if (source !== stream) return;
        // A terminal error can mean an expired cursor. REST covers the gap.
        if (stream.readyState === EventSource.CLOSED) cursor = undefined;
        close();
        foreground.reschedule();
        void refreshSession().catch(() => undefined);
      };
    },
    () => (connected.value ? 60_000 : 15_000),
    close,
  );

  function reset(): void {
    foreground.stop();
    cursor = undefined;
    event.value = undefined;
  }

  onScopeDispose(reset);
  return { connected, event, start: foreground.start, reset };
});

// Refresh after positioning the stream, and merge notifications at the page's
// existing REST deadline. The page decides which platform events matter.
export function watchPlatformRefresh(
  refresh: ReturnType<typeof createForegroundRefresh>,
  matches: (event: { type: string; node_id: string }) => boolean,
): void {
  const platform = usePlatformEvents();
  watch(
    () => platform.connected,
    (connected) => {
      if (connected) refresh.request(platformEventRefreshDelay);
      else refresh.reschedule();
    },
  );
  watch(
    () => platform.event,
    (event) => {
      if (event && matches(event)) refresh.request(platformEventRefreshDelay);
    },
    { flush: "sync" },
  );
}
