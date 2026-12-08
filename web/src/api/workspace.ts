import { computed, shallowRef } from "vue";
import type { Schemas, Workspace } from "./models";
import { client, read } from "./transport";

const session = shallowRef<Schemas["AdminSession"]>();
export const workspace = computed(() => session.value?.workspace);
let sessionRequest: Promise<Schemas["AdminSession"]> | undefined;

function getSession(refresh = false): Promise<Schemas["AdminSession"]> {
  if (sessionRequest) return sessionRequest;
  if (session.value && !refresh) return Promise.resolve(session.value);
  const request = read(client.GET("/auth/session", { cache: "no-store" }))
    .then((value) => {
      if (sessionRequest === request) session.value = value;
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
  sessionRequest = undefined;
  session.value = undefined;
}

export function cachedWorkspaceId(): string | undefined {
  return workspace.value?.id;
}
