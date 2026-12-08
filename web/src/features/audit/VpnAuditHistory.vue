<script setup lang="ts">
import {
  onBeforeUnmount,
  onMounted,
  ref,
  shallowRef,
  watch,
  computed,
} from "vue";
import { useI18n } from "vue-i18n";
import type { ListVpnAuditRecordsRequest } from "@/api/events";
import type { VpnAuditRecord } from "@/api/models";
import { listVpnAuditRecords } from "@/api/events";
import { listNodes } from "@/api/nodes";
import { downloadBlob } from "@/shared/download";
import { bytes, duration } from "@/shared/metrics";
import { formatTimestamp, sessionStartLabel } from "@/shared/timestamp";
import { createReadRequest } from "@/shared/read-request";
import SectionCard from "@/components/common/SectionCard.vue";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/native-select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

const { t } = useI18n();
const kind = ref<"sessions" | "network" | "observations">("sessions");
const destination = ref("");
const displayed = ref(kind.value);
const username = ref("");
const nodeId = ref("");
const since = ref("");
const until = ref("");
const items = shallowRef<VpnAuditRecord[]>();
const reading = ref(false);
const nextCursor = ref<string>();
let submitted: ListVpnAuditRecordsRequest = {};
const error = ref("");
const reads = createReadRequest();
const exportReads = createReadRequest();
const exporting = ref(false);
const exportFailed = ref(false);
const exportCount = ref(0);
const exportLimited = ref(false);
const maxExportRecords = 10_000;
const maxExportBytes = 16 * 1024 * 1024;
function cancelExport() {
  exportReads.cancel();
  exporting.value = false;
}
const nodeReads = createReadRequest();
const nodes = shallowRef<{ id: string; name: string }[]>([]);
const nodesNext = ref<string>();
const nodeSearch = ref("");
const selectedNode = shallowRef<{ id: string; name: string }>();
const nodeOptions = computed(() =>
  selectedNode.value &&
  !nodes.value.some((n) => n.id === selectedNode.value?.id)
    ? [selectedNode.value, ...nodes.value]
    : nodes.value,
);
watch(nodeId, (id) => {
  selectedNode.value = nodeOptions.value.find((n) => n.id === id);
});
let nodeSearchTimer: ReturnType<typeof setTimeout> | undefined;
watch(nodeSearch, () => {
  clearTimeout(nodeSearchTimer);
  nodeReads.cancel();
  nodesLoading.value = false;
  nodes.value = [];
  nodesNext.value = undefined;
  nodeSearchTimer = setTimeout(() => void loadNodes(), 300);
});
const nodesFailed = ref(false);
const nodesLoading = ref(false);
onMounted(() => void loadNodes());
onBeforeUnmount(() => {
  reads.cancel();
  exportReads.cancel();
  nodeReads.cancel();
  clearTimeout(nodeSearchTimer);
});

async function loadNodes() {
  if (nodeReads.pending) return;
  clearTimeout(nodeSearchTimer);
  const read = nodeReads.begin();
  nodesLoading.value = true;
  nodesFailed.value = false;
  const cursor = nodesNext.value;
  try {
    const page = await listNodes(
      {
        q: nodeSearch.value.trim(),
        sort: "name",
        page_size: 50,
        ...(cursor ? { cursor } : {}),
      },
      read.signal,
    );
    if (!read.current()) return;
    const seen = new Set(nodes.value.map(({ id }) => id));
    nodes.value = [
      ...nodes.value,
      ...page.items
        .filter(({ id }) => !seen.has(id))
        .map(({ id, name }) => ({ id, name })),
    ];
    nodesNext.value = page.page.next_cursor;
  } catch {
    if (read.current()) nodesFailed.value = true;
  } finally {
    if (read.finish()) nodesLoading.value = false;
  }
}

function setKind(value: unknown) {
  if (value === "sessions" || value === "network" || value === "observations")
    kind.value = value;
}

async function search(more = false) {
  const read = reads.begin();
  reading.value = true;
  if (!more) {
    exportReads.cancel();
    exporting.value = false;
    exportFailed.value = false;
    exportLimited.value = false;
    items.value = undefined;
    nextCursor.value = undefined;
  }
  error.value = "";
  try {
    if (!more)
      submitted = {
        ...(username.value.trim() ? { username: username.value.trim() } : {}),
        ...(nodeId.value.trim() ? { node_id: nodeId.value.trim() } : {}),
        ...(since.value ? { since: new Date(since.value).toISOString() } : {}),
        ...(until.value ? { until: new Date(until.value).toISOString() } : {}),
        kind: kind.value,
        ...(kind.value === "network" && destination.value.trim()
          ? { destination_ip: destination.value.trim() }
          : {}),
        page_size: 200,
      };
    const page = await listVpnAuditRecords(
      {
        ...submitted,
        ...(more && nextCursor.value ? { cursor: nextCursor.value } : {}),
      },
      read.signal,
    );
    if (read.current()) {
      items.value = more ? [...(items.value ?? []), ...page.items] : page.items;
      displayed.value = submitted.kind ?? "sessions";
      nextCursor.value = page.page.next_cursor;
    }
  } catch {
    if (read.current()) error.value = t("vpnAuditLoadFailed");
  } finally {
    if (read.finish()) reading.value = false;
  }
}

