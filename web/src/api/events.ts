import type { operations } from "./generated/schema";
import type { AuditVerification, Schemas } from "./models";
import { client, read } from "./transport";
import { getWorkspace } from "./workspace";

export const platformEventsEvent = "ocservia:platform-events";

export async function eventStreamPath(after?: string): Promise<string> {
  const query = new URLSearchParams();
  if (after) query.set("after", after);
  // Both loopback and bearer development principals require explicit scope.
  if (import.meta.env.DEV) query.set("workspace_id", (await getWorkspace()).id);
  const encoded = query.toString();
  return `/api/v1/events/stream${encoded ? `?${encoded}` : ""}`;
}

export function listEvents(
  after?: string,
  signal?: AbortSignal,
  order?: "asc" | "desc",
  pageSize = 200,
) {
  return read(
    client.GET("/events", {
      params: {
        query: {
          page_size: pageSize,
          ...(after ? { after } : {}),
          ...(order ? { order } : {}),
        },
      },
      signal: signal ?? null,
    }),
  );
}

export type AuditQuery = NonNullable<
  operations["listAuditEvents"]["parameters"]["query"]
>;
export function listAuditEvents(query: AuditQuery, signal?: AbortSignal) {
  return read(
    client.GET("/audit/events", {
      params: {
        query: { page_size: 50, ...query },
      },
      signal: signal ?? null,
    }),
  );
}

export async function verifyAuditChain(
  signal?: AbortSignal,
): Promise<AuditVerification> {
  const { id: workspaceId } = await getWorkspace();
  const result = await client.POST("/audit:verify", {
    signal: signal ?? null,
  });
  const verification = (result.data ?? result.error) as Partial<
    Schemas["AuditVerification"]
  > | null;
  if (
    !verification ||
    verification.workspace_id !== workspaceId ||
    typeof verification.valid !== "boolean" ||
    typeof verification.checkpoint_valid !== "boolean" ||
    ![verification.events, verification.compacted_events].every(
      (count) => Number.isSafeInteger(count) && Number(count) >= 0,
    )
  )
    throw new Error("Invalid audit verification response");
  return verification as Schemas["AuditVerification"];
}

export type ListVpnAuditRecordsRequest = NonNullable<
  operations["listVpnAuditRecords"]["parameters"]["query"]
>;

export function listVpnAuditRecords(
  query: ListVpnAuditRecordsRequest,
  signal?: AbortSignal,
) {
  return read(
    client.GET("/audit/vpn", {
      params: { query },
      signal: signal ?? null,
    }),
  );
}
