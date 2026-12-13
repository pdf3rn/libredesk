<template>
  <LoadingOverlay :loading="formLoading" reserve-height>
    <AdminToolbar v-model:search="searchTerm" searchable class="mb-5">
      <template #actions>
        <MacroUsageDialog />
        <Button variant="outline" @click="exportCSV">
          <Download class="size-4" />
          {{ $t('quickReply.export') }}
        </Button>
        <Importer
          entity-key="globals.terms.macro"
          :upload-fn="api.importMacros"
          :get-status-fn="api.getMacroImportStatus"
          @import-complete="getMacros"
        >
          <template #csv-example>
            <div
              class="bg-muted p-3 rounded-md text-xs font-mono overflow-x-auto leading-relaxed whitespace-pre"
            >
              {{ CSV_EXAMPLE }}
            </div>
          </template>
        </Importer>
        <router-link :to="{ name: 'new-macro' }">
          <Button>
            {{ $t('macro.new') }}
          </Button>
        </router-link>
      </template>
    </AdminToolbar>
    <div>
      <DataTable
        v-model:search="searchTerm"
        :searchable="false"
        :columns="createColumns(t)"
        :data="macros"
        :loading="formLoading"
      />
    </div>
  </LoadingOverlay>
</template>

<script setup>
import AdminToolbar from '@main/layouts/admin/AdminToolbar.vue'

import { ref, onMounted, onUnmounted } from 'vue'
import DataTable from '@main/components/datatable/DataTable.vue'
import { createColumns } from '@main/features/admin/macros/dataTableColumns.js'
import LoadingOverlay from '@main/components/layout/LoadingOverlay.vue'
import { useEmitter } from '@main/composables/useEmitter'
import { EMITTER_EVENTS } from '@main/constants/emitterEvents.js'
import { handleHTTPError } from '@shared-ui/utils/http.js'
import { Button } from '@shared-ui/components/ui/button'
import { useI18n } from 'vue-i18n'
import api from '@main/api'
import { Download } from 'lucide-vue-next'
import Importer from '@/components/importer/Importer.vue'
import MacroUsageDialog from '@main/features/admin/macros/MacroUsageDialog.vue'

const CSV_EXAMPLE = `name,shortcut,category,content,visibility,team,inboxes,visible_when
Horario,horario,Info,"Abrimos de 9 a 18, {{contact.first_name}}",all,,,replying
Envíos,envio,Logística,Enviamos en 24 h,team,Ventas,"Tienda, WhatsApp",`

// The shared macros as CSV, to edit in a spreadsheet and import back.
const exportCSV = async () => {
  try {
    const resp = await api.exportMacros()
    const url = URL.createObjectURL(resp.data)
    const a = document.createElement('a')
    a.href = url
    a.download = 'macros.csv'
    a.click()
    URL.revokeObjectURL(url)
  } catch (error) {
    emit.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  }
}

const searchTerm = ref('')
const { t } = useI18n()
const formLoading = ref(false)
const macros = ref([])
const emit = useEmitter()

onMounted(() => {
  getMacros()
  emit.on(EMITTER_EVENTS.REFRESH_LIST, refreshList)
})

onUnmounted(() => {
  emit.off(EMITTER_EVENTS.REFRESH_LIST, refreshList)
})

const refreshList = (data) => {
  if (data?.model === 'macros') getMacros()
}

const getMacros = async () => {
  try {
    formLoading.value = true
    const resp = await api.getMacrosCompact()
    macros.value = resp.data.data
  } catch (error) {
    emit.emit(EMITTER_EVENTS.SHOW_TOAST, {
      variant: 'destructive',
      description: handleHTTPError(error).message
    })
  } finally {
    formLoading.value = false
  }
}
</script>
