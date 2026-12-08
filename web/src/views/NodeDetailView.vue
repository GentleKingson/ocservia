<script setup lang="ts">
import {
  ArrowUpCircle,
  Ban,
  CircleStop,
  LogOut,
  Power,
  Server,
  ShieldOff,
} from "@lucide/vue";
import { computed, onBeforeUnmount, ref, useTemplateRef, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { useI18n } from "vue-i18n";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { NativeSelect } from "../components/ui/native-select";
import CursorNavigation from "../components/common/CursorNavigation.vue";
import DataState from "../components/common/DataState.vue";
import SectionCard from "../components/common/SectionCard.vue";
import StatusBadge from "../components/common/StatusBadge.vue";
import NodeDetailHeader from "../components/nodes/NodeDetailHeader.vue";
import NodeDetailUsersGroupsSection from "../components/nodes/NodeDetailUsersGroupsSection.vue";
import NodeDetailNav from "../components/nodes/NodeDetailNav.vue";
import NodeDetailSkeleton from "../components/nodes/NodeDetailSkeleton.vue";
import NodeObservedDetails from "../components/nodes/NodeObservedDetails.vue";
import NodeSectionState from "../components/nodes/NodeSectionState.vue";
import NodeSessionCount from "../components/nodes/NodeSessionCount.vue";
import NodeTelemetryHistory from "../components/nodes/NodeTelemetryHistory.vue";
import UserPolicyDialog from "../components/nodes/UserPolicyDialog.vue";
import { cachedWorkspaceId } from "@/api/workspace";
import { useNodeDetail } from "@/features/nodes/node-detail";
import type { NodeWorkflowInputs } from "@/features/node-workflow";
import {
  canDetachOperation,
  useNodeOperations,
} from "@/features/operations/node-operation";
import { operationTone } from "../features/operations/state-tone";
import { operationStatusKey } from "../shared/operation-status";
import { bytes, currentSessions, duration } from "../shared/metrics";
import { formatTimestamp, sessionStartLabel } from "../shared/timestamp";
import NodeConfigurationDialog from "@/features/configuration/NodeConfigurationDialog.vue";
import NodeCertificateDialog from "@/features/certificates/NodeCertificateDialog.vue";
import NodeActionDialog from "@/components/nodes/NodeActionDialog.vue";
import NodeUserGroupDialog from "@/components/nodes/NodeUserGroupDialog.vue";

const route = useRoute();
const router = useRouter();
const operations = useNodeOperations();
const workspaceId = cachedWorkspaceId();
const operationSessionRevision = operations.sessionRevision;
const section = computed(() =>
  ["#node-sessions", "#node-users-groups", "#node-management"].includes(
    route.hash,
  )
    ? route.hash
    : "#node-overview",
);
const { t } = useI18n();
const routeNodeId = computed(() => {
  const value = route.params.nodeId;
  return (Array.isArray(value) ? value[0] : value) ?? "";
});
const {
  currentNode,
  selectionError,
  readReady: nodeReadReady,
  sessions,
  bans,
  userGroups,
  requestRefresh,
  setSessionQuery,
  setBanSearch,
} = useNodeDetail(routeNodeId, section);
const readReady = computed(
  () =>
    !!workspaceId && workspaceId === cachedWorkspaceId() && nodeReadReady.value,
);
const title = computed(() => {
  if (currentNode.value) return currentNode.value.name;
  // A list link can supply the loading label, never a cached node or write target.
  const { nodeTitle, titleNodeId, titleWorkspaceId } =
    router.options.history.state;
  if (
    workspaceId &&
    titleWorkspaceId === workspaceId &&
    titleNodeId === routeNodeId.value &&
    typeof nodeTitle === "string"
  )
    return nodeTitle;
  return t("nodeDetail");
});
const {
  items: sessionItems,
  state: sessionsState,
  previous: sessionsPrevious,
  next: sessionsNext,
} = sessions;
const {
  items: banItems,
  state: bansState,
  previous: bansPrevious,
  next: bansNext,
} = bans;
const { state: userGroupReadState, data: userGroupState } = userGroups;
const sessionSearch = ref("");
const sessionSort = ref<"id" | "connected">("id");
const ipBanSearch = ref("");
function submitSessionQuery() {
  setSessionQuery({
    q: sessionSearch.value.trim(),
    sort: sessionSort.value,
  });
}
const detailState = computed(() => {
  if (!routeNodeId.value || selectionError.value === "notFound")
    return "not-found";
  if (currentNode.value) return "ready";
  return selectionError.value === "unavailable" ? "unavailable" : "loading";
});
const detailLoading = computed(() => detailState.value === "loading");

const configuration =
  useTemplateRef<InstanceType<typeof NodeConfigurationDialog>>("configuration");

const certificates =
  useTemplateRef<InstanceType<typeof NodeCertificateDialog>>("certificates");

const userGroup =
  useTemplateRef<InstanceType<typeof NodeUserGroupDialog>>("userGroup");
const nodeAction =
  useTemplateRef<InstanceType<typeof NodeActionDialog>>("nodeAction");
const policyDialog = ref<{ username: string }>();
const dialogContext: Pick<
  NodeWorkflowInputs,
  "currentNode" | "readReady" | "trackOperation"
> = {
  currentNode,
  readReady,
  async trackOperation(context, operation) {
    // The mutation can acknowledge after navigation, but not into a new login.
    if (
      !workspaceId ||
      context.workspaceId !== workspaceId ||
      cachedWorkspaceId() !== workspaceId ||
      operations.sessionRevision !== operationSessionRevision
    )
      return;
    await operations.track(context.nodeId, () => Promise.resolve(operation));
  },
};
const actionContext = { currentNode, readReady, sessionsState, bansState };
const userGroupContext = {
  currentNode,
  userGroupState,
  readReady: computed(
    () => readReady.value && userGroupReadState.value === "ready",
  ),
};
const usersState = computed(
  () => userGroupState.value?.filter((item) => item.kind === "user") ?? [],
);
const groupsState = computed(
  () => userGroupState.value?.filter((item) => item.kind === "group") ?? [],
);
const operation = computed(() => operations.byNode.get(routeNodeId.value));
const currentOperation = computed(() => operation.value?.latest);
const operationBusy = computed(() => operation.value?.tracking ?? false);
watch(currentOperation, (value) => {
  if (value?.state === "succeeded") requestRefresh();
});
function closeNodeDialogs(): void {
  userGroup.value?.close();
  nodeAction.value?.close();
  configuration.value?.close();
  certificates.value?.close();
  policyDialog.value = undefined;
}

watch(
  routeNodeId,
  (nodeId) => {
    operations.setDisplayedNode(nodeId || undefined);
    closeNodeDialogs();
    sessionSearch.value = "";
    sessionSort.value = "id";
    ipBanSearch.value = "";
  },
  { immediate: true, flush: "sync" },
);
onBeforeUnmount(() => {
  operations.setDisplayedNode();
  closeNodeDialogs();
});

const upgradeEligible = computed(
  () =>
    Boolean(currentNode.value?.agent_upgrade_eligible) &&
    Boolean(currentNode.value?.recommended_agent_version),
);

function actionAvailable(action: string): boolean {
  return (
    readReady.value &&
    currentNode.value?.effective_actions?.[action]?.allowed === true
  );
}
function actionExplanation(action: string): string {
  const availability = currentNode.value?.effective_actions?.[action];
  return availability?.allowed
    ? ""
    : t("action_" + (availability?.reason ?? "unknown"));
}
function actionState(action: string) {
  return {
    allowed: actionAvailable(action),
    explanation: actionExplanation(action),
  };
}

function openPolicy(username: string): void {
  if (currentNode.value) policyDialog.value = { username };
}
</script>

<template>
  <main>
    <NodeDetailHeader :title="title" :node-id="routeNodeId" />

    <NodeDetailSkeleton v-if="detailLoading" />
    <div
      v-else-if="detailState === 'not-found'"
      class="bg-card border-border text-muted-foreground grid min-h-56 place-content-center justify-items-center gap-2.5 rounded-xl border p-7 text-center text-sm shadow-xs"
    >
      <Server class="size-6" aria-hidden="true" /><span>{{
        $t("nodeNotFound")
      }}</span>
    </div>
    <DataState
      v-else-if="detailState === 'unavailable'"
      kind="error"
      :message="$t('nodeUnavailable')"
    />

    <template v-else-if="currentNode">
      <NodeDetailNav :active="section" />
      <p
        v-if="
          selectionError === 'unavailable' || currentNode.freshness === 'stale'
        "
        class="m-0 rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900"
        role="status"
      >
        {{
          $t(
            selectionError === "unavailable"
              ? "fleetRefreshFailed"
              : "staleNode",
          )
        }}
      </p>
      <NodeObservedDetails
        v-if="section === '#node-overview'"
        id="node-overview"
        :node="currentNode"
        :stale="selectionError === 'unavailable'"
      >
        <div class="mb-4 grid gap-3">
          <div class="flex flex-wrap gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              :disabled="operationBusy || !actionAvailable('service.reload')"
              :title="actionExplanation('service.reload') || $t('reloadOcserv')"
              @click="nodeAction?.open('reload', '', $t('reloadOcserv'))"
            >
              <Power aria-hidden="true" />{{ $t("reload") }}
            </Button>
            <Button
              v-if="upgradeEligible"
              type="button"
              variant="outline"
              size="sm"
              data-testid="upgrade-agent"
              :disabled="operationBusy || !readReady"
              :title="$t('upgradeAgentTitle')"
              @click="
                nodeAction?.open(
                  'upgradeAgent',
                  currentNode.recommended_agent_version ?? '',
                  $t('upgradeAgentTitle'),
                )
              "
            >
              <ArrowUpCircle aria-hidden="true" />{{ $t("upgradeAgent") }}
            </Button>
          </div>
          <p
            v-if="actionExplanation('service.reload')"
            class="text-muted-foreground m-0 text-xs"
          >
            {{ $t("reload") }}: {{ actionExplanation("service.reload") }}
          </p>
        </div>
      </NodeObservedDetails>
      <div
        v-if="currentOperation"
        class="flex flex-wrap items-center gap-2 text-sm"
        data-testid="operation-status"
        aria-live="polite"
      >
        <span class="text-muted-foreground">{{ $t("latestOperation") }}</span>
        <StatusBadge
          :tone="operationTone(currentOperation)"
          :label="$t(operationStatusKey(currentOperation))"
          data-testid="operation-state"
        />
        <code
          v-if="currentOperation.agent_upgrade_target_version"
          class="text-xs"
          >{{ currentOperation.agent_upgrade_target_version }}</code
        >
        <Button
          v-if="operationBusy && canDetachOperation(currentOperation)"
          type="button"
          variant="ghost"
          size="icon-sm"
          :title="$t('stopTrackingOperation')"
          :aria-label="$t('stopTrackingOperation')"
          @click="operations.detach(routeNodeId)"
        >
          <CircleStop aria-hidden="true" />
        </Button>
      </div>
      <p
        v-if="operation?.error !== undefined"
        class="text-destructive m-0 text-sm break-words"
        role="alert"
      >
        {{ operation.error || $t("operationTrackingFailed") }}
      </p>
      <NodeTelemetryHistory
        v-if="section === '#node-overview'"
        :node-id="currentNode.id"
      />

      <SectionCard
        v-if="section === '#node-sessions'"
        id="node-sessions"
        :title="$t('sessions')"
      >
        <div class="grid gap-2">
          <div class="text-sm">
            <h3 class="m-0 inline font-semibold">{{ $t("sessionCount") }}:</h3>
            {{ " "
            }}<NodeSessionCount
              :node="currentNode"
              :stale="selectionError === 'unavailable'"
            />
          </div>
          <form
            class="flex flex-wrap gap-2"
            @submit.prevent="submitSessionQuery"
          >
            <Input
              v-model="sessionSearch"
              type="search"
              maxlength="64"
              class="w-auto grow"
              :aria-label="$t('searchSessions')"
              :placeholder="$t('searchSessions')"
            />
            <NativeSelect
              v-model="sessionSort"
              :aria-label="$t('sortBy')"
              @update:model-value="submitSessionQuery"
            >
              <option value="id">{{ $t("sessionId") }}</option>
              <option value="connected">{{ $t("sortConnected") }}</option>
            </NativeSelect>
            <Button type="submit" variant="outline">{{
              $t("vpnAuditSearch")
            }}</Button>
          </form>
          <NodeSectionState :state="sessionsState" />
          <ul v-if="sessionItems.length" class="m-0 grid list-none p-0">
            <li
              v-for="session in sessionItems"
              :key="session.id"
              class="border-border flex items-center justify-between gap-2 border-b py-1.5 last:border-b-0"
            >
              <span class="grid min-w-0 text-sm">
                <strong class="break-words">{{ session.username }}</strong>
                <span
                  class="text-muted-foreground flex flex-wrap gap-x-2 text-xs wrap-anywhere"
                >
                  <span>{{ $t("sessionId") }}: {{ session.id }}</span>
                  <span>{{ $t("clientIp") }}: {{ session.client_ip }}</span>
                  <span
                    >{{ $t("vpnAuditVpnIp") }}:
                    {{ session.vpn_ip ?? "—" }}</span
                  >
                </span>
                <span class="text-muted-foreground text-xs"
                  >{{ $t(sessionStartLabel(session.start_estimated)) }}:
                  {{ formatTimestamp(session.connected_at) }}
                  <template v-if="session.start_estimated === false">
                    ·
                    {{
                      $t("durationAtObservation", {
                        duration: duration(
                          (Date.parse(session.observed_at ?? "") -
                            Date.parse(session.connected_at)) /
                            1000,
                        ),
                      })
                    }}</template
                  ></span
                >
                <span class="text-muted-foreground text-xs"
                  >{{ $t("vpnRx") }}:
                  {{
                    bytes(
                      session.bytes_in_missing ? undefined : session.bytes_in,
                    )
                  }}
                  · {{ $t("vpnTx") }}:
                  {{
                    bytes(
                      session.bytes_out_missing ? undefined : session.bytes_out,
                    )
                  }}</span
                >
              </span>
              <span class="flex shrink-0 gap-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  :disabled="
                    operationBusy ||
                    !readReady ||
                    sessionsState !== 'ready' ||
                    !currentSessions(currentNode) ||
                    !currentNode.boot_id
                  "
                  :title="$t('disconnect')"
                  :aria-label="$t('disconnect')"
                  @click="
                    nodeAction?.open('disconnect', session.id, $t('disconnect'))
                  "
                >
                  <LogOut aria-hidden="true" />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  class="text-destructive hover:text-destructive"
                  :disabled="
                    operationBusy ||
                    !readReady ||
                    sessionsState !== 'ready' ||
                    !currentSessions(currentNode) ||
                    !currentNode.boot_id
                  "
                  :title="$t('terminate')"
                  :aria-label="$t('terminate')"
                  @click="
                    nodeAction?.open('terminate', session.id, $t('terminate'))
                  "
                >
                  <ShieldOff aria-hidden="true" />
                </Button>
              </span>
            </li>
          </ul>
          <p
            v-else-if="sessionsState === 'ready'"
            class="text-muted-foreground m-0 text-sm"
          >
            {{
              $t(
                currentNode.freshness === "never"
                  ? "notObserved"
                  : "noSessions",
              )
            }}
          </p>
          <CursorNavigation
            :previous="sessionsPrevious"
            :next="!!sessionsNext"
            :busy="sessionsState === 'loading'"
            @move="sessions.move"
          />
        </div>
        <div class="grid gap-2">
          <h3 class="m-0 text-sm font-semibold">{{ $t("ipBans") }}</h3>
          <form
            class="flex flex-wrap gap-2"
            @submit.prevent="setBanSearch(ipBanSearch.trim())"
          >
            <Input
              v-model="ipBanSearch"
              type="search"
              maxlength="64"
              class="w-auto grow"
              :aria-label="$t('searchIpBans')"
              :placeholder="$t('searchIpBans')"
            />
            <Button type="submit" variant="outline">{{
              $t("vpnAuditSearch")
            }}</Button>
          </form>
          <NodeSectionState :state="bansState" />
          <ul v-if="banItems.length" class="m-0 grid list-none p-0">
            <li
              v-for="ban in banItems"
              :key="ban.ip"
              class="border-border flex items-center justify-between gap-2 border-b py-1.5 last:border-b-0"
            >
              <span class="min-w-0 text-sm break-all"
                ><strong>{{ ban.ip }}</strong> ·
                {{ $t("remainingAtObservation") }}:
                {{ duration(ban.seconds_remaining) }}</span
              >
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                :disabled="operationBusy || !readReady || bansState !== 'ready'"
                :title="$t('removeBan')"
                :aria-label="$t('removeBan')"
                @click="nodeAction?.open('unban', ban.ip, $t('removeBan'))"
              >
                <Ban aria-hidden="true" />
              </Button>
            </li>
          </ul>
          <p
            v-else-if="bansState === 'ready'"
            class="text-muted-foreground m-0 text-sm"
          >
            {{
              $t(currentNode.freshness === "never" ? "notObserved" : "noIpBans")
            }}
          </p>
          <CursorNavigation
            :previous="bansPrevious"
            :next="!!bansNext"
            :busy="bansState === 'loading'"
            @move="bans.move"
          />
        </div>
      </SectionCard>

      <NodeDetailUsersGroupsSection
        v-if="section === '#node-users-groups'"
        :users="usersState"
        :groups="groupsState"
        :busy="operationBusy || !userGroupContext.readReady.value"
        :read-state="userGroupReadState"
        :user-action="actionState('user.manage')"
        :group-action="actionState('group.manage')"
        @desired="(kind, name, version) => userGroup?.open(kind, name, version)"
        @policy="openPolicy"
      />

      <SectionCard
        v-if="section === '#node-management'"
        id="node-management"
        :title="$t('nodeManagement')"
      >
        <div class="grid gap-3 sm:grid-cols-2">
          <div id="node-configuration">
            <Button
              type="button"
              variant="outline"
              size="sm"
              :disabled="
                operationBusy ||
                configuration?.currentConfigRevision === undefined ||
                !actionAvailable('config.plan')
              "
              :title="$t('configPlan')"
              @click="configuration?.open()"
            >
              {{ $t("configPlan") }}
            </Button>
            <p
              v-if="actionExplanation('config.plan')"
              class="text-muted-foreground m-0 text-xs"
            >
              {{ actionExplanation("config.plan") }}
            </p>
          </div>
          <div id="node-certificates">
            <Button
              type="button"
              variant="outline"
              size="sm"
              :disabled="operationBusy || !actionAvailable('certificate.read')"
              :title="
                actionExplanation('certificate.read') ||
                $t('certificateLifecycle')
              "
              @click="certificates?.open()"
            >
              {{ $t("certificateLifecycle") }}
            </Button>
            <p
              v-if="actionExplanation('certificate.issue')"
              class="text-muted-foreground m-0 text-xs"
            >
              {{ actionExplanation("certificate.issue") }}
            </p>
          </div>
        </div>
      </SectionCard>
    </template>

    <NodeActionDialog ref="nodeAction" :context="actionContext" />

    <UserPolicyDialog
      v-if="policyDialog"
      :key="policyDialog.username"
      :node-id="currentNode?.id"
      :username="policyDialog.username"
      @close="policyDialog = undefined"
    />

    <NodeConfigurationDialog
      :key="routeNodeId"
      ref="configuration"
      :context="dialogContext"
      :action-available="actionAvailable"
      :action-explanation="actionExplanation"
    />
    <NodeCertificateDialog
      ref="certificates"
      :context="dialogContext"
      :action-available="actionAvailable"
      :action-explanation="actionExplanation"
    />
    <NodeUserGroupDialog ref="userGroup" :context="userGroupContext" />
  </main>
</template>
