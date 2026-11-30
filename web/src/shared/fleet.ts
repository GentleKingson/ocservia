import { ResponseError } from "@/api/transport";
import type {
  NodeObservedState,
  Operation,
  OperationSummary,
  Schemas,
  UserGroupResourceState,
} from "@/api/models";
import { defineStore } from "pinia";
import { computed, onScopeDispose, ref, shallowRef } from "vue";

import {
  disconnectSession,
  getOperation,
  operationSummary,
  reloadService,
  removeIpBan,
  terminateSession,
} from "../api/operations";
import {
  getFleetSummary,
  getNode,
  listNodeIpBans,
  listNodes,
  listNodeSessions,
  listNodeUserGroupState,
  type NodeListQuery,
  type SessionListQuery,
} from "../api/nodes";
import {
  eventStreamPath,
  listEvents,
  platformEventsEvent,
} from "../api/events";
import { probeAuthentication } from "../api/platform";
import { upgradeNodeAgent } from "../api/agents";
import {
  createUser,
  disableUser,
  enableUser,
  rotateUserPassword,
  applyGroup,
} from "../api/users";

import { createReadRequest } from "./read-request";
import { abortableDelay } from "./abortable-delay";
import { createForegroundRefresh, isPageActive } from "./foreground-refresh";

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
const upgradeTerminalStates = new Set([...terminalStates, "unknown"]);
const recoveryPollDelays = [1_500, 3_000, 5_000] as const;
const fleetEventRefreshDelay = 5_000;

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

export type DetailReadState = "loading" | "ready" | "unavailable" | "stale";

function createDetailSection<T>(empty: T, onSettled: () => void) {
  const data = shallowRef<T>(empty);
  const state = ref<DetailReadState>("loading");
  const reads = createReadRequest();

  async function load(
    read: (signal: AbortSignal) => Promise<T>,
  ): Promise<void> {
    if (reads.pending) return;
    const request = reads.begin();
    try {
      const result = await read(request.signal);
      if (!request.current()) return;
      data.value = result;
      state.value = "ready";
    } catch {
      if (!request.current()) return;
      state.value =
        state.value === "ready" || state.value === "stale"
          ? "stale"
          : "unavailable";
    } finally {
      if (request.finish()) onSettled();
    }
  }

  function reset(): void {
    reads.cancel();
    data.value = empty;
    state.value = "loading";
  }

  return { data, state, load, reset, cancel: reads.cancel };
}

function cursorNavigation() {
  const stack = ref<string[]>([]);
  return {
    cursor: () => stack.value.at(-1),
    previous: computed(() => stack.value.length > 0),
    reset: () => {
      stack.value = [];
    },
    move: (direction: -1 | 1, next?: string) => {
      if (direction === -1) return stack.value.pop() !== undefined;
      if (!next || next === stack.value.at(-1)) return false;
      stack.value.push(next);
      return true;
    },
  };
}

