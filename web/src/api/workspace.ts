import type { Workspace } from "./models";
import { client, read } from "./transport";

let managementWorkspace: Workspace | undefined;
let workspaceRequest: Promise<Workspace> | undefined;

export function getWorkspace(): Promise<Workspace> {
  if (managementWorkspace) return Promise.resolve(managementWorkspace);
  if (workspaceRequest) return workspaceRequest;
  const request = read(client.GET("/workspaces"))
    .then(({ items }) => {
      const [workspace] = items;
      if (!workspace || items.length !== 1)
        throw new Error("Expected one authorized management workspace");
      if (workspaceRequest === request) managementWorkspace = workspace;
      return workspace;
    })
    .finally(() => {
      if (workspaceRequest === request) workspaceRequest = undefined;
    });
  workspaceRequest = request;
  return request;
}

export function clearWorkspace(): void {
  managementWorkspace = undefined;
  workspaceRequest = undefined;
}

export function cachedWorkspaceId(): string | undefined {
  return managementWorkspace?.id;
}
