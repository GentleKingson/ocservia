import type { Schemas } from "./models";
import type { operations } from "./generated/schema";
import { client, read } from "./transport";
import { getWorkspaceId } from "./workspace";

export type NodeListQuery = NonNullable<
  operations["listNodes"]["parameters"]["query"]
>;
export type SessionListQuery = NonNullable<
  operations["listNodeSessions"]["parameters"]["query"]
>;
export type BanListQuery = NonNullable<
  operations["listNodeIpBans"]["parameters"]["query"]
>;

export async function listNodes(query: NodeListQuery, signal?: AbortSignal) {
  return read(
    client.GET("/nodes", {
      params: {
        header: { "X-Workspace-ID": await getWorkspaceId() },
        query,
      },
      signal: signal ?? null,
    }),
  );
}

export async function getFleetSummary(signal: AbortSignal) {
  return read(
    client.GET("/nodes/summary", {
      params: { header: { "X-Workspace-ID": await getWorkspaceId() } },
      signal,
    }),
  );
}

export function getNode(nodeId: string, signal?: AbortSignal) {
  return read(
    client.GET("/nodes/{node_id}", {
      params: { path: { node_id: nodeId } },
      signal: signal ?? null,
    }),
  );
}

export function listNodeSessions(
  nodeId: string,
  query: SessionListQuery,
  signal?: AbortSignal,
) {
  return read(
    client.GET("/nodes/{node_id}/sessions", {
      params: {
        path: { node_id: nodeId },
        query,
      },
      signal: signal ?? null,
    }),
  );
}

export function listNodeIpBans(
  nodeId: string,
  query: BanListQuery,
  signal?: AbortSignal,
) {
  return read(
    client.GET("/nodes/{node_id}/ip-bans", {
      params: { path: { node_id: nodeId }, query },
      signal: signal ?? null,
    }),
  );
}

export function listNodeUserGroupState(nodeId: string, signal?: AbortSignal) {
  return read(
    client.GET("/nodes/{node_id}/user-group-state", {
      params: { path: { node_id: nodeId } },
      signal: signal ?? null,
    }),
  );
}

export function listNodeTelemetry(
  nodeId: string,
  metric: Schemas["TelemetryMetric"],
  resolution: Schemas["TelemetryPointPage"]["resolution"],
  since: string,
  until: string,
  signal: AbortSignal,
) {
  return read(
    client.GET("/nodes/{node_id}/telemetry", {
      params: {
        path: { node_id: nodeId },
        query: { metric, resolution, since, until },
      },
      signal,
    }),
  );
}