export const useFleetStore = defineStore("fleet", () => {
  const nodes = shallowRef<NodeObservedState[]>([]);
  const nodesNext = ref<string>();
  const nodesNav = cursorNavigation();
  let nodesQuery: NodeListQuery = {};
  const stats = shallowRef<Schemas["FleetSummary"]>();
  const operations = shallowRef<OperationSummary>();
  const operationsAt = ref<Date>();
  const operationsUnavailable = ref(false);
  const selected = shallowRef<NodeObservedState>();
  function rescheduleDetail(): void {
    foregroundRefresh.reschedule();
  }
  const sessionSection = createDetailSection<
    Schemas["NodeSessionPage"] | undefined
  >(undefined, rescheduleDetail);
  const ipBanSection = createDetailSection<
    Schemas["NodeIpBanPage"] | undefined
  >(undefined, rescheduleDetail);
  const sessionsNav = cursorNavigation();
  const bansNav = cursorNavigation();
  let sessionQuery: SessionListQuery = {};
  let banSearch = "";
  const userGroupSection = createDetailSection<UserGroupResourceState[]>(
    [],
    rescheduleDetail,
  );
  const detailSections = [sessionSection, ipBanSection, userGroupSection];
  const latestOperation = ref<Operation>();
  const operationNodeId = ref<string>();
  const operationTracking = ref(false);
  const operationError = ref<string>();
  const loading = ref(false);
  const initialized = ref(false);
  const selecting = ref(false);
  const selectionError = ref<"" | "notFound" | "unavailable">("");
  const unavailable = ref(false);
  const snapshotAt = ref<Date>();
  let source: EventSource | undefined;
  // Platform event the node snapshot already covers. The stream resumes after
  // it; without a cursor the server replays the whole workspace history and
  // every replayed page triggers another rebuild.
  let eventCursor: string | undefined;
  const streamConnected = ref(false);
  let selectionTarget: string | undefined;
  let mode: "nodes" | "overview" | "detail" | undefined;
  let activeSection = "";
  let connectSequence = 0;
  let connecting = false;
  const rebuildReads = createReadRequest();
  const selectReads = createReadRequest();
  let operationController: AbortController | undefined;

  async function rebuild(): Promise<void> {
    if (!isPageActive()) return;
    const request = rebuildReads.begin();
    loading.value = true;
    try {
      if (mode === "overview") {
        // An operations error must not discard a successful fleet read, or vice versa.
        const [fleetRead, operationsRead] = await Promise.allSettled([
          getFleetSummary(request.signal),
          operationSummary(request.signal),
        ]);
        if (!request.current()) return;
        operationsUnavailable.value = operationsRead.status === "rejected";
        if (operationsRead.status === "fulfilled") {
          operations.value = operationsRead.value;
          operationsAt.value = new Date();
        }
        if (fleetRead.status === "rejected") throw fleetRead.reason;
        stats.value = fleetRead.value;
      } else {
        const cursor = nodesNav.cursor();
        const page = await listNodes(
          { page_size: 50, ...nodesQuery, ...(cursor ? { cursor } : {}) },
          request.signal,
        );
        if (!request.current()) return;
        nodes.value = page.items;
        nodesNext.value = page.page.next_cursor;
      }
      snapshotAt.value = new Date();
      initialized.value = true;
      unavailable.value = false;
    } catch {
      if (!request.current()) return;
      unavailable.value = true;
    } finally {
      if (request.finish()) {
        loading.value = false;
      }
    }
  }

  function readNodePage(delay = 0): void {
    rebuildReads.cancel();
    nodes.value = [];
    nodesNext.value = undefined;
    loading.value = true;
    foregroundRefresh.request(delay);
  }

  async function select(nodeId: string): Promise<void> {
    if (selectionTarget !== nodeId) {
      clearOperation();
      selected.value = undefined;
      for (const section of detailSections) section.reset();
      sessionsNav.reset();
      bansNav.reset();
      sessionQuery = {};
      banSearch = "";
    }
    selectionTarget = nodeId;
    const request = selectReads.begin();
    selecting.value = true;
    selectionError.value = "";
    try {
      const node = await getNode(nodeId, request.signal);
      if (!request.current()) return;
      selected.value = node;
    } catch (error) {
      if (!request.current()) return;
      if (error instanceof ResponseError && error.response.status === 404) {
        selected.value = undefined;
        for (const section of detailSections) section.reset();
        selectionError.value = "notFound";
      } else {
        selectionError.value = "unavailable";
      }
      return;
    } finally {
      if (request.finish()) {
        selecting.value = false;
        foregroundRefresh.reschedule();
      }
    }

    loadActiveSection(nodeId);
  }

  function loadActiveSection(nodeId: string): void {
    if (activeSection === "#node-sessions") {
      loadSessionPage(nodeId);
      loadBanPage(nodeId);
    } else if (activeSection === "#node-users-groups")
      void userGroupSection.load(
        async (signal) => (await listNodeUserGroupState(nodeId, signal)).items,
      );
  }

  function loadSessionPage(nodeId: string): void {
    const cursor = sessionsNav.cursor();
    void sessionSection.load((signal) =>
      listNodeSessions(
        nodeId,
        { page_size: 50, ...sessionQuery, ...(cursor ? { cursor } : {}) },
        signal,
      ),
    );
  }

  function loadBanPage(nodeId: string): void {
    const cursor = bansNav.cursor();
    void ipBanSection.load((signal) =>
      listNodeIpBans(
        nodeId,
        { page_size: 50, q: banSearch, ...(cursor ? { cursor } : {}) },
        signal,
      ),
    );
  }

  async function runOperation(
    create: (
      node: NodeObservedState,
      signal: AbortSignal,
    ) => Promise<Operation>,
    terminal: Set<string> = terminalStates,
  ): Promise<void> {
    const node = selected.value;
    if (!node || node.id !== selectionTarget || operationTracking.value) return;
    const nodeId = node.id;
    const controller = new AbortController();
    operationController = controller;
    latestOperation.value = undefined;
    operationNodeId.value = nodeId;
    operationTracking.value = true;
    const selectSequenceAtStart = selectReads.revision;
    const isLatestOperation = () => operationController === controller;
    function observeOperation(operation: Operation): void {
      if (operation.node_id !== nodeId)
        throw new Error("Operation does not belong to the selected node");
      latestOperation.value = operation;
    }
    operationError.value = undefined;
    try {
      let currentOperation = await create(node, controller.signal);
      if (!isLatestOperation()) return;
      observeOperation(currentOperation);
      let recoveryAttempt = 0;
      while (!terminal.has(currentOperation.state)) {
        await abortableDelay(
          pollDelay(currentOperation.state, recoveryAttempt),
          controller.signal,
          "Operation polling aborted",
        );
        if (currentOperation.state === "offline_pending")
          await waitForVisiblePage(controller.signal);
        if (!isLatestOperation()) return;
        const nextOperation = await getOperation(
          currentOperation.id,
          controller.signal,
        );
        if (!isLatestOperation()) return;
        observeOperation(nextOperation);
        recoveryAttempt =
          nextOperation.state === currentOperation.state
            ? recoveryAttempt + 1
            : 0;
        currentOperation = nextOperation;
      }
      if (
        isLatestOperation() &&
        currentOperation.state === "succeeded" &&
        selectReads.revision === selectSequenceAtStart &&
        selected.value?.id === nodeId
      ) {
        await select(nodeId);
      }
    } catch (error) {
      if (!isLatestOperation() || controller.signal.aborted) return;
      operationError.value = error instanceof Error ? error.message : "";
    } finally {
      if (operationController === controller) {
        operationController = undefined;
        operationTracking.value = false;
      }
    }
  }

  async function runSectionOperation(
    section: { state: { value: DetailReadState } },
    create: Parameters<typeof runOperation>[0],
  ): Promise<void> {
    if (section.state.value === "ready" && !selectionError.value)
      await runOperation(create);
  }

  function detachOperation(): void {
    operationController?.abort();
    operationController = undefined;
    operationTracking.value = false;
  }

  function clearOperation(): void {
    detachOperation();
    latestOperation.value = undefined;
    operationNodeId.value = undefined;
    operationError.value = undefined;
  }

  function pauseRefresh(): void {
    connectSequence += 1;
    connecting = false;
    source?.close();
    source = undefined;
    streamConnected.value = false;
    // Suspend snapshot reads only; accepted operations keep their own tracking.
    rebuildReads.cancel();
    selectReads.cancel();
    for (const section of detailSections) section.cancel();
    // Cancellation fences old finalizers; the read owner settles its UI state.
    loading.value = false;
    selecting.value = false;
  }

  const foregroundRefresh = createForegroundRefresh(
    async () => {
      if (!source) void connect();
      if (mode === "detail") {
        if (selectionTarget && !selectReads.pending)
          await select(selectionTarget);
      } else if (mode && !rebuildReads.pending) {
        await rebuild();
      }
    },
    () =>
      streamConnected.value &&
      (mode === "detail"
        ? selectionError.value !== "unavailable" &&
          detailSections.every(
            ({ state }) =>
              state.value !== "stale" && state.value !== "unavailable",
          )
        : !unavailable.value &&
          (mode !== "overview" || !operationsUnavailable.value))
        ? 60_000
        : 15_000,
    pauseRefresh,
  );

  // Polling belongs to the view. The Controller owns accepted mutations.
  function clearSelection(): void {
    clearOperation();
    selectReads.cancel();
    selectionTarget = undefined;
    selected.value = undefined;
    for (const section of detailSections) section.reset();
    selecting.value = false;
    selectionError.value = "";
    activeSection = "";
  }

  function stop(): void {
    foregroundRefresh.stop();
    mode = undefined;
    clearSelection();
  }

  async function connect(): Promise<void> {
    foregroundRefresh.start(false);
    if (!isPageActive() || connecting || source) return;
    connecting = true;
    const sequence = ++connectSequence;
    try {
      // Do not replay all retained events on the first visit.
      if (!eventCursor) {
        const page = await listEvents(undefined, undefined, "desc", 1).catch(
          () => undefined,
        );
        if (sequence !== connectSequence || !isPageActive()) return;
        eventCursor = page?.items[0]?.id;
      }
      const path = await eventStreamPath(eventCursor);
      if (sequence !== connectSequence || !isPageActive()) return;
      const stream = new EventSource(path);
      source = stream;
      stream.onopen = () => {
        if (sequence !== connectSequence || source !== stream) return;
        streamConnected.value = true;
        // Cover updates between the initial read and the stream positioning.
        foregroundRefresh.request(fleetEventRefreshDelay);
      };
      stream.addEventListener("platform", (message) => {
        if (sequence !== connectSequence || source !== stream) {
          stream.close();
          return;
        }
        if (!(message instanceof MessageEvent)) return;
        if (message.lastEventId) eventCursor = message.lastEventId;
        let event: unknown;
        try {
          event = JSON.parse(
            typeof message.data === "string" ? message.data : "",
          );
        } catch {
          return;
        }
        if (
          typeof event !== "object" ||
          event === null ||
          !("type" in event) ||
          !("node_id" in event) ||
          typeof event.node_id !== "string"
        )
          return;
        const connectionChanged =
          event.type === "connected" ||
          event.type === "disconnected" ||
          event.type === "path_changed";
        const commandFinished =
          event.type === "command_result" || event.type === "simulation_result";
        const selectedEvent = event.node_id === selectionTarget;
        if (
          mode === "detail"
            ? selectedEvent &&
              (connectionChanged ||
                commandFinished ||
                event.type === "telemetry")
            : connectionChanged || (mode === "overview" && commandFinished)
        )
          foregroundRefresh.request(fleetEventRefreshDelay);
        if (commandFinished && typeof window !== "undefined")
          window.dispatchEvent(new Event(platformEventsEvent));
      });
      stream.onerror = () => {
        if (sequence !== connectSequence || source !== stream) {
          stream.close();
          return;
        }
        // Reposition after a terminal error, such as an expired cursor.
        // A REST refresh on reconnect covers the gap.
        if (stream.readyState === EventSource.CLOSED) eventCursor = undefined;
        stream.close();
        source = undefined;
        streamConnected.value = false;
        foregroundRefresh.reschedule();
        void probeAuthentication().catch(() => undefined);
      };
    } catch {
      // Snapshot polling continues if the stream cannot be opened.
    } finally {
      if (sequence === connectSequence) connecting = false;
    }
  }

  function disconnect(): void {
    stop();
    eventCursor = undefined;
    initialized.value = false;
    unavailable.value = false;
    nodes.value = [];
    stats.value = undefined;
    operations.value = undefined;
    operationsAt.value = undefined;
    operationsUnavailable.value = false;
    snapshotAt.value = undefined;
  }
  onScopeDispose(disconnect);
  return {
    nodes,
    selected,
    sessions: computed(() => sessionSection.data.value?.items ?? []),
    sessionsState: sessionSection.state,
    sessionsPrevious: sessionsNav.previous,
    sessionsNext: computed(() => sessionSection.data.value?.page.next_cursor),
    setSessionQuery: (query: SessionListQuery) => {
      sessionQuery = query;
      sessionsNav.reset();
      sessionSection.reset();
      if (selectionTarget) loadSessionPage(selectionTarget);
    },
    moveSessions: (direction: -1 | 1) => {
      if (
        selectionTarget &&
        sessionsNav.move(direction, sessionSection.data.value?.page.next_cursor)
      ) {
        sessionSection.reset();
        loadSessionPage(selectionTarget);
      }
    },
    ipBans: computed(() => ipBanSection.data.value?.items ?? []),
    ipBansState: ipBanSection.state,
    bansPrevious: bansNav.previous,
    bansNext: computed(() => ipBanSection.data.value?.page.next_cursor),
    setBanSearch: (query: string) => {
      banSearch = query;
      bansNav.reset();
      ipBanSection.reset();
      if (selectionTarget) loadBanPage(selectionTarget);
    },
    moveBans: (direction: -1 | 1) => {
      if (
        selectionTarget &&
        bansNav.move(direction, ipBanSection.data.value?.page.next_cursor)
      ) {
        ipBanSection.reset();
        loadBanPage(selectionTarget);
      }
    },
    userGroupState: userGroupSection.data,
    userGroupReadState: userGroupSection.state,
    latestOperation,
    operationNodeId,
    operationTracking,
    operationError,
    loading,
    initialized,
    selecting,
    selectionError,
    unavailable,
    snapshotAt,
    stats,
    operations,
    operationsAt,
    operationsUnavailable,
    rebuild,
    nodesPrevious: nodesNav.previous,
    nodesNext,
    setNodesQuery: (query: NodeListQuery) => {
      nodesQuery = query;
      nodesNav.reset();
      readNodePage(200);
    },
    moveNodes: (direction: -1 | 1) => {
      if (nodesNav.move(direction, nodesNext.value)) readNodePage();
    },
    start: (view: "nodes" | "overview" | "detail") => {
      if (mode !== view) {
        rebuildReads.cancel();
        loading.value = false;
        initialized.value = false;
        unavailable.value = false;
        snapshotAt.value = undefined;
      }
      mode = view;
      foregroundRefresh.start(false);
      if (mode !== "detail") foregroundRefresh.request();
      else if (!source) void connect();
    },
    setSection: (hash: string) => {
      if (activeSection !== hash)
        for (const section of detailSections) section.cancel();
      activeSection = hash;
      if (selected.value && !selecting.value && !selectionError.value)
        loadActiveSection(selected.value.id);
    },
    clearSelection,
    stop,
    streamConnected,
    select,
    connect,
    disconnect,
    disconnectSession: (sessionId: string, reason: string) =>
      runSectionOperation(sessionSection, (node, signal) =>
        disconnectSession(node, sessionId, reason, signal),
      ),
    terminateSession: (sessionId: string, reason: string) =>
      runSectionOperation(sessionSection, (node, signal) =>
        terminateSession(node, sessionId, reason, signal),
      ),
    removeIpBan: (ip: string, reason: string) =>
      runSectionOperation(ipBanSection, (node, signal) =>
        removeIpBan(node, ip, reason, signal),
      ),
    reloadService: (reason: string) =>
      runOperation((node, signal) => reloadService(node, reason, signal)),
    upgradeAgent: (targetVersion: string, reason: string) =>
      runOperation(
        (node, signal) => upgradeNodeAgent(node, targetVersion, reason, signal),
        upgradeTerminalStates,
      ),
    createUser: (
      name: string,
      version: number,
      sealedPassword: string,
      secretKeyId: string,
      reason: string,
    ) =>
      runSectionOperation(userGroupSection, (node, signal) =>
        createUser(
          node.id,
          name,
          version,
          sealedPassword,
          secretKeyId,
          reason,
          signal,
        ),
      ),
    disableUser: (username: string, version: number, reason: string) =>
      runSectionOperation(userGroupSection, (node, signal) =>
        disableUser(node.id, username, version, reason, signal),
      ),
    enableUser: (username: string, version: number, reason: string) =>
      runSectionOperation(userGroupSection, (node, signal) =>
        enableUser(node.id, username, version, reason, signal),
      ),
    rotateUserPassword: (
      username: string,
      version: number,
      sealedPassword: string,
      secretKeyId: string,
      reason: string,
    ) =>
      runSectionOperation(userGroupSection, (node, signal) =>
        rotateUserPassword(
          node.id,
          username,
          version,
          sealedPassword,
          secretKeyId,
          reason,
          signal,
        ),
      ),
    applyGroup: (
      groupName: string,
      version: number,
      members: string[],
      reason: string,
    ) =>
      runSectionOperation(userGroupSection, (node, signal) =>
        applyGroup(node.id, groupName, version, members, reason, signal),
      ),
    trackOperation: (operationId: string) =>
      runOperation((_node, signal) => getOperation(operationId, signal)),
    detachOperation,
  };
});
