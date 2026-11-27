import { defineConfig } from 'vitest/config';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  resolve: { alias: { '/vendor': fileURLToPath(new URL('./web/vendor', import.meta.url)) } },
  test: {
    environment: 'jsdom',
    include: ['test/web/**/*.test.js'],
  },
});
