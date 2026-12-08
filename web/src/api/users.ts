import type { UserPolicyRequest } from "./models";
import { client, fencedRequest, newIdempotencyKey, read } from "./transport";

export function getUserPasswordSealingKey(
  nodeId: string,
  signal?: AbortSignal,
) {
  return read(
    client.GET("/nodes/{node_id}/user-password-sealing-key", {
      params: { path: { node_id: nodeId } },
      signal: signal ?? null,
    }),
  );
}

export function setUserPassword(
  action: "create" | "rotate",
  nodeId: string,
  name: string,
  version: number,
  sealedPassword: string,
  secretKeyId: string,
  reason: string,
  signal?: AbortSignal,
) {
  const { header, body } = fencedRequest(version, reason, 86400);
  const options = {
    params: { path: { node_id: nodeId, username: name }, header },
    body: {
      ...body,
      sealed_password: {
        version: 1,
        purpose: "user_password",
        key_id: secretKeyId,
        ciphertext: sealedPassword,
      } as const,
    },
    signal: signal ?? null,
  };
  return read(
    action === "create"
      ? client.POST("/nodes/{node_id}/users", {
          ...options,
          body: { ...options.body, name },
        })
      : client.POST(
          "/nodes/{node_id}/users/{username}:rotate-password",
          options,
        ),
  );
}

export function setUserEnabled(
  action: "disable" | "enable",
  nodeId: string,
  username: string,
  version: number,
  reason: string,
  signal?: AbortSignal,
) {
  const { header, body } = fencedRequest(version, reason, 86400);
  return read(
    client.POST(`/nodes/{node_id}/users/{username}:${action}`, {
      params: { path: { node_id: nodeId, username }, header },
      body,
      signal: signal ?? null,
    }),
  );
}

export function applyGroup(
  nodeId: string,
  groupName: string,
  version: number,
  members: string[],
  reason: string,
  signal?: AbortSignal,
) {
  const { header, body } = fencedRequest(version, reason, 86400);
  return read(
    client.PUT("/nodes/{node_id}/groups/{group_name}", {
      params: { path: { node_id: nodeId, group_name: groupName }, header },
      body: { ...body, members: [...new Set(members)] },
      signal: signal ?? null,
    }),
  );
}

export function getUserPolicy(
  nodeId: string,
  username: string,
  signal?: AbortSignal,
) {
  return read(
    client.GET("/nodes/{node_id}/users/{username}/policy", {
      params: { path: { node_id: nodeId, username } },
      signal: signal ?? null,
    }),
  );
}

export function setUserPolicy(
  nodeId: string,
  username: string,
  policy: UserPolicyRequest,
  signal?: AbortSignal,
) {
  return read(
    client.PUT("/nodes/{node_id}/users/{username}/policy", {
      params: {
        path: { node_id: nodeId, username },
        header: { "Idempotency-Key": newIdempotencyKey() },
      },
      body: policy,
      signal: signal ?? null,
    }),
  );
}
