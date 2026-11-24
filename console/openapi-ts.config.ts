import { defineConfig } from '@hey-api/openapi-ts';

export default defineConfig({
  input: '../api/openapi.json',
  output: {
    path: 'src/client',
  },
  plugins: [
    '@hey-api/typescript',
    '@hey-api/sdk',
    'zod',
    {
      name: '@hey-api/client-fetch',
    },
  ],
});
