import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  plugins: [react()],
  clearScreen: false,
  resolve: { dedupe: ['react', 'react-dom', 'react-router', 'react-router-dom', 'lucide-react'] },
  server: {
    port: 1420,
    strictPort: true,
    host: process.env.TAURI_DEV_HOST || '127.0.0.1',
    watch: { ignored: ['**/src-tauri/**'] },
    fs: { allow: [fileURLToPath(new URL('../..', import.meta.url))] },
  },
  build: { target: ['es2022', 'safari15'] },
});
