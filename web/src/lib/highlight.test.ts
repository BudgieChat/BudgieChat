import { expect, it } from 'vitest'
import { highlight } from './highlight'

it('splits code into kinds and keeps every character', async () => {
  const code = 'func main() { x := "s" // hi\n}'
  const toks = (await highlight('golang', code))!
  expect(toks.map((t) => t.v).join('')).toBe(code)
  const kind = (v: string) => toks.find((t) => t.v.trim() === v)?.k
  expect([kind('func'), kind('main'), kind(':='), kind('"s"'), kind('// hi')]).toEqual([
    'keyword',
    'function',
    'operator',
    'string',
    'comment',
  ])
  toks.forEach((t, i) => i > 0 && expect(t.k).not.toBe(toks[i - 1].k))
})

it('loads dependencies first and leaves unknown languages plain', async () => {
  expect(await highlight('c++', 'int x = 1;')).not.toBeNull()
  expect(await highlight('PHP', '<?php echo 1;')).not.toBeNull()
  expect(await highlight('js', 'let x')).not.toBeNull()
  expect(await highlight('nosuchlang', 'x')).toBeNull()
  // the second time there is no promise, so nothing flashes plain
  expect(highlight('js', 'let x')).not.toBeInstanceOf(Promise)
  expect(await highlight('extend', 'x')).toBeNull()
  expect(await highlight('constructor', 'x')).toBeNull()
})

// Past 5,000 characters a block stays plain
it('colors a block of 5,000 characters and leaves 5,001 plain', async () => {
  const at = (n: number) => '1;'.repeat(n / 2).padEnd(n, ' ')
  expect(at(5_000)).toHaveLength(5_000)
  expect(await highlight('js', at(5_000))).not.toBeNull()
  const over = highlight('js', at(5_000) + 'x')
  // plain at once, no promise to wait for
  expect(over).toBeNull()
  expect(highlight('js', 'x'.repeat(20_001))).toBeNull()
  expect(highlight('js', 'x'.repeat(19_999))).toBeNull()
})
