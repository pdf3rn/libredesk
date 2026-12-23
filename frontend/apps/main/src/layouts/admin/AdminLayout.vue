<template>
  <div ref="scroller" class="overflow-y-auto overscroll-contain min-h-0 flex-1">
    <div class="admin-content p-4 sm:p-6 min-h-full flex flex-col">
      <div
        class="flex flex-col items-center justify-center flex-grow"
        v-if="$route.name === 'admin'"
      >
        <div>{{ $t('admin.empty') }}</div>
      </div>
      <div class="flex-grow flex flex-col">
        <router-view />
      </div>
    </div>
  </div>
</template>

<script setup>
import { provide, ref, watch } from 'vue'
import { useRoute } from 'vue-router'

// The help column can be taller than a page, so a scroll position outlives the page it was for.
const scroller = ref(null)
const scrollToTop = () => {
  if (scroller.value) scroller.value.scrollTop = 0
}
provide('adminScrollToTop', scrollToTop)
const route = useRoute()
watch(() => route.path, scrollToTop, { flush: 'post' })
</script>

<style scoped>
.admin-content {
  container-type: inline-size;
}
</style>
