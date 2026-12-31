// Monaco's theme from the kit's roles. Monaco takes colours as hex, and the
// theme's roles are written in the theme's own colour space, so each role is
// read off the element (getComputedStyle) and drawn into a 1×1 canvas, whose
// pixel gives it in sRGB. Defined once per scheme, at the editor's mount.
import type { MonacoApi } from './monacoSetup';

/** A CSS colour as six hex digits (no leading mark), through a canvas pixel; undefined where there is no canvas. */
export function cssColorHex(value: string): string | undefined {
  if (!value.trim() || typeof document === 'undefined') return undefined;
  const canvas = document.createElement('canvas');
  canvas.width = 1;
  canvas.height = 1;
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  if (!ctx) return undefined;
  ctx.fillStyle = value;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
  // a role that is see-through (transparent) has no colour of its own here: the caller's fallback role stands
  if (a !== 255) return undefined;
  return [r, g, b].map((n) => (n ?? 0).toString(16).padStart(2, '0')).join('');
}

const role = (el: Element, name: string) => cssColorHex(getComputedStyle(el).getPropertyValue(name));

/** The theme's name for the element's scheme & edition, defined from its roles. */
export function kitTheme(m: MonacoApi, el: Element): string {
  const night = el.closest('[data-scheme="dark"]') !== null;
  const edition = el.closest('[data-edition]')?.getAttribute('data-edition') ?? 'corporate';
  const name = `arbor-kit-${edition}-${night ? 'night' : 'day'}`;
  const hex = (n: string, fallback: string) => role(el, n) ?? fallback;
  const c = (n: string, fallback: string) => `#${hex(n, fallback)}`;
  const t = (n: string, fallback: string) => hex(n, fallback);
  const inkFallback = night ? 'ffffff' : '000000';
  const paperFallback = night ? '000000' : 'ffffff';
  m.editor.defineTheme(name, {
    base: night ? 'vs-dark' : 'vs',
    inherit: true,
    rules: [
      { token: 'comment', foreground: t('--ink-mute', '808080'), fontStyle: 'italic' },
      { token: 'keyword', foreground: t('--lane-4', '808080') },
      { token: 'keyword.control', foreground: t('--lane-4', '808080') },
      { token: 'keyword.operator', foreground: t('--lane-4', '808080') },
      { token: 'storage', foreground: t('--lane-4', '808080') },
      { token: 'storage.type', foreground: t('--lane-4', '808080') },
      { token: 'type', foreground: t('--accent-ink', '808080') },
      { token: 'type.identifier', foreground: t('--accent-ink', '808080') },
      { token: 'identifier.function', foreground: t('--lane-2', '808080') },
      { token: 'entity.name.function', foreground: t('--lane-2', '808080') },
      { token: 'support.function', foreground: t('--lane-2', '808080') },
      { token: 'annotation', foreground: t('--lane-7', '808080') },
      { token: 'decorator', foreground: t('--lane-7', '808080') },
      { token: 'variable.predefined', foreground: t('--lane-7', '808080') },
      { token: 'string', foreground: t('--ok-ink', inkFallback) },
      { token: 'string.quote', foreground: t('--ok-ink', inkFallback) },
      { token: 'string.key.json', foreground: t('--accent-ink', inkFallback) },
      { token: 'string.value.json', foreground: t('--ok-ink', inkFallback) },
      { token: 'string.escape', foreground: t('--lane-6', '808080') },
      { token: 'regexp', foreground: t('--lane-6', '808080') },
      { token: 'attribute.name', foreground: t('--accent-ink', inkFallback) },
      { token: 'attribute.value', foreground: t('--ok-ink', inkFallback) },
      { token: 'tag', foreground: t('--lane-4', '808080') },
      { token: 'key', foreground: t('--accent-ink', inkFallback) },
      { token: 'number', foreground: t('--warn-ink', inkFallback) },
      { token: 'constant', foreground: t('--warn-ink', inkFallback) },
      { token: 'keyword.json', foreground: t('--warn-ink', inkFallback) },
      { token: 'keyword.md', foreground: t('--accent-ink', inkFallback), fontStyle: 'bold' },
      { token: 'markup.heading', foreground: t('--accent-ink', inkFallback), fontStyle: 'bold' },
      { token: 'string.md', foreground: t('--ok-ink', inkFallback) },
      { token: 'markup.inline.raw', foreground: t('--ok-ink', inkFallback) },
      { token: 'delimiter', foreground: t('--ink-soft', '808080') },
      { token: 'delimiter.bracket', foreground: t('--ink-soft', '808080') },
      { token: 'operator', foreground: t('--ink-soft', '808080') },
    ],
    colors: {
      'editor.background': c('--paper', paperFallback),
      'editor.foreground': c('--ink', inkFallback),
      'editorGutter.background': c('--paper', paperFallback),
      'editor.lineHighlightBackground': c('--paper-soft', paperFallback),
      'editor.selectionBackground': c('--accent-soft', paperFallback),
      'editor.inactiveSelectionBackground': c('--paper-deep', paperFallback),
      'editorIndentGuide.background1': c('--rule', '808080'),
      'editorIndentGuide.activeBackground1': c('--rule-strong', '808080'),
      'editorLineNumber.foreground': c('--ink-mute', '808080'),
      'editorLineNumber.activeForeground': c('--ink-soft', '808080'),
      'editorCursor.foreground': c('--accent', '808080'),
      // the suggest and hover widgets: a lifted sheet of the paper, the selection the deeper paper, not Monaco's blue
      'editorWidget.background': c('--paper-float', paperFallback),
      'editorWidget.border': c('--rule', '808080'),
      'editorSuggestWidget.background': c('--paper-float', paperFallback),
      'editorSuggestWidget.border': c('--rule', '808080'),
      'editorSuggestWidget.foreground': c('--ink', inkFallback),
      'editorSuggestWidget.selectedBackground': c('--paper-deep', paperFallback),
      'editorSuggestWidget.selectedForeground': c('--ink', inkFallback),
      'editorSuggestWidget.selectedIconForeground': c('--ink', inkFallback),
      'editorSuggestWidget.highlightForeground': c('--accent-ink', '808080'),
      'editorSuggestWidget.focusHighlightForeground': c('--accent-ink', '808080'),
      'list.activeSelectionBackground': c('--paper-deep', paperFallback),
      'list.activeSelectionForeground': c('--ink', inkFallback),
      'list.hoverBackground': c('--paper-soft', paperFallback),
      'editorHoverWidget.background': c('--paper-float', paperFallback),
      'editorHoverWidget.border': c('--rule', '808080'),
      'editorHoverWidget.foreground': c('--ink', inkFallback),
    },
  });
  return name;
}
