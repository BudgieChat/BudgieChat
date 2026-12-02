// Only what Prettier cannot do: blank lines between the steps of a function.
// tsc checks the rest.
import stylistic from '@stylistic/eslint-plugin'
import parser from '@typescript-eslint/parser'

const blocks = ['if', 'for', 'while', 'switch', 'try', 'block-like']

export default [
  {
    files: ['src/core/**/*.ts', 'test/**/*.ts'],
    languageOptions: { parser },
    plugins: { '@stylistic': stylistic },
    rules: {
      '@stylistic/padding-line-between-statements': [
        'error',
        { blankLine: 'always', prev: '*', next: blocks },
        { blankLine: 'always', prev: blocks, next: '*' },
        { blankLine: 'always', prev: '*', next: 'return' },
        { blankLine: 'always', prev: ['const', 'let'], next: '*' },
        { blankLine: 'any', prev: ['const', 'let'], next: ['const', 'let'] },
      ],
    },
  },
]
