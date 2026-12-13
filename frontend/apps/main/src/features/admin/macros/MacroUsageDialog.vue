<template>
  <Dialog v-model:open="open">
    <DialogTrigger as-child>
      <Button variant="outline">
        <BarChart3 class="size-4" />
        {{ t('quickReply.usage.title') }}
      </Button>
    </DialogTrigger>
    <DialogContent class="sm:max-w-3xl">
      <DialogHeader>
        <DialogTitle>{{ t('quickReply.usage.title') }}</DialogTitle>
        <DialogDescription>{{ t('quickReply.usage.description') }}</DialogDescription>
      </DialogHeader>
      <div class="flex flex-wrap items-end gap-3">
        <label class="grid gap-1 text-sm">
          {{ t('quickReply.usage.from') }}
          <Input v-model="from" type="date" class="w-40" />
        </label>
        <label class="grid gap-1 text-sm">
          {{ t('quickReply.usage.to') }}
          <Input v-model="to" type="date" class="w-40" />
        </label>
        <Button type="button" :isLoading="loading" @click="load">
          {{ t('quickReply.usage.show') }}
        </Button>
      </div>
      <div class="max-h-[50vh] overflow-y-auto">
        <table v-if="rows.length" class="w-full text-sm">
          <thead class="text-left text-muted-foreground">
            <tr>
              <th class="py-2 pr-2 font-medium">{{ t('globals.terms.name') }}</th>
              <th class="py-2 pr-2 font-medium">{{ t('quickReply.shortcut') }}</th>
              <th class="py-2 pr-2 font-medium text-right">{{ t('quickReply.usage.uses') }}</th>
              <th class="py-2 pr-2 font-medium">{{ t('quickReply.usage.topAgents') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in rows" :key="row.macro_id" class="border-t">
              <td class="py-2 pr-2">{{ row.name }}</td>
              <td class="py-2 pr-2 font-mono text-xs">
                {{ row.shortcut ? `/${row.shortcut}` : '' }}
              </td>
              <td class="py-2 pr-2 text-right tabular-nums">{{ row.uses }}</td>
              <td class="py-2 pr-2 text-muted-foreground">
                {{ (row.agents || []).map((a) => `${a.name || '?'} (${a.uses})`).join(', ') }}
              </td>
            </tr>
          </tbody>
        </table>
        <p v-else-if="!loading" class="py-6 text-center text-sm text-muted-foreground">
          {{ t('globals.messages.noResultsFound') }}
        </p>
      </div>
    </DialogContent>
  </Dialog>
</template>

<script setup>
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { BarChart3 } from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import { Input } from '@shared-ui/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger
} from '@shared-ui/components/ui/dialog'
import { handleHTTPError } from '@shared-ui/utils/http.js'
import { useEmitter } from '@main/composables/useEmitter'
import { EMITTER_EVENTS } from '@main/constants/emitterEvents.js'
import api from '@main/api'

const { t } = useI18n()
const emitter = useEmitter()
const open = ref(false)
const loading = ref(false)
const rows = ref([])

const isoDate = (d) =>
  `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
const today = new Date()
const to = ref(isoDate(today))
const from = ref(isoDate(new Date(today.getFullYear(), today.getMonth(), today.getDate() - 29)))

// Most used first; macros nobody used go last.
const load = async () => {
  loading.value = true
  try {
    const resp = await api.getMacroUsage({ from: from.value, to: to.value })
    rows.value = [...(resp.data.data || [])].sort((a, b) => b.uses - a.uses)
  } catch (error) {
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  } finally {
    loading.value = false
  }
}

watch(open, (isOpen) => isOpen && load())
</script>
