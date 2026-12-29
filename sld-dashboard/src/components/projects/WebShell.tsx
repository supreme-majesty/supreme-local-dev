import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, forwardRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { Terminal as XTerm, type ILink } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import {
  CheckSquare,
  ChevronDown,
  ChevronUp,
  ClipboardPaste,
  Copy,
  CornerDownLeft,
  Maximize2,
  Minimize2,
  Minus,
  Play,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Terminal as TerminalIcon,
  Trash2,
  X,
} from "lucide-react";
import { v2, type ProjectView, type ShellSuggestion } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface Props {
  project: ProjectView;
  compact?: boolean;
  onOpenFileInDashboard?: (path: string, line?: number) => void;
}

type ConnState = "connecting" | "connected" | "disconnected" | "error";

interface ShellTab {
  id: string;
  label: string;
  container: string;
  sessionKey: number;
  connState: ConnState;
}

interface SearchMatch {
  line: number;
  start: number;
  length: number;
}

interface ContextMenuState {
  x: number;
  y: number;
  hasSelection: boolean;
}

interface TerminalHandle {
  send: (text: string) => void;
  pasteText: (text: string) => void;
  focus: () => void;
  clear: () => void;
  selectAll: () => void;
  clearSelection: () => void;
  hasSelection: () => boolean;
  copySelection: () => Promise<boolean>;
  copySelectionOrBuffer: () => Promise<boolean>;
  copyBuffer: () => Promise<boolean>;
  fit: () => void;
  findMatches: (query: string) => SearchMatch[];
  highlightMatch: (match: SearchMatch) => void;
}

