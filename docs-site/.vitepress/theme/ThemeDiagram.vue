<script setup lang="ts">
import { withBase } from 'vitepress'

defineProps<{
  name: 'architecture' | 'nexus3-cutover'
  alt: string
}>()
</script>

<template>
  <div class="arka-diagram">
    <picture v-for="mode in ['light', 'dark']" :key="mode" :class="'only-' + mode">
      <img
        :src="withBase('/assets/diagrams/arka-' + name + '-' + mode + '.svg')"
        :alt="alt"
        width="1280"
        :height="name === 'architecture' ? 700 : 420"
        loading="lazy"
        decoding="async"
      >
    </picture>
  </div>
</template>
