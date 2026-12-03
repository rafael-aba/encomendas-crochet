import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    // `make web-dev` runs Vite on :5173; API calls go to the Go server.
    proxy: { '/api': 'http://127.0.0.1:8080' },
  },
  build: {
    // The build goes straight into the backend, where backend/web/embed.go
    // embeds it into the Go binary (Go can only embed files inside its own
    // module). emptyOutDir must be explicit for a folder outside frontend/.
    outDir: '../backend/web/dist',
    emptyOutDir: true,
  },
})
