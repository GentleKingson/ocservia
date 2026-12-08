import type { NodeObservedState } from "./models";
import { client, fencedHeaders, newIdempotencyKey, read } from "./transport";

export function upgradeNodeAgent(
  node: NodeObservedState,
  targetVersion: string,
  reason: string,
  signal?: AbortSignal,
) {
  return read(
    client.POST("/nodes/{node_id}/agent-upgrade", {
      params: {
        path: { node_id: node.id },
        header: fencedHeaders(node.version),
      },
      body: { target_version: targetVersion, reason },
      signal: signal ?? null,
    }),
  );
}

export function createAgentRollout(
  targetVersion: string,
  nodeIds: string[],
  batchSize: number,
  reason: string,
  signal?: AbortSignal,
) {
  return read(
    client.POST("/agent-rollouts", {
      params: {
        header: {
          "Idempotency-Key": newIdempotencyKey(),
        },
      },
      body: {
        target_version: targetVersion,
        node_ids: nodeIds,
        batch_size: batchSize,
        reason,
      },
      signal: signal ?? null,
    }),
  );
}

export function listAgentRollouts(limit?: number, signal?: AbortSignal) {
  return read(
    client.GET("/agent-rollouts", {
      params: {
        ...(limit === undefined ? {} : { query: { limit } }),
      },
      signal: signal ?? null,
    }),
  );
}

export function getAgentRollout(rolloutId: string, signal?: AbortSignal) {
  return read(
    client.GET("/agent-rollouts/{rollout_id}", {
      params: {
        path: { rollout_id: rolloutId },
      },
      signal: signal ?? null,
    }),
  );
}

export function resumeAgentRollout(rolloutId: string, signal?: AbortSignal) {
  return read(
    client.POST("/agent-rollouts/{rollout_id}/resume", {
      params: {
        path: { rollout_id: rolloutId },
        header: {
          "Idempotency-Key": newIdempotencyKey(),
        },
      },
      signal: signal ?? null,
    }),
  );
}