const URL_RE = /https?:\/\/[^\s"'<>)\]]+/g;
// Matches common stack-trace & compiler file:line paths (PHP, Laravel, Rails, Node, TS, Go, Python).
const FILE_LINE_RE =
  /(?:^|[\s([{"'])((?:\/app\/|\/var\/www\/html\/)?(?:[a-zA-Z0-9_.-]+\/)+[a-zA-Z0-9_.-]+\.(?:php|rb|ts|tsx|js|jsx|mjs|cjs|vue|svelte|py|go|blade\.php|erb|css|scss|json|yaml|yml|sql|env|md))(?::(\d+))?(?=$|[\s)\]}"',;])/g;

const CATEGORY_STYLE: Record<string, string> = {
  history: "bg-slate-500/15 text-slate-300 border-slate-500/30",
  task: "bg-blue-500/15 text-blue-300 border-blue-500/30",
  artisan: "bg-rose-500/15 text-rose-300 border-rose-500/30",
  composer: "bg-amber-500/15 text-amber-300 border-amber-500/30",
  npm: "bg-emerald-500/15 text-emerald-300 border-emerald-500/30",
  rails: "bg-red-500/15 text-red-300 border-red-500/30",
  python: "bg-yellow-500/15 text-yellow-300 border-yellow-500/30",
  go: "bg-cyan-500/15 text-cyan-300 border-cyan-500/30",
  make: "bg-purple-500/15 text-purple-300 border-purple-500/30",
  database: "bg-indigo-500/15 text-indigo-300 border-indigo-500/30",
  redis: "bg-orange-500/15 text-orange-300 border-orange-500/30",
  nginx: "bg-teal-500/15 text-teal-300 border-teal-500/30",
  git: "bg-fuchsia-500/15 text-fuchsia-300 border-fuchsia-500/30",
  system: "bg-zinc-500/15 text-zinc-300 border-zinc-500/30",
};

function historyKey(projectId: string) {
  return `sld_shell_history_${projectId}`;
}

function loadShellHistory(projectId: string): string[] {
  try {
    const raw = localStorage.getItem(historyKey(projectId));
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      return parsed.filter((x): x is string => typeof x === "string" && x.trim().length > 0).slice(0, 40);
    }
  } catch {
    // Ignore corrupt localStorage
  }
  return [];
}

function saveShellHistory(projectId: string, items: string[]) {
  try {
    localStorage.setItem(historyKey(projectId), JSON.stringify(items.slice(0, 40)));
  } catch {
    // Ignore quota errors
  }
}

function looksSensitive(cmd: string): boolean {
  return /(?:password|passwd|secret|token|api[_-]?key|mysql_pwd|pgpassword)\s*=\s*\S+/i.test(cmd);
}

/**
 * Copies text to clipboard using Clipboard API when available, falling back
 * to a hidden textarea + execCommand('copy') so Copy works on non-HTTPS hosts too.
 */
async function copyTextToClipboard(text: string): Promise<boolean> {
  if (!text) return false;
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to legacy textarea copy
  }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.left = "-9999px";
    ta.style.top = "0";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

async function readClipboardText(): Promise<string | null> {
  try {
    if (navigator.clipboard?.readText) {
      return await navigator.clipboard.readText();
    }
  } catch {
    return null;
  }
  return null;
}

async function openFileInIDE(projectId: string, filePath: string, line?: number) {
  const res = await fetch("/api/system/open-editor", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      project: projectId,
      path: filePath,
      line: line || 0,
    }),
  });
  if (!res.ok) return;
  const data = (await res.json()) as { url?: string };
  if (data?.url) {
    window.location.href = data.url;
  }
}

/**
 * Single live PTY terminal instance backed by xterm.js + WebSocket.
 * Kept mounted across tab switches so long-running processes, watchers,
 * and scrollback stay alive.
 */
const TerminalSession = forwardRef<
  TerminalHandle,
  {
    projectId: string;
    container: string;
    sessionKey: number;
    fontSize: number;
    visible: boolean;
    onStateChange: (state: ConnState) => void;
    onCommandSubmitted: (cmd: string) => void;
    onOpenSearch: () => void;
    onFocusCommandBar: () => void;
    onContextMenuRequest: (x: number, y: number, hasSelection: boolean) => void;
    onCopied: (label?: string) => void;
    onPasteBlocked: () => void;
    onOpenFileLink?: (path: string, line: number | undefined, openExternal: boolean) => void;
  }
>(function TerminalSession(
  {
    projectId,
    container,
    sessionKey,
    fontSize,
    visible,
    onStateChange,
    onCommandSubmitted,
    onOpenSearch,
    onFocusCommandBar,
    onContextMenuRequest,
    onCopied,
    onPasteBlocked,
    onOpenFileLink,
  },
  ref,
) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<XTerm | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const inputLineRef = useRef("");

  const callbacksRef = useRef({
    onStateChange,
    onCommandSubmitted,
    onOpenSearch,
    onFocusCommandBar,
    onContextMenuRequest,
    onCopied,
    onPasteBlocked,
    onOpenFileLink,
  });
  useEffect(() => {
    callbacksRef.current = {
      onStateChange,
      onCommandSubmitted,
      onOpenSearch,
      onFocusCommandBar,
      onContextMenuRequest,
      onCopied,
      onPasteBlocked,
      onOpenFileLink,
    };
  }, [
    onStateChange,
    onCommandSubmitted,
    onOpenSearch,
    onFocusCommandBar,
    onContextMenuRequest,
    onCopied,
    onPasteBlocked,
    onOpenFileLink,
  ]);

  const sendBytes = useCallback((text: string) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(new TextEncoder().encode(text));
    }
  }, []);

  const fitAndResize = useCallback(() => {
    const fit = fitRef.current;
    const term = termRef.current;
    const ws = wsRef.current;
    if (!fit || !term) return;
    try {
      fit.fit();
    } catch {
      return;
    }
    if (ws && ws.readyState === WebSocket.OPEN) {
      const cols = Math.max(20, Math.min(400, term.cols));
      const rows = Math.max(5, Math.min(150, term.rows));
      ws.send(JSON.stringify({ type: "resize", cols, rows }));
    }
  }, []);

  useImperativeHandle(
    ref,
    () => ({
      send: (text: string) => sendBytes(text),
      pasteText: (text: string) => {
        if (!text) return;
        const term = termRef.current;
        if (term) {
          term.paste(text);
          term.focus();
        } else {
          sendBytes(text);
        }
      },
      focus: () => termRef.current?.focus(),
      clear: () => termRef.current?.clear(),
      selectAll: () => termRef.current?.selectAll(),
      clearSelection: () => termRef.current?.clearSelection(),
      hasSelection: () => Boolean(termRef.current?.hasSelection()),
      fit: () => fitAndResize(),
      copySelection: async () => {
        const term = termRef.current;
        if (!term) return false;
        const sel = term.getSelection();
        if (!sel) return false;
        const ok = await copyTextToClipboard(sel);
        if (ok) term.clearSelection();
        return ok;
      },
      copyBuffer: async () => {
        const term = termRef.current;
        if (!term) return false;
        const buf = term.buffer.active;
        const lines: string[] = [];
        for (let i = 0; i < buf.length; i++) {
          const line = buf.getLine(i);
          if (line) lines.push(line.translateToString(true));
        }
        const text = lines.join("\n").trimEnd();
        if (!text) return false;
        return copyTextToClipboard(text);
      },
      copySelectionOrBuffer: async () => {
        const term = termRef.current;
        if (!term) return false;
        const sel = term.getSelection();
        if (sel) {
          return copyTextToClipboard(sel);
        }
        const buf = term.buffer.active;
        const lines: string[] = [];
        for (let i = 0; i < buf.length; i++) {
          const line = buf.getLine(i);
          if (line) lines.push(line.translateToString(true));
        }
        const text = lines.join("\n").trimEnd();
        if (!text) return false;
        return copyTextToClipboard(text);
      },
      findMatches: (query: string) => {
        const term = termRef.current;
        const q = query.trim().toLowerCase();
        if (!term || !q) return [];
        const buf = term.buffer.active;
        const matches: SearchMatch[] = [];
        for (let y = 0; y < buf.length; y++) {
          const line = buf.getLine(y)?.translateToString(true);
          if (!line) continue;
          const lower = line.toLowerCase();
          let pos = 0;
          while ((pos = lower.indexOf(q, pos)) !== -1) {
            matches.push({ line: y, start: pos, length: q.length });
            pos += Math.max(1, q.length);
            if (matches.length >= 500) return matches;
          }
        }
        return matches;
      },
      highlightMatch: (match: SearchMatch) => {
        const term = termRef.current;
        if (!term) return;
        term.scrollToLine(Math.max(0, match.line - Math.floor(term.rows / 3)));
        term.select(match.start, match.line, match.length);
      },
    }),
    [fitAndResize, sendBytes],
  );

  const fontSizeRef = useRef(fontSize);
  useEffect(() => {
    fontSizeRef.current = fontSize;
  }, [fontSize]);

  // Live font-size updates without restarting the PTY.
  useEffect(() => {
    const term = termRef.current;
    if (!term) return;
    term.options.fontSize = fontSize;
    if (visible) {
      requestAnimationFrame(() => fitAndResize());
    }
  }, [fontSize, visible, fitAndResize]);

  // Refit & focus when tab becomes visible.
  useEffect(() => {
    if (!visible) return;
    const id = requestAnimationFrame(() => {
      fitAndResize();
      termRef.current?.focus();
    });
    return () => cancelAnimationFrame(id);
  }, [visible, fitAndResize]);

  useEffect(() => {
    if (!container || !hostRef.current) return;

    const term = new XTerm({
      cursorBlink: true,
      cursorStyle: "bar",
      fontSize: fontSizeRef.current,
      lineHeight: 1.25,
      fontFamily: '"JetBrains Mono", "Cascadia Code", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      scrollback: 10000,
      minimumContrastRatio: 4.5,
      allowProposedApi: false,
      theme: {
        background: "#090d16",
        foreground: "#e2e8f0",
        cursor: "#60a5fa",
        cursorAccent: "#090d16",
        selectionBackground: "#3b82f688",
        selectionInactiveBackground: "#3b82f644",
        black: "#1e293b",
        red: "#f87171",
        green: "#4ade80",
        yellow: "#facc15",
        blue: "#60a5fa",
        magenta: "#c084fc",
        cyan: "#22d3ee",
        white: "#f1f5f9",
        brightBlack: "#64748b",
        brightRed: "#fca5a5",
        brightGreen: "#86efac",
        brightYellow: "#fde047",
        brightBlue: "#93c5fd",
        brightMagenta: "#d8b4fe",
        brightCyan: "#67e8f9",
        brightWhite: "#ffffff",
      },
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(hostRef.current);
    try {
      fit.fit();
    } catch {
      // Container may be hidden briefly on mount
    }
    termRef.current = term;
    fitRef.current = fit;

    // Clickable http(s) URLs + file:line paths (opens directly in your configured IDE!).
    const linkProvider = term.registerLinkProvider({
      provideLinks(bufferLineNumber, callback) {
        const line = term.buffer.active.getLine(bufferLineNumber - 1)?.translateToString(true);
        if (!line) {
          callback(undefined);
          return;
        }
        const links: ILink[] = [];

        URL_RE.lastIndex = 0;
        let um: RegExpExecArray | null;
        while ((um = URL_RE.exec(line)) !== null) {
          const urlText = um[0].replace(/[.,;:]+$/, "");
          links.push({
            range: {
              start: { x: um.index + 1, y: bufferLineNumber },
              end: { x: um.index + urlText.length, y: bufferLineNumber },
            },
            text: urlText,
            activate: () => {
              window.open(urlText, "_blank", "noopener,noreferrer");
            },
          });
        }

        FILE_LINE_RE.lastIndex = 0;
        let fm: RegExpExecArray | null;
        while ((fm = FILE_LINE_RE.exec(line)) !== null) {
          const filePath = fm[1];
          const lineNum = fm[2] ? Number(fm[2]) : undefined;
          const display = lineNum ? `${filePath}:${lineNum}` : filePath;
          const startIdx = fm.index + fm[0].indexOf(filePath);
          links.push({
            range: {
              start: { x: startIdx + 1, y: bufferLineNumber },
              end: { x: startIdx + display.length, y: bufferLineNumber },
            },
            text: display,
            activate: (ev) => {
              const normalized = filePath.replace(/^\/(?:app|var\/www\/html)\//, "");
              if (callbacksRef.current.onOpenFileLink) {
                callbacksRef.current.onOpenFileLink(normalized, lineNum, Boolean(ev?.shiftKey));
              } else {
                openFileInIDE(projectId, filePath, lineNum).catch(() => undefined);
              }
            },
          });
        }

        callback(links.length > 0 ? links : undefined);
      },
    });

    callbacksRef.current.onStateChange("connecting");
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    const params = new URLSearchParams({
      container,
      cols: String(Math.max(20, term.cols)),
      rows: String(Math.max(5, term.rows)),
    });
    const url = `${proto}//${window.location.host}/api/v2/projects/${encodeURIComponent(projectId)}/shell?${params}`;
    const ws = new WebSocket(url);
    ws.binaryType = "arraybuffer";
    wsRef.current = ws;

    const encoder = new TextEncoder();

    // Keyboard shortcuts:
    // - Ctrl+C / Cmd+C: copies selection when text is highlighted; otherwise sends SIGINT (^C)
    // - Ctrl+Shift+C: always copies selection (never sends SIGINT)
    // - Ctrl+V / Cmd+V: lets browser fire native paste into xterm's textarea (bracketed paste, works on HTTP & HTTPS)
    // - Ctrl+Shift+V: programmatic clipboard paste
    // - Ctrl+Shift+F: in-terminal search
    // - Ctrl+/: focus IntelliSense command bar
    term.attachCustomKeyEventHandler((ev) => {
      if (ev.type !== "keydown") return true;
      const mod = ev.ctrlKey || ev.metaKey;
      const key = ev.key.toLowerCase();

      if (mod && !ev.altKey && key === "c") {
        if (ev.shiftKey) {
          ev.preventDefault();
          const sel = term.getSelection();
          if (sel) {
            void copyTextToClipboard(sel).then((ok) => {
              if (ok) {
                term.clearSelection();
                callbacksRef.current.onCopied("Selection copied");
              }
            });
          }
          return false;
        }
        if (term.hasSelection()) {
          ev.preventDefault();
          const sel = term.getSelection();
          void copyTextToClipboard(sel).then((ok) => {
            if (ok) {
              term.clearSelection();
              callbacksRef.current.onCopied("Selection copied");
            }
          });
          return false;
        }
        // No selection: allow Ctrl+C to send SIGINT (^C) to the PTY.
        return true;
      }

      if (mod && !ev.altKey && key === "v") {
        if (ev.shiftKey) {
          ev.preventDefault();
          void readClipboardText().then((txt) => {
            if (txt === null) {
              callbacksRef.current.onPasteBlocked();
            } else if (txt.length > 0) {
              term.paste(txt);
            }
          });
          return false;
        }
        // Return false WITHOUT preventDefault so the browser triggers its native
        // 'paste' event into xterm's hidden textarea (zero double-paste, works on HTTP).
        return false;
      }

      if (ev.ctrlKey && ev.shiftKey && key === "f") {
        ev.preventDefault();
        ev.stopPropagation();
        callbacksRef.current.onOpenSearch();
        return false;
      }

      if (mod && ev.key === "/") {
        ev.preventDefault();
        callbacksRef.current.onFocusCommandBar();
        return false;
      }
      return true;
    });

    // Track user-typed commands cleanly for IntelliSense history.
    const onDataDisposable = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(encoder.encode(data));
      }
      if (data === "\r" || data === "\n") {
        const line = inputLineRef.current.trim();
        inputLineRef.current = "";
        if (line.length >= 2 && !looksSensitive(line)) {
          callbacksRef.current.onCommandSubmitted(line);
        }
      } else if (data === "\x7f" || data === "\b") {
        inputLineRef.current = inputLineRef.current.slice(0, -1);
      } else if (data === "\x03" || data === "\x15") {
        // Ctrl+C / Ctrl+U cancels current line
        inputLineRef.current = "";
      } else if (!data.startsWith("\x1b") && data.length < 256) {
        inputLineRef.current += data.replace(/[\r\n]/g, "");
      }
    });

    // Right-click opens our custom Copy/Paste/Select All context menu while preserving active selection.
    const hostEl = hostRef.current;
    const onContextMenu = (ev: MouseEvent) => {
      ev.preventDefault();
      ev.stopPropagation();
      callbacksRef.current.onContextMenuRequest(ev.clientX, ev.clientY, term.hasSelection());
    };
    hostEl.addEventListener("contextmenu", onContextMenu, true);

    // Smooth drag-selection auto-scroll when dragging near/past the bottom or top edge
    // (or using the mouse wheel while holding left-click to select off-screen output).
    let isDraggingSelect = false;
    let dragStartY = 0;
    let dragLastX = 0;
    let dragLastY = 0;
    let dragMoved = false;
    let synthMoveGuard = false;
    let edgeScrollTimer: number | null = null;

    const dispatchSelectionMove = (clientX: number, clientY: number) => {
      synthMoveGuard = true;
      try {
        document.dispatchEvent(
          new MouseEvent("mousemove", {
            clientX,
            clientY,
            bubbles: true,
            cancelable: true,
            buttons: 1,
          }),
        );
      } finally {
        synthMoveGuard = false;
      }
    };

    const stopDragSelect = () => {
      isDraggingSelect = false;
      dragMoved = false;
      if (edgeScrollTimer !== null) {
        window.clearInterval(edgeScrollTimer);
        edgeScrollTimer = null;
      }
    };

    const onHostMouseDown = (ev: MouseEvent) => {
      if (ev.button !== 0) return;
      isDraggingSelect = true;
      dragStartY = ev.clientY;
      dragLastX = ev.clientX;
      dragLastY = ev.clientY;
      dragMoved = false;
      if (edgeScrollTimer !== null) window.clearInterval(edgeScrollTimer);
      edgeScrollTimer = window.setInterval(() => {
        if (!isDraggingSelect || !dragMoved) return;
        const rect = hostEl.getBoundingClientRect();
        const bottomEdge = Math.min(rect.bottom, window.innerHeight);
        const topEdge = Math.max(rect.top, 0);

        // Near bottom edge (where cursor hits screen/container bottom and xterm's own _dragScroll returns 0)
        if (dragLastY >= bottomEdge - 28 && dragLastY > dragStartY + 8) {
          const dist = Math.max(1, dragLastY - (bottomEdge - 28));
          const step = dist > 20 ? 2 : 1;
          if (dragLastY <= rect.bottom + 2) {
            term.scrollLines(step);
            // Keep synthetic clientY just inside rect.bottom so xterm updates selectionEnd
            // to the newly scrolled bottom row without double-triggering its own _dragScroll.
            dispatchSelectionMove(dragLastX, rect.bottom - 2);
          }
        } else if (dragLastY <= topEdge + 24 && dragLastY < dragStartY - 8) {
          const dist = Math.max(1, topEdge + 24 - dragLastY);
          const step = dist > 20 ? -2 : -1;
          if (dragLastY >= rect.top - 2) {
            term.scrollLines(step);
            dispatchSelectionMove(dragLastX, rect.top + 2);
          }
        }
      }, 50);
    };

    const onWindowMouseMove = (ev: MouseEvent) => {
      if (!isDraggingSelect || synthMoveGuard) return;
      if ((ev.buttons & 1) === 0) {
        stopDragSelect();
        return;
      }
      dragLastX = ev.clientX;
      dragLastY = ev.clientY;
      if (Math.abs(ev.clientY - dragStartY) > 6) {
        dragMoved = true;
      }
    };

    const onWindowWheelWhileSelecting = () => {
      if (!isDraggingSelect) return;
      requestAnimationFrame(() => {
        if (isDraggingSelect) {
          dispatchSelectionMove(dragLastX, dragLastY);
        }
      });
    };

    hostEl.addEventListener("mousedown", onHostMouseDown);
    window.addEventListener("mousemove", onWindowMouseMove);
    window.addEventListener("mouseup", stopDragSelect);
    window.addEventListener("blur", stopDragSelect);
    window.addEventListener("wheel", onWindowWheelWhileSelecting, { passive: true });

    let disposed = false;

    ws.onopen = () => {
      if (disposed) return;
      callbacksRef.current.onStateChange("connected");
      term.focus();
      fitAndResize();
    };
    ws.onmessage = (event) => {
      if (disposed) return;
      if (event.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(event.data));
      } else if (typeof event.data === "string") {
        term.write(event.data);
      }
    };
    ws.onerror = () => {
      if (!disposed) callbacksRef.current.onStateChange("error");
    };
    ws.onclose = (ev) => {
      if (disposed) return;
      callbacksRef.current.onStateChange("disconnected");
      if (ev.reason) {
        term.writeln(`\r\n\x1b[90m[${ev.reason}]\x1b[0m`);
      } else {
        term.writeln("\r\n\x1b[90m[Connection closed — click Reconnect to start a new shell]\x1b[0m");
      }
    };

    const ro = new ResizeObserver(() => {
      if (!disposed) fitAndResize();
    });
    ro.observe(hostEl);

    return () => {
      disposed = true;
      stopDragSelect();
      ro.disconnect();
      hostEl.removeEventListener("contextmenu", onContextMenu, true);
      hostEl.removeEventListener("mousedown", onHostMouseDown);
      window.removeEventListener("mousemove", onWindowMouseMove);
      window.removeEventListener("mouseup", stopDragSelect);
      window.removeEventListener("blur", stopDragSelect);
      window.removeEventListener("wheel", onWindowWheelWhileSelecting);
      linkProvider.dispose();
      onDataDisposable.dispose();
      ws.close();
      wsRef.current = null;
      term.dispose();
      termRef.current = null;
      fitRef.current = null;
    };
  }, [projectId, container, sessionKey, fitAndResize]);

  return (
    <div
      className={cn("w-full h-full", !visible && "hidden")}
      aria-hidden={!visible}
    >
      <div ref={hostRef} className="w-full h-full" />
    </div>
  );
});

