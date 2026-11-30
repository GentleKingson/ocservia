<script setup lang="ts">
import { ArrowDownUp, Columns3, ListFilter, Search, X } from "@lucide/vue";
import { computed } from "vue";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  activeFilterCount,
  nodeFilterGroupNames,
  nodeFilterGroups,
  nodeSorts,
  optionalNodeColumns,
  type NodeFilterGroup,
  type NodeListState,
  type OptionalNodeColumn,
} from "@/features/nodes/node-list";

const props = defineProps<{
  state: NodeListState;
  counts: Record<NodeFilterGroup, Record<string, number>>;
  shown: number;
  total: number;
}>();
const emit = defineEmits<{ update: [state: NodeListState] }>();

const filterCount = computed(() => activeFilterCount(props.state));
const activeFilters = computed(() =>
  nodeFilterGroupNames.flatMap((group) =>
    props.state.filters[group].map((value) => ({ group, value })),
  ),
);

const columnLabels: Record<OptionalNodeColumn, string> = {
  path: "path",
  ocserv: "ocservVersion",
  platform: "archOs",
};

function update(patch: Partial<NodeListState>): void {
  emit("update", { ...props.state, ...patch });
}

function toggle<T extends string>(values: readonly T[], value: T): T[] {
  return values.includes(value)
    ? values.filter((item) => item !== value)
    : [...values, value];
}

function toggleFilter(group: NodeFilterGroup, value: string): void {
  update({
    filters: {
      ...props.state.filters,
      [group]: toggle(props.state.filters[group], value),
    },
  });
}

function clearFilters(): void {
  update({
    search: "",
    filters: Object.fromEntries(
      nodeFilterGroupNames.map((group) => [group, []]),
    ) as unknown as NodeListState["filters"],
  });
}

// Menus stay open while several values are toggled.
function keepOpen(event: Event): void {
  event.preventDefault();
}
</script>

<template>
  <div class="mb-2 grid gap-2">
    <div class="flex items-center gap-1.5">
      <div class="relative min-w-0 flex-1">
        <Search
          class="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2"
          aria-hidden="true"
        />
        <Input
          type="search"
          class="h-9 pl-9"
          :aria-label="$t('searchNodes')"
          :placeholder="$t('searchNodesPlaceholder')"
          :model-value="state.search"
          @update:model-value="update({ search: String($event) })"
        />
      </div>
      <DropdownMenu>
        <DropdownMenuTrigger as-child>
          <Button
            type="button"
            variant="outline"
            :aria-label="
              filterCount ? `${$t('filters')} (${filterCount})` : $t('filters')
            "
            :title="$t('filters')"
            class="relative size-9 @min-[600px]/nodes:w-auto"
          >
            <ListFilter aria-hidden="true" />
            <span class="hidden @min-[600px]/nodes:inline">{{
              $t("filters")
            }}</span>
            <span
              v-if="filterCount"
              aria-hidden="true"
              class="bg-primary text-primary-foreground absolute -top-1 -right-1 min-w-4 rounded-full px-1 text-center text-xs leading-4 tabular-nums @min-[600px]/nodes:static"
              >{{ filterCount }}</span
            >
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" class="w-56">
          <template v-for="(group, index) in nodeFilterGroupNames" :key="group">
            <DropdownMenuSeparator v-if="index > 0" />
            <DropdownMenuLabel
              class="text-muted-foreground text-xs font-medium uppercase"
              >{{ $t(group) }}</DropdownMenuLabel
            >
            <DropdownMenuCheckboxItem
              v-for="value in nodeFilterGroups[group]"
              :key="value"
              :model-value="state.filters[group].includes(value)"
              @select="keepOpen"
              @update:model-value="toggleFilter(group, value)"
            >
              {{ $t(value) }}
              <span class="text-muted-foreground ml-auto tabular-nums">{{
                counts[group][value] ?? 0
              }}</span>
            </DropdownMenuCheckboxItem>
          </template>
        </DropdownMenuContent>
      </DropdownMenu>
      <DropdownMenu>
        <DropdownMenuTrigger as-child>
          <Button
            type="button"
            variant="outline"
            :aria-label="$t('optionalColumns')"
            :title="$t('optionalColumns')"
            class="size-9 @min-[600px]/nodes:w-auto"
          >
            <Columns3 aria-hidden="true" />
            <span class="hidden @min-[600px]/nodes:inline">{{
              $t("optionalColumns")
            }}</span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" class="w-44">
          <DropdownMenuLabel
            class="text-muted-foreground text-xs font-normal"
            >{{ $t("optionalColumnsHint") }}</DropdownMenuLabel
          >
          <DropdownMenuCheckboxItem
            v-for="column in optionalNodeColumns"
            :key="column"
            :model-value="state.columns.includes(column)"
            @select="keepOpen"
            @update:model-value="
              update({ columns: toggle(state.columns, column) })
            "
          >
            {{ $t(columnLabels[column]) }}
          </DropdownMenuCheckboxItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <DropdownMenu>
        <DropdownMenuTrigger as-child>
          <Button
            type="button"
            variant="outline"
            :aria-label="$t('sortBy')"
            :title="$t('sortBy')"
            class="size-9 @min-[600px]/nodes:w-auto"
          >
            <ArrowDownUp aria-hidden="true" />
            <span class="hidden @min-[600px]/nodes:inline">{{
              $t("sortBy")
            }}</span>
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuCheckboxItem
            v-for="sort in nodeSorts"
            :key="sort"
            :model-value="state.sort === sort"
            @select="update({ sort })"
          >
            {{ $t(sort === "name" ? "sortName" : "lastHeartbeat") }}
          </DropdownMenuCheckboxItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
    <div class="flex flex-wrap items-center gap-2">
      <Badge
        v-for="filter in activeFilters"
        :key="`${filter.group}:${filter.value}`"
        variant="secondary"
        class="h-7 gap-1 pr-1 pl-2.5 text-sm font-normal"
      >
        <span class="text-muted-foreground">{{ $t(filter.group) }}:</span>
        {{ $t(filter.value) }}
        <Button
          type="button"
          variant="ghost"
          size="icon"
          class="size-5 rounded-full"
          :aria-label="
            $t('removeFilter', {
              filter: `${$t(filter.group)}: ${$t(filter.value)}`,
            })
          "
          @click="toggleFilter(filter.group, filter.value)"
        >
          <X class="size-3.5" aria-hidden="true" />
        </Button>
      </Badge>
      <Button
        v-if="filterCount > 0"
        type="button"
        variant="ghost"
        size="sm"
        class="h-7"
        @click="clearFilters"
      >
        {{ $t("clearFilters") }}
      </Button>
      <p class="text-muted-foreground m-0 mr-auto text-xs" aria-live="polite">
        {{ $t("showingNodes", { shown, total }) }}
      </p>
      <slot />
    </div>
  </div>
</template>
