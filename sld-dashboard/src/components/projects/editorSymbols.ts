export interface EditorSymbol {
  name: string;
  kind: "class" | "function" | "method" | "type" | "heading" | "key" | "route";
  line: number;
  detail?: string;
}

export interface EditorPrefs {
  fontSize: number;
  wordWrap: boolean;
  minimap: boolean;
  rainbowBrackets: boolean;
  tabSize: 2 | 4;
  lineNumbers: "on" | "relative" | "off";
  renderWhitespace: "none" | "boundary" | "all";
}

const PREFS_KEY = "sld_files_editor_prefs";

export const DEFAULT_EDITOR_PREFS: EditorPrefs = {
  fontSize: 13,
  wordWrap: true,
  minimap: false,
  rainbowBrackets: true,
  tabSize: 2,
  lineNumbers: "on",
  renderWhitespace: "none",
};

export function loadEditorPrefs(): EditorPrefs {
  try {
    const raw = localStorage.getItem(PREFS_KEY);
    if (!raw) return DEFAULT_EDITOR_PREFS;
    const parsed = JSON.parse(raw) as Partial<EditorPrefs>;
    return {
      fontSize:
        typeof parsed.fontSize === "number" && parsed.fontSize >= 10 && parsed.fontSize <= 22
          ? parsed.fontSize
          : DEFAULT_EDITOR_PREFS.fontSize,
      wordWrap: typeof parsed.wordWrap === "boolean" ? parsed.wordWrap : DEFAULT_EDITOR_PREFS.wordWrap,
      minimap: typeof parsed.minimap === "boolean" ? parsed.minimap : DEFAULT_EDITOR_PREFS.minimap,
      rainbowBrackets:
        typeof parsed.rainbowBrackets === "boolean"
          ? parsed.rainbowBrackets
          : DEFAULT_EDITOR_PREFS.rainbowBrackets,
      tabSize: parsed.tabSize === 4 ? 4 : 2,
      lineNumbers:
        parsed.lineNumbers === "relative" || parsed.lineNumbers === "off" ? parsed.lineNumbers : "on",
      renderWhitespace:
        parsed.renderWhitespace === "boundary" || parsed.renderWhitespace === "all"
          ? parsed.renderWhitespace
          : "none",
    };
  } catch {
    return DEFAULT_EDITOR_PREFS;
  }
}

export function saveEditorPrefs(prefs: EditorPrefs) {
  try {
    localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
  } catch {
    // Ignore storage quota errors
  }
}

/**
 * Extracts outline symbols for Go-to-Symbol (Ctrl+Shift+O) and active breadcrumb display.
 */
export function extractFileSymbols(content: string, language: string): EditorSymbol[] {
  if (!content) return [];
  const lines = content.split("\n");
  const out: EditorSymbol[] = [];
  const maxLines = Math.min(lines.length, 4000);

  for (let i = 0; i < maxLines; i++) {
    const line = lines[i];
    const ln = i + 1;

    if (language === "markdown") {
      const m = line.match(/^(#{1,4})\s+(.+?)\s*#*$/);
      if (m) out.push({ name: m[2], kind: "heading", line: ln, detail: `H${m[1].length}` });
      continue;
    }

    if (language === "json") {
      const m = line.match(/^\s{0,4}"([^"]+)"\s*:/);
      if (m) out.push({ name: m[1], kind: "key", line: ln });
      continue;
    }

    if (language === "yaml") {
      const m = line.match(/^([A-Za-z0-9_.-]+)\s*:/);
      if (m) out.push({ name: m[1], kind: "key", line: ln });
      continue;
    }

    if (language === "css" || language === "scss" || language === "less") {
      const m = line.match(/^\s*([.#@][A-Za-z0-9_-][^{,;]*)\s*\{/);
      if (m) out.push({ name: m[1].trim(), kind: "key", line: ln });
      continue;
    }

    if (language === "go") {
      const fn = line.match(/^func\s+(?:\(([^)]+)\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(/);
      if (fn) {
        out.push({
          name: fn[2],
          kind: fn[1] ? "method" : "function",
          line: ln,
          detail: fn[1] ? `(${fn[1].trim()})` : undefined,
        });
        continue;
      }
      const tp = line.match(/^type\s+([A-Za-z_][A-Za-z0-9_]*)\s+(struct|interface|[^\s{]+)/);
      if (tp) {
        out.push({ name: tp[1], kind: tp[2] === "struct" ? "class" : "type", line: ln, detail: tp[2] });
      }
      continue;
    }

    if (language === "php") {
      const cls = line.match(/^\s*(?:final\s+|abstract\s+)?(class|interface|trait|enum)\s+([A-Za-z_][A-Za-z0-9_]*)/);
      if (cls) {
        out.push({ name: cls[2], kind: cls[1] === "interface" ? "type" : "class", line: ln, detail: cls[1] });
        continue;
      }
      const fn = line.match(/^\s*(?:(?:public|protected|private|static|final|abstract)\s+)*function\s+&?([A-Za-z_][A-Za-z0-9_]*)\s*\(/);
      if (fn) {
        out.push({ name: fn[1], kind: "method", line: ln });
        continue;
      }
      const rt = line.match(/Route::(get|post|put|patch|delete|any|resource|apiResource)\(\s*['"]([^'"]+)['"]/i);
      if (rt) {
        out.push({ name: `${rt[1].toUpperCase()} ${rt[2]}`, kind: "route", line: ln });
      }
      continue;
    }

    if (language === "ruby") {
      const cls = line.match(/^\s*(class|module)\s+([A-Za-z_][A-Za-z0-9_:]*)/);
      if (cls) {
        out.push({ name: cls[2], kind: "class", line: ln, detail: cls[1] });
        continue;
      }
      const fn = line.match(/^\s*def\s+(?:self\.)?([A-Za-z_][A-Za-z0-9_?!]*)/);
      if (fn) out.push({ name: fn[1], kind: "method", line: ln });
      continue;
    }

    if (language === "python") {
      const cls = line.match(/^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)/);
      if (cls) {
        out.push({ name: cls[1], kind: "class", line: ln });
        continue;
      }
      const fn = line.match(/^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)/);
      if (fn) out.push({ name: fn[1], kind: line.startsWith(" ") ? "method" : "function", line: ln });
      continue;
    }

    // JS / TS / JSX / TSX / generic fallback
    const cls = line.match(/^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][A-Za-z0-9_$]*)/);
    if (cls) {
      out.push({ name: cls[1], kind: "class", line: ln });
      continue;
    }
    const iface = line.match(/^\s*(?:export\s+)?(interface|type|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)/);
    if (iface) {
      out.push({ name: iface[2], kind: "type", line: ln, detail: iface[1] });
      continue;
    }
    const fn = line.match(/^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*[<(]/);
    if (fn) {
      out.push({ name: fn[1], kind: "function", line: ln });
      continue;
    }
    const arrow = line.match(
      /^\s*(?:export\s+)?const\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>/,
    );
    if (arrow) {
      out.push({ name: arrow[1], kind: "function", line: ln });
    }
  }

  return out;
}