export function WebShell({ project, compact = false, onOpenFileInDashboard }: Props) {
  const { success, info } = useToast();
  const runningContainers = useMemo(
    () => (project.services ?? []).filter((s) => s.state === "running"),
    [project.services],
  );

  // Pick a sensible default container (prefer main app runtime over sidecars/workers).
  const defaultContainer = useMemo(() => {
    const preferred = runningContainers.find((s) => {
      const svc = s.service.toLowerCase();
      return (
        svc === "php" ||
        svc === "app" ||
        svc === "web" ||
        svc === "node" ||
        svc === "python" ||
        svc === "ruby" ||
        svc === "go" ||
        svc === "image" ||
        svc === "dockerfile" ||
        svc.startsWith("app-")
      );
    });
    return preferred?.name ?? runningContainers[0]?.name ?? "";
  }, [runningContainers]);

  const serviceNameFor = useCallback(
    (containerName: string) =>
      runningContainers.find((c) => c.name === containerName)?.service ?? "shell",
    [runningContainers],
  );

  const [tabs, setTabs] = useState<ShellTab[]>(() =>
    defaultContainer
      ? [
          {
            id: "tab-1",
            label: serviceNameFor(defaultContainer),
            container: defaultContainer,
            sessionKey: 0,
            connState: "connecting",
          },
        ]
      : [],
  );
  const [activeTabId, setActiveTabId] = useState<string>("tab-1");
  const [fontSize, setFontSize] = useState<number>(13);
  const [fullscreen, setFullscreen] = useState(false);

  // In-terminal search state
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [matches, setMatches] = useState<SearchMatch[]>([]);
  const [matchIdx, setMatchIdx] = useState(0);
  const searchInputRef = useRef<HTMLInputElement | null>(null);

  // IntelliSense command bar state
  const [intelQuery, setIntelQuery] = useState("");
  const [intelOpen, setIntelOpen] = useState(false);
  const [intelIdx, setIntelIdx] = useState(0);
  const [history, setHistory] = useState<string[]>(() => loadShellHistory(project.id));
  const intelInputRef = useRef<HTMLInputElement | null>(null);
  const intelWrapRef = useRef<HTMLDivElement | null>(null);

  // Custom right-click terminal context menu
  const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
  const contextMenuRef = useRef<HTMLDivElement | null>(null);

  const termRefs = useRef<Record<string, TerminalHandle | null>>({});

  // Dismiss terminal context menu on outside click, Escape, or window resize.
  useEffect(() => {
    if (!contextMenu) return;
    const onMouseDown = (e: MouseEvent) => {
      if (contextMenuRef.current && !contextMenuRef.current.contains(e.target as Node)) {
        setContextMenu(null);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setContextMenu(null);
        if (activeTabId) termRefs.current[activeTabId]?.focus();
      }
    };
    const onDismiss = () => setContextMenu(null);
    window.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("resize", onDismiss);
    return () => {
      window.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("resize", onDismiss);
    };
  }, [contextMenu, activeTabId]);

  // Sync tabs when containers start/stop.
  useEffect(() => {
    if (runningContainers.length === 0) return;
    let cancelled = false;
    queueMicrotask(() => {
      if (cancelled) return;
      setTabs((prev) => {
        if (prev.length === 0 && defaultContainer) {
          const initial: ShellTab = {
            id: "tab-1",
            label: serviceNameFor(defaultContainer),
            container: defaultContainer,
            sessionKey: 0,
            connState: "connecting",
          };
          setActiveTabId(initial.id);
          return [initial];
        }
        return prev.map((t) =>
          runningContainers.some((c) => c.name === t.container)
            ? t
            : {
                ...t,
                container: defaultContainer,
                label: serviceNameFor(defaultContainer),
                sessionKey: t.sessionKey + 1,
              },
        );
      });
    });
    return () => {
      cancelled = true;
    };
  }, [defaultContainer, runningContainers, serviceNameFor]);

  const activeTab = tabs.find((t) => t.id === activeTabId) ?? tabs[0];

  // Fetch project + container-aware IntelliSense command suggestions.
  const suggestionsQuery = useQuery({
    queryKey: ["v2", "shell-suggestions", project.id, activeTab?.container],
    queryFn: () => v2.shellSuggestions(project.id, activeTab?.container),
    enabled: Boolean(project.id && activeTab?.container),
    staleTime: 60_000,
  });

  const recordCommand = useCallback(
    (cmd: string) => {
      const cleaned = cmd.trim();
      if (!cleaned || looksSensitive(cleaned)) return;
      setHistory((prev) => {
        const next = [cleaned, ...prev.filter((c) => c !== cleaned)].slice(0, 40);
        saveShellHistory(project.id, next);
        return next;
      });
    },
    [project.id],
  );

  // Merge recent history + live project suggestions for IntelliSense.
  const allSuggestions = useMemo<ShellSuggestion[]>(() => {
    const serverItems = suggestionsQuery.data?.suggestions ?? [];
    const seen = new Set<string>();
    const merged: ShellSuggestion[] = [];
    for (const cmd of history.slice(0, 10)) {
      if (!seen.has(cmd)) {
        seen.add(cmd);
        merged.push({
          command: cmd,
          label: cmd,
          description: "Recent shell command",
          category: "history",
        });
      }
    }
    for (const item of serverItems) {
      if (!seen.has(item.command)) {
        seen.add(item.command);
        merged.push(item);
      }
    }
    return merged;
  }, [history, suggestionsQuery.data]);

  const filteredSuggestions = useMemo(() => {
    const q = intelQuery.trim().toLowerCase();
    if (!q) return allSuggestions.slice(0, 24);
    const terms = q.split(/\s+/).filter(Boolean);
    const scored = allSuggestions
      .map((item) => {
        const hay = `${item.label} ${item.command} ${item.description} ${item.category}`.toLowerCase();
        if (!terms.every((t) => hay.includes(t))) return null;
        let score = 0;
        const cmdLow = item.command.toLowerCase();
        const labelLow = item.label.toLowerCase();
        if (cmdLow.startsWith(q) || labelLow.startsWith(q)) score += 100;
        if (item.category === "history") score += 20;
        if (item.category === "task") score += 15;
        if (cmdLow.includes(q)) score += 10;
        return { item, score };
      })
      .filter((x): x is { item: ShellSuggestion; score: number } => x !== null)
      .sort((a, b) => b.score - a.score);
    return scored.slice(0, 20).map((s) => s.item);
  }, [allSuggestions, intelQuery]);

  // Quick-action chips: top 6 non-history stack-aware commands.
  const quickChips = useMemo(
    () => (suggestionsQuery.data?.suggestions ?? []).slice(0, 6),
    [suggestionsQuery.data],
  );

  // Close IntelliSense dropdown on outside click.
  useEffect(() => {
    if (!intelOpen) return;
    const onDown = (e: MouseEvent) => {
      if (intelWrapRef.current && !intelWrapRef.current.contains(e.target as Node)) {
        setIntelOpen(false);
      }
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [intelOpen]);

  // Refit active terminal when entering/exiting fullscreen.
  useEffect(() => {
    const id = requestAnimationFrame(() => {
      if (activeTab) termRefs.current[activeTab.id]?.fit();
    });
    return () => cancelAnimationFrame(id);
  }, [fullscreen, activeTab]);

  // Re-run buffer search when searchQuery changes.
  useEffect(() => {
    let cancelled = false;
    queueMicrotask(() => {
      if (cancelled) return;
      if (!searchOpen || !activeTab) {
        setMatches([]);
        setMatchIdx(0);
        return;
      }
      const found = termRefs.current[activeTab.id]?.findMatches(searchQuery) ?? [];
      setMatches(found);
      setMatchIdx(found.length > 0 ? found.length - 1 : 0);
      if (found.length > 0) {
        termRefs.current[activeTab.id]?.highlightMatch(found[found.length - 1]);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [searchQuery, searchOpen, activeTab]);

  const jumpMatch = (delta: number) => {
    if (!activeTab || matches.length === 0) return;
    const next = (matchIdx + delta + matches.length) % matches.length;
    setMatchIdx(next);
    termRefs.current[activeTab.id]?.highlightMatch(matches[next]);
  };

  const runOrInsertCommand = (cmd: string, execute: boolean) => {
    if (!activeTab) return;
    const handle = termRefs.current[activeTab.id];
    if (!handle) return;
    handle.send(execute ? cmd + "\r" : cmd);
    if (execute) recordCommand(cmd);
    setIntelQuery("");
    setIntelOpen(false);
    handle.focus();
  };

  const addTab = (containerName?: string) => {
    const target = containerName || activeTab?.container || defaultContainer;
    if (!target) return;
    const id = `tab-${Date.now()}`;
    const svc = serviceNameFor(target);
    const sameSvcCount = tabs.filter((t) => t.container === target).length;
    const label = sameSvcCount > 0 ? `${svc} #${sameSvcCount + 1}` : svc;
    setTabs((prev) => [
      ...prev,
      { id, label, container: target, sessionKey: 0, connState: "connecting" },
    ]);
    setActiveTabId(id);
  };

  const closeTab = (id: string) => {
    if (tabs.length <= 1) return;
    const nextTabs = tabs.filter((t) => t.id !== id);
    setTabs(nextTabs);
    if (activeTabId === id) {
      setActiveTabId(nextTabs[nextTabs.length - 1].id);
    }
  };

  const updateTab = useCallback((id: string, patch: Partial<ShellTab>) => {
    setTabs((prev) => prev.map((t) => (t.id === id ? { ...t, ...patch } : t)));
  }, []);

  if (runningContainers.length === 0) {
    return (
      <div className="rounded-lg border border-dashed border-[var(--border)] bg-[var(--card)] p-8 text-center space-y-2">
        <TerminalIcon size={28} className="mx-auto text-[var(--muted-foreground)] opacity-60" />
        <p className="text-sm font-medium text-[var(--foreground)]">No running containers</p>
        <p className="text-xs text-[var(--muted-foreground)]">
          Start this project first to open an interactive shell inside its containers.
        </p>
      </div>
    );
  }

  return (
    <div
      className={cn(
        "flex flex-col",
        compact ? "h-full min-h-0 gap-1.5" : "space-y-2.5",
        fullscreen &&
          "fixed inset-0 z-50 bg-[var(--background)] p-4 space-y-2.5",
      )}
    >
      {/* Multi-Tab Bar + Container Switcher + Controls */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--border)] bg-[var(--card)] px-2.5 py-2">
        {/* Tabs */}
        <div className="flex items-center gap-1 overflow-x-auto min-w-0">
          {tabs.map((tab) => {
            const active = tab.id === activeTab?.id;
            return (
              <div
                key={tab.id}
                onClick={() => setActiveTabId(tab.id)}
                className={cn(
                  "group inline-flex items-center gap-2 h-8 px-2.5 rounded-lg text-xs font-mono cursor-pointer border transition-colors shrink-0",
                  active
                    ? "bg-[var(--background)] border-[var(--primary)]/50 text-[var(--foreground)] shadow-xs"
                    : "border-transparent text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                )}
              >
                <span
                  className={cn(
                    "w-1.5 h-1.5 rounded-full shrink-0",
                    tab.connState === "connected"
                      ? "bg-emerald-400"
                      : tab.connState === "connecting"
                        ? "bg-amber-400 animate-pulse"
                        : "bg-red-400",
                  )}
                />
                <span className="max-w-[140px] truncate">{tab.label}</span>
                {tabs.length > 1 && (
                  <button
                    type="button"
                    aria-label={`Close ${tab.label}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      closeTab(tab.id);
                    }}
                    className="p-0.5 rounded hover:bg-[var(--muted)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <X size={11} />
                  </button>
                )}
              </div>
            );
          })}
          <button
            type="button"
            onClick={() => addTab()}
            title="Open a new shell tab"
            className="inline-flex items-center justify-center h-8 w-8 rounded-lg border border-dashed border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:border-[var(--primary)]/50 hover:bg-[var(--card-hover)] shrink-0 transition-colors"
          >
            <Plus size={14} />
          </button>
        </div>

        {/* Active tab container selector & terminal actions */}
        <div className="flex flex-wrap items-center gap-1.5 shrink-0">
          {activeTab && (
            <label className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
              <TerminalIcon size={13} className="text-blue-400 shrink-0" />
              <select
                value={activeTab.container}
                onChange={(e) => {
                  const next = e.target.value;
                  updateTab(activeTab.id, {
                    container: next,
                    label: serviceNameFor(next),
                    sessionKey: activeTab.sessionKey + 1,
                    connState: "connecting",
                  });
                }}
                className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono text-[var(--foreground)] max-w-[220px]"
              >
                {runningContainers.map((c) => (
                  <option key={c.name} value={c.name}>
                    {c.service} ({c.name})
                  </option>
                ))}
              </select>
            </label>
          )}

          <div className="h-5 w-px bg-[var(--border)] mx-0.5 hidden sm:block" />

          <button
            type="button"
            onClick={() => {
              setSearchOpen((v) => !v);
              setTimeout(() => searchInputRef.current?.focus(), 0);
            }}
            title="Search terminal output (Ctrl+Shift+F)"
            className={cn(
              "inline-flex items-center justify-center h-8 w-8 rounded-lg border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors",
              searchOpen && "border-[var(--primary)] text-[var(--primary)] bg-[var(--primary)]/10",
            )}
          >
            <Search size={13} />
          </button>

          <button
            type="button"
            onClick={() => setFontSize((s) => Math.max(11, s - 1))}
            title="Decrease font size"
            className="inline-flex items-center justify-center h-8 w-7 rounded-lg border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <Minus size={12} />
          </button>
          <button
            type="button"
            onClick={() => setFontSize((s) => Math.min(20, s + 1))}
            title="Increase font size"
            className="inline-flex items-center justify-center h-8 w-7 rounded-lg border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <Plus size={12} />
          </button>

          <Button
            size="sm"
            variant="ghost"
            onClick={async () => {
              if (!activeTab) return;
              const ok = await termRefs.current[activeTab.id]?.copySelectionOrBuffer();
              if (ok) success("Copied to clipboard", "Terminal selection/output copied");
            }}
            title="Copy selected text (or full buffer if nothing selected)"
          >
            <Copy size={13} />
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() => activeTab && termRefs.current[activeTab.id]?.clear()}
            title="Clear terminal screen"
          >
            <Trash2 size={13} />
          </Button>
          <Button
            size="sm"
            variant="secondary"
            onClick={() =>
              activeTab &&
              updateTab(activeTab.id, {
                sessionKey: activeTab.sessionKey + 1,
                connState: "connecting",
              })
            }
            title="Restart shell session"
          >
            <RefreshCw size={13} /> Reconnect
          </Button>
          <button
            type="button"
            onClick={() => setFullscreen((v) => !v)}
            title={fullscreen ? "Exit fullscreen" : "Expand terminal fullscreen"}
            className="inline-flex items-center justify-center h-8 w-8 rounded-lg border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            {fullscreen ? <Minimize2 size={13} /> : <Maximize2 size={13} />}
          </button>
        </div>
      </div>

      {/* IntelliSense Smart Command Bar */}
      <div ref={intelWrapRef} className="relative">
        <div className="flex items-center gap-2 rounded-xl border border-[var(--border)] bg-[var(--card)] px-3 py-1.5 focus-within:border-[var(--primary)]/60 transition-colors">
          <Sparkles size={14} className="text-blue-400 shrink-0" />
          <input
            ref={intelInputRef}
            type="text"
            value={intelQuery}
            onFocus={() => {
              setIntelOpen(true);
              setIntelIdx(0);
            }}
            onChange={(e) => {
              setIntelQuery(e.target.value);
              setIntelOpen(true);
              setIntelIdx(0);
            }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                setIntelOpen(true);
                setIntelIdx((i) =>
                  filteredSuggestions.length > 0 ? (i + 1) % filteredSuggestions.length : 0,
                );
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setIntelIdx((i) =>
                  filteredSuggestions.length > 0
                    ? (i - 1 + filteredSuggestions.length) % filteredSuggestions.length
                    : 0,
                );
              } else if (e.key === "Tab") {
                const picked = filteredSuggestions[intelIdx];
                if (picked) {
                  e.preventDefault();
                  runOrInsertCommand(picked.command, false);
                }
              } else if (e.key === "Enter") {
                e.preventDefault();
                const picked = intelOpen ? filteredSuggestions[intelIdx] : undefined;
                if (picked && (intelQuery.trim() === "" || picked.command.toLowerCase().includes(intelQuery.trim().toLowerCase()) || picked.label.toLowerCase().includes(intelQuery.trim().toLowerCase()))) {
                  runOrInsertCommand(picked.command, !picked.insert_only);
                } else if (intelQuery.trim()) {
                  runOrInsertCommand(intelQuery.trim(), true);
                }
              } else if (e.key === "Escape") {
                setIntelOpen(false);
                if (activeTab) termRefs.current[activeTab.id]?.focus();
              }
            }}
            placeholder="Shell IntelliSense (Ctrl+/) — search Artisan, Composer, NPM, Rails, DB, Make, or recent commands…"
            className="flex-1 bg-transparent text-xs font-mono text-[var(--foreground)] placeholder:text-[var(--muted-foreground)] focus:outline-none h-7"
          />
          <span className="hidden md:inline-flex items-center gap-1 text-[10px] text-[var(--muted-foreground)] shrink-0">
            <kbd className="px-1.5 py-0.5 rounded bg-[var(--muted)] font-mono">Tab</kbd> insert
            <kbd className="px-1.5 py-0.5 rounded bg-[var(--muted)] font-mono ml-1">Enter</kbd> run
          </span>
        </div>

        {/* Autocomplete Dropdown */}
        {intelOpen && filteredSuggestions.length > 0 && (
          <div className="absolute left-0 right-0 top-full mt-1 z-40 max-h-72 overflow-y-auto rounded-xl border border-[var(--border)] bg-[var(--card)] shadow-2xl divide-y divide-[var(--border)]/50">
            {filteredSuggestions.map((item, idx) => {
              const selected = idx === intelIdx;
              const badgeCls =
                CATEGORY_STYLE[item.category] ?? CATEGORY_STYLE.system;
              return (
                <div
                  key={`${item.category}:${item.command}`}
                  onMouseEnter={() => setIntelIdx(idx)}
                  onClick={() => runOrInsertCommand(item.command, !item.insert_only)}
                  className={cn(
                    "flex items-center gap-2.5 px-3 py-2 cursor-pointer transition-colors",
                    selected ? "bg-[var(--primary)]/12" : "hover:bg-[var(--card-hover)]",
                  )}
                >
                  <span
                    className={cn(
                      "px-1.5 py-0.5 rounded border text-[10px] font-semibold uppercase tracking-wide shrink-0 w-18 text-center",
                      badgeCls,
                    )}
                  >
                    {item.category}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="text-xs font-mono font-medium text-[var(--foreground)] truncate">
                        {item.command}
                      </span>
                      {item.insert_only && (
                        <span className="text-[10px] text-amber-400 shrink-0">needs args</span>
                      )}
                    </div>
                    {item.description && (
                      <p className="text-[11px] text-[var(--muted-foreground)] truncate">
                        {item.description}
                      </p>
                    )}
                  </div>
                  <div className="flex items-center gap-1 shrink-0">
                    <button
                      type="button"
                      title="Insert into terminal without executing (Tab)"
                      onClick={(e) => {
                        e.stopPropagation();
                        runOrInsertCommand(item.command, false);
                      }}
                      className="px-1.5 py-1 rounded text-[10px] font-mono text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--muted)] transition-colors"
                    >
                      Insert
                    </button>
                    {!item.insert_only && (
                      <button
                        type="button"
                        title="Run now (Enter)"
                        onClick={(e) => {
                          e.stopPropagation();
                          runOrInsertCommand(item.command, true);
                        }}
                        className="inline-flex items-center gap-1 px-2 py-1 rounded text-[10px] font-medium bg-[var(--primary)]/15 text-[var(--primary)] hover:bg-[var(--primary)] hover:text-white transition-colors"
                      >
                        <Play size={10} /> Run
                      </button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Contextual Quick-Run Chips */}
      {!compact && quickChips.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 text-xs">
          <span className="text-[11px] text-[var(--muted-foreground)] mr-0.5">Quick run:</span>
          {quickChips.map((item) => (
            <button
              key={item.command}
              type="button"
              disabled={activeTab?.connState !== "connected"}
              title={`${item.command}\n${item.description}`}
              onClick={() => runOrInsertCommand(item.command, !item.insert_only)}
              className="inline-flex items-center gap-1 px-2 py-1 rounded-md border border-[var(--border)] bg-[var(--card)] font-mono text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:border-blue-500/40 disabled:opacity-40 transition-colors"
            >
              <span>{item.label}</span>
              {!item.insert_only && <CornerDownLeft size={10} className="opacity-50" />}
            </button>
          ))}
        </div>
      )}

      {/* In-Terminal Search Bar */}
      {searchOpen && (
        <div className="flex items-center gap-2 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-1.5 text-xs">
          <Search size={13} className="text-[var(--muted-foreground)] shrink-0" />
          <input
            ref={searchInputRef}
            type="text"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                jumpMatch(e.shiftKey ? -1 : 1);
              } else if (e.key === "Escape") {
                setSearchOpen(false);
                if (activeTab) termRefs.current[activeTab.id]?.focus();
              }
            }}
            placeholder="Find in terminal output…"
            className="flex-1 bg-transparent font-mono text-xs text-[var(--foreground)] focus:outline-none"
          />
          <span className="text-[11px] font-mono text-[var(--muted-foreground)] shrink-0">
            {matches.length > 0 ? `${matchIdx + 1} / ${matches.length}` : searchQuery ? "0 matches" : ""}
          </span>
          <button
            type="button"
            onClick={() => jumpMatch(-1)}
            disabled={matches.length === 0}
            className="p-1 rounded hover:bg-[var(--muted)] disabled:opacity-30"
            title="Previous match (Shift+Enter)"
          >
            <ChevronUp size={13} />
          </button>
          <button
            type="button"
            onClick={() => jumpMatch(1)}
            disabled={matches.length === 0}
            className="p-1 rounded hover:bg-[var(--muted)] disabled:opacity-30"
            title="Next match (Enter)"
          >
            <ChevronDown size={13} />
          </button>
          <button
            type="button"
            onClick={() => {
              setSearchOpen(false);
              if (activeTab) termRefs.current[activeTab.id]?.focus();
            }}
            className="p-1 rounded hover:bg-[var(--muted)]"
            title="Close search (Esc)"
          >
            <X size={13} />
          </button>
        </div>
      )}

      {/* Live Terminal Viewport */}
      <div
        className={cn(
          "rounded-xl border border-[var(--border)] bg-[#090d16] shadow-inner overflow-hidden",
          compact ? "flex-1 min-h-0 p-2" : fullscreen ? "flex-1 min-h-0 p-3" : "h-[540px] p-3",
        )}
      >
        {tabs.map((tab) => (
          <TerminalSession
            key={tab.id}
            ref={(el) => {
              termRefs.current[tab.id] = el;
            }}
            projectId={project.id}
            container={tab.container}
            sessionKey={tab.sessionKey}
            fontSize={fontSize}
            visible={tab.id === activeTab?.id}
            onStateChange={(state) => updateTab(tab.id, { connState: state })}
            onCommandSubmitted={recordCommand}
            onOpenSearch={() => {
              setSearchOpen(true);
              setTimeout(() => searchInputRef.current?.focus(), 0);
            }}
            onFocusCommandBar={() => {
              intelInputRef.current?.focus();
              setIntelOpen(true);
            }}
            onContextMenuRequest={(clientX, clientY, hasSelection) => {
              const menuW = 216;
              const menuH = 248;
              const x = Math.max(8, Math.min(clientX, window.innerWidth - menuW - 8));
              const y = Math.max(8, Math.min(clientY, window.innerHeight - menuH - 8));
              setContextMenu({ x, y, hasSelection });
            }}
            onCopied={(label) => success("Copied", label ?? "Copied to clipboard")}
            onPasteBlocked={() =>
              info("Press Ctrl+V to paste", "Clipboard read permission was blocked by the browser")
            }
            onOpenFileLink={(relPath, lineNum, openExternal) => {
              if (!openExternal && onOpenFileInDashboard) {
                onOpenFileInDashboard(relPath, lineNum);
              } else {
                openFileInIDE(project.id, relPath, lineNum).catch(() => undefined);
              }
            }}
          />
        ))}
      </div>

      {/* Terminal Right-Click Context Menu */}
      {contextMenu && activeTab && (
        <div
          ref={contextMenuRef}
          style={{ left: contextMenu.x, top: contextMenu.y }}
          onContextMenu={(e) => e.preventDefault()}
          className="fixed z-50 w-52 rounded-xl border border-[var(--border)] bg-[var(--card)]/98 backdrop-blur-md p-1.5 shadow-2xl text-xs"
        >
          <button
            type="button"
            disabled={!contextMenu.hasSelection}
            onMouseDown={(e) => e.preventDefault()}
            onClick={async () => {
              setContextMenu(null);
              const ok = await termRefs.current[activeTab.id]?.copySelection();
              if (ok) success("Copied", "Selection copied to clipboard");
              termRefs.current[activeTab.id]?.focus();
            }}
            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)] disabled:opacity-40 disabled:pointer-events-none transition-colors"
          >
            <span className="inline-flex items-center gap-2">
              <Copy size={13} className="text-blue-400" />
              Copy
            </span>
            <kbd className="text-[10px] font-mono text-[var(--muted-foreground)]">Ctrl+C</kbd>
          </button>

          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={async () => {
              setContextMenu(null);
              const txt = await readClipboardText();
              if (txt === null) {
                info("Press Ctrl+V to paste", "Browser blocked programmatic clipboard read");
                termRefs.current[activeTab.id]?.focus();
                return;
              }
              if (txt.length > 0) {
                termRefs.current[activeTab.id]?.pasteText(txt);
              } else {
                termRefs.current[activeTab.id]?.focus();
              }
            }}
            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <span className="inline-flex items-center gap-2">
              <ClipboardPaste size={13} className="text-emerald-400" />
              Paste
            </span>
            <kbd className="text-[10px] font-mono text-[var(--muted-foreground)]">Ctrl+V</kbd>
          </button>

          <div className="my-1 border-t border-[var(--border)]/70" />

          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              setContextMenu(null);
              termRefs.current[activeTab.id]?.selectAll();
              termRefs.current[activeTab.id]?.focus();
            }}
            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <span className="inline-flex items-center gap-2">
              <CheckSquare size={13} className="text-[var(--muted-foreground)]" />
              Select All
            </span>
          </button>

          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={async () => {
              setContextMenu(null);
              const ok = await termRefs.current[activeTab.id]?.copyBuffer();
              if (ok) success("Copied", "All terminal output copied");
              termRefs.current[activeTab.id]?.focus();
            }}
            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <span className="inline-flex items-center gap-2">
              <Copy size={13} className="text-[var(--muted-foreground)]" />
              Copy All Output
            </span>
          </button>

          <div className="my-1 border-t border-[var(--border)]/70" />

          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              setContextMenu(null);
              setSearchOpen(true);
              setTimeout(() => searchInputRef.current?.focus(), 0);
            }}
            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <span className="inline-flex items-center gap-2">
              <Search size={13} className="text-[var(--muted-foreground)]" />
              Find in Output
            </span>
            <kbd className="text-[10px] font-mono text-[var(--muted-foreground)]">Ctrl+Shift+F</kbd>
          </button>

          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              setContextMenu(null);
              termRefs.current[activeTab.id]?.clear();
              termRefs.current[activeTab.id]?.focus();
            }}
            className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <span className="inline-flex items-center gap-2">
              <Trash2 size={13} className="text-[var(--muted-foreground)]" />
              Clear Terminal
            </span>
          </button>
        </div>
      )}

      {/* Subtle Footer Hint */}
      {!compact && (
        <div className="flex flex-wrap items-center justify-between gap-2 px-1 text-[11px] text-[var(--muted-foreground)]">
          <span>
            Tip: <span className="font-mono text-[var(--foreground)]/80">Tab</span> completes files/commands ·{" "}
            <span className="font-mono text-[var(--foreground)]/80">↑/↓</span> searches command history ·{" "}
            click any <span className="font-mono text-blue-400">file:line</span> to open in Files (Shift+Click for IDE)
          </span>
          <span className="font-mono text-[10px]">
            Ctrl+C/V or Right-click copy/paste · Ctrl+Shift+F find · Ctrl+/ IntelliSense
          </span>
        </div>
      )}
    </div>
  );
}

export default WebShell;
