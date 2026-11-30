<script setup lang="ts">
import { RefreshCw } from "@lucide/vue";
import type { AgentRollout, Operation } from "@/api/models";
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  shallowRef,
  watch,
} from "vue";
import { useRoute } from "vue-router";
import { useI18n } from "vue-i18n";

import { listOperations } from "../api/operations";
import { listAgentRollouts } from "../api/agents";
import { operationStatusKey } from "../shared/operation-status";
import { operationTone, rolloutTone } from "../features/operations/state-tone";
import DataState from "../components/common/DataState.vue";
import PageHeader from "../components/common/PageHeader.vue";
import SectionCard from "../components/common/SectionCard.vue";
import StatusBadge from "../components/common/StatusBadge.vue";
import { Button } from "@/components/ui/button";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { createReadRequest } from "../shared/read-request";
import { formatTimestamp } from "../shared/timestamp";

const operations = shallowRef<Operation[]>([]);
const { t } = useI18n();
const rollouts = shallowRef<AgentRollout[]>([]);
const rolloutsUnavailable = ref(false);
const route = useRoute();
const active = computed(() => route.query.scope === "active");
const selectedId = ref<string>();
const selectedOperation = computed(() =>
  operations.value.find((item) => item.id === selectedId.value),
);
const loading = ref(false);
const rolloutLoading = ref(true);
const error = ref("");
const hasMore = ref(false);
const nextCursor = ref<string>();
const operationReads = createReadRequest();
const rolloutReads = createReadRequest();

async function loadOperations(reset = true): Promise<void> {
  const request = operationReads.begin();
  if (reset) {
    nextCursor.value = undefined;
    hasMore.value = false;
  }
  loading.value = true;
  error.value = "";
  try {
    const page = await listOperations(
      reset ? undefined : nextCursor.value,
      request.signal,
      active.value,
    );
    if (!request.current()) return;
    operations.value = reset
      ? page.items
      : [...operations.value, ...page.items];
    hasMore.value = page.page.has_more && Boolean(page.page.next_cursor);
    nextCursor.value = page.page.next_cursor;
  } catch (cause) {
    if (!request.current()) return;
    error.value =
      (cause instanceof Error && cause.message) || t("operationsUnavailable");
  } finally {
    if (request.finish()) {
      loading.value = false;
    }
  }
}

async function loadRollouts(): Promise<void> {
  const request = rolloutReads.begin();
  rolloutLoading.value = true;
  try {
    const page = await listAgentRollouts(10, request.signal);
    if (!request.current()) return;
    rollouts.value = page.rollouts;
    rolloutsUnavailable.value = false;
  } catch {
    if (!request.current()) return;
    rolloutsUnavailable.value = true;
  } finally {
    if (request.finish()) rolloutLoading.value = false;
  }
}

function refresh(): void {
  void loadOperations();
  if (!active.value) void loadRollouts();
}

onMounted(() => {
  refresh();
});
watch(active, () => {
  operations.value = [];
  selectedId.value = undefined;
  refresh();
});
onBeforeUnmount(() => {
  operationReads.cancel();
  rolloutReads.cancel();
});
</script>

