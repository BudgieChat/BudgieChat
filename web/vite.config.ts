import { defineConfig } from 'vitest/config'
import { svelte } from '@sveltejs/vite-plugin-svelte'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath } from 'node:url'

export default defineConfig({
  plugins: [tailwindcss(), svelte()],
  resolve: {
    alias: {
      '@budgiechat/core': fileURLToPath(new URL('./src/core/index.ts', import.meta.url)),
    },
  },
  server: {
    // the Go server in the parent folder (make dev). changeOrigin stays false: the
    // websocket checks that Origin matches Host.
    proxy: {
      '/api': { target: 'http://localhost:8080', ws: true },
      '/hooks': { target: 'http://localhost:8080' },
    },
  },
  // the binary embeds internal/webui/dist
  build: { outDir: '../internal/webui/dist', emptyOutDir: true },
  test: { include: ['src/**/*.test.ts', 'test/**/*.test.ts'] },
})
