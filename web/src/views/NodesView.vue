<script setup lang="ts">
import { useIntervalFn, useNow } from "@vueuse/core";
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  useTemplateRef,
  watch,
} from "vue";
import { useI18n } from "vue-i18n";
import { useRoute, useRouter } from "vue-router";
import { revokeNode } from "@/api/enrollment";
import { ResponseError } from "@/api/transport";
import OperationDialog from "../components/common/OperationDialog.vue";
import { downloadBlob } from "../shared/download";
import type { NodeObservedState } from "@/api/models";
import type { NodeListQuery } from "@/api/nodes";

import CursorNavigation from "../components/common/CursorNavigation.vue";
import DataState from "../components/common/DataState.vue";
import PageHeader from "../components/common/PageHeader.vue";
import StatusBadge from "../components/common/StatusBadge.vue";
import NodeHeartbeat from "../components/nodes/NodeHeartbeat.vue";
import NodeInstallDialog from "../components/nodes/NodeInstallDialog.vue";
import NodeRolloutDialog from "../components/nodes/NodeRolloutDialog.vue";
import NodeServiceStatus from "../components/nodes/NodeServiceStatus.vue";
import NodeSessionCount from "../components/nodes/NodeSessionCount.vue";
import NodeTableToolbar from "../components/nodes/NodeTableToolbar.vue";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "../components/ui/table";
import {
  activeFilterCount,
  nodeFilterGroupNames,
  readNodeListQuery,
  writeNodeListQuery,
  type NodeListState,
} from "../features/nodes/node-list";
import { agentVersionBadge } from "../shared/agent-version";
import { useFleetStore } from "../shared/fleet";
import { relativeTimestamp } from "../shared/timestamp";
import { pathLatency } from "../shared/metrics";

const fleet = useFleetStore();
const route = useRoute();
const router = useRouter();
const { locale } = useI18n();
const now = useNow({ scheduler: (update) => useIntervalFn(update, 30_000) });

// The URL owns the search, filters and sort, not the display-only columns.
const listState = computed(() => readNodeListQuery(route.query));
function updateListState(state: NodeListState): void {
  void router.replace({ query: writeNodeListQuery(route.query, state) });
}
function clearFilters(): void {
  updateListState({
    ...listState.value,
    search: "",
    filters: readNodeListQuery({}).filters,
  });
}

const listFiltersActive = computed(
  () => activeFilterCount(listState.value) > 0,
);
const query = computed<NodeListQuery>((previous) => {
  const next = {
    q: listState.value.search.trim(),
    sort: listState.value.sort,
    ...Object.fromEntries(
      nodeFilterGroupNames.map((group) => [
        group,
        listState.value.filters[group].join(","),
      ]),
    ),
  };
  return previous && JSON.stringify(previous) === JSON.stringify(next)
    ? previous
    : next;
});
onMounted(() => {
  fleet.start("nodes");
  fleet.setNodesQuery(query.value);
});
watch(query, (value) => {
  fleet.setNodesQuery(value);
});

const visibleNodes = computed(() => fleet.nodes);
const visibleColumns = computed(() => new Set(listState.value.columns));
const showColumn = (column: NodeListState["columns"][number]) =>
  visibleColumns.value.has(column);

const relativeHeartbeats = computed(() => {
  const nowMs = now.value.getTime();
  const activeLocale = locale.value;
  const relative = new Map<string, string | undefined>();
  for (const { last_heartbeat_at: value } of visibleNodes.value) {
    if (value && !relative.has(value))
      relative.set(value, relativeTimestamp(value, nowMs, activeLocale));
  }
  return relative;
});

const trustBadge: Record<string, string> = {
  active: "border-success/40 text-success",
  pending: "border-primary/40 text-primary",
  revoked: "border-destructive/40 text-destructive",
};
const selectionMode = ref(false);

const installDialog = ref(false);
const retirementNode = ref<NodeObservedState>();
const retirementError = ref("");
const retiring = ref(false);
let retirementRequest: AbortController | undefined;

function closeRetirement() {
  retirementRequest?.abort();
  retirementRequest = undefined;
  retirementNode.value = undefined;
  retirementError.value = "";
  retiring.value = false;
}
onBeforeUnmount(closeRetirement);

