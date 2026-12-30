import { defineConfig } from 'vite';

export default defineConfig({
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:8080',
      '/preview': 'http://127.0.0.1:8080',
      '/apps': 'http://127.0.0.1:8080',
      '/share': 'http://127.0.0.1:8080',
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: false,
    rollupOptions: {
      output: {
        manualChunks: {
          'vendor-lit': ['lit', 'lit/decorators.js', 'lit/directives/unsafe-html.js'],
        },
      },
    },
  },
});
