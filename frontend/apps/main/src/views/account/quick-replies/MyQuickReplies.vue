<template>
  <div class="h-full relative">
    <div class="flex flex-col space-y-5 max-w-3xl">
      <div class="flex items-center justify-between gap-3">
        <div class="space-y-1">
          <span class="sub-title">{{ $t('quickReply.mine') }}</span>
          <p class="text-sm text-muted-foreground">{{ $t('quickReply.mineHelp') }}</p>
        </div>
        <Button v-if="!editing" @click="startNew">{{ $t('quickReply.new') }}</Button>
      </div>

      <template v-if="editing">
        <MacroForm
          :key="editing.id || 'new'"
          personal
          :initialValues="editing"
          :submitForm="save"
          :isLoading="saving"
        />
        <Button variant="ghost" class="self-start" @click="editing = null">
          {{ $t('globals.messages.cancel') }}
        </Button>
      </template>

      <template v-else>
        <Spinner v-if="loading" />
        <p v-else-if="!items.length" class="text-sm text-muted-foreground">
          {{ $t('quickReply.noneYet') }}
        </p>
        <ul v-else class="divide-y rounded-md border">
          <li v-for="item in items" :key="item.id" class="flex items-center gap-3 px-4 py-3">
            <button type="button" class="min-w-0 flex-1 text-left" @click="edit(item.id)">
              <div class="flex items-center gap-2">
                <span v-if="item.shortcut" class="font-mono text-xs text-primary"
                  >/{{ item.shortcut }}</span
                >
                <span class="font-medium truncate">{{ item.name }}</span>
                <span
                  v-if="item.category"
                  class="rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground"
                >
                  {{ item.category }}
                </span>
              </div>
              <p v-if="item.preview" class="truncate text-sm text-muted-foreground">
                {{ item.preview }}
              </p>
            </button>
            <Button
              variant="ghost"
              size="icon"
              :aria-label="$t('globals.messages.delete')"
              @click="remove(item)"
            >
              <Trash2 class="size-4" />
            </Button>
          </li>
        </ul>
      </template>
    </div>
  </div>
</template>

<script setup>
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Trash2 } from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import { Spinner } from '@shared-ui/components/ui/spinner'
import { handleHTTPError } from '@shared-ui/utils/http.js'
import MacroForm from '@main/features/admin/macros/MacroForm.vue'
import { useEmitter } from '@main/composables/useEmitter'
import { EMITTER_EVENTS } from '@main/constants/emitterEvents.js'
import { useMacroStore } from '@main/stores/macro'
import api from '@main/api'

const { t } = useI18n()
const emitter = useEmitter()
const macroStore = useMacroStore()
const items = ref([])
const loading = ref(false)
const saving = ref(false)
// The quick reply being edited: {} for a new one, null while listing.
const editing = ref(null)

const toastError = (error) =>
  emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
    variant: 'destructive',
    description: handleHTTPError(error).message
  })

const load = async () => {
  loading.value = true
  try {
    const resp = await api.getMyMacros()
    items.value = resp.data.data || []
  } catch (error) {
    toastError(error)
  } finally {
    loading.value = false
  }
}

const startNew = () => {
  editing.value = {}
}

const edit = async (id) => {
  try {
    const resp = await api.getMacro(id)
    editing.value = resp.data.data
  } catch (error) {
    toastError(error)
  }
}

const save = async (values) => {
  saving.value = true
  try {
    if (editing.value?.id) await api.updateMacro(editing.value.id, values)
    else await api.createMacro(values)
    macroStore.clearCache()
    emitter.emit(EMITTER_EVENTS.SHOW_TOAST, {
      description: t('globals.messages.savedSuccessfully')
    })
    editing.value = null
    await load()
  } catch (error) {
    toastError(error)
  } finally {
    saving.value = false
  }
}

const remove = async (item) => {
  if (!window.confirm(t('quickReply.confirmDelete', { name: item.name }))) return
  try {
    await api.deleteMacro(item.id)
    macroStore.clearCache()
    await load()
  } catch (error) {
    toastError(error)
  }
}

onMounted(load)
</script>
