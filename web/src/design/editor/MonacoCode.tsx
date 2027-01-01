// Read-only Monaco code viewer for bundle sources, prompts, and manifests.
// Loaded lazily by CodeView so initial console paint never waits on Monaco.
import Editor from '@monaco-editor/react';
import { useEffect, useId, useRef, useState } from 'react';
import { cn } from '../cn';
import { monaco } from './monacoSetup';
import { kitTheme } from './theme';
import s from './MonacoCode.module.css';

export interface MonacoCodeProps {
  value: string;
  language: string;
  ext: string;
  lines: number;
  wrap: boolean;
  frameless?: boolean;
  label: string;
}

let tsConfigured = false;
function configureSourceDefaults() {
  if (tsConfigured) return;
  tsConfigured = true;
  // Bundle sources import external SDK modules that are not loaded into the
  // browser worker's virtual filesystem; keep full syntax/AST highlighting
  // without false unresolved-module squiggles.
  const ts = monaco.typescript;
  ts.typescriptDefaults.setDiagnosticsOptions({
    noSemanticValidation: true,
    noSyntaxValidation: false,
  });
  ts.javascriptDefaults.setDiagnosticsOptions({
    noSemanticValidation: true,
    noSyntaxValidation: false,
  });
  ts.typescriptDefaults.setCompilerOptions({
    target: ts.ScriptTarget.ESNext,
    module: ts.ModuleKind.ESNext,
    jsx: ts.JsxEmit.ReactJSX,
    allowNonTsExtensions: true,
  });
}

export default function MonacoCode({ value, language, ext, lines, wrap, frameless, label }: MonacoCodeProps) {
  const id = useId().replace(/[^a-zA-Z0-9]/g, '');
  const modelUri = `inmemory://arbor-kit/code-${id}.${ext}`;
  const host = useRef<HTMLDivElement>(null);
  const [theme, setTheme] = useState<string>();

  useEffect(() => {
    configureSourceDefaults();
    const sync = () => {
      if (host.current) setTheme(kitTheme(monaco, host.current));
    };
    sync();
    if (typeof MutationObserver === 'undefined' || typeof document === 'undefined') return undefined;
    const obs = new MutationObserver(sync);
    obs.observe(document.documentElement, { attributes: true, attributeFilter: ['data-scheme', 'data-edition'] });
    return () => obs.disconnect();
  }, []);

  const height = `calc(${lines} * 1.5em + 1.25em)`;
  return (
    <div ref={host} className={cn(s.frame, frameless && s.frameless)} aria-label={label}>
      <Editor
        height={height}
        language={language}
        path={modelUri}
        value={value}
        theme={theme}
        options={{
          readOnly: true,
          domReadOnly: true,
          minimap: { enabled: false },
          lineNumbers: 'on',
          lineNumbersMinChars: 3,
          folding: true,
          glyphMargin: false,
          scrollBeyondLastLine: false,
          renderLineHighlight: 'line',
          fontSize: 12,
          tabSize: 2,
          wordWrap: wrap ? 'on' : 'off',
          automaticLayout: true,
          overviewRulerLanes: 0,
          padding: { top: 10, bottom: 10 },
          scrollbar: { verticalScrollbarSize: 8, horizontalScrollbarSize: 8 },
          fixedOverflowWidgets: true,
          ariaLabel: label,
        }}
      />
    </div>
  );
}
