import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createServer } from 'vite'

// Load the browser client with the same Vite substitutions as the app.
// No network listener, printer or additional test dependencies are needed.
for (const [name, api, page, expected] of [
  ['desktop default', undefined, 'http://wails.localhost/printers', 'ws://localhost:8080/ws'],
  ['custom desktop port', 'http://127.0.0.1:9876', 'http://wails.localhost/', 'ws://127.0.0.1:9876/ws'],
  ['development', undefined, 'http://localhost:5173/', 'ws://localhost:8080/ws'],
  ['Docker HTTP', '', 'http://host:8080/dashboard', 'ws://host:8080/ws'],
  ['Docker HTTPS', '', 'https://host/printers/1', 'wss://host/ws'],
  ['relative prefix', '/print', 'https://host/dashboard', 'wss://host/print/ws'],
  ['separate API', 'https://api.example.org:8443/print/', 'https://host/', 'wss://api.example.org:8443/print/ws'],
]) {
  test(name, async t => {
    const server = await createServer({
      configFile: false,
      envFile: false,
      server: { middlewareMode: true, hmr: false, watch: null },
      optimizeDeps: { noDiscovery: true },
      define: {
        'import.meta.env.DEV': name === 'development',
        'import.meta.env.VITE_API_URL': JSON.stringify(api) ?? 'undefined',
      },
    })
    t.after(() => server.close())
    const original = globalThis.WebSocket
    t.after(() => {
      globalThis.WebSocket = original
      delete globalThis.window
    })
    globalThis.window = { location: new URL(page) }
    let socket
    globalThis.WebSocket = class {
      static OPEN = 1
      constructor(url) {
        this.url = String(url)
        socket = this
      }
    }

    // Server rendering skips effects. Exercise the hook's public connect
    // callback explicitly, including its real React Query cache writes.
    const { useWebSocket } = await server.ssrLoadModule('/src/hooks/useWebSocket.ts')
    const client = new QueryClient()
    t.after(() => client.clear())
    let connect
    function Probe() {
      connect = useWebSocket().reconnect
      return null
    }
    renderToStaticMarkup(createElement(QueryClientProvider, { client }, createElement(Probe)))
    connect()
    assert.equal(socket.url, expected)
    const fleet = ['printer-states']
    const printer = [...fleet, 'one']
    const other = { printer_id: 'two', status: 'idle' }
    client.setQueryData(fleet, { two: other })
    socket.onopen()
    assert.equal(client.getQueryState(fleet).isInvalidated, true)
    const data = { printer_id: 'one', status: 'printing' }
    socket.onmessage({ data: JSON.stringify({ type: 'printer_state_updated', data }) })
    assert.deepEqual(client.getQueryData(fleet), { one: data, two: other })
    assert.deepEqual(client.getQueryData(printer), data)
  })
}
