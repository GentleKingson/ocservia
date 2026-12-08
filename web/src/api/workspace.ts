import type { Schemas, Workspace } from "./models";
import { client, read } from "./transport";

let session: Schemas["AdminSession"] | undefined;
let sessionRequest: Promise<Schemas["AdminSession"]> | undefined;

function getSession(refresh = false): Promise<Schemas["AdminSession"]> {
  if (sessionRequest) return sessionRequest;
  if (session && !refresh) return Promise.resolve(session);
  const request = read(client.GET("/auth/session", { cache: "no-store" }))
    .then((value) => {
      if (sessionRequest === request) session = value;
      return value;
    })
    .finally(() => {
      if (sessionRequest === request) sessionRequest = undefined;
    });
  sessionRequest = request;
  return request;
}

export async function getWorkspace(): Promise<Workspace> {
  return (await getSession()).workspace;
}

export function refreshSession(): Promise<Schemas["AdminSession"]> {
  return getSession(true);
}

export function clearSession(): void {
  session = undefined;
  sessionRequest = undefined;
}

export function cachedWorkspaceId(): string | undefined {
  return session?.workspace.id;
}
