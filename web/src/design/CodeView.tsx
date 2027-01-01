import { Component, lazy, Suspense, type ReactNode } from 'react';
import { cn } from './cn';
import s from './CodeView.module.css';

/** Monaco code viewer chunk, loaded lazily on first mount. */
const MonacoCode = lazy(() => import('./editor/MonacoCode'));

const EXT_LANGUAGE: Record<string, { language: string; ext: string; prose?: boolean }> = {
  ts: { language: 'typescript', ext: 'ts' },
  tsx: { language: 'typescript', ext: 'tsx' },
  mts: { language: 'typescript', ext: 'ts' },
  cts: { language: 'typescript', ext: 'ts' },
  js: { language: 'javascript', ext: 'js' },
  jsx: { language: 'javascript', ext: 'jsx' },
  mjs: { language: 'javascript', ext: 'js' },
  cjs: { language: 'javascript', ext: 'js' },
  json: { language: 'json', ext: 'json' },
  md: { language: 'markdown', ext: 'md', prose: true },
  mdx: { language: 'markdown', ext: 'md', prose: true },
  yaml: { language: 'yaml', ext: 'yaml' },
  yml: { language: 'yaml', ext: 'yaml' },
  css: { language: 'css', ext: 'css' },
  html: { language: 'html', ext: 'html' },
  sh: { language: 'shell', ext: 'sh' },
  bash: { language: 'shell', ext: 'sh' },
  zsh: { language: 'shell', ext: 'sh' },
  go: { language: 'go', ext: 'go' },
  py: { language: 'python', ext: 'py' },
  sql: { language: 'sql', ext: 'sql' },
  toml: { language: 'ini', ext: 'ini' },
  ini: { language: 'ini', ext: 'ini' },
};

export function languageOfPath(path?: string, explicit?: string): { language: string; ext: string; prose: boolean } {
  if (explicit) return { language: explicit, ext: explicit, prose: explicit === 'markdown' };
  const ext = path ? /\.([a-z0-9]+)$/i.exec(path)?.[1]?.toLowerCase() : undefined;
  const hit = ext ? EXT_LANGUAGE[ext] : undefined;
  if (hit) return { language: hit.language, ext: hit.ext, prose: !!hit.prose };
  return { language: 'plaintext', ext: 'txt', prose: false };
}

export interface CodeViewProps {
  /** Accessible name for the code region. */
  label: string;
  /** Source text to display. */
  value: string;
  /** Optional file path used to infer Monaco language and syntax rules. */
  path?: string;
  /** Optional explicit Monaco language id overriding path inference. */
  language?: string;
  /** Visible height in lines (default 22). */
  lines?: number;
  /** Soft-wrap long lines (defaults to true for Markdown, false for code). */
  wrap?: boolean;
  /** Omit outer border/radius when mounted inside a framed workbench pane. */
  frameless?: boolean;
}

/**
 * An atom: a read-only Monaco code viewer with syntax highlighting, line
 * numbers, and code folding, backed by a plain `<pre>` fallback while the
 * Monaco chunk loads or in headless environments without workers.
 */
export function CodeView({ label, value, path, language, lines = 22, wrap, frameless }: CodeViewProps) {
  const info = languageOfPath(path, language);
  const shouldWrap = wrap ?? info.prose;
  const hasWorkers = typeof window !== 'undefined' && typeof Worker !== 'undefined';
  const plain = (
    <pre className={cn(s.plain, shouldWrap && s.wrap, frameless && s.frameless)} aria-label={label}>
      <code>{value}</code>
    </pre>
  );
  if (!hasWorkers) return plain;
  return (
    <EditorBoundary fallback={plain}>
      <Suspense fallback={plain}>
        <MonacoCode
          label={label}
          value={value}
          language={info.language}
          ext={info.ext}
          lines={lines}
          wrap={shouldWrap}
          frameless={frameless}
        />
      </Suspense>
    </EditorBoundary>
  );
}

class EditorBoundary extends Component<{ fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() { return { failed: true }; }
  componentDidCatch(e: unknown) { console.warn('[kit] the code viewer did not load; using plain pre', e); }
  render() { return this.state.failed ? this.props.fallback : this.props.children; }
}
