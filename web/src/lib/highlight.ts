// Syntax highlight for code blocks that name their language. Prism and each
// language load only when a block needs them; an unknown language stays plain.
// The language is never guessed.
import type Prism from 'prismjs'

export interface Tok {
  k: string // keyword, string, comment, number, type, function, operator or plain; app.css colors them
  v: string
}

let core: Promise<typeof Prism> | undefined

function prism(): Promise<typeof Prism> {
  if (!core) {
    // manual: Prism must not look for code elements in the page on its own
    ;(globalThis as { Prism?: unknown }).Prism = { manual: true }
    core = import('prismjs').then((m) => m.default)
  }
  return core
}

// javascript, markup, css and clike come with prism itself
const load: Record<string, () => Promise<unknown>> = {
  bash: () => import('prismjs/components/prism-bash'),
  c: () => import('prismjs/components/prism-c'),
  cpp: () => load.c().then(() => import('prismjs/components/prism-cpp')),
  csharp: () => import('prismjs/components/prism-csharp'),
  dart: () => import('prismjs/components/prism-dart'),
  diff: () => import('prismjs/components/prism-diff'),
  docker: () => import('prismjs/components/prism-docker'),
  go: () => import('prismjs/components/prism-go'),
  graphql: () => import('prismjs/components/prism-graphql'),
  hcl: () => import('prismjs/components/prism-hcl'),
  ini: () => import('prismjs/components/prism-ini'),
  java: () => import('prismjs/components/prism-java'),
  json: () => import('prismjs/components/prism-json'),
  kotlin: () => import('prismjs/components/prism-kotlin'),
  lua: () => import('prismjs/components/prism-lua'),
  makefile: () => import('prismjs/components/prism-makefile'),
  markdown: () => import('prismjs/components/prism-markdown'),
  nginx: () => import('prismjs/components/prism-nginx'),
  php: () =>
    import('prismjs/components/prism-markup-templating').then(
      () => import('prismjs/components/prism-php'),
    ),
  powershell: () => import('prismjs/components/prism-powershell'),
  protobuf: () => import('prismjs/components/prism-protobuf'),
  python: () => import('prismjs/components/prism-python'),
  ruby: () => import('prismjs/components/prism-ruby'),
  rust: () => import('prismjs/components/prism-rust'),
  scala: () => load.java().then(() => import('prismjs/components/prism-scala')),
  sql: () => import('prismjs/components/prism-sql'),
  swift: () => import('prismjs/components/prism-swift'),
  toml: () => import('prismjs/components/prism-toml'),
  typescript: () => import('prismjs/components/prism-typescript'),
  yaml: () => import('prismjs/components/prism-yaml'),
}

const alias: Record<string, string> = {
  js: 'javascript',
  jsx: 'javascript',
  ts: 'typescript',
  tsx: 'typescript',
  py: 'python',
  golang: 'go',
  kt: 'kotlin',
  kts: 'kotlin',
  rs: 'rust',
  cs: 'csharp',
  'c#': 'csharp',
  'c++': 'cpp',
  h: 'c',
  hpp: 'cpp',
  rb: 'ruby',
  sh: 'bash',
  shell: 'bash',
  zsh: 'bash',
  console: 'bash',
  yml: 'yaml',
  md: 'markdown',
  html: 'markup',
  xml: 'markup',
  svg: 'markup',
  dockerfile: 'docker',
  proto: 'protobuf',
  make: 'makefile',
  ps1: 'powershell',
  pwsh: 'powershell',
  tf: 'hcl',
  terraform: 'hcl',
  jsonc: 'json',
}
const builtIn = ['javascript', 'markup', 'css', 'clike']

// Prism token types to the kinds app.css knows
const kinds: Record<string, string> = {
  keyword: 'keyword',
  important: 'keyword',
  atrule: 'keyword',
  tag: 'keyword',
  directive: 'keyword',
  string: 'string',
  'template-string': 'string',
  char: 'string',
  regex: 'string',
  'attr-value': 'string',
  url: 'string',
  comment: 'comment',
  prolog: 'comment',
  doctype: 'comment',
  cdata: 'comment',
  number: 'number',
  boolean: 'number',
  constant: 'number',
  'class-name': 'type',
  namespace: 'type',
  'attr-name': 'type',
  function: 'function',
  builtin: 'function',
  'function-variable': 'function',
  method: 'function',
  operator: 'operator',
}

// done keeps results, so a block drawn again gets its tokens at once instead of
// showing plain for a moment. ponytail: cleared when full, an lru if that shows
const done = new Map<string, Tok[] | null>()

// highlight splits code into tokens, or gives null for a language it does not know.
// A block seen before gets its tokens without a promise.
export function highlight(lang: string, code: string): Tok[] | null | Promise<Tok[] | null> {
  // ponytail: past 5,000 characters a block stays plain; prism can be slow on long input
  if (code.length > 5_000) return null
  const key = lang + '\n' + code
  if (done.has(key)) return done.get(key)!
  return tokens(lang, code).then((t) => {
    if (done.size >= 500) done.clear()
    done.set(key, t)
    return t
  })
}

async function tokens(lang: string, code: string): Promise<Tok[] | null> {
  lang = lang.toLowerCase()
  const name = Object.hasOwn(alias, lang) ? alias[lang] : lang
  if (!builtIn.includes(name) && !Object.hasOwn(load, name)) return null
  const p = await prism()
  if (Object.hasOwn(load, name)) await load[name]()
  const grammar = p.languages[name]
  if (!grammar) return null
  return flatten(p.tokenize(code, grammar), 'plain', [])
}

function flatten(stream: (string | Prism.Token)[], outer: string, out: Tok[]): Tok[] {
  for (const t of stream) {
    if (typeof t === 'string') {
      push(out, outer, t)
      continue
    }
    const k = kinds[t.type] ?? outer
    if (typeof t.content === 'string') push(out, k, t.content)
    else flatten(Array.isArray(t.content) ? t.content : [t.content], k, out)
  }
  return out
}

// neighbours of the same kind are joined
function push(out: Tok[], k: string, v: string) {
  const last = out.at(-1)
  if (last?.k === k) last.v += v
  else if (v) out.push({ k, v })
}
