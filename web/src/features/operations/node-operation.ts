import { ref } from "vue";
import type { Operation } from "@/api/models";
import { getOperation } from "@/api/operations";
import { createReadRequest } from "@/shared/read-request";
import { abortableDelay } from "@/shared/abortable-delay";

const terminalStates = new Set([
  "succeeded",
  "failed",
  "expired",
  "rolled_back",
  "drifted",
  "superseded",
]);
// A reconciled agent upgrade ends in one of the family outcomes; unknown is
// terminal there because no retry of the same upgrade may be inferred.
const recoveryPollDelays = [1_500, 3_000, 5_000] as const;

function pollDelay(state: Operation["state"], recoveryAttempt: number): number {
  if (state === "offline_pending")
    return Math.min(5_000 * 2 ** Math.min(recoveryAttempt, 4), 60_000);
  if (state !== "unknown") return 750;
  return (
    recoveryPollDelays[
      Math.min(recoveryAttempt, recoveryPollDelays.length - 1)
    ] ?? 5_000
  );
}

async function waitForVisiblePage(signal: AbortSignal): Promise<void> {
  signal.throwIfAborted();
  if (typeof document === "undefined" || document.visibilityState !== "hidden")
    return;
  const page = document;
  await new Promise<void>((resolve, reject) => {
    function cleanup() {
      page.removeEventListener("visibilitychange", onVisibility);
      signal.removeEventListener("abort", onAbort);
    }
    function onVisibility() {
      if (page.visibilityState === "hidden") return;
      cleanup();
      resolve();
    }
    function onAbort() {
      cleanup();
      reject(new DOMException("Operation polling aborted", "AbortError"));
    }
    page.addEventListener("visibilitychange", onVisibility);
    signal.addEventListener("abort", onAbort, { once: true });
  });
}

// Command tracking owns its cancellation and recovery independently of node reads.
export function createNodeOperation() {
  const latestOperation = ref<Operation>();
  const operationNodeId = ref<string>();
  const operationTracking = ref(false);
  const operationError = ref<string>();
  const reads = createReadRequest();
  async function track(
    nodeId: string,
    create: (signal: AbortSignal) => Promise<Operation>,
    stopOnUnknown = false,
  ): Promise<boolean | undefined> {
    if (operationTracking.value) return;
    const request = reads.begin();
    latestOperation.value = undefined;
    operationNodeId.value = nodeId;
    operationTracking.value = true;
    function observeOperation(operation: Operation): void {
      if (operation.node_id !== nodeId)
        throw new Error("Operation does not belong to the selected node");
      latestOperation.value = operation;
    }
    operationError.value = undefined;
    try {
      let currentOperation = await create(request.signal);
      if (!request.current()) return;
      observeOperation(currentOperation);
      let recoveryAttempt = 0;
      while (
        !terminalStates.has(currentOperation.state) &&
        !(stopOnUnknown && currentOperation.state === "unknown")
      ) {
        await abortableDelay(
          pollDelay(currentOperation.state, recoveryAttempt),
          request.signal,
          "Operation polling aborted",
        );
        if (currentOperation.state === "offline_pending")
          await waitForVisiblePage(request.signal);
        if (!request.current()) return;
        const nextOperation = await getOperation(
          currentOperation.id,
          request.signal,
        );
        if (!request.current()) return;
        observeOperation(nextOperation);
        recoveryAttempt =
          nextOperation.state === currentOperation.state
            ? recoveryAttempt + 1
            : 0;
        currentOperation = nextOperation;
      }
      return currentOperation.state === "succeeded";
    } catch (error) {
      if (!request.current() || request.signal.aborted) return;
      operationError.value = error instanceof Error ? error.message : "";
    } finally {
      if (request.finish()) {
        operationTracking.value = false;
      }
    }
  }

  function detachOperation(): void {
    reads.cancel();
    operationTracking.value = false;
  }

  function clearOperation(): void {
    detachOperation();
    latestOperation.value = undefined;
    operationNodeId.value = undefined;
    operationError.value = undefined;
  }

  return {
    latestOperation,
    operationNodeId,
    operationTracking,
    operationError,
    track,
    detachOperation,
    clearOperation,
  };
}
