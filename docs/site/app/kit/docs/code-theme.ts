const paint = (foreground: string, ...scope: string[]) => ({ scope, settings: { foreground } })

/** The colours of code in every site. They are the tokens of the kit, so one theme serves light and dark. */
export const codeTheme = {
  name: 'kit',
  type: 'light' as const,
  colors: { 'editor.background': '#00000000', 'editor.foreground': 'var(--fg)' },
  tokenColors: [
    paint('var(--code-quiet)', 'comment', 'punctuation', 'meta.brace', 'keyword.operator'),
    paint('var(--code-text)', 'string', 'constant', 'markup.inline.raw'),
    paint('var(--code-word)', 'keyword', 'storage', 'entity.name.tag'),
    paint(
      'var(--code-name)',
      'entity.name.function',
      'entity.name.command',
      'support.function',
      'entity.name.type',
      'support.type.property-name',
      'meta.object-literal.key',
    ),
  ],
}

/** Shiki asks for one theme per scheme. */
export const codeThemes = { light: codeTheme, dark: codeTheme }
