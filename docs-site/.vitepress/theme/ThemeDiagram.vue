<script setup lang="ts">
import { computed } from 'vue'
import { withBase } from 'vitepress'

const diagrams = {
  architecture: { width: 1280, height: 700 },
  'nexus3-cutover': { width: 1280, height: 420 },
  'storage-reliability': { width: 1280, height: 480 },
  'hot-index-pipeline': { width: 1280, height: 480 },
  'v11-supply-chain': { width: 1280, height: 480 },
} as const

const props = defineProps<{
  name: keyof typeof diagrams
  alt: string
}>()

const diagram = computed(() => diagrams[props.name])
</script>

<template>
  <div class="arka-diagram">
    <picture v-for="mode in ['light', 'dark']" :key="mode" :class="'only-' + mode">
      <img
        :src="withBase('/assets/diagrams/arka-' + name + '-' + mode + '.svg')"
        :alt="alt"
        :width="diagram.width"
        :height="diagram.height"
        loading="lazy"
        decoding="async"
      >
    </picture>
  </div>
</template>
