import { defineConfig } from 'vite'
import preact from '@preact/preset-vite'

// The app is served under a secret path prefix, so every asset URL is relative.
export default defineConfig({
  plugins: [preact()],
  base: './',
  build: {
    outDir: '../internal/web/dist',
    emptyOutDir: true,
    target: 'es2020',
    assetsInlineLimit: 0,
    chunkSizeWarningLimit: 900,
    sourcemap: false,
  },
})
