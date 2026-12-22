import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';

function getNodeModulePackageName(id: string): string | null {
  const normalized = id.replace(/\\/g, '/');
  const marker = '/node_modules/';
  const lastIdx = normalized.lastIndexOf(marker);
  if (lastIdx === -1) return null;
  const rest = normalized.slice(lastIdx + marker.length);
  const parts = rest.split('/');
  if (parts.length === 0) return null;
  const first = parts[0];
  if (!first) return null;
  if (first.startsWith('@') && parts[1]) {
    return `${first}/${parts[1]}`;
  }
  return first;
}

const REACT_PACKAGES = new Set([
  'react',
  'react-dom',
  'scheduler',
  'react-router',
  'react-router-dom',
]);

const QUERY_PACKAGES = new Set(['@tanstack/react-query', '@tanstack/query-core']);

const RADIX_SUPPORT_PACKAGES = new Set([
  'aria-hidden',
  'detect-node-es',
  'focus-lock',
  'get-nonce',
  'react-remove-scroll',
  'react-remove-scroll-bar',
  'react-style-singleton',
  'tabbable',
  'use-callback-ref',
  'use-sidecar',
]);

export default defineConfig({
  base: '/',
  plugins: [react(), tailwindcss()],
  build: {
    // Keep the browser targets used by Vite 6 for JS and CSS transforms.
    target: ['es2020', 'edge88', 'firefox78', 'chrome87', 'safari14'],
    rollupOptions: {
      output: {
        manualChunks(id) {
          const pkg = getNodeModulePackageName(id);
          if (!pkg) return undefined;
          if (REACT_PACKAGES.has(pkg)) return 'vendor-react';
          if (QUERY_PACKAGES.has(pkg)) return 'vendor-query';
          if (pkg === 'lucide-react') return 'vendor-icons';
          if (pkg === 'simple-icons') return 'vendor-brand-icons';
          if (pkg === 'zod') return 'vendor-zod';
          if (
            pkg.startsWith('@radix-ui/') ||
            pkg.startsWith('@floating-ui/') ||
            RADIX_SUPPORT_PACKAGES.has(pkg)
          ) {
            return 'vendor-radix';
          }
          return undefined;
        },
      },
    },
  },
  server: {
    proxy: {
      '/api': 'http://localhost:8080',
      '/repository': 'http://localhost:8080',
      '/browse/': 'http://localhost:8080',
    },
  },
});
