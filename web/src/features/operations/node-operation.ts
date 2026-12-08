import { onScopeDispose, ref, shallowReactive } from "vue";
import { defineStore } from "pinia";
import type { Operation } from "@/api/models";
import { getOperation } from "@/api/operations";
import { cachedWorkspaceId } from "@/api/workspace";
import { createReadRequest } from "@/shared/read-request";
import { abortableDelay } from "@/shared/abortable-delay";

const inactiveLimit = 32;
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

interface NodeOperationEntry {
  latest: Operation | undefined;
  tracking: boolean;
  error: string | undefined;
  reads: ReturnType<typeof createReadRequest>;
  inactiveOrder: number;
}

// Navigation and observation reads never cancel an accepted operation.
export const useNodeOperations = defineStore("node-operations", () => {
  const byNode = shallowReactive(new Map<string, NodeOperationEntry>());
  const sessionRevision = ref(0);
  let displayedNodeId: string | undefined;
  let inactiveOrder = 0;

  function setDisplayedNode(nodeId?: string): void {
    displayedNodeId = nodeId;
  }

  function stopTracking(entry: NodeOperationEntry): void {
    entry.inactiveOrder = ++inactiveOrder;
    entry.tracking = false;
    if (byNode.size <= inactiveLimit) return;

    // Only this transition can add an inactive entry. Keep the displayed one
    // and evict the oldest other inactive result, never an ongoing request.
    let count = 0;
    let oldestNodeId: string | undefined;
    let oldestOrder = Infinity;
    for (const [nodeId, candidate] of byNode) {
      if (candidate.tracking) continue;
      count += 1;
      if (nodeId !== displayedNodeId && candidate.inactiveOrder < oldestOrder) {
        oldestNodeId = nodeId;
        oldestOrder = candidate.inactiveOrder;
      }
    }
    if (count > inactiveLimit && oldestNodeId !== undefined)
      byNode.delete(oldestNodeId);
  }

  async function track(
    nodeId: string,
    create: (signal: AbortSignal) => Promise<Operation>,
  ): Promise<void> {
    const workspaceId = cachedWorkspaceId();
    if (!workspaceId || byNode.get(nodeId)?.tracking) return;
    const entry = shallowReactive<NodeOperationEntry>({
      latest: undefined,
      tracking: true,
      error: undefined,
      reads: createReadRequest(),
      inactiveOrder: 0,
    });
    const request = entry.reads.begin();
    byNode.set(nodeId, entry);
    const ownsEntry = () => byNode.get(nodeId) === entry;
    const current = () =>
      ownsEntry() && request.current() && cachedWorkspaceId() === workspaceId;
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
      if (ownsEntry() && request.finish()) stopTracking(entry);
    }
  }

  function detach(nodeId: string): void {
    const entry = byNode.get(nodeId);
    if (!entry?.tracking) return;
    entry.reads.cancel();
    stopTracking(entry);
  }

  function reset(): void {
    sessionRevision.value += 1;
    displayedNodeId = undefined;
    for (const entry of byNode.values()) entry.reads.cancel();
    byNode.clear();
  }
  onScopeDispose(reset);
  return { byNode, sessionRevision, setDisplayedNode, track, detach, reset };
});

export function canDetachOperation(operation: Operation): boolean {
  return recovery(operation) !== undefined;
}
