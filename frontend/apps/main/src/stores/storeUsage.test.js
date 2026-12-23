import { describe, expect, it } from 'vitest'

const sources = import.meta.glob(['../**/*.vue', '../**/*.js', '!../**/*.test.js'], {
  query: '?raw',
  import: 'default',
  eager: true
})

// Names each store offers, by the name of its composable. Setup stores list them in their return;
// the ones with state and actions declare them anywhere in the file.
const stores = {}
for (const source of Object.values(sources)) {
  for (const [, name, options] of source.matchAll(/export const (use\w+Store)\s*=\s*defineStore\([^,]+,\s*(\{)?/g)) {
    stores[name] = new Set((options ? source : source.slice(source.lastIndexOf('return {'))).match(/\w+/g))
  }
}

describe('store usage', () => {
  // A merge can remove or rename a store function that our components still call.
  it('components only use what the stores return', () => {
    const missing = []
    for (const [path, source] of Object.entries(sources)) {
      for (const [, variable, store] of source.matchAll(/const (\w+)\s*=\s*(use\w+Store)\(/g)) {
        for (const [, name] of source.matchAll(new RegExp(`(?<![\\w.])${variable}\\??\\.(\\w+)`, 'g'))) {
          if (stores[store] && !stores[store].has(name) && !name.startsWith('$')) missing.push(`${path}: ${store}.${name}`)
        }
      }
    }
    expect(Object.keys(stores).length).toBeGreaterThan(5)
    expect(missing).toEqual([])
  })
})