async function downloadRetirementProof() {
  const node = retirementNode.value;
  if (!node || retiring.value) return;
  const request = new AbortController();
  retirementRequest = request;
  retiring.value = true;
  retirementError.value = "";
  try {
    const result = await revokeNode(
      node.id,
      "Retire node from Nodes console",
      request.signal,
    );
    if (request.signal.aborted) return;
    if (
      result.id !== node.id ||
      result.status !== "revoked" ||
      !/^[0-9a-f]{128}$/.test(result.retirement_proof)
    ) {
      throw new Error("Invalid retirement proof response");
    }
    downloadBlob(
      new Blob([result.retirement_proof + "\n"], { type: "text/plain" }),
      node.id + ".proof",
    );
    closeRetirement();
    void fleet.rebuild();
  } catch (error) {
    if (request.signal.aborted) return;
    retirementError.value =
      error instanceof ResponseError && error.response.status === 503
        ? "retirementPending"
        : "retirementFailed";
  } finally {
    if (retirementRequest === request) retiring.value = false;
  }
}
const selected = ref(new Map<string, NodeObservedState>());
const selectedSet = computed(() => new Set(selected.value.keys()));
const rolloutDialog =
  useTemplateRef<InstanceType<typeof NodeRolloutDialog>>("rolloutDialog");

const selectedNodes = computed(() => [...selected.value.values()]);
// Keep explicit selections across pages; reconcile them when visible again.
// Rollout submission independently checks current server-side eligibility.
watch(visibleNodes, (nodes) => {
  for (const node of nodes) {
    if (!selected.value.has(node.id)) continue;
    if (node.agent_upgrade_eligible) selected.value.set(node.id, node);
    else selected.value.delete(node.id);
  }
});

function toggleSelection(nodeId: string): void {
  if (selected.value.delete(nodeId)) return;
  const node = visibleNodes.value.find((item) => item.id === nodeId);
  if (node?.agent_upgrade_eligible) selected.value.set(nodeId, node);
}

// Selection stays keyed by node ID across filters. The header checkbox only
// covers visible rows so a filter cannot silently widen the rollout scope.
const visibleEligibleIds = computed(() =>
  visibleNodes.value
    .filter((node) => node.agent_upgrade_eligible)
    .map((node) => node.id),
);
const allVisibleEligibleSelected = computed(
  () =>
    visibleEligibleIds.value.length > 0 &&
    visibleEligibleIds.value.every((id) => selectedSet.value.has(id)),
);
function selectVisibleEligible(event: Event): void {
  const checked = (event.target as HTMLInputElement).checked;
  for (const node of visibleNodes.value) {
    if (checked && node.agent_upgrade_eligible)
      selected.value.set(node.id, node);
    else selected.value.delete(node.id);
  }
}
const hiddenSelectedCount = computed(() => {
  const visible = new Set(visibleNodes.value.map((node) => node.id));
  return selectedNodes.value.filter((node) => !visible.has(node.id)).length;
});

async function handleRolloutStarted(rolloutId: string): Promise<void> {
  selected.value.clear();
  await router.push({
    name: "rollout-detail",
    params: { rolloutId },
  });
}
</script>

