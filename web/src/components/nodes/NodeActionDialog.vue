<script setup lang="ts">
import { computed, ref, type Ref } from "vue";
import { upgradeNodeAgent } from "@/api/agents";
import type { NodeObservedState } from "@/api/models";
import { reloadService, removeIpBan, sessionAction } from "@/api/operations";
import { cachedWorkspaceId } from "@/api/workspace";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import FormField from "@/components/common/FormField.vue";
import OperationDialog from "@/components/common/OperationDialog.vue";
import type { DetailReadState } from "@/features/nodes/node-detail";
import { useNodeOperations } from "@/features/operations/node-operation";

const props = defineProps<{
  context: {
    currentNode: Readonly<Ref<NodeObservedState | undefined>>;
    readReady: Readonly<Ref<boolean>>;
    sessionsState: Readonly<Ref<DetailReadState>>;
    bansState: Readonly<Ref<DetailReadState>>;
  };
}>();
const { currentNode, readReady, sessionsState, bansState } = props.context;
const operations = useNodeOperations();
type ActionKind =
  "disconnect" | "terminate" | "unban" | "reload" | "upgradeAgent";
const pendingAction = ref<{
  kind: ActionKind;
  target: string;
  label: string;
  nodeId: string;
  workspaceId: string;
  bootId: string | undefined;
}>();
const actionReady = computed(() => {
  const action = pendingAction.value;
  const node = currentNode.value;
  if (
    !action ||
    !node ||
    !readReady.value ||
    node.id !== action.nodeId ||
    cachedWorkspaceId() !== action.workspaceId ||
    operations.byNode.get(node.id)?.tracking
  )
    return false;
  switch (action.kind) {
    case "disconnect":
    case "terminate":
      return (
        sessionsState.value === "ready" &&
        !!action.bootId &&
        action.bootId === node.boot_id
      );
    case "unban":
      return bansState.value === "ready";
    case "reload":
    case "upgradeAgent":
      return true;
  }
});
const reason = ref("");
function openAction(kind: ActionKind, target: string, label: string): void {
  const node = currentNode.value;
  const workspaceId = cachedWorkspaceId();
  if (!node || !workspaceId) return;
  reason.value = "";
  pendingAction.value = {
    kind,
    target,
    label,
    nodeId: node.id,
    workspaceId,
    bootId: node.boot_id,
  };
}

async function submitAction(): Promise<void> {
  const action = pendingAction.value;
  const node = currentNode.value;
  const explanation = reason.value.trim();
  if (!action || !node || !explanation || !actionReady.value) return;
  pendingAction.value = undefined;
  await operations.track(node.id, (signal) => {
    switch (action.kind) {
      case "disconnect":
      case "terminate":
        return sessionAction(
          action.kind,
          node,
          action.target,
          explanation,
          signal,
        );
      case "unban":
        return removeIpBan(node, action.target, explanation, signal);
      case "upgradeAgent":
        return upgradeNodeAgent(node, action.target, explanation, signal);
      case "reload":
        return reloadService(node, explanation, signal);
    }
  });
}

function close() {
  pendingAction.value = undefined;
}
defineExpose({ open: openAction, close });
</script>
<template>
  <OperationDialog
    v-if="pendingAction"
    :title="pendingAction.label"
    :subject="pendingAction.target || currentNode?.name"
    @close="close"
    @submit="submitAction"
  >
    <FormField
      v-if="pendingAction.kind === 'upgradeAgent'"
      id="upgrade-target"
      :label="$t('targetVersion')"
      :help="$t('upgradeTargetReadOnly')"
    >
      <output id="upgrade-target" class="font-mono text-sm">{{
        pendingAction.target
      }}</output>
    </FormField>
    <FormField id="operation-reason" :label="$t('reason')">
      <Textarea
        id="operation-reason"
        v-model="reason"
        maxlength="512"
        required
      />
    </FormField>
    <template #footer>
      <Button
        type="submit"
        :variant="
          pendingAction.kind === 'terminate' ? 'destructive' : 'default'
        "
        :disabled="!reason.trim() || !actionReady"
      >
        {{ $t("confirm") }}
      </Button>
    </template>
  </OperationDialog>
</template>
