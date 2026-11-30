import type { LocationQuery, LocationQueryRaw } from "vue-router";

// Filter buckets only hold values the API defines. Missing optional fields
// fall into "unknown"; owner, tag, IP and region are not node fields.
export const nodeFilterGroups = {
  trust: ["pending", "active", "revoked"],
  connection: ["online", "offline"],
  freshness: ["fresh", "stale", "never"],
  path: ["direct", "relay", "unknown"],
  agent: ["current", "upgrade_available", "ahead", "unsupported", "unknown"],
} as const;
export type NodeFilterGroup = keyof typeof nodeFilterGroups;
export const nodeFilterGroupNames = Object.keys(
  nodeFilterGroups,
) as NodeFilterGroup[];

export const optionalNodeColumns = ["path", "ocserv", "platform"] as const;
export type OptionalNodeColumn = (typeof optionalNodeColumns)[number];

export const nodeSorts = ["name", "heartbeat"] as const;
export type NodeSort = (typeof nodeSorts)[number];

export interface NodeListState {
  search: string;
  filters: Record<NodeFilterGroup, string[]>;
  sort: NodeSort;
  columns: OptionalNodeColumn[];
}

const queryKeys = {
  search: "q",
  sort: "sort",
  columns: "columns",
} as const;

function queryValues(value: LocationQuery[string] | undefined): string[] {
  const values = Array.isArray(value) ? value : [value];
  return values.flatMap((item) => (item ? item.split(",") : []));
}

function known<T extends string>(allowed: readonly T[], values: string[]): T[] {
  return allowed.filter((value) => values.includes(value));
}

export function readNodeListQuery(query: LocationQuery): NodeListState {
  const search = queryValues(query[queryKeys.search]).join(",");
  const sort = queryValues(query[queryKeys.sort])[0];
  return {
    search,
    filters: Object.fromEntries(
      nodeFilterGroupNames.map((group) => [
        group,
        known(nodeFilterGroups[group], queryValues(query[group])),
      ]),
    ) as Record<NodeFilterGroup, string[]>,
    sort: sort === "heartbeat" ? "heartbeat" : "name",
    columns: known(optionalNodeColumns, queryValues(query[queryKeys.columns])),
  };
}

// Writes only this list's keys, dropping defaults, and keeps every other
// query parameter untouched.
export function writeNodeListQuery(
  query: LocationQuery,
  state: NodeListState,
): LocationQueryRaw {
  const ours = new Set<string>([
    ...Object.values(queryKeys),
    ...nodeFilterGroupNames,
  ]);
  const next: LocationQueryRaw = Object.fromEntries(
    Object.entries(query).filter(([key]) => !ours.has(key)),
  );
  const set = (key: string, value: string) => {
    if (value) next[key] = value;
  };
  set(queryKeys.search, state.search);
  for (const group of nodeFilterGroupNames)
    set(group, known(nodeFilterGroups[group], state.filters[group]).join(","));
  set(queryKeys.sort, state.sort === "name" ? "" : state.sort);
  set(queryKeys.columns, known(optionalNodeColumns, state.columns).join(","));
  return next;
}

export function activeFilterCount(state: NodeListState): number {
  return nodeFilterGroupNames.reduce(
    (count, group) => count + state.filters[group].length,
    state.search.trim() ? 1 : 0,
  );
}
