import type { NodeObservedState } from "@/api/models";
import type { StateTone } from "@/features/operations/state-tone";

function versionLabel(node: NodeObservedState): string {
  if (!node.agent_version) return "versionNotObserved";
  if (!node.recommended_agent_version) return "recommendationNotConfigured";
  if (!node.agent_version_state || node.agent_version_state === "unknown")
    return "versionNotComparable";
  return node.agent_version_state;
}

const tones: Record<string, StateTone> = {
  current: "success",
  upgrade_available: "warning",
  unsupported: "danger",
};

export function agentVersionBadge(
  node: NodeObservedState,
  t: (key: string) => string,
) {
  const key = versionLabel(node);
  return { label: t(key), tone: tones[key] ?? "neutral" };
}