<template>
  <main class="@container/nodes">
    <PageHeader :title="$t('nodes')">
      <template #actions>
        <Button type="button" @click="installDialog = true">{{
          $t("installNode")
        }}</Button>
      </template>
    </PageHeader>
    <NodeInstallDialog v-if="installDialog" @close="installDialog = false" />

    <OperationDialog
      v-if="retirementNode"
      :title="
        $t(
          retirementNode.trust_status === 'revoked'
            ? 'downloadRetirementProof'
            : 'retireNode',
        )
      "
      :subject="retirementNode.name + ' · ' + retirementNode.id"
      :error="retirementError ? $t(retirementError) : ''"
      @close="closeRetirement"
      @submit="downloadRetirementProof"
    >
      <p class="text-sm">
        {{
          $t(
            retirementNode.trust_status === "revoked"
              ? "retirementCopy"
              : "retirementConfirm",
          )
        }}
      </p>
      <template #footer>
        <Button
          type="submit"
          :variant="
            retirementNode.trust_status === 'revoked'
              ? 'default'
              : 'destructive'
          "
          :disabled="retiring"
        >
          {{
            $t(
              retirementNode.trust_status === "revoked"
                ? "downloadRetirementProof"
                : "retireAndDownload",
            )
          }}
        </Button>
      </template>
    </OperationDialog>

    <div v-if="!fleet.initialized && fleet.unavailable && !fleet.loading">
      <DataState kind="error" :message="$t('fleetLoadFailed')" />
      <Button
        type="button"
        variant="outline"
        class="mt-3"
        @click="fleet.rebuild()"
      >
        {{ $t("retry") }}
      </Button>
    </div>
    <DataState
      v-else-if="!fleet.initialized"
      kind="loading"
      :message="$t('loading')"
    />

    <template v-else>
      <section class="min-w-0">
        <p
          v-if="fleet.unavailable"
          class="text-destructive mb-2 text-sm"
          role="status"
        >
          {{ $t("fleetRefreshFailed") }}
        </p>
        <NodeTableToolbar
          :state="listState"
          :shown="visibleNodes.length"
          @update="updateListState"
        >
          <Button
            v-if="
              selectionMode || visibleEligibleIds.length || selectedNodes.length
            "
            type="button"
            variant="ghost"
            size="xs"
            class="@min-[600px]/nodes:hidden"
            :aria-pressed="selectionMode"
            @click="
              selectionMode = !selectionMode;
              if (!selectionMode) selected.clear();
            "
          >
            {{ $t(selectionMode ? "cancel" : "selectNodes") }}
          </Button>
        </NodeTableToolbar>
        <div
          v-if="selectedNodes.length"
          class="bg-muted/50 mb-2 flex flex-wrap items-center gap-2 rounded-lg px-3 py-2 text-sm"
        >
          <span
            class="text-muted-foreground mr-auto text-xs"
            aria-live="polite"
            >{{
              $t("selectionSummary", {
                selected: selectedNodes.length,
                hidden: hiddenSelectedCount,
              })
            }}</span
          >
          <Button
            type="button"
            variant="ghost"
            size="sm"
            @click="selected.clear()"
          >
            {{ $t("clearSelection") }}
          </Button>
          <Button type="button" size="sm" @click="rolloutDialog?.open()">
            {{ $t("rollingUpgrade") }}
          </Button>
        </div>
        <DataState
          v-if="fleet.loading && !visibleNodes.length"
          kind="loading"
          :message="$t('loading')"
        />
        <div
          v-else-if="visibleNodes.length === 0"
          class="bg-card border-border text-muted-foreground grid min-h-40 place-content-center justify-items-center gap-3 rounded-xl border p-7 text-center text-sm shadow-xs"
        >
          <p>
            {{
              $t(
                fleet.unavailable
                  ? "fleetLoadFailed"
                  : listState.search || listFiltersActive || fleet.nodesPrevious
                    ? "noMatchingNodes"
                    : "noNodes",
              )
            }}
          </p>
          <Button
            v-if="listState.search || listFiltersActive"
            type="button"
            variant="outline"
            @click="clearFilters"
          >
            {{ $t("clearFilters") }}
          </Button>
        </div>
        <div
          v-else
          class="node-list bg-card border-border overflow-hidden rounded-lg border"
          :class="{ selecting: selectionMode }"
        >
          <Table>
            <TableHeader>
              <TableRow class="hover:bg-transparent">
                <TableHead class="node-heading">
                  <div class="flex items-center gap-2">
                    <input
                      type="checkbox"
                      class="accent-primary m-0 size-4 align-middle"
                      :aria-label="$t('selectVisibleNodes')"
                      :checked="allVisibleEligibleSelected"
                      :disabled="visibleEligibleIds.length === 0"
                      @change="selectVisibleEligible"
                    />
                    <span class="hidden @min-[600px]/nodes:inline">{{
                      $t("node")
                    }}</span>
                    <span class="@min-[600px]/nodes:hidden">{{
                      $t("selectVisible")
                    }}</span>
                  </div>
                </TableHead>
                <TableHead>{{ $t("trust") }}</TableHead>
                <TableHead>{{ $t("connection") }}</TableHead>
                <TableHead>{{ $t("ocservService") }}</TableHead>
                <TableHead class="text-right">{{ $t("sessions") }}</TableHead>
                <TableHead>{{ $t("agent") }}</TableHead>
                <TableHead class="wide-cell">{{
                  $t("lastHeartbeat")
                }}</TableHead>
                <TableHead v-if="showColumn('path')">{{
                  $t("path")
                }}</TableHead>
                <TableHead v-if="showColumn('ocserv')">{{
                  $t("ocservVersion")
                }}</TableHead>
                <TableHead v-if="showColumn('platform')">{{
                  $t("archOs")
                }}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              <TableRow
                v-for="node in visibleNodes"
                :key="node.id"
                :data-state="
                  node.agent_upgrade_eligible && selectedSet.has(node.id)
                    ? 'selected'
                    : undefined
                "
              >
                <TableCell class="node-name">
                  <div class="flex items-center gap-2">
                    <span class="selection-box w-4 shrink-0">
                      <input
                        v-if="node.agent_upgrade_eligible"
                        type="checkbox"
                        class="accent-primary m-0 size-4 align-middle"
                        :aria-label="`${$t('rollingUpgrade')}: ${node.name}`"
                        :checked="selectedSet.has(node.id)"
                        @change="toggleSelection(node.id)"
                      />
                    </span>
                    <RouterLink
                      :to="{
                        name: 'node-detail',
                        params: { nodeId: node.id },
                      }"
                      class="text-foreground focus-visible:outline-ring min-w-0 font-medium wrap-anywhere hover:underline focus-visible:rounded-sm focus-visible:outline-2 focus-visible:outline-offset-2"
                      >{{ node.name }}</RouterLink
                    >
                  </div>
                </TableCell>
                <TableCell class="trust-cell" :data-label="$t('trust')">
                  <Badge
                    variant="outline"
                    :class="trustBadge[node.trust_status]"
                    >{{ $t(node.trust_status) }}</Badge
                  >
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    class="block"
                    @click="retirementNode = node"
                  >
                    {{
                      $t(
                        node.trust_status === "revoked"
                          ? "downloadRetirementProof"
                          : "retireNode",
                      )
                    }}
                  </Button>
                </TableCell>
                <TableCell
                  class="connection-cell"
                  :data-label="$t('connection')"
                >
                  <span class="inline-flex items-center gap-1.5">
                    <span
                      class="size-2 rounded-full"
                      :class="
                        node.connection_state === 'online'
                          ? 'bg-success'
                          : 'bg-muted-foreground/50'
                      "
                      aria-hidden="true"
                    ></span>
                    {{ $t(node.connection_state) }}
                  </span>
                  <NodeHeartbeat
                    class="@min-[960px]/nodes:hidden"
                    :node="node"
                    :relative="
                      relativeHeartbeats.get(node.last_heartbeat_at ?? '')
                    "
                  />
                </TableCell>
                <TableCell
                  class="service-cell"
                  :data-label="$t('ocservService')"
                >
                  <NodeServiceStatus :node="node" :stale="fleet.unavailable" />
                </TableCell>
                <TableCell
                  class="sessions-cell text-right"
                  :data-label="$t('sessions')"
                >
                  <NodeSessionCount :node="node" :stale="fleet.unavailable" />
                </TableCell>
                <TableCell class="agent-cell" :data-label="$t('agent')">
                  <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <span v-if="node.agent_version">{{
                      node.agent_version
                    }}</span>
                    <StatusBadge
                      data-testid="agent-version-state"
                      v-bind="agentVersionBadge(node, $t)"
                    />
                  </div>
                </TableCell>
                <TableCell class="wide-cell">
                  <NodeHeartbeat
                    :node="node"
                    :relative="
                      relativeHeartbeats.get(node.last_heartbeat_at ?? '')
                    "
                  />
                </TableCell>
                <TableCell v-if="showColumn('path')" :data-label="$t('path')">
                  {{ $t(node.path?.mode ?? "unknown") }}
                  <span
                    v-if="node.path"
                    class="text-muted-foreground block text-xs"
                    >{{ pathLatency(node.path) }}</span
                  >
                </TableCell>
                <TableCell
                  v-if="showColumn('ocserv')"
                  :data-label="$t('ocservVersion')"
                  >{{ node.ocserv_version ?? $t("notAvailable") }}</TableCell
                >
                <TableCell
                  v-if="showColumn('platform')"
                  :data-label="$t('archOs')"
                >
                  {{ node.architecture || $t("unknown") }}
                  <span class="text-muted-foreground block text-xs">{{
                    node.os_release ?? $t("notAvailable")
                  }}</span>
                </TableCell>
              </TableRow>
            </TableBody>
          </Table>
        </div>
        <CursorNavigation
          class="mt-3"
          :previous="fleet.nodesPrevious"
          :next="!!fleet.nodesNext"
          :busy="fleet.loading"
          @move="fleet.moveNodes"
        />
      </section>
    </template>

    <NodeRolloutDialog
      ref="rolloutDialog"
      :selected-nodes="selectedNodes"
      :on-started="handleRolloutStarted"
    />
  </main>