<template>
  <main>
    <PageHeader :title="$t('operations')">
      <template #actions>
        <Button
          type="button"
          variant="outline"
          size="icon"
          :disabled="loading"
          :title="$t('refresh')"
          :aria-label="$t('refresh')"
          @click="refresh()"
        >
          <RefreshCw aria-hidden="true" />
        </Button>
      </template>
    </PageHeader>
    <p v-if="error" class="text-destructive m-0 mb-4 text-sm" role="alert">
      {{ error }}
    </p>
    <SectionCard v-if="!active" :title="$t('rollouts')">
      <DataState
        v-if="rolloutsUnavailable"
        kind="error"
        :message="$t('rolloutUnavailable')"
      />
      <DataState
        v-else-if="rolloutLoading"
        kind="loading"
        :message="$t('loading')"
      />
      <Table v-if="rollouts.length" class="min-w-[36rem]">
        <TableHeader>
          <TableRow class="hover:bg-transparent">
            <TableHead class="text-muted-foreground">{{
              $t("targetVersion")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("state")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("reason")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("created")
            }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-for="item in rollouts" :key="item.id">
            <TableCell>
              <RouterLink
                :to="{ name: 'rollout-detail', params: { rolloutId: item.id } }"
                class="text-primary font-mono underline-offset-4 hover:underline"
                >{{ item.target_version }}</RouterLink
              >
            </TableCell>
            <TableCell>
              <StatusBadge
                :tone="rolloutTone(item.state)"
                :label="$t(`rolloutState_${item.state}`)"
              />
            </TableCell>
            <TableCell class="max-w-64 truncate" :title="item.reason">{{
              item.reason
            }}</TableCell>
            <TableCell class="text-muted-foreground">{{
              formatTimestamp(item.created_at)
            }}</TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <p
        v-else-if="!rolloutLoading && !rolloutsUnavailable"
        class="text-muted-foreground m-0 text-sm"
      >
        {{ $t("noRollouts") }}
      </p>
    </SectionCard>
    <DataState
      v-if="loading && operations.length === 0"
      kind="loading"
      :message="$t('loading')"
    />
    <SectionCard
      v-else-if="!error || operations.length"
      :title="$t(active ? 'overviewActiveOperations' : 'recentOperations')"
    >
      <template #actions
        ><RouterLink
          class="text-primary text-sm hover:underline"
          :to="active ? '/operations' : '/operations?scope=active'"
          >{{ active ? "Show all operations" : "Show active only" }}</RouterLink
        ></template
      >
      <p
        v-if="operations.length === 0"
        class="text-muted-foreground m-0 text-sm"
      >
        {{ $t("noOperations") }}
      </p>
      <Table v-else class="min-w-[44rem]">
        <TableHeader>
          <TableRow class="hover:bg-transparent">
            <TableHead class="text-muted-foreground">{{
              $t("operationId")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("state")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("operationNode")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("created")
            }}</TableHead>
            <TableHead class="text-muted-foreground">{{
              $t("updated")
            }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow
            v-for="operation in operations"
            :key="operation.id"
            :data-state="
              selectedOperation?.id === operation.id ? 'selected' : undefined
            "
          >
            <TableCell>
              <Button
                type="button"
                variant="link"
                class="h-auto p-0 font-mono text-xs"
                :aria-pressed="selectedOperation?.id === operation.id"
                @click="selectedId = operation.id"
              >
                {{ operation.id }}
              </Button>
              <small class="text-muted-foreground block"
                >{{ operation.kind?.replaceAll("_", " ") ?? "—"
                }}<template v-if="operation.resource_key">
                  · {{ operation.resource_key }}</template
                ></small
              >
            </TableCell>
            <TableCell>
              <span class="flex flex-wrap items-center gap-2">
                <StatusBadge
                  :tone="operationTone(operation)"
                  :label="$t(operationStatusKey(operation))"
                />
                <code
                  v-if="operation.agent_upgrade_target_version"
                  class="text-xs"
                  >{{ operation.agent_upgrade_target_version }}</code
                >
              </span>
            </TableCell>
            <TableCell>
              <RouterLink
                v-if="operation.node_id"
                :to="{
                  name: 'node-detail',
                  params: { nodeId: operation.node_id },
                }"
                class="text-primary font-mono text-xs underline-offset-4 hover:underline"
                :title="operation.node_id"
                >{{
                  operation.node_name || operation.node_id.slice(0, 8)
                }}</RouterLink
              ><span v-else class="text-muted-foreground">{{
                $t("notAvailable")
              }}</span>
            </TableCell>
            <TableCell class="text-muted-foreground whitespace-normal">{{
              formatTimestamp(operation.created_at)
            }}</TableCell>
            <TableCell class="text-muted-foreground whitespace-normal">{{
              formatTimestamp(operation.updated_at)
            }}</TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <Button
        v-if="hasMore"
        type="button"
        variant="outline"
        class="justify-self-center"
        :disabled="loading"
        @click="loadOperations(false)"
      >
        {{ $t("loadMore") }}
      </Button>
    </SectionCard>
    <SectionCard
      v-if="selectedOperation"
      :title="$t('operationDetails')"
      data-testid="operation-detail"
    >
      <dl
        class="m-0 grid gap-x-6 gap-y-1 text-sm sm:grid-cols-[max-content_1fr] sm:gap-y-3"
      >
        <dt class="text-muted-foreground">
          {{ $t("operationId") }}
        </dt>
        <dd class="m-0 break-all">
          <code>{{ selectedOperation.id }}</code>
        </dd>
        <dt class="text-muted-foreground">{{ $t("state") }}</dt>
        <dd class="m-0">
          <StatusBadge
            :tone="operationTone(selectedOperation)"
            :label="$t(operationStatusKey(selectedOperation))"
          />
        </dd>
        <template v-if="selectedOperation.agent_upgrade_target_version">
          <dt class="text-muted-foreground">
            {{ $t("targetVersion") }}
          </dt>
          <dd class="m-0 break-all">
            <code>{{ selectedOperation.agent_upgrade_target_version }}</code>
          </dd>
        </template>
        <dt class="text-muted-foreground">Command ID</dt>
        <dd class="m-0 break-all">{{ selectedOperation.command_id ?? "—" }}</dd>
        <dt class="text-muted-foreground">Operation / target</dt>
        <dd class="m-0 break-all">
          {{ selectedOperation.kind?.replaceAll("_", " ") ?? "—" }} ·
          {{
            selectedOperation.resource_key ||
            selectedOperation.node_name ||
            selectedOperation.node_id ||
            "—"
          }}
        </dd>
        <dt class="text-muted-foreground">Expires</dt>
        <dd class="m-0">{{ formatTimestamp(selectedOperation.expires_at) }}</dd>
        <template v-if="selectedOperation.from_version"
          ><dt class="text-muted-foreground">Previous version</dt>
          <dd class="m-0">{{ selectedOperation.from_version }}</dd></template
        >
        <template
          v-if="
            selectedOperation.config_apply_failure_code ||
            selectedOperation.failure_code
          "
        >
          <dt class="text-muted-foreground">
            {{ $t("failureCode") }}
          </dt>
          <dd class="text-destructive m-0 break-all">
            <code>{{
              selectedOperation.config_apply_failure_code ||
              selectedOperation.failure_code
            }}</code>
          </dd>
        </template>
        <dt class="text-muted-foreground">
          {{ $t("operationNode") }}
        </dt>
        <dd class="m-0 break-all">
          <RouterLink
            v-if="selectedOperation.node_id"
            :to="{
              name: 'node-detail',
              params: { nodeId: selectedOperation.node_id },
            }"
            class="text-primary font-mono underline-offset-4 hover:underline"
            >{{ selectedOperation.node_id }}</RouterLink
          >
          <span v-else>{{ $t("notAvailable") }}</span>
        </dd>
        <dt class="text-muted-foreground">{{ $t("created") }}</dt>
        <dd class="m-0">
          {{ formatTimestamp(selectedOperation.created_at) }}
        </dd>
        <dt class="text-muted-foreground">{{ $t("updated") }}</dt>
        <dd class="m-0">
          {{ formatTimestamp(selectedOperation.updated_at) }}
        </dd>
      </dl>
    </SectionCard>
  </main>
</template>
