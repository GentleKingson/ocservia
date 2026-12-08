import type { Schemas } from "@/api/models";
import { computed, ref, shallowRef } from "vue";
import { createReadRequest } from "./read-request";

export function cursorNavigation() {
  const stack = ref<string[]>([]);
  return {
    cursor: () => stack.value.at(-1),
    previous: computed(() => stack.value.length > 0),
    reset: () => {
      stack.value = [];
    },
    move(direction: -1 | 1, next?: string) {
      if (direction === -1) return stack.value.pop() !== undefined;
      if (!next || next === stack.value.at(-1)) return false;
      stack.value.push(next);
      return true;
    },
  };
}

export function createCursorList<T>(
  read: (
    cursor: string | undefined,
    signal: AbortSignal,
  ) => Promise<{ items: T[]; page: Schemas["PageInfo"] }>,
) {
  const items = shallowRef<T[]>();
  const cursor = ref<string>();
  const loading = ref(false);
  const error = shallowRef<{ cause: unknown }>();
  const reads = createReadRequest();

  function cancel(): void {
    reads.cancel();
    loading.value = false;
  }

  function reset(): void {
    cancel();
    items.value = undefined;
    cursor.value = undefined;
    error.value = undefined;
  }

  async function load(more = false): Promise<boolean> {
    const after = more ? cursor.value : undefined;
    if (more && (!after || reads.pending)) return false;
    const request = reads.begin();
    if (!more) cursor.value = undefined;
    loading.value = true;
    error.value = undefined;
    try {
      const page = await read(after, request.signal);
      if (!request.current()) return false;
      items.value = more ? [...(items.value ?? []), ...page.items] : page.items;
      cursor.value = page.page.has_more ? page.page.next_cursor : undefined;
      return true;
    } catch (cause) {
      if (request.current()) error.value = { cause };
      return false;
    } finally {
      if (request.finish()) loading.value = false;
    }
  }

  return { items, cursor, loading, error, load, cancel, reset };
}