</template>

<style scoped>
.node-list :deep(td) {
  white-space: normal;
  overflow-wrap: anywhere;
}
.node-name {
  max-width: 20rem;
}
@container nodes (width < 960px) {
  .wide-cell {
    display: none;
  }
}
@container nodes (width < 600px) {
  .node-list :deep(table),
  .node-list :deep(tbody),
  .node-list.selecting :deep(thead) {
    display: block;
  }
  .node-list :deep(thead),
  .node-list :deep(th),
  .node-list:not(.selecting) .selection-box {
    display: none;
  }
  .node-list.selecting .node-heading {
    display: grid;
    align-content: center;
  }
  .node-list :deep(tbody tr) {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    grid-template-areas: "name name" "connection service" "trust sessions" "agent agent";
    align-items: start;
    gap: 0.5rem 1rem;
    padding: 0.75rem;
  }
  .node-list :deep(td) {
    padding: 0;
  }
  .node-list :deep(td[data-label])::before {
    content: attr(data-label);
    display: block;
    color: var(--muted-foreground);
    font-size: 0.75rem;
    line-height: 1.25rem;
  }
  .node-name {
    grid-area: name;
    max-width: none;
  }
  .connection-cell {
    grid-area: connection;
  }
  .service-cell {
    grid-area: service;
  }
  .sessions-cell {
    grid-area: sessions;
    text-align: left;
  }
  .trust-cell {
    grid-area: trust;
  }
  .agent-cell {
    grid-area: agent;
  }
}
</style>
