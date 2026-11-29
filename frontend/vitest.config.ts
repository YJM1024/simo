import { defineConfig } from 'vitest/config'

const layer = process.env.SIMO_TEST_LAYER
const allTests = '{src,test,tests,testing}/**/*.{test,spec}.{ts,tsx}'
const integration = '{src,test,tests,testing}/**/*.integration.{test,spec}.{ts,tsx}'

export default defineConfig({
  test: {
    environment: 'jsdom',
    setupFiles: ['./testing/setup.ts'],
    include: [layer === 'integration' ? integration : allTests],
    exclude: layer === 'unit' ? [integration] : [],
    coverage: {
      provider: 'v8',
      include: ['src/**/*.{ts,tsx}'],
      exclude: [
        allTests,
        'src/**/*.d.ts',
        'src/**/*.test-utils.{ts,tsx}',
        'src/**/__tests__/**',
      ],
      reporter: ['text-summary', 'json-summary'],
      reportOnFailure: true,
    },
  },
})