function recordDuration(row: VpnAuditRecord) {
  if (displayed.value === "observations" && row.start_estimated !== false)
    return "—";
  const start = row.flow_started_at ?? row.connected_at;
  if (!start) return "—";
  const seconds = (Date.parse(row.last_seen_at) - Date.parse(start)) / 1000;
  return duration(seconds);
}

async function download() {
  if (!items.value?.length || exporting.value) return;
  const read = exportReads.begin();
  const query = submitted;
  const chunks: BlobPart[] = ["[\n"];
  let exportBytes = 5;
  const cursors = new Set<string>();
  let cursor: string | undefined;
  exporting.value = true;
  exportFailed.value = false;
  exportLimited.value = false;
  exportCount.value = 0;
  try {
    do {
      const page = await listVpnAuditRecords(
        { ...query, ...(cursor ? { cursor } : {}) },
        read.signal,
      );
      if (!read.current()) return;
      if (!page.items.length && page.page.next_cursor)
        throw new Error("Empty VPN audit cursor page");
      const chunk = new Blob([
        page.items.map((row) => JSON.stringify(row)).join(",\n"),
      ]);
      const separator = exportCount.value && page.items.length ? ",\n" : "";
      if (
        exportCount.value + page.items.length > maxExportRecords ||
        exportBytes + chunk.size + separator.length > maxExportBytes
      ) {
        exportLimited.value = true;
        return;
      }
      if (page.items.length) chunks.push(separator, chunk);
      exportBytes += chunk.size + separator.length;
      exportCount.value += page.items.length;
      cursor = page.page.next_cursor;
      if (cursor && cursors.has(cursor))
        throw new Error("Repeated VPN audit cursor");
      if (cursor) cursors.add(cursor);
    } while (cursor);
    chunks.push("\n]\n");
    downloadBlob(
      new Blob(chunks, { type: "application/json" }),
      `vpn-${query.kind ?? "sessions"}.json`,
    );
  } catch {
    if (read.current()) exportFailed.value = true;
  } finally {
    if (read.finish()) exporting.value = false;
  }
}
</script>
<template>
  <SectionCard :title="t('vpnAuditHistory')">
    <form
      class="flex flex-wrap items-end gap-3"
      @submit.prevent="search(false)"
    >
      <label
        >{{ t("vpnAuditSource")
        }}<NativeSelect :model-value="kind" @update:model-value="setKind">
          <option value="sessions">{{ t("vpnAuditSessions") }}</option>
          <option value="observations">{{ t("vpnAuditSnapshots") }}</option>
          <option value="network">{{ t("vpnAuditNetwork") }}</option>
        </NativeSelect></label
      >
      <label v-if="kind === 'network'"
        >{{ t("vpnAuditDestinationIp") }}<Input v-model="destination"
      /></label>
      <label
        >{{ t("vpnAuditUsername") }}<Input v-model="username" maxlength="128"
      /></label>
      <div class="flex flex-wrap items-end gap-2">
        <label
          >{{ t("vpnAuditNodeSearch")
          }}<Input v-model="nodeSearch" maxlength="128"
        /></label>
        <label
          >{{ t("node")
          }}<NativeSelect v-model="nodeId" class="max-w-72">
            <option value="">{{ t("vpnAuditAllNodes") }}</option>
            <option v-for="node in nodeOptions" :key="node.id" :value="node.id">
              {{ node.name || node.id }}
            </option>
          </NativeSelect></label
        >
        <Button
          v-if="nodesNext || nodesFailed || nodesLoading"
          type="button"
          variant="outline"
          :disabled="nodesLoading"
          @click="loadNodes"
        >
          {{
            t(
              nodesLoading
                ? "loading"
                : nodesFailed
                  ? "retry"
                  : "vpnAuditMoreNodes",
            )
          }}
        </Button>
      </div>
      <label
        >{{ t("vpnAuditFrom") }}<Input v-model="since" type="datetime-local"
      /></label>
      <label
        >{{ t("vpnAuditBefore") }}<Input v-model="until" type="datetime-local"
      /></label>
      <Button type="submit" :disabled="reading">{{
        t(reading ? "vpnAuditSearching" : "vpnAuditSearch")
      }}</Button>
      <Button
        type="button"
        variant="outline"
        :disabled="!items?.length || exporting"
        @click="download"
        >{{ t(exporting ? "vpnAuditExporting" : "vpnAuditExport") }}</Button
      >
      <Button
        v-if="exporting"
        type="button"
        variant="outline"
        @click="cancelExport"
        >{{ t("cancel") }}</Button
      >
    </form>
    <p class="text-muted-foreground m-0 text-xs">
      {{ t("vpnAuditLocalRange") }}
      {{ t(`vpnAuditFilter_${kind}`) }}
      {{ t("vpnAuditExportHelp") }}
    </p>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-if="nodesFailed" role="status">{{ t("vpnAuditNodesFailed") }}</p>
    <p v-if="exporting" role="status">
      {{ t("vpnAuditExportProgress", { count: exportCount }) }}
    </p>
    <p v-if="exportLimited" role="alert">{{ t("vpnAuditExportLimit") }}</p>
    <p v-if="exportFailed" role="alert">{{ t("vpnAuditExportFailed") }}</p>
    <p v-if="items && !items.length">{{ t("vpnAuditEmpty") }}</p>
    <Table v-if="items?.length">
      <caption class="text-left">
        {{
          t("vpnAuditCount", { count: items.length })
        }}
      </caption>
      <TableHeader>
        <TableRow>
          <TableHead>{{ t("vpnAuditEvent") }}</TableHead>
          <TableHead>{{ t("vpnAuditUser") }}</TableHead>
          <TableHead>{{ t("vpnAuditNodeSession") }}</TableHead>
          <TableHead>{{ t("vpnAuditSourceIp") }}</TableHead>
          <TableHead>{{ t("vpnAuditVpnIp") }}</TableHead>
          <TableHead>{{
            t(
              displayed === "observations"
                ? "vpnAuditSessionStart"
                : "vpnAuditConnected",
            )
          }}</TableHead>
          <TableHead>{{ t("vpnAuditObserved") }}</TableHead>
          <TableHead v-if="displayed === 'observations'">
            {{ t("vpnAuditAbsent") }}
          </TableHead>
          <TableHead v-if="displayed === 'network'">
            {{ t("vpnAuditDestination") }}
          </TableHead>
          <TableHead v-if="displayed === 'network'">{{
            t("vpnAuditFlowStart")
          }}</TableHead>
          <TableHead>{{ t("vpnAuditDuration") }}</TableHead>
          <TableHead>{{ t("vpnAuditRx") }}</TableHead>
          <TableHead>{{ t("vpnAuditTx") }}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        <TableRow
          v-for="row in items"
          :key="
            row.event_id ??
            [row.node_id, row.session_id, row.connected_at].join('/')
          "
        >
          <TableCell>{{ row.event_type }}</TableCell>
          <TableCell>{{ row.username }}</TableCell>
          <TableCell>{{ row.node_id }} / {{ row.session_id }}</TableCell>
          <TableCell>{{ row.client_ip }}</TableCell>
          <TableCell>{{ row.vpn_ip || "—" }}</TableCell>
          <TableCell>
            {{ formatTimestamp(row.connected_at) }}
            <small
              v-if="displayed === 'observations' && row.connected_at"
              class="text-muted-foreground block"
            >
              {{ t(sessionStartLabel(row.start_estimated)) }}
            </small>
          </TableCell>
          <TableCell>{{ formatTimestamp(row.last_seen_at) }}</TableCell>
          <TableCell v-if="displayed === 'observations'">
            {{ formatTimestamp(row.absent_at) }}
          </TableCell>
          <TableCell v-if="displayed === 'network'">
            {{ row.destination_ip }} {{ row.destination_port ?? "" }} /
            {{ row.protocol }}
          </TableCell>
          <TableCell v-if="displayed === 'network'">
            {{ formatTimestamp(row.flow_started_at) }}
          </TableCell>
          <TableCell>{{ recordDuration(row) }}</TableCell>
          <TableCell>{{
            bytes(row.bytes_in == null ? undefined : Number(row.bytes_in))
          }}</TableCell>
          <TableCell>{{
            bytes(row.bytes_out == null ? undefined : Number(row.bytes_out))
          }}</TableCell>
        </TableRow>
      </TableBody>
    </Table>
    <Button
      v-if="nextCursor"
      variant="outline"
      :disabled="reading"
      @click="search(true)"
      >{{ t("vpnAuditOlder") }}</Button
    >
  </SectionCard>
</template>
