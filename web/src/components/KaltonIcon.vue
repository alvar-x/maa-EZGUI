<template>
  <svg
    viewBox="0 0 120 120"
    class="kalton-icon inline-block shrink-0 select-none"
    aria-hidden="true"
  >
    <defs>
      <linearGradient :id="gradId" x1="0.3" y1="0.05" x2="0.7" y2="1">
        <stop offset="0%" stop-color="#F9F8F5" />
        <stop offset="62%" stop-color="#ECECF0" />
        <stop offset="100%" stop-color="#CFD1DC" />
      </linearGradient>
    </defs>
    <ellipse class="kalton-shadow" cx="60" cy="104" rx="22" ry="5" fill="#1E293B" />
    <g class="kalton-body">
      <ellipse cx="60" cy="87" rx="14" ry="4.5" fill="#525362" />
      <path d="M49 87 L52.5 95.5 L56.5 88 Z" fill="#3B3C48" />
      <path d="M63.5 88 L67.5 95.5 L71 87 Z" fill="#3B3C48" />
      <path
        d="M 40 43 C 39 30, 42 20, 46 19.5 C 50 19.5, 54 29, 56.5 34.5 Q 60 33.5, 63.5 34.5 C 66 29, 70 19.5, 74 19.5 C 78 20, 81 30, 80 43 C 85 55, 91 71, 95 82.5 C 91 86, 85 87.5, 79 86.5 C 72 89.5, 48 89.5, 41 86.5 C 35 87.5, 29 86, 25 82.5 C 29 71, 35 55, 40 43 Z"
        :fill="`url(#${gradId})`"
        stroke="#3D3C45"
        stroke-width="3"
        stroke-linejoin="round"
      />
      <path d="M 35 74 C 37 79, 39 83, 41 86" fill="none" stroke="#C6C8D4" stroke-width="1.8" stroke-linecap="round" />
      <path d="M 85 74 C 83 79, 81 83, 79 86" fill="none" stroke="#C6C8D4" stroke-width="1.8" stroke-linecap="round" />
      <path d="M 47 87 L 83 62" fill="none" stroke="#B7BAC7" stroke-width="1.4" stroke-dasharray="2.6 3" stroke-linecap="round" />
      <g class="kalton-face">
        <path
          d="M 50.5 50.8 L 54.5 53 L 50.5 55.2"
          fill="none"
          stroke="#34333B"
          stroke-width="2.6"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
        <path
          d="M 69.5 50.8 L 65.5 53 L 69.5 55.2"
          fill="none"
          stroke="#34333B"
          stroke-width="2.6"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
        <path
          d="M 56.2 58.5 Q 58.1 61, 60 58.8 Q 61.9 61, 63.8 58.5"
          fill="none"
          stroke="#34333B"
          stroke-width="2.2"
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      </g>
    </g>
  </svg>
</template>

<script setup lang="ts">
import { useId } from 'vue'

const gradId = `kalton-cloth-${useId()}`
</script>

<style scoped>
@keyframes kaltonSpinSmooth {
  0%     { transform: translateY(0px)    scaleX(1.000); }
  6.25%  { transform: translateY(-1.8px) scaleX(0.924); }
  12.5%  { transform: translateY(-3.5px) scaleX(0.707); }
  18.75% { transform: translateY(-4.6px) scaleX(0.383); }
  25%    { transform: translateY(-5.0px) scaleX(0.020); }
  31.25% { transform: translateY(-4.6px) scaleX(-0.383); }
  37.5%  { transform: translateY(-3.5px) scaleX(-0.707); }
  43.75% { transform: translateY(-1.8px) scaleX(-0.924); }
  50%    { transform: translateY(0px)    scaleX(-1.000); }
  56.25% { transform: translateY(-1.8px) scaleX(-0.924); }
  62.5%  { transform: translateY(-3.5px) scaleX(-0.707); }
  68.75% { transform: translateY(-4.6px) scaleX(-0.383); }
  75%    { transform: translateY(-5.0px) scaleX(-0.020); }
  81.25% { transform: translateY(-4.6px) scaleX(0.383); }
  87.5%  { transform: translateY(-3.5px) scaleX(0.707); }
  93.75% { transform: translateY(-1.8px) scaleX(0.924); }
  100%   { transform: translateY(0px)    scaleX(1.000); }
}

@keyframes kaltonShadowSmooth {
  0%, 50%, 100% { transform: scale(1); opacity: 0.28; }
  25%, 75%      { transform: scale(0.86); opacity: 0.16; }
}

@keyframes kaltonFaceFlip {
  0%, 24.9%, 75.1%, 100% { opacity: 1; }
  25%, 75% { opacity: 0; }
}

.kalton-body {
  animation: kaltonSpinSmooth 2.2s linear infinite;
  transform-origin: 60px 64px;
  will-change: transform;
}

.kalton-shadow {
  animation: kaltonShadowSmooth 2.2s ease-in-out infinite;
  transform-origin: 60px 104px;
}

.kalton-face {
  animation: kaltonFaceFlip 2.2s steps(1, end) infinite;
}

@media (prefers-reduced-motion: reduce) {
  .kalton-body,
  .kalton-shadow,
  .kalton-face {
    animation: none;
  }
}
</style>
