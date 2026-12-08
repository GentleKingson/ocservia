import { onScopeDispose, shallowReactive } from "vue";
import { defineStore } from "pinia";
import type { Operation } from "@/api/models";
import { getOperation } from "@/api/operations";
import { cachedWorkspaceId } from "@/api/workspace";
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
export function isAgentUpgrade(operation: Operation): boolean {
  return operation.kind === "agent_upgrade" || !!operation.agent_upgrade_state;
}

// An upgrade's unknown is final; only ordinary unknown commands reconcile.
function recovery(operation: Operation) {
  if (operation.state === "offline_pending") return "offline";
  if (operation.state === "unknown" && !isAgentUpgrade(operation))
    return "unknown";
}

const recoveryPollDelays = [1_500, 3_000, 5_000] as const;

function pollDelay(operation: Operation, recoveryAttempt: number): number {
  const mode = recovery(operation);
  if (mode === "offline")
    return Math.min(5_000 * 2 ** Math.min(recoveryAttempt, 4), 60_000);
  if (mode !== "unknown") return 750;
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

// Navigation and observation reads never cancel an accepted operation.
export const useNodeOperations = defineStore("node-operations", () => {
  const byNode = shallowReactive(
    new Map<
      string,
      {
        latest: Operation | undefined;
        tracking: boolean;
        error: string | undefined;
        reads: ReturnType<typeof createReadRequest>;
      }
    >(),
  );

  async function track(
    nodeId: string,
    create: (signal: AbortSignal) => Promise<Operation>,
  ): Promise<void> {
    const workspaceId = cachedWorkspaceId();
    if (!workspaceId || byNode.get(nodeId)?.tracking) return;
    const entry = shallowReactive({
      latest: undefined as Operation | undefined,
      tracking: true,
      error: undefined as string | undefined,
      reads: createReadRequest(),
    });
    byNode.set(nodeId, entry);
    const request = entry.reads.begin();
    const current = () =>
      request.current() && cachedWorkspaceId() === workspaceId;
    try {
      let operation = await create(request.signal);
      const operationId = operation.id;
      let recoveryAttempt = 0;
      while (current()) {
        if (operation.node_id !== nodeId || operation.id !== operationId)
          throw new Error("Unexpected operation response");
        entry.latest = operation;
        if (
          terminalStates.has(operation.state) ||
          (operation.state === "unknown" && !recovery(operation))
        )
          return;
        await abortableDelay(
          pollDelay(operation, recoveryAttempt),
          request.signal,
          "Operation polling aborted",
        );
        await waitForVisiblePage(request.signal);
        if (!current()) return;
        const nextOperation = await getOperation(operationId, request.signal);
        recoveryAttempt =
          nextOperation.state === operation.state ? recoveryAttempt + 1 : 0;
        operation = nextOperation;
      }
    } catch (error) {
      if (current()) entry.error = error instanceof Error ? error.message : "";
    } finally {
      if (request.finish()) entry.tracking = false;
    }
  }

  function detach(nodeId: string): void {
    const entry = byNode.get(nodeId);
    if (!entry) return;
    entry.reads.cancel();
    entry.tracking = false;
  }

  function reset(): void {
    for (const nodeId of byNode.keys()) detach(nodeId);
    byNode.clear();
  }
  onScopeDispose(reset);
  return { byNode, track, detach, reset };
});

export function canDetachOperation(operation: Operation): boolean {
  return recovery(operation) !== undefined;
}
