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
import type { NodeObservedState } from "@/api/models";
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  useTemplateRef,
  watch,
} from "vue";
import { useRoute } from "vue-router";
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
import { useFleetStore } from "../shared/fleet";
import { operationTone } from "../features/operations/state-tone";
import { operationStatusKey } from "../shared/operation-status";
import { bytes, currentSessions, duration } from "../shared/metrics";
import { formatTimestamp, sessionStartLabel } from "../shared/timestamp";
import NodeConfigurationDialog from "@/features/configuration/NodeConfigurationDialog.vue";
import NodeCertificateDialog from "@/features/certificates/NodeCertificateDialog.vue";
import NodeActionDialog from "@/components/nodes/NodeActionDialog.vue";
import NodeUserGroupDialog from "@/components/nodes/NodeUserGroupDialog.vue";

const route = useRoute();
const fleet = useFleetStore();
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
const currentNode = computed<NodeObservedState | undefined>(() =>
  fleet.selected?.id === routeNodeId.value ? fleet.selected : undefined,
);
const sessionSearch = ref("");
const sessionSort = ref<"id" | "connected">("id");
const ipBanSearch = ref("");
function submitSessionQuery() {
  fleet.setSessionQuery({
    q: sessionSearch.value.trim(),
    sort: sessionSort.value,
  });
}
const detailState = computed(() => {
  if (!routeNodeId.value || fleet.selectionError === "notFound")
    return "not-found";
  if (currentNode.value) return "ready";
  return fleet.selectionError === "unavailable" ? "unavailable" : "loading";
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
const readReady = computed(
  () => Boolean(currentNode.value) && !fleet.selecting && !fleet.selectionError,
);
const dialogContext = {
  currentNode,
  readReady,
  trackOperation: (id: string) => fleet.trackOperation(id),
};
const usersState = computed(() =>
  fleet.userGroupState.filter((item) => item.kind === "user"),
);
const groupsState = computed(() =>
  fleet.userGroupState.filter((item) => item.kind === "group"),
);
const currentOperation = computed(() => {
  const operation = fleet.latestOperation;
  return currentNode.value && operation?.node_id === currentNode.value.id
    ? operation
    : undefined;
});
const operationBelongsToNode = computed(
  () => !!currentNode.value && fleet.operationNodeId === currentNode.value.id,
);
const operationBusy = computed(
  () =>
    operationBelongsToNode.value &&
    fleet.operationTracking &&
    (!fleet.latestOperation || !!currentOperation.value),
);
function closeNodeDialogs(): void {
  userGroup.value?.close();
  nodeAction.value?.close();
  configuration.value?.close();
  certificates.value?.close();
  policyDialog.value = undefined;
}

function selectRouteNode(): void {
  closeNodeDialogs();
  sessionSearch.value = "";
  sessionSort.value = "id";
  ipBanSearch.value = "";
  if (routeNodeId.value) void fleet.select(routeNodeId.value);
  else fleet.detachOperation();
}

onMounted(() => {
  fleet.setSection(section.value);
  selectRouteNode();
  fleet.start("detail");
});
onBeforeUnmount(() => {
  closeNodeDialogs();
  fleet.clearSelection();
});
watch(section, (value) => {
  fleet.setSection(value);
});
watch(routeNodeId, selectRouteNode, { flush: "sync" });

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
    <NodeDetailHeader
      :title="
        currentNode?.name ??
        fleet.nodes?.find((node) => node.id === routeNodeId)?.name ??
        $t('nodeDetail')
      "
      :node-id="routeNodeId"
    />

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
          fleet.selectionError === 'unavailable' ||
          currentNode.freshness === 'stale'
        "
        class="m-0 rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-900"
        role="status"
      >
        {{
          $t(
            fleet.selectionError === "unavailable"
              ? "fleetRefreshFailed"
              : "staleNode",
          )
        }}
      </p>
      <NodeObservedDetails
        v-if="section === '#node-overview'"
        id="node-overview"
        :node="currentNode"
        :stale="fleet.selectionError === 'unavailable'"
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
          v-if="
            operationBusy &&
            (currentOperation.state === 'unknown' ||
              currentOperation.state === 'offline_pending')
          "
          type="button"
          variant="ghost"
          size="icon-sm"
          :title="$t('stopTrackingOperation')"
          :aria-label="$t('stopTrackingOperation')"
          @click="fleet.detachOperation"
        >
          <CircleStop aria-hidden="true" />
        </Button>
      </div>
      <p
        v-if="operationBelongsToNode && fleet.operationError !== undefined"
        class="text-destructive m-0 text-sm break-words"
        role="alert"
      >
        {{ fleet.operationError || $t("operationTrackingFailed") }}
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
              :stale="fleet.selectionError === 'unavailable'"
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
          <NodeSectionState :state="fleet.sessionsState" />
          <ul v-if="fleet.sessions.length" class="m-0 grid list-none p-0">
            <li
              v-for="session in fleet.sessions"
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
                    fleet.sessionsState !== 'ready' ||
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
                    fleet.sessionsState !== 'ready' ||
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
            v-else-if="fleet.sessionsState === 'ready'"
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
            :previous="fleet.sessionsPrevious"
            :next="!!fleet.sessionsNext"
            :busy="fleet.sessionsState === 'loading'"
            @move="fleet.moveSessions"
          />
        </div>
        <div class="grid gap-2">
          <h3 class="m-0 text-sm font-semibold">{{ $t("ipBans") }}</h3>
          <form
            class="flex flex-wrap gap-2"
            @submit.prevent="fleet.setBanSearch(ipBanSearch.trim())"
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
          <NodeSectionState :state="fleet.ipBansState" />
          <ul v-if="fleet.ipBans.length" class="m-0 grid list-none p-0">
            <li
              v-for="ban in fleet.ipBans"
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
                :disabled="
                  operationBusy || !readReady || fleet.ipBansState !== 'ready'
                "
                :title="$t('removeBan')"
                :aria-label="$t('removeBan')"
                @click="nodeAction?.open('unban', ban.ip, $t('removeBan'))"
              >
                <Ban aria-hidden="true" />
              </Button>
            </li>
          </ul>
          <p
            v-else-if="fleet.ipBansState === 'ready'"
            class="text-muted-foreground m-0 text-sm"
          >
            {{
              $t(currentNode.freshness === "never" ? "notObserved" : "noIpBans")
            }}
          </p>
          <CursorNavigation
            :previous="fleet.bansPrevious"
            :next="!!fleet.bansNext"
            :busy="fleet.ipBansState === 'loading'"
            @move="fleet.moveBans"
          />
        </div>
      </SectionCard>

      <NodeDetailUsersGroupsSection
        v-if="section === '#node-users-groups'"
        :users="usersState"
        :groups="groupsState"
        :busy="
          operationBusy || !readReady || fleet.userGroupReadState !== 'ready'
        "
        :read-state="fleet.userGroupReadState"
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

    <NodeActionDialog ref="nodeAction" :node-name="currentNode?.name" />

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
    <NodeUserGroupDialog ref="userGroup" :context="dialogContext" />
  </main>
</template>
