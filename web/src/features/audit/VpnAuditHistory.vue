<script setup lang="ts">
import { onBeforeUnmount, ref, shallowRef } from "vue";
import { useI18n } from "vue-i18n";
import type { ListVpnAuditRecordsRequest } from "@/api/events";
import type { VpnAuditRecord } from "@/api/models";
import { listVpnAuditRecords } from "@/api/events";
import { downloadBlob } from "@/shared/download";
import { bytes, duration } from "@/shared/metrics";
import { formatTimestamp } from "@/shared/timestamp";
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
onBeforeUnmount(reads.cancel);

function setKind(value: unknown) {
  if (value === "sessions" || value === "network" || value === "observations")
    kind.value = value;
}

async function search(more = false) {
  const read = reads.begin();
  reading.value = true;
  if (!more) {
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
      nextCursor.value = page.next_cursor;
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

function download() {
  if (!items.value?.length) return;
  downloadBlob(
    new Blob([JSON.stringify(items.value, null, 2)], {
      type: "application/json",
    }),
    `vpn-${displayed.value}.json`,
  );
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
      <label>{{ t("vpnAuditNodeId") }}<Input v-model="nodeId" /></label>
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
        :disabled="!items?.length"
        @click="download"
        >{{ t("vpnAuditExport") }}</Button
      >
    </form>
    <p class="text-muted-foreground m-0 text-xs">
      {{ t("vpnAuditLocalRange") }}
      {{ t(`vpnAuditFilter_${kind}`) }}
      {{ t("vpnAuditExportHelp") }}
    </p>
    <p v-if="error" role="alert">{{ error }}</p>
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
              {{
                t(
                  row.start_estimated == null
                    ? "vpnAuditStartUnknown"
                    : row.start_estimated
                      ? "firstObserved"
                      : "eventConnected",
                )
              }}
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
