<script setup lang="ts">
import { useId } from 'vue'

withDefaults(
  defineProps<{
    size?: number
  }>(),
  {
    size: 34,
  },
)

const id = useId()
const bgId = `${id}-bg`
const glowId = `${id}-glow`
const rimId = `${id}-rim`
const pillarId = `${id}-pillar`
const chevronId = `${id}-chevron`
const coreId = `${id}-core`
const shadowId = `${id}-shadow`
const coreGlowId = `${id}-core-glow`
</script>

<template>
  <svg
    :width="size"
    :height="size"
    viewBox="0 0 512 512"
    aria-hidden="true"
    style="display: inline-block; flex-shrink: 0"
  >
    <defs>
      <linearGradient :id="bgId" x1="0" y1="0" x2="512" y2="512" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#3b82f6" />
        <stop offset="48%" stop-color="#2563eb" />
        <stop offset="100%" stop-color="#1e3a8a" />
      </linearGradient>
      <radialGradient :id="glowId" cx="150" cy="108" r="360" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#60a5fa" stop-opacity="0.42" />
        <stop offset="55%" stop-color="#3b82f6" stop-opacity="0.08" />
        <stop offset="100%" stop-color="#3b82f6" stop-opacity="0" />
      </radialGradient>
      <linearGradient :id="rimId" x1="0" y1="0" x2="512" y2="512" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#ffffff" stop-opacity="0.30" />
        <stop offset="100%" stop-color="#ffffff" stop-opacity="0.06" />
      </linearGradient>
      <linearGradient :id="pillarId" x1="0" y1="122" x2="0" y2="390" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#eff6ff" stop-opacity="0.94" />
        <stop offset="100%" stop-color="#93c5fd" stop-opacity="0.78" />
      </linearGradient>
      <linearGradient :id="chevronId" x1="134" y1="122" x2="378" y2="292" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#ffffff" />
        <stop offset="100%" stop-color="#f0f9ff" />
      </linearGradient>
      <linearGradient :id="coreId" x1="230" y1="332" x2="282" y2="384" gradientUnits="userSpaceOnUse">
        <stop offset="0%" stop-color="#ffffff" />
        <stop offset="45%" stop-color="#bae6fd" />
        <stop offset="100%" stop-color="#38bdf8" />
      </linearGradient>
      <filter :id="shadowId" filterUnits="userSpaceOnUse" x="60" y="90" width="392" height="270">
        <feGaussianBlur stdDeviation="8" />
      </filter>
      <filter :id="coreGlowId" filterUnits="userSpaceOnUse" x="190" y="292" width="132" height="132">
        <feDropShadow dx="0" dy="4" stdDeviation="8" flood-color="#38bdf8" flood-opacity="0.50" />
      </filter>
    </defs>

    <rect width="512" height="512" rx="116" :fill="`url(#${bgId})`" />
    <rect width="512" height="512" rx="116" :fill="`url(#${glowId})`" />

    <rect x="104" y="122" width="60" height="268" rx="30" :fill="`url(#${pillarId})`" />
    <rect x="348" y="122" width="60" height="268" rx="30" :fill="`url(#${pillarId})`" />

    <path
      d="M134 160L256 270L378 160"
      fill="none"
      stroke="#172554"
      stroke-opacity="0.30"
      stroke-width="62"
      stroke-linecap="round"
      stroke-linejoin="round"
      :filter="`url(#${shadowId})`"
    />

    <path
      d="M134 152L256 262L378 152"
      fill="none"
      :stroke="`url(#${chevronId})`"
      stroke-width="60"
      stroke-linecap="round"
      stroke-linejoin="round"
    />

    <g :filter="`url(#${coreGlowId})`">
      <rect
        x="230"
        y="332"
        width="52"
        height="52"
        rx="14"
        transform="rotate(45 256 358)"
        :fill="`url(#${coreId})`"
      />
    </g>

    <rect
      x="3"
      y="3"
      width="506"
      height="506"
      rx="113"
      fill="none"
      :stroke="`url(#${rimId})`"
      stroke-width="4"
    />
  </svg>
</template>
