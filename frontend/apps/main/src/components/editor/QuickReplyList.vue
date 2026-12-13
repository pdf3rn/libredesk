<template>
  <div
    v-if="items.length > 0"
    class="quick-reply-list bg-background border rounded-lg shadow-lg overflow-hidden max-h-72 overflow-y-auto"
    role="listbox"
    :aria-label="$t('quickReply.title')"
  >
    <button
      v-for="(item, index) in items"
      :key="item.id"
      type="button"
      role="option"
      :aria-selected="index === selectedIndex"
      class="quick-reply-item w-full text-left px-3 py-2 hover:bg-muted"
      :class="{ 'bg-muted': index === selectedIndex }"
      @mousedown.prevent
      @click="selectItem(index)"
    >
      <template v-if="item.kind === 'whatsapp_template'">
        <div class="text-sm font-medium">{{ $t('quickReply.windowClosed') }}</div>
        <div class="text-xs text-muted-foreground">{{ $t('quickReply.windowClosedHint') }}</div>
      </template>
      <template v-else>
        <div class="flex items-center gap-2 min-w-0">
          <span v-if="item.shortcut" class="font-mono text-xs text-primary shrink-0"
            >/{{ item.shortcut }}</span
          >
          <span class="text-sm font-medium truncate">{{ item.name }}</span>
          <span
            v-if="item.category"
            class="ml-auto shrink-0 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground"
          >
            {{ item.category }}
          </span>
        </div>
        <div v-if="item.preview" class="text-xs text-muted-foreground truncate">
          {{ item.preview }}
        </div>
        <div v-if="item.attachments.length" class="text-[11px] text-muted-foreground">
          {{ $t('quickReply.files', { count: item.attachments.length }, item.attachments.length) }}
        </div>
        <div v-if="item.problem" class="text-[11px] text-destructive">{{ $t(item.problem) }}</div>
      </template>
    </button>
  </div>
  <div v-else class="quick-reply-list bg-background border rounded-lg shadow-lg p-3">
    <span class="text-sm text-muted-foreground">{{ $t('quickReply.none') }}</span>
  </div>
</template>

<script setup>
import { ref, watch, nextTick } from 'vue'

const props = defineProps({
  items: { type: Array, default: () => [] },
  command: { type: Function, required: true },
  query: { type: String, default: '' }
})
const selectedIndex = ref(0)
const selectItem = (index) => props.items[index] && props.command(props.items[index])
watch(
  () => props.items,
  () => {
    selectedIndex.value = 0
  }
)
watch(selectedIndex, () =>
  nextTick(() =>
    document.querySelector('.quick-reply-item.bg-muted')?.scrollIntoView({ block: 'nearest' })
  )
)
defineExpose({
  onKeyDown: ({ event }) => {
    if (!props.items.length) return false
    if (event.key === 'ArrowUp')
      selectedIndex.value = (selectedIndex.value + props.items.length - 1) % props.items.length
    else if (event.key === 'ArrowDown')
      selectedIndex.value = (selectedIndex.value + 1) % props.items.length
    else if (event.key === 'Enter' || event.key === 'Tab') selectItem(selectedIndex.value)
    else return false
    return true
  }
})
</script>

<style scoped>
.quick-reply-list {
  min-width: 280px;
  max-width: 420px;
}
</style>
