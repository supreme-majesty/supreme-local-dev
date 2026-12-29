import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type DragEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import Editor, { DiffEditor, type BeforeMount, type OnMount } from "@monaco-editor/react";
import {
  AlertTriangle,
  BookOpen,
  Braces,
  Check,
  ChevronDown,
  ChevronRight,
  Columns2,
  Copy,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  File,
  FilePlus,
  Folder,
  FolderMinus,
  FolderPlus,
  GitBranch,
  GitCompare,
  Globe,
  History,
  Maximize2,
  Minimize2,
  Minus,
  PanelLeft,
  Pencil,
  Plus,
  RefreshCw,
  Replace,
  Save,
  Search,
  SlidersHorizontal,
  Sparkles,
  Terminal as TerminalIcon,
  Trash2,
  Upload,
  Wand2,
  WrapText,
  X,
} from "lucide-react";
import {
  ApiError,
  v2,
  type FileBlameLine,
  type FileContentMatch,
  type FileDiagnostic,
  type FileEntry,
  type FileNameMatch,
  type FileWatchDelta,
  type GitCommitDetail,
  type ProjectView,
} from "@/api/v2";
import {
  extractFileSymbols,
  loadEditorPrefs,
  saveEditorPrefs,
  type EditorPrefs,
} from "@/components/projects/editorSymbols";
import { MarkdownPreview } from "@/components/projects/MarkdownPreview";
import { MaterialFileIcon, MaterialFolderIcon } from "@/components/projects/MaterialFileIcons";
import { ProjectFilesGitPanel } from "@/components/projects/ProjectFilesGitPanel";
import {
  registerSldAutocomplete,
  setProjectAutocompleteContext,
} from "@/components/projects/monacoAutocomplete";
import { Button } from "@/components/ui/Button";
import { Modal } from "@/components/ui/Modal";
import { useTheme } from "@/hooks/useTheme";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const WebShell = lazy(() => import("@/components/projects/WebShell"));

interface Props {
  projectId: string;
  projectName?: string;
  project?: ProjectView;
  openTarget?: { path: string; line?: number; nonce: number } | null;
  onConfigSaved?: () => void;
}

type TabKind = "text" | "image" | "pdf" | "binary";

interface OpenFileTab {
  path: string;
  kind: TabKind;
  content: string;
  originalContent: string;
  size: number;
  modTime: string;
  loading?: boolean;
  error?: string;
  conflict?: boolean;
  deletedOnDisk?: boolean;
  cacheBust?: number;
  diffMode?: boolean;
  diffOriginal?: string;
  diffIsNew?: boolean;
  diffLoading?: boolean;
  pendingReveal?: { line: number; column: number };
}

interface TreeInlineEdit {
  mode: "new-file" | "new-folder" | "rename";
  parentDir: string;
  targetPath?: string;
  value: string;
}

interface TreeContextMenu {
  x: number;
  y: number;
  entry: FileEntry | null; // null = root background
}

const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "bmp", "avif"]);
const PDF_EXTS = new Set(["pdf"]);
const BINARY_EXTS = new Set([
  "zip", "tar", "gz", "tgz", "bz2", "xz", "7z", "rar",
  "woff", "woff2", "ttf", "otf", "eot",
  "mp3", "wav", "ogg", "mp4", "webm", "mov",
  "sqlite", "sqlite3", "db", "bin", "exe", "dll", "so", "dylib", "wasm", "phar",
]);

function extOf(path: string): string {
  const base = path.split("/").pop()?.toLowerCase() ?? "";
  const idx = base.lastIndexOf(".");
  return idx > 0 ? base.slice(idx + 1) : "";
}

function kindForPath(path: string): TabKind {
  const ext = extOf(path);
  if (IMAGE_EXTS.has(ext)) return "image";
  if (PDF_EXTS.has(ext)) return "pdf";
  if (BINARY_EXTS.has(ext)) return "binary";
  return "text";
}

function baseName(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx >= 0 ? path.slice(idx + 1) : path;
}

function parentDirOf(path: string): string {
  const idx = path.lastIndexOf("/");
  return idx >= 0 ? path.slice(0, idx) : "";
}

function languageFor(name: string): string {
  const lower = name.toLowerCase();
  if (lower.startsWith(".env")) return "ini";
  if (lower === "dockerfile" || lower.endsWith(".dockerfile")) return "dockerfile";
  if (lower === "makefile" || lower === "gnumakefile") return "shell";
  if (lower.endsWith(".blade.php")) return "html";
  if (lower.endsWith(".erb")) return "html";
  if (lower === "gemfile" || lower === "rakefile" || lower === "config.ru") return "ruby";
  if (lower === "caddyfile" || lower.endsWith(".conf")) return "ini";
  const ext = extOf(lower);
  const map: Record<string, string> = {
    php: "php",
    js: "javascript",
    jsx: "javascript",
    mjs: "javascript",
    cjs: "javascript",
    ts: "typescript",
    tsx: "typescript",
    mts: "typescript",
    cts: "typescript",
    json: "json",
    jsonc: "json",
    css: "css",
    scss: "scss",
    less: "less",
    html: "html",
    htm: "html",
    vue: "html",
    svelte: "html",
    twig: "html",
    md: "markdown",
    mdx: "markdown",
    sql: "sql",
    yml: "yaml",
    yaml: "yaml",
    py: "python",
    rb: "ruby",
    go: "go",
    rs: "rust",
    java: "java",
    kt: "kotlin",
    cs: "csharp",
    cpp: "cpp",
    c: "c",
    h: "c",
    sh: "shell",
    bash: "shell",
    zsh: "shell",
    ps1: "powershell",
    xml: "xml",
    svg: "xml",
    ini: "ini",
    toml: "ini",
    graphql: "graphql",
    gql: "graphql",
  };
  return map[ext] ?? "plaintext";
}

function formatSize(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "0 B";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(2)} MB`;
}

function formatRelativeTime(iso?: string): string {
  if (!iso) return "";
  const ms = Date.now() - new Date(iso).getTime();
  if (!Number.isFinite(ms) || ms < 0) return "";
  const sec = Math.floor(ms / 1000);
  if (sec < 60) return "just now";
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m ago`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h ago`;
  const days = Math.floor(hr / 24);
  if (days < 30) return `${days}d ago`;
  return new Date(iso).toLocaleDateString();
}

function fileIconFor(name: string, className = "shrink-0") {
  return <MaterialFileIcon name={name} size={15} className={className} />;
}

const GIT_STATUS_STYLE: Record<string, { badge: string; text: string; title: string }> = {
  M: { badge: "text-amber-400", text: "M", title: "Modified" },
  A: { badge: "text-emerald-400", text: "A", title: "Added" },
  U: { badge: "text-emerald-400", text: "U", title: "Untracked" },
  D: { badge: "text-red-400", text: "D", title: "Deleted" },
  R: { badge: "text-cyan-400", text: "R", title: "Renamed" },
};

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fallback below
  }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.left = "-9999px";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

async function openFileInIDE(projectId: string, filePath: string, line = 0) {
  const res = await fetch("/api/system/open-editor", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ project: projectId, path: filePath, line }),
  });
  if (!res.ok) {
    throw new Error("Could not open file in IDE");
  }
  const data = (await res.json()) as { url?: string };
  if (data?.url) {
    window.location.href = data.url;
  }
}

const SIDEBAR_WIDTH_KEY = "sld_files_sidebar_width";
const AUTO_SAVE_KEY = "sld_files_autosave";
const DEFAULT_SIDEBAR_WIDTH = 288;
const MIN_SIDEBAR_WIDTH = 180;
const MAX_SIDEBAR_WIDTH = 560;

function loadAutoSave(): boolean {
  try {
    const raw = localStorage.getItem(AUTO_SAVE_KEY);
    if (raw === "false") return false;
    if (raw === "true") return true;
  } catch {
    // Ignore storage errors
  }
  return true;
}

function loadSidebarWidth(): number {
  try {
    const raw = Number(localStorage.getItem(SIDEBAR_WIDTH_KEY));
    if (Number.isFinite(raw) && raw >= MIN_SIDEBAR_WIDTH && raw <= MAX_SIDEBAR_WIDTH) {
      return raw;
    }
  } catch {
    // Ignore storage errors
  }
  return DEFAULT_SIDEBAR_WIDTH;
}

const defineSldThemes: BeforeMount = (monaco) => {
  monaco.editor.defineTheme("sld-dark", {
    base: "vs-dark",
    inherit: true,
    rules: [],
    colors: {
      "editor.background": "#090d16",
      "editorGutter.background": "#0b101b",
      "editor.lineHighlightBackground": "#1e293b55",
      "editor.selectionBackground": "#3b82f655",
      "editor.inactiveSelectionBackground": "#3b82f630",
      "editorLineNumber.foreground": "#64748b",
      "editorLineNumber.activeForeground": "#e2e8f0",
      "editorCursor.foreground": "#60a5fa",
      "editorWidget.background": "#0f172a",
      "editorWidget.border": "#1e293b",
      "diffEditor.insertedTextBackground": "#22c55e22",
      "diffEditor.removedTextBackground": "#ef444422",
      // 6-level Rainbow Brackets + Active Bracket Guides (Dark)
      "editorBracketHighlight.foreground1": "#FFD700",
      "editorBracketHighlight.foreground2": "#DA70D6",
      "editorBracketHighlight.foreground3": "#38BDF8",
      "editorBracketHighlight.foreground4": "#4ADE80",
      "editorBracketHighlight.foreground5": "#FB923C",
      "editorBracketHighlight.foreground6": "#22D3EE",
      "editorBracketHighlight.unexpectedBracket.foreground": "#FF5555",
      "editorBracketPairGuide.activeBackground1": "#FFD700aa",
      "editorBracketPairGuide.activeBackground2": "#DA70D6aa",
      "editorBracketPairGuide.activeBackground3": "#38BDF8aa",
      "editorBracketPairGuide.activeBackground4": "#4ADE80aa",
      "editorBracketPairGuide.activeBackground5": "#FB923Caa",
      "editorBracketPairGuide.activeBackground6": "#22D3EEaa",
      "editorBracketPairGuide.background1": "#FFD70028",
      "editorBracketPairGuide.background2": "#DA70D628",
      "editorBracketPairGuide.background3": "#38BDF828",
      "editorBracketPairGuide.background4": "#4ADE8028",
      "editorBracketPairGuide.background5": "#FB923C28",
      "editorBracketPairGuide.background6": "#22D3EE28",
    },
  });

  monaco.editor.defineTheme("sld-light", {
    base: "vs",
    inherit: true,
    rules: [],
    colors: {
      // 6-level Rainbow Brackets + Active Bracket Guides (Light)
      "editorBracketHighlight.foreground1": "#B45309",
      "editorBracketHighlight.foreground2": "#9333EA",
      "editorBracketHighlight.foreground3": "#0284C7",
      "editorBracketHighlight.foreground4": "#15803D",
      "editorBracketHighlight.foreground5": "#C2410C",
      "editorBracketHighlight.foreground6": "#0E7490",
      "editorBracketHighlight.unexpectedBracket.foreground": "#DC2626",
      "editorBracketPairGuide.activeBackground1": "#B45309aa",
      "editorBracketPairGuide.activeBackground2": "#9333EAaa",
      "editorBracketPairGuide.activeBackground3": "#0284C7aa",
      "editorBracketPairGuide.activeBackground4": "#15803Daa",
      "editorBracketPairGuide.activeBackground5": "#C2410Caa",
      "editorBracketPairGuide.activeBackground6": "#0E7490aa",
    },
  });
};

export function ProjectFiles({ projectId, projectName, project, openTarget, onConfigSaved }: Props) {
  const { isDark } = useTheme();
  const editorTheme = isDark ? "sld-dark" : "sld-light";
  const { success, error: toastError } = useToast();

  // Resizable & collapsible sidebar state
  const [sidebarWidth, setSidebarWidth] = useState<number>(loadSidebarWidth);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [resizingSidebar, setResizingSidebar] = useState(false);
  const splitContainerRef = useRef<HTMLDivElement | null>(null);
  const monacoRef = useRef<Parameters<BeforeMount>[0] | null>(null);

  // Sidebar & tree state
  const [sidebarMode, setSidebarMode] = useState<"explorer" | "search" | "git">("explorer");
  const [showHidden, setShowHidden] = useState(true);
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set([""]));
  const [dirCache, setDirCache] = useState<Record<string, FileEntry[]>>({});
  const [loadingDirs, setLoadingDirs] = useState<Set<string>>(() => new Set());
  const [treeError, setTreeError] = useState<string | null>(null);
  const [selectedPath, setSelectedPath] = useState<string>("");
  const [inlineEdit, setInlineEdit] = useState<TreeInlineEdit | null>(null);
  const [contextMenu, setContextMenu] = useState<TreeContextMenu | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<FileEntry | null>(null);
  const [deleting, setDeleting] = useState(false);
  const [dragTargetDir, setDragTargetDir] = useState<string | null>(null);
  const [uploading, setUploading] = useState(false);

  // Open editor tabs
  const [tabs, setTabs] = useState<OpenFileTab[]>([]);
  const [activePath, setActivePath] = useState<string | null>(null);
  const [savingPath, setSavingPath] = useState<string | null>(null);
  const [cursorPos, setCursorPos] = useState<{ line: number; column: number }>({ line: 1, column: 1 });
  const [editorPrefs, setEditorPrefs] = useState<EditorPrefs>(loadEditorPrefs);
  const { wordWrap, minimap, rainbowBrackets, fontSize, tabSize, lineNumbers, renderWhitespace } = editorPrefs;
  const updateEditorPrefs = useCallback((patch: Partial<EditorPrefs>) => {
    setEditorPrefs((prev) => {
      const next = { ...prev, ...patch };
      saveEditorPrefs(next);
      return next;
    });
  }, []);
  const setWordWrap = useCallback(
    (v: boolean | ((prev: boolean) => boolean)) =>
      setEditorPrefs((prev) => {
        const next = { ...prev, wordWrap: typeof v === "function" ? v(prev.wordWrap) : v };
        saveEditorPrefs(next);
        return next;
      }),
    [],
  );
  const setMinimap = useCallback(
    (v: boolean | ((prev: boolean) => boolean)) =>
      setEditorPrefs((prev) => {
        const next = { ...prev, minimap: typeof v === "function" ? v(prev.minimap) : v };
        saveEditorPrefs(next);
        return next;
      }),
    [],
  );
  const setRainbowBrackets = useCallback(
    (v: boolean | ((prev: boolean) => boolean)) =>
      setEditorPrefs((prev) => {
        const next = { ...prev, rainbowBrackets: typeof v === "function" ? v(prev.rainbowBrackets) : v };
        saveEditorPrefs(next);
        return next;
      }),
    [],
  );
  const setFontSize = useCallback(
    (v: number | ((prev: number) => number)) =>
      setEditorPrefs((prev) => {
        const next = { ...prev, fontSize: typeof v === "function" ? v(prev.fontSize) : v };
        saveEditorPrefs(next);
        return next;
      }),
    [],
  );
  const [settingsOpen, setSettingsOpen] = useState(false);
  const settingsRef = useRef<HTMLDivElement | null>(null);

  // Go-to-Symbol palette (Ctrl+Shift+O)
  const [symbolPaletteOpen, setSymbolPaletteOpen] = useState(false);
  const [symbolQuery, setSymbolQuery] = useState("");
  const [symbolIdx, setSymbolIdx] = useState(0);
  const symbolInputRef = useRef<HTMLInputElement | null>(null);

  // Live Diagnostics (Monaco markers + Problems badge)
  const [diagnostics, setDiagnostics] = useState<FileDiagnostic[]>([]);
  const [diagnosticsChecker, setDiagnosticsChecker] = useState("");
  const [diagIdx, setDiagIdx] = useState(0);
  const diagTimerRef = useRef<number | null>(null);

  // Git Blame inline annotations + commit diff modal
  const [blameEnabled, setBlameEnabled] = useState<boolean>(() => {
    try {
      const saved = localStorage.getItem("sld_files_git_blame");
      return saved === null ? true : saved === "true";
    } catch {
      return true;
    }
  });
  const [blameLines, setBlameLines] = useState<Map<number, FileBlameLine>>(new Map());
  const blameDecoRef = useRef<string[]>([]);
  const [blameCommitModal, setBlameCommitModal] = useState<{
    loading: boolean;
    detail?: GitCommitDetail;
    error?: string;
  } | null>(null);
  const [fullscreen, setFullscreen] = useState(false);
  const [imageZoom, setImageZoom] = useState<"fit" | 100 | 150 | 200>("fit");
  const [imageDims, setImageDims] = useState<{ w: number; h: number } | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);

  // Real-time host/disk Live Sync state (SSE hybrid fsnotify + stat-delta watcher)
  const [liveSyncEnabled, setLiveSyncEnabled] = useState(true);
  const [liveSyncState, setLiveSyncState] = useState<"connecting" | "connected" | "paused">("connecting");
  const [justSynced, setJustSynced] = useState(false);
  const justSyncedTimerRef = useRef<number | null>(null);
  const recentlySavedRef = useRef<Map<string, { modTime: string; at: number }>>(new Map());
  const lastGitRefetchRef = useRef<number>(0);

  // Auto Save state (persisted in localStorage, 900ms debounce after typing stops)
  const [autoSave, setAutoSave] = useState<boolean>(loadAutoSave);
  const [autoSavedFlash, setAutoSavedFlash] = useState(false);
  const autoSavedTimerRef = useRef<number | null>(null);

  const toggleAutoSave = useCallback(() => {
    setAutoSave((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(AUTO_SAVE_KEY, String(next));
      } catch {
        // Ignore storage errors
      }
      return next;
    });
  }, []);

  // Quick Open (Ctrl+P)
  const [quickOpenVisible, setQuickOpenVisible] = useState(false);
  const [quickQuery, setQuickQuery] = useState("");
  const [quickIdx, setQuickIdx] = useState(0);
  const [quickFiles, setQuickFiles] = useState<FileNameMatch[]>([]);
  const [quickLoading, setQuickLoading] = useState(false);
  const quickInputRef = useRef<HTMLInputElement | null>(null);

  // Find & Replace in Files (Ctrl+Shift+F)
  const [contentQuery, setContentQuery] = useState("");
  const [replaceText, setReplaceText] = useState("");
  const [showReplace, setShowReplace] = useState(false);
  const [contentCase, setContentCase] = useState(false);
  const [contentRegex, setContentRegex] = useState(false);
  const [contentWholeWord, setContentWholeWord] = useState(false);
  const [includeGlob, setIncludeGlob] = useState("");
  const [excludeGlob, setExcludeGlob] = useState("");
  const [showGlobFilters, setShowGlobFilters] = useState(false);
  const [replacing, setReplacing] = useState(false);
  const [contentMatches, setContentMatches] = useState<FileContentMatch[]>([]);
  const [contentTruncated, setContentTruncated] = useState(false);
  const [contentSearching, setContentSearching] = useState(false);
  const contentInputRef = useRef<HTMLInputElement | null>(null);

  // Split editor, Markdown preview, Live Preview, Formatting & Bottom Terminal Drawer
  const [splitPath, setSplitPath] = useState<string | null>(null);
  const [markdownPreview, setMarkdownPreview] = useState(false);
  const [formatting, setFormatting] = useState(false);
  const [livePreviewOpen, setLivePreviewOpen] = useState(false);
  const [livePreviewPath, setLivePreviewPath] = useState("/");
  const [livePreviewKey, setLivePreviewKey] = useState(0);
  const [terminalOpen, setTerminalOpen] = useState(false);
  const [terminalHeight, setTerminalHeight] = useState(240);
  const [resizingTerminal, setResizingTerminal] = useState(false);
  const [draggingTreePath, setDraggingTreePath] = useState<string | null>(null);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const uploadDirRef = useRef<string>("");
  const contextMenuRef = useRef<HTMLDivElement | null>(null);
  const editorRef = useRef<Parameters<OnMount>[0] | null>(null);

  // Git status query (for badges in tree, Git sidebar & status bar)
  const gitStatusQuery = useQuery({
    queryKey: ["v2", "files-git-status", projectId],
    queryFn: () => v2.filesGitStatus(projectId),
    staleTime: 10_000,
  });
  const gitFiles = useMemo(() => gitStatusQuery.data?.files ?? {}, [gitStatusQuery.data]);
  const isGitRepo = gitStatusQuery.data?.is_git ?? false;
  const gitChangeCount = useMemo(() => Object.keys(gitFiles).length, [gitFiles]);

  // Dynamic project autocomplete metadata (project file paths, .env keys, Laravel/Rails routes)
  const autocompleteQuery = useQuery({
    queryKey: ["v2", "files-autocomplete", projectId],
    queryFn: () => v2.filesAutocomplete(projectId),
    staleTime: 30_000,
  });
  useEffect(() => {
    if (!autocompleteQuery.data) return;
    setProjectAutocompleteContext({
      files: autocompleteQuery.data.files ?? [],
      envKeys: autocompleteQuery.data.env_keys ?? [],
      routes: autocompleteQuery.data.routes ?? [],
    });
  }, [autocompleteQuery.data]);

  // Map folders that contain modified/untracked files so collapsed folders show a subtle dot.
  const dirtyFolderSet = useMemo(() => {
    const dirs = new Set<string>();
    for (const rel of Object.keys(gitFiles)) {
      let cur = parentDirOf(rel);
      while (cur) {
        dirs.add(cur);
        cur = parentDirOf(cur);
      }
    }
    return dirs;
  }, [gitFiles]);

  const toastErrorRef = useRef(toastError);
  useEffect(() => {
    toastErrorRef.current = toastError;
  }, [toastError]);

  const loadDir = useCallback(
    async (dirPath: string) => {
      setLoadingDirs((prev) => {
        const next = new Set(prev);
        next.add(dirPath);
        return next;
      });
      try {
        const res = await v2.files(projectId, dirPath);
        setDirCache((prev) => ({ ...prev, [dirPath]: res.entries }));
        if (dirPath === "") setTreeError(null);
      } catch (e) {
        const msg = (e as Error).message;
        if (dirPath === "") {
          setTreeError(msg);
        } else {
          toastErrorRef.current("Could not read folder", msg);
        }
      } finally {
        setLoadingDirs((prev) => {
          const next = new Set(prev);
          next.delete(dirPath);
          return next;
        });
      }
    },
    [projectId],
  );

  // Reset state and load root directory only when switching projects.
  useEffect(() => {
    setDirCache({});
    setTreeError(null);
    setExpanded(new Set([""]));
    setTabs([]);
    setActivePath(null);
    setSelectedPath("");
    setInlineEdit(null);
    setContextMenu(null);
    void loadDir("");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [projectId]);

  const refreshTree = useCallback(
    async (specificDirs?: string[]) => {
      const targets = specificDirs ?? Array.from(expanded);
      await Promise.all(targets.map((d) => loadDir(d)));
      void gitStatusQuery.refetch();
    },
    [expanded, loadDir, gitStatusQuery],
  );

  const toggleFolder = useCallback(
    (dirPath: string) => {
      setSelectedPath(dirPath);
      setExpanded((prev) => {
        const next = new Set(prev);
        if (next.has(dirPath)) {
          next.delete(dirPath);
        } else {
          next.add(dirPath);
          if (!dirCache[dirPath]) {
            void loadDir(dirPath);
          }
        }
        return next;
      });
    },
    [dirCache, loadDir],
  );

  const openFile = useCallback(
    async (path: string, opts?: { line?: number; column?: number; diff?: boolean; forceReload?: boolean }) => {
      setSelectedPath(path);
      const existing = tabs.find((t) => t.path === path);
      if (existing && !opts?.forceReload) {
        setActivePath(path);
        if (opts?.line) {
          setTabs((prev) =>
            prev.map((t) =>
              t.path === path ? { ...t, pendingReveal: { line: opts.line!, column: opts.column ?? 1 } } : t,
            ),
          );
        }
        if (opts?.diff && existing.kind === "text") {
          setTabs((prev) => prev.map((t) => (t.path === path ? { ...t, diffMode: true, diffLoading: true } : t)));
          try {
            const diff = await v2.fileDiff(projectId, path);
            setTabs((prev) =>
              prev.map((t) =>
                t.path === path
                  ? { ...t, diffMode: true, diffOriginal: diff.original, diffIsNew: diff.is_new, diffLoading: false }
                  : t,
              ),
            );
          } catch (e) {
            toastError("Could not load Git diff", (e as Error).message);
            setTabs((prev) => prev.map((t) => (t.path === path ? { ...t, diffMode: false, diffLoading: false } : t)));
          }
        }
        return;
      }

      const kind = kindForPath(path);
      setActivePath(path);
      setImageZoom("fit");
      setImageDims(null);

      // Look up known entry metadata from dirCache if available
      const cachedEntry = dirCache[parentDirOf(path)]?.find((e) => e.path === path);

      if (kind !== "text") {
        const mediaTab: OpenFileTab = {
          path,
          kind,
          content: "",
          originalContent: "",
          size: cachedEntry?.size ?? 0,
          modTime: cachedEntry?.mod_time ?? "",
        };
        setTabs((prev) => {
          const idx = prev.findIndex((t) => t.path === path);
          if (idx >= 0) return prev.map((t, i) => (i === idx ? mediaTab : t));
          return [...prev, mediaTab];
        });
        return;
      }

      // Optimistically add loading tab
      const placeholder: OpenFileTab = {
        path,
        kind: "text",
        content: existing?.content ?? "",
        originalContent: existing?.originalContent ?? "",
        size: cachedEntry?.size ?? 0,
        modTime: cachedEntry?.mod_time ?? "",
        loading: true,
        pendingReveal: opts?.line ? { line: opts.line, column: opts.column ?? 1 } : undefined,
      };
      setTabs((prev) => {
        const idx = prev.findIndex((t) => t.path === path);
        if (idx >= 0) return prev.map((t, i) => (i === idx ? placeholder : t));
        return [...prev, placeholder];
      });

      try {
        const f = await v2.readFile(projectId, path);
        let diffOriginal: string | undefined;
        let diffIsNew: boolean | undefined;
        if (opts?.diff) {
          try {
            const d = await v2.fileDiff(projectId, path);
            diffOriginal = d.original;
            diffIsNew = d.is_new;
          } catch {
            // Fall back to regular editor
          }
        }
        setTabs((prev) =>
          prev.map((t) =>
            t.path === path
              ? {
                  ...t,
                  kind: "text",
                  content: f.content,
                  originalContent: f.content,
                  size: f.size,
                  modTime: f.mod_time,
                  loading: false,
                  error: undefined,
                  conflict: false,
                  diffMode: Boolean(opts?.diff && diffOriginal !== undefined),
                  diffOriginal,
                  diffIsNew,
                }
              : t,
          ),
        );
      } catch (e) {
        if (e instanceof ApiError && e.status === 415) {
          // Server detected binary file -> switch gracefully to binary preview card
          setTabs((prev) =>
            prev.map((t) =>
              t.path === path
                ? { ...t, kind: "binary", loading: false, error: undefined }
                : t,
            ),
          );
          return;
        }
        setTabs((prev) =>
          prev.map((t) =>
            t.path === path ? { ...t, loading: false, error: (e as Error).message } : t,
          ),
        );
      }
    },
    [tabs, dirCache, projectId, toastError],
  );

  const activeTab = useMemo(
    () => tabs.find((t) => t.path === activePath) ?? null,
    [tabs, activePath],
  );
  const activeDirty = Boolean(
    activeTab && activeTab.kind === "text" && activeTab.content !== activeTab.originalContent,
  );

  // Reveal pending line/col in Monaco once active tab finishes loading
  useEffect(() => {
    if (!activeTab?.pendingReveal || activeTab.loading || activeTab.diffMode) return;
    const editor = editorRef.current;
    if (!editor) return;
    const { line, column } = activeTab.pendingReveal;
    editor.revealLineInCenter(line);
    editor.setPosition({ lineNumber: line, column });
    editor.focus();
    setTabs((prev) =>
      prev.map((t) => (t.path === activeTab.path ? { ...t, pendingReveal: undefined } : t)),
    );
  }, [activeTab]);

  const saveTab = useCallback(
    async (tab: OpenFileTab | null, force = false, opts?: { silent?: boolean }) => {
      if (!tab || tab.kind !== "text") return;
      const contentToSave = tab.content;
      if (!force && contentToSave === tab.originalContent) return;
      setSavingPath(tab.path);
      try {
        const res = await v2.writeFile(
          projectId,
          tab.path,
          contentToSave,
          force ? undefined : tab.modTime || undefined,
        );
        const newSize = new TextEncoder().encode(contentToSave).length;
        const savedModTime = res.mod_time ?? tab.modTime;
        recentlySavedRef.current.set(tab.path, { modTime: savedModTime, at: Date.now() });
        // Preserve any keystrokes typed while the save request was in flight by
        // setting originalContent to contentToSave rather than overwriting t.content.
        setTabs((prev) =>
          prev.map((t) =>
            t.path === tab.path
              ? {
                  ...t,
                  originalContent: contentToSave,
                  modTime: savedModTime,
                  size: newSize,
                  conflict: false,
                  deletedOnDisk: false,
                }
              : t,
          ),
        );
        if (opts?.silent) {
          setAutoSavedFlash(true);
          if (autoSavedTimerRef.current !== null) {
            window.clearTimeout(autoSavedTimerRef.current);
          }
          autoSavedTimerRef.current = window.setTimeout(() => {
            setAutoSavedFlash(false);
            autoSavedTimerRef.current = null;
          }, 1600);
        } else {
          success("Saved", tab.path);
        }
        void gitStatusQuery.refetch();
        if (tab.path === ".sld/config.yaml") onConfigSaved?.();
      } catch (e) {
        if (e instanceof ApiError && e.status === 409) {
          setTabs((prev) => prev.map((t) => (t.path === tab.path ? { ...t, conflict: true } : t)));
        } else {
          toastError("Could not save file", (e as Error).message);
        }
      } finally {
        setSavingPath(null);
      }
    },
    [projectId, success, toastError, gitStatusQuery, onConfigSaved],
  );

  const activeTabPath = activeTab?.path;
  const activeTabKind = activeTab?.kind;
  const activeTabLoading = activeTab?.loading;
  const activeTabContent = activeTab?.content;
  const activeTabOriginalContent = activeTab?.originalContent;
  const activeTabConflict = activeTab?.conflict;
  const activeTabDeletedOnDisk = activeTab?.deletedOnDisk;

  // Debounced Auto Save (900ms after last edit). Automatically pauses on conflicted or deleted tabs.
  useEffect(() => {
    if (!autoSave || !activeTabPath || activeTabKind !== "text") return;
    if (activeTabLoading || activeTabConflict || activeTabDeletedOnDisk) return;
    if (activeTabContent === activeTabOriginalContent) return;
    if (savingPath === activeTabPath) return;

    const targetPath = activeTabPath;
    const timer = window.setTimeout(() => {
      const latest = tabsRef.current.find((t) => t.path === targetPath);
      if (
        latest &&
        latest.kind === "text" &&
        !latest.conflict &&
        !latest.deletedOnDisk &&
        latest.content !== latest.originalContent
      ) {
        void saveTab(latest, false, { silent: true });
      }
    }, 900);

    return () => window.clearTimeout(timer);
  }, [
    autoSave,
    activeTabPath,
    activeTabKind,
    activeTabLoading,
    activeTabContent,
    activeTabOriginalContent,
    activeTabConflict,
    activeTabDeletedOnDisk,
    savingPath,
    saveTab,
  ]);

  // Keep latest mutable refs so SSE watcher handlers never stale-close or cause reconnect loops.
  const tabsRef = useRef(tabs);
  const expandedRef = useRef(expanded);
  const activePathRef = useRef(activePath);
  const loadDirRef = useRef(loadDir);
  const gitRefetchRef = useRef(gitStatusQuery.refetch);
  useEffect(() => {
    tabsRef.current = tabs;
  }, [tabs]);
  useEffect(() => {
    expandedRef.current = expanded;
  }, [expanded]);
  useEffect(() => {
    activePathRef.current = activePath;
  }, [activePath]);
  useEffect(() => {
    loadDirRef.current = loadDir;
  }, [loadDir]);
  useEffect(() => {
    gitRefetchRef.current = gitStatusQuery.refetch;
  }, [gitStatusQuery.refetch]);

  // Stable serialized watch target key: changes only when expanded folders or open tab paths change.
  const watchTargetKey = useMemo(() => {
    const dirs = Array.from(expanded).sort();
    const files = tabs.map((t) => t.path).sort();
    return JSON.stringify({ dirs, files });
  }, [expanded, tabs]);

  // Live SSE watcher: auto-updates tree, open editor tabs (preserving cursor/scroll),
  // media previews, and Git badges whenever files/folders change from a host IDE or CLI.
  useEffect(() => {
    if (!projectId || !liveSyncEnabled) {
      setLiveSyncState("paused");
      return;
    }

    let es: EventSource | null = null;
    let closed = false;
    setLiveSyncState("connecting");

    const flashSynced = () => {
      setJustSynced(true);
      if (justSyncedTimerRef.current !== null) {
        window.clearTimeout(justSyncedTimerRef.current);
      }
      justSyncedTimerRef.current = window.setTimeout(() => {
        setJustSynced(false);
        justSyncedTimerRef.current = null;
      }, 1800);
    };

    const connectTimer = window.setTimeout(() => {
      if (closed) return;
      const parsed = JSON.parse(watchTargetKey) as { dirs: string[]; files: string[] };
      const url = v2.watchFilesUrl(projectId, parsed.dirs, parsed.files);
      es = new EventSource(url);

      es.addEventListener("ready", () => {
        if (!closed) setLiveSyncState("connected");
      });

      es.onopen = () => {
        if (!closed) setLiveSyncState("connected");
      };

      es.onerror = () => {
        if (!closed) setLiveSyncState("connecting");
      };

      es.addEventListener("change", (ev) => {
        if (closed) return;
        let delta: FileWatchDelta;
        try {
          delta = JSON.parse((ev as MessageEvent<string>).data) as FileWatchDelta;
        } catch {
          return;
        }

        let didUpdate = false;

        // 1. Refresh only expanded folders that actually changed on disk.
        if (delta.dirs && delta.dirs.length > 0) {
          const openDirs = expandedRef.current;
          for (const d of delta.dirs) {
            if (openDirs.has(d)) {
              didUpdate = true;
              void loadDirRef.current(d);
            }
          }
        }

        // 2. Sync modified open tabs (auto-reload clean tabs in place; flag dirty tabs).
        if (delta.changed_files && delta.changed_files.length > 0) {
          for (const filePath of delta.changed_files) {
            const tab = tabsRef.current.find((t) => t.path === filePath);
            if (!tab) continue;

            const incomingMod = delta.file_mod_times?.[filePath];
            const recentSave = recentlySavedRef.current.get(filePath);
            if (
              (incomingMod && tab.modTime && incomingMod === tab.modTime) ||
              (recentSave && Date.now() - recentSave.at < 2500 && (!incomingMod || recentSave.modTime === incomingMod))
            ) {
              continue;
            }

            didUpdate = true;

            if (tab.kind === "image" || tab.kind === "pdf") {
              setTabs((prev) =>
                prev.map((t) =>
                  t.path === filePath
                    ? { ...t, cacheBust: Date.now(), deletedOnDisk: false, modTime: incomingMod ?? t.modTime }
                    : t,
                ),
              );
              continue;
            }

            if (tab.kind !== "text") {
              setTabs((prev) =>
                prev.map((t) =>
                  t.path === filePath ? { ...t, deletedOnDisk: false, modTime: incomingMod ?? t.modTime } : t,
                ),
              );
              continue;
            }

            const isDirty = tab.content !== tab.originalContent;
            if (isDirty) {
              setTabs((prev) =>
                prev.map((t) => (t.path === filePath ? { ...t, conflict: true, deletedOnDisk: false } : t)),
              );
              continue;
            }

            // Clean open text tab -> seamlessly fetch latest code & preserve cursor/scroll!
            void v2
              .readFile(projectId, filePath)
              .then(async (fresh) => {
                if (closed) return;
                const latestTab = tabsRef.current.find((t) => t.path === filePath);
                if (!latestTab) return;
                // Re-check dirty right before applying in case user started typing during fetch.
                if (latestTab.content !== latestTab.originalContent) {
                  setTabs((prev) =>
                    prev.map((t) => (t.path === filePath ? { ...t, conflict: true, deletedOnDisk: false } : t)),
                  );
                  return;
                }

                const isActiveEditor = activePathRef.current === filePath && !latestTab.diffMode;
                const editor = isActiveEditor ? editorRef.current : null;
                const savedPos = editor?.getPosition() ?? null;
                const savedScrollTop = editor?.getScrollTop() ?? null;

                let diffOriginal = latestTab.diffOriginal;
                let diffIsNew = latestTab.diffIsNew;
                if (latestTab.diffMode) {
                  try {
                    const diff = await v2.fileDiff(projectId, filePath);
                    diffOriginal = diff.original;
                    diffIsNew = diff.is_new;
                  } catch {
                    // Keep existing diff base
                  }
                }

                setTabs((prev) =>
                  prev.map((t) =>
                    t.path === filePath
                      ? {
                          ...t,
                          content: fresh.content,
                          originalContent: fresh.content,
                          size: fresh.size,
                          modTime: fresh.mod_time,
                          conflict: false,
                          deletedOnDisk: false,
                          diffOriginal,
                          diffIsNew,
                        }
                      : t,
                  ),
                );

                if (editor && savedPos) {
                  requestAnimationFrame(() => {
                    editor.setPosition(savedPos);
                    if (savedScrollTop !== null) editor.setScrollTop(savedScrollTop);
                  });
                }
              })
              .catch(() => {
                // File may be mid-write or temporarily locked; next tick will retry cleanly.
              });
          }
        }

        // 3. Flag open tabs whose files were deleted externally on disk.
        if (delta.deleted_files && delta.deleted_files.length > 0) {
          const delSet = new Set(delta.deleted_files);
          didUpdate = true;
          setTabs((prev) =>
            prev.map((t) => (delSet.has(t.path) ? { ...t, deletedOnDisk: true } : t)),
          );
        }

        // 4. Refresh Git badges (throttled to at most once every 1.5s).
        if (delta.git_changed) {
          const now = Date.now();
          if (now - lastGitRefetchRef.current > 1500) {
            lastGitRefetchRef.current = now;
            void gitRefetchRef.current();
          }
        }

        if (didUpdate) flashSynced();
      });
    }, 250);

    return () => {
      closed = true;
      window.clearTimeout(connectTimer);
      if (es) es.close();
    };
  }, [projectId, liveSyncEnabled, watchTargetKey]);

  // Keep a ref to latest saveTab + activeTab for Monaco's Ctrl+S binding
  const saveRef = useRef<() => void>(() => {});
  useEffect(() => {
    saveRef.current = () => {
      if (activeTab) void saveTab(activeTab);
    };
  }, [activeTab, saveTab]);

  const closeTab = useCallback(
    (path: string) => {
      const target = tabs.find((t) => t.path === path);
      if (target && target.kind === "text" && target.content !== target.originalContent) {
        if (!window.confirm(`Discard unsaved changes in ${baseName(path)}?`)) return;
      }
      setTabs((prev) => {
        const idx = prev.findIndex((t) => t.path === path);
        const next = prev.filter((t) => t.path !== path);
        if (activePath === path) {
          const fallback = next[Math.min(idx, next.length - 1)]?.path ?? null;
          setActivePath(fallback);
        }
        return next;
      });
    },
    [tabs, activePath],
  );

  const toggleDiffForActive = useCallback(async () => {
    if (!activeTab || activeTab.kind !== "text") return;
    if (activeTab.diffMode) {
      setTabs((prev) => prev.map((t) => (t.path === activeTab.path ? { ...t, diffMode: false } : t)));
      return;
    }
    setTabs((prev) =>
      prev.map((t) => (t.path === activeTab.path ? { ...t, diffMode: true, diffLoading: true } : t)),
    );
    try {
      const diff = await v2.fileDiff(projectId, activeTab.path);
      setTabs((prev) =>
        prev.map((t) =>
          t.path === activeTab.path
            ? { ...t, diffMode: true, diffOriginal: diff.original, diffIsNew: diff.is_new, diffLoading: false }
            : t,
        ),
      );
    } catch (e) {
      toastError("Could not load Git diff", (e as Error).message);
      setTabs((prev) =>
        prev.map((t) => (t.path === activeTab.path ? { ...t, diffMode: false, diffLoading: false } : t)),
      );
    }
  }, [activeTab, projectId, toastError]);

  // Inline create / rename submit
  const commitInlineEdit = useCallback(async () => {
    if (!inlineEdit) return;
    const raw = inlineEdit.value.trim().replace(/^\/+|\/+$/g, "");
    if (!raw) {
      setInlineEdit(null);
      return;
    }
    const parent = inlineEdit.parentDir;
    const fullPath = parent ? `${parent}/${raw}` : raw;

    try {
      if (inlineEdit.mode === "new-file") {
        // Auto-create nested parent folders if user typed e.g. "Services/Billing.php"
        const nestedParent = parentDirOf(fullPath);
        if (nestedParent && nestedParent !== parent) {
          try {
            await v2.mkdir(projectId, nestedParent);
          } catch {
            // Folder may already exist
          }
        }
        await v2.writeFile(projectId, fullPath, "");
        setInlineEdit(null);
        await refreshTree([parent, ...(nestedParent ? [nestedParent] : [])]);
        void openFile(fullPath);
        success("Created file", fullPath);
      } else if (inlineEdit.mode === "new-folder") {
        await v2.mkdir(projectId, fullPath);
        setInlineEdit(null);
        setExpanded((prev) => new Set([...prev, parent, fullPath]));
        await refreshTree([parent, fullPath]);
        success("Created folder", fullPath);
      } else if (inlineEdit.mode === "rename" && inlineEdit.targetPath) {
        const from = inlineEdit.targetPath;
        if (from === fullPath) {
          setInlineEdit(null);
          return;
        }
        await v2.renameFile(projectId, from, fullPath);
        setInlineEdit(null);
        // Update any open tabs whose path was renamed (or inside a renamed folder)
        setTabs((prev) =>
          prev.map((t) => {
            if (t.path === from) return { ...t, path: fullPath };
            if (t.path.startsWith(from + "/")) {
              return { ...t, path: fullPath + t.path.slice(from.length) };
            }
            return t;
          }),
        );
        setActivePath((prev) => {
          if (prev === from) return fullPath;
          if (prev && prev.startsWith(from + "/")) return fullPath + prev.slice(from.length);
          return prev;
        });
        await refreshTree([parentDirOf(from), parentDirOf(fullPath)]);
        success("Renamed", `${baseName(from)} → ${baseName(fullPath)}`);
      }
    } catch (e) {
      toastError("Operation failed", (e as Error).message);
    }
  }, [inlineEdit, projectId, refreshTree, openFile, success, toastError]);

  const startInlineCreate = useCallback(
    (mode: "new-file" | "new-folder", parentDir: string) => {
      setSidebarMode("explorer");
      setExpanded((prev) => new Set([...prev, parentDir]));
      if (!dirCache[parentDir]) {
        void loadDir(parentDir);
      }
      setInlineEdit({ mode, parentDir, value: "" });
    },
    [dirCache, loadDir],
  );

  const handleDuplicate = useCallback(
    async (entry: FileEntry) => {
      try {
        const res = await v2.duplicateFile(projectId, entry.path);
        await refreshTree([parentDirOf(entry.path)]);
        void openFile(res.path);
        success("Duplicated", res.path);
      } catch (e) {
        toastError("Could not duplicate", (e as Error).message);
      }
    },
    [projectId, refreshTree, openFile, success, toastError],
  );

  const confirmDelete = useCallback(async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await v2.deleteFile(projectId, deleteTarget.path);
      const removed = deleteTarget.path;
      setTabs((prev) => {
        const next = prev.filter((t) => t.path !== removed && !t.path.startsWith(removed + "/"));
        if (activePath === removed || activePath?.startsWith(removed + "/")) {
          setActivePath(next[0]?.path ?? null);
        }
        return next;
      });
      await refreshTree([parentDirOf(removed)]);
      success("Deleted", removed);
      setDeleteTarget(null);
    } catch (e) {
      toastError("Could not delete", (e as Error).message);
    } finally {
      setDeleting(false);
    }
  }, [deleteTarget, projectId, activePath, refreshTree, success, toastError]);

  const handleUpload = useCallback(
    async (dir: string, files: FileList | File[]) => {
      if (!files || files.length === 0) return;
      setUploading(true);
      try {
        const res = await v2.uploadFiles(projectId, dir, files);
        setExpanded((prev) => new Set([...prev, dir]));
        await refreshTree([dir]);
        success(
          "Uploaded",
          res.uploaded.length === 1 ? res.uploaded[0] : `${res.uploaded.length} files uploaded`,
        );
        if (res.uploaded.length === 1) {
          void openFile(res.uploaded[0]);
        }
      } catch (e) {
        toastError("Upload failed", (e as Error).message);
      } finally {
        setUploading(false);
      }
    },
    [projectId, refreshTree, success, toastError, openFile],
  );

  // Open external jump target (e.g. clicking file:line stack trace in Shell).
  const openFileRef = useRef(openFile);
  useEffect(() => {
    openFileRef.current = openFile;
  }, [openFile]);
  useEffect(() => {
    if (!openTarget?.path) return;
    void openFileRef.current(openTarget.path, { line: openTarget.line, column: 1 });
  }, [openTarget]);

  const formatActiveTab = useCallback(async () => {
    if (!activeTab || activeTab.kind !== "text" || activeTab.loading) return;
    setFormatting(true);
    try {
      const res = await v2.formatFile(projectId, activeTab.path, activeTab.content);
      if (res.changed) {
        setTabs((prev) =>
          prev.map((t) => (t.path === activeTab.path ? { ...t, content: res.formatted } : t)),
        );
        success("Formatted", `${baseName(activeTab.path)} (${res.formatter})`);
      } else {
        success("Already formatted", `${baseName(activeTab.path)} (${res.formatter})`);
      }
    } catch (e) {
      toastError("Format failed", (e as Error).message);
    } finally {
      setFormatting(false);
    }
  }, [activeTab, projectId, success, toastError]);

  const moveTreeEntry = useCallback(
    async (fromPath: string, targetDir: string) => {
      if (!fromPath || fromPath === ".git" || fromPath.startsWith(".git/")) return;
      const name = baseName(fromPath);
      const toPath = targetDir ? `${targetDir}/${name}` : name;
      if (fromPath === toPath || toPath.startsWith(fromPath + "/")) return;
      try {
        await v2.renameFile(projectId, fromPath, toPath);
        setTabs((prev) =>
          prev.map((t) => {
            if (t.path === fromPath) return { ...t, path: toPath };
            if (t.path.startsWith(fromPath + "/")) return { ...t, path: toPath + t.path.slice(fromPath.length) };
            return t;
          }),
        );
        setActivePath((prev) => {
          if (prev === fromPath) return toPath;
          if (prev && prev.startsWith(fromPath + "/")) return toPath + prev.slice(fromPath.length);
          return prev;
        });
        setSplitPath((prev) => {
          if (prev === fromPath) return toPath;
          if (prev && prev.startsWith(fromPath + "/")) return toPath + prev.slice(fromPath.length);
          return prev;
        });
        setExpanded((prev) => new Set([...prev, targetDir]));
        await refreshTree([parentDirOf(fromPath), targetDir]);
        success("Moved", `${name} → ${targetDir || "/"}`);
      } catch (e) {
        toastError("Move failed", (e as Error).message);
      }
    },
    [projectId, refreshTree, success, toastError],
  );

  const runReplaceAll = useCallback(async () => {
    const q = contentQuery.trim();
    if (!q) return;
    setReplacing(true);
    try {
      const preview = await v2.replaceInFiles(projectId, {
        query: q,
        replacement: replaceText,
        case_sensitive: contentCase,
        regex: contentRegex,
        whole_word: contentWholeWord,
        include: includeGlob,
        exclude: excludeGlob,
        dry_run: true,
      });
      if (preview.total_replacements === 0) {
        toastError("Nothing to replace", "No matching occurrences found.");
        return;
      }
      if (
        !window.confirm(
          `Replace ${preview.total_replacements} occurrence${preview.total_replacements === 1 ? "" : "s"} across ${preview.files_changed} file${preview.files_changed === 1 ? "" : "s"}?`,
        )
      ) {
        return;
      }
      const res = await v2.replaceInFiles(projectId, {
        query: q,
        replacement: replaceText,
        case_sensitive: contentCase,
        regex: contentRegex,
        whole_word: contentWholeWord,
        include: includeGlob,
        exclude: excludeGlob,
        dry_run: false,
      });
      success(
        "Replaced",
        `${res.total_replacements} occurrence${res.total_replacements === 1 ? "" : "s"} in ${res.files_changed} file${res.files_changed === 1 ? "" : "s"}`,
      );
      // Reload any open clean tabs that were updated
      const touched = new Set(res.results.map((r) => r.path));
      for (const t of tabsRef.current) {
        if (touched.has(t.path) && t.kind === "text" && t.content === t.originalContent) {
          void openFile(t.path, { forceReload: true });
        }
      }
      // Refresh search matches & git badges
      const refreshed = await v2.searchFilesByContent(projectId, q, {
        caseSensitive: contentCase,
        regex: contentRegex,
        wholeWord: contentWholeWord,
        include: includeGlob,
        exclude: excludeGlob,
      });
      setContentMatches(refreshed.matches);
      setContentTruncated(refreshed.truncated);
      void gitStatusQuery.refetch();
    } catch (e) {
      toastError("Replace failed", (e as Error).message);
    } finally {
      setReplacing(false);
    }
  }, [
    projectId,
    contentQuery,
    replaceText,
    contentCase,
    contentRegex,
    contentWholeWord,
    includeGlob,
    excludeGlob,
    success,
    toastError,
    openFile,
    gitStatusQuery,
  ]);

  const startTerminalResize = useCallback(
    (ev: React.MouseEvent) => {
      ev.preventDefault();
      const startY = ev.clientY;
      const startH = terminalHeight;
      setResizingTerminal(true);
      document.body.style.cursor = "row-resize";
      document.body.style.userSelect = "none";

      const onMove = (m: MouseEvent) => {
        const next = Math.max(140, Math.min(440, startH + (startY - m.clientY)));
        setTerminalHeight(next);
      };
      const onUp = () => {
        setResizingTerminal(false);
        document.body.style.cursor = "";
        document.body.style.userSelect = "";
        window.removeEventListener("mousemove", onMove);
        window.removeEventListener("mouseup", onUp);
      };
      window.addEventListener("mousemove", onMove);
      window.addEventListener("mouseup", onUp);
    },
    [terminalHeight],
  );

  // Global keyboard shortcuts inside the Files view: Ctrl+P, Ctrl+Shift+F, Ctrl+S, Ctrl+`, Shift+Alt+F
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const mod = e.ctrlKey || e.metaKey;
      if (mod && !e.shiftKey && e.key.toLowerCase() === "p") {
        e.preventDefault();
        setQuickOpenVisible(true);
        setQuickQuery("");
        setQuickIdx(0);
        setTimeout(() => quickInputRef.current?.focus(), 0);
      } else if (mod && e.shiftKey && e.key.toLowerCase() === "o") {
        if (activeTab && activeTab.kind === "text") {
          e.preventDefault();
          setSymbolPaletteOpen(true);
          setSymbolQuery("");
          setSymbolIdx(0);
          setTimeout(() => symbolInputRef.current?.focus(), 0);
        }
      } else if (mod && e.shiftKey && e.key.toLowerCase() === "f") {
        e.preventDefault();
        setSidebarMode("search");
        setTimeout(() => contentInputRef.current?.focus(), 0);
      } else if (mod && e.key === "`" && project) {
        e.preventDefault();
        setTerminalOpen((v) => !v);
      } else if (e.shiftKey && e.altKey && e.key.toLowerCase() === "f") {
        if (activeTab && activeTab.kind === "text") {
          e.preventDefault();
          void formatActiveTab();
        }
      } else if (mod && e.key.toLowerCase() === "s") {
        if (activeTab && activeTab.kind === "text") {
          e.preventDefault();
          void saveTab(activeTab);
        }
      } else if (e.key === "Escape") {
        if (quickOpenVisible) setQuickOpenVisible(false);
        if (symbolPaletteOpen) setSymbolPaletteOpen(false);
        if (settingsOpen) setSettingsOpen(false);
        if (contextMenu) setContextMenu(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [activeTab, saveTab, formatActiveTab, project, quickOpenVisible, symbolPaletteOpen, settingsOpen, contextMenu]);

  // Dismiss editor settings popover on outside click
  useEffect(() => {
    if (!settingsOpen) return;
    const onDown = (e: MouseEvent) => {
      if (settingsRef.current && !settingsRef.current.contains(e.target as Node)) {
        setSettingsOpen(false);
      }
    };
    window.addEventListener("mousedown", onDown);
    return () => window.removeEventListener("mousedown", onDown);
  }, [settingsOpen]);

  // Extract outline symbols for active text file & compute symbol at current cursor line
  const activeSymbols = useMemo(() => {
    if (!activeTab || activeTab.kind !== "text") return [];
    return extractFileSymbols(activeTab.content, languageFor(baseName(activeTab.path)));
  }, [activeTab]);

  const activeSymbolAtCursor = useMemo(() => {
    let found = null as (typeof activeSymbols)[number] | null;
    for (const sym of activeSymbols) {
      if (sym.line <= cursorPos.line) found = sym;
      else break;
    }
    return found;
  }, [activeSymbols, cursorPos.line]);

  const filteredSymbols = useMemo(() => {
    const q = symbolQuery.trim().toLowerCase();
    if (!q) return activeSymbols;
    return activeSymbols.filter(
      (s) => s.name.toLowerCase().includes(q) || (s.detail?.toLowerCase().includes(q) ?? false),
    );
  }, [activeSymbols, symbolQuery]);

  const jumpToLine = useCallback((line: number, column = 1) => {
    const editor = editorRef.current;
    if (!editor) return;
    editor.revealLineInCenter(line);
    editor.setPosition({ lineNumber: line, column });
    editor.focus();
  }, []);

  const activeTabModTime = activeTab?.modTime;
  const activeTabDiffMode = activeTab?.diffMode;

  // Debounced syntax diagnostics -> Monaco editor markers
  useEffect(() => {
    if (diagTimerRef.current !== null) {
      window.clearTimeout(diagTimerRef.current);
      diagTimerRef.current = null;
    }
    if (!activeTabPath || activeTabKind !== "text" || activeTabLoading) {
      setDiagnostics([]);
      setDiagnosticsChecker("");
      const monaco = monacoRef.current;
      const model = editorRef.current?.getModel();
      if (monaco && model) {
        monaco.editor.setModelMarkers(model, "sld-diagnostics", []);
      }
      return;
    }
    const targetPath = activeTabPath;
    const targetContent = activeTabContent ?? "";
    let cancelled = false;
    diagTimerRef.current = window.setTimeout(async () => {
      try {
        const res = await v2.fileDiagnostics(projectId, targetPath, targetContent);
        if (cancelled) return;
        const list = res.diagnostics ?? [];
        setDiagnostics(list);
        setDiagnosticsChecker(res.checker ?? "");
        const monaco = monacoRef.current;
        const model = editorRef.current?.getModel();
        if (monaco && model) {
          monaco.editor.setModelMarkers(
            model,
            "sld-diagnostics",
            list.map((d) => ({
              startLineNumber: Math.max(1, d.line),
              startColumn: Math.max(1, d.column),
              endLineNumber: Math.max(1, d.end_line || d.line),
              endColumn: Math.max(2, d.end_column || d.column + 1),
              message: d.message,
              source: d.source || res.checker || "sld",
              severity:
                d.severity === "warning"
                  ? monaco.MarkerSeverity.Warning
                  : monaco.MarkerSeverity.Error,
            })),
          );
        }
      } catch {
        // Ignore transient lint errors
      }
    }, 650);
    return () => {
      cancelled = true;
      if (diagTimerRef.current !== null) {
        window.clearTimeout(diagTimerRef.current);
        diagTimerRef.current = null;
      }
    };
  }, [projectId, activeTabPath, activeTabContent, activeTabLoading, activeTabKind]);

  const toggleBlame = useCallback(() => {
    setBlameEnabled((prev) => {
      const next = !prev;
      try {
        localStorage.setItem("sld_files_git_blame", String(next));
      } catch {
        // Ignore storage errors
      }
      return next;
    });
  }, []);

  // Fetch Git Blame for active tracked file
  useEffect(() => {
    if (!blameEnabled || !isGitRepo || !activeTabPath || activeTabKind !== "text" || activeTabLoading) {
      setBlameLines(new Map());
      return;
    }
    let cancelled = false;
    v2.fileBlame(projectId, activeTabPath)
      .then((res) => {
        if (cancelled) return;
        const map = new Map<number, FileBlameLine>();
        if (res.supported && res.lines) {
          for (const ln of res.lines) {
            map.set(ln.line, ln);
          }
        }
        setBlameLines(map);
      })
      .catch(() => {
        if (!cancelled) setBlameLines(new Map());
      });
    return () => {
      cancelled = true;
    };
  }, [projectId, blameEnabled, isGitRepo, activeTabPath, activeTabModTime, activeTabLoading, activeTabKind]);

  const activeBlameLine = blameLines.get(cursorPos.line) ?? null;

  // Apply GitLens-style inline blame ghost annotation on active cursor line
  useEffect(() => {
    const editor = editorRef.current;
    const monaco = monacoRef.current;
    if (!editor || !monaco) return;
    if (!blameEnabled || !activeBlameLine || !activeTabPath || activeTabDiffMode || activeTabKind !== "text") {
      if (blameDecoRef.current.length > 0) {
        blameDecoRef.current = editor.deltaDecorations(blameDecoRef.current, []);
      }
      return;
    }
    const model = editor.getModel();
    if (!model || cursorPos.line > model.getLineCount()) return;
    const maxCol = model.getLineMaxColumn(cursorPos.line);
    const shortSummary =
      activeBlameLine.summary.length > 56
        ? `${activeBlameLine.summary.slice(0, 53)}…`
        : activeBlameLine.summary;
    const label = activeBlameLine.uncommitted
      ? "Not Committed Yet"
      : `${activeBlameLine.author}, ${activeBlameLine.relative_date}${shortSummary ? ` • ${shortSummary}` : ""}`;
    const hoverMd = activeBlameLine.uncommitted
      ? `**Uncommitted change** (working tree)`
      : `**${activeBlameLine.author}** (${activeBlameLine.relative_date})\n\n\`${activeBlameLine.short_hash}\` — ${activeBlameLine.summary}`;
    blameDecoRef.current = editor.deltaDecorations(blameDecoRef.current, [
      {
        range: new monaco.Range(cursorPos.line, 1, cursorPos.line, maxCol),
        options: {
          isWholeLine: false,
          linesDecorationsClassName: "sld-blame-gutter",
          hoverMessage: { value: hoverMd },
          after: {
            content: `   ${label}`,
            inlineClassName: "sld-blame-inline",
          },
        },
      },
    ]);
  }, [blameEnabled, activeBlameLine, cursorPos.line, activeTabPath, activeTabDiffMode, activeTabKind]);

  const openBlameCommit = useCallback(
    async (hash: string) => {
      if (!hash || /^0+$/.test(hash)) return;
      setBlameCommitModal({ loading: true });
      try {
        const detail = await v2.gitCommitDetail(projectId, hash);
        setBlameCommitModal({ loading: false, detail });
      } catch (e) {
        setBlameCommitModal({ loading: false, error: (e as Error).message });
      }
    },
    [projectId],
  );

  const revealDirInExplorer = useCallback(
    async (dirPath: string) => {
      setSidebarCollapsed(false);
      setSidebarMode("explorer");
      const parts = dirPath.split("/").filter(Boolean);
      const nextExpanded = new Set(expanded);
      let acc = "";
      for (const part of parts) {
        acc = acc ? `${acc}/${part}` : part;
        nextExpanded.add(acc);
        if (!dirCache[acc]) {
          await loadDir(acc);
        }
      }
      setExpanded(nextExpanded);
    },
    [expanded, dirCache, loadDir],
  );

  // Dismiss context menu on outside click
  useEffect(() => {
    if (!contextMenu) return;
    const onDown = (e: MouseEvent) => {
      if (contextMenuRef.current && !contextMenuRef.current.contains(e.target as Node)) {
        setContextMenu(null);
      }
    };
    window.addEventListener("mousedown", onDown, true);
    return () => window.removeEventListener("mousedown", onDown, true);
  }, [contextMenu]);

  // Debounced Quick Open filename search
  useEffect(() => {
    if (!quickOpenVisible) return;
    let cancelled = false;
    setQuickLoading(true);
    const timer = window.setTimeout(async () => {
      try {
        const res = await v2.searchFilesByName(projectId, quickQuery);
        if (!cancelled) {
          setQuickFiles(res.files);
          setQuickIdx(0);
        }
      } catch {
        if (!cancelled) setQuickFiles([]);
      } finally {
        if (!cancelled) setQuickLoading(false);
      }
    }, quickQuery ? 120 : 0);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [quickOpenVisible, quickQuery, projectId]);

  // Debounced Find in Files content search
  useEffect(() => {
    if (sidebarMode !== "search") return;
    const q = contentQuery.trim();
    if (!q) {
      setContentMatches([]);
      setContentTruncated(false);
      setContentSearching(false);
      return;
    }
    let cancelled = false;
    setContentSearching(true);
    const timer = window.setTimeout(async () => {
      try {
        const res = await v2.searchFilesByContent(projectId, q, {
          caseSensitive: contentCase,
          regex: contentRegex,
          wholeWord: contentWholeWord,
          include: includeGlob,
          exclude: excludeGlob,
        });
        if (!cancelled) {
          setContentMatches(res.matches);
          setContentTruncated(res.truncated);
        }
      } catch {
        if (!cancelled) setContentMatches([]);
      } finally {
        if (!cancelled) setContentSearching(false);
      }
    }, 220);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [sidebarMode, contentQuery, contentCase, contentRegex, contentWholeWord, includeGlob, excludeGlob, projectId]);

  // Group content search matches by file
  const groupedMatches = useMemo(() => {
    const map = new Map<string, FileContentMatch[]>();
    for (const m of contentMatches) {
      const list = map.get(m.path) ?? [];
      list.push(m);
      map.set(m.path, list);
    }
    return Array.from(map.entries());
  }, [contentMatches]);

  // Target folder for toolbar New File / New Folder / Upload buttons
  const currentTargetDir = useMemo(() => {
    if (!selectedPath) return "";
    // Check if selectedPath is a known directory in cache
    const parent = parentDirOf(selectedPath);
    const entry = dirCache[parent]?.find((e) => e.path === selectedPath);
    if (entry?.is_dir) return entry.path;
    return parent;
  }, [selectedPath, dirCache]);

  const openTreeMenu = (e: React.MouseEvent, entry: FileEntry | null) => {
    e.preventDefault();
    e.stopPropagation();
    const menuW = 216;
    const menuH = entry ? (entry.is_dir ? 235 : 290) : 130;
    const x = Math.max(8, Math.min(e.clientX, window.innerWidth - menuW - 8));
    const y = Math.max(8, Math.min(e.clientY, window.innerHeight - menuH - 8));
    setContextMenu({ x, y, entry });
  };

  const onDropOnDir = (e: DragEvent, targetDir: string) => {
    e.preventDefault();
    e.stopPropagation();
    setDragTargetDir(null);
    const movedPath = e.dataTransfer.getData("application/x-sld-path") || draggingTreePath;
    setDraggingTreePath(null);
    if (movedPath) {
      void moveTreeEntry(movedPath, targetDir);
      return;
    }
    if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
      void handleUpload(targetDir, e.dataTransfer.files);
    }
  };

  // Recursive file tree renderer
  const renderTreeNodes = (dirPath: string, depth: number) => {
    const entries = (dirCache[dirPath] ?? []).filter(
      (e) => showHidden || !e.name.startsWith("."),
    );
    const showInlineHere =
      inlineEdit && (inlineEdit.mode === "new-file" || inlineEdit.mode === "new-folder") && inlineEdit.parentDir === dirPath;

    return (
      <>
        {showInlineHere && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void commitInlineEdit();
            }}
            style={{ paddingLeft: `${depth * 14 + 10}px` }}
            className="flex items-center gap-1.5 pr-2 py-1"
          >
            {inlineEdit.mode === "new-folder" ? (
              <FolderPlus size={14} className="text-blue-400 shrink-0" />
            ) : (
              <FilePlus size={14} className="text-emerald-400 shrink-0" />
            )}
            <input
              autoFocus
              value={inlineEdit.value}
              onChange={(e) => setInlineEdit({ ...inlineEdit, value: e.target.value })}
              onKeyDown={(e) => {
                if (e.key === "Escape") setInlineEdit(null);
              }}
              onBlur={() => {
                if (!inlineEdit.value.trim()) setInlineEdit(null);
              }}
              placeholder={inlineEdit.mode === "new-folder" ? "folder name…" : "file name (e.g. App.tsx)…"}
              className="h-6 min-w-0 flex-1 rounded border border-[var(--primary)] bg-[var(--background)] px-1.5 text-xs font-mono text-[var(--foreground)] focus:outline-none"
            />
          </form>
        )}

        {entries.map((entry) => {
          const isExpanded = entry.is_dir && expanded.has(entry.path);
          const isLoading = entry.is_dir && loadingDirs.has(entry.path);
          const isRenaming = inlineEdit?.mode === "rename" && inlineEdit.targetPath === entry.path;
          const isSelected = selectedPath === entry.path || activePath === entry.path;
          const gitCode = !entry.is_dir ? gitFiles[entry.path] : undefined;
          const gitStyle = gitCode ? GIT_STATUS_STYLE[gitCode] : undefined;
          const hasDirtyChildren = entry.is_dir && dirtyFolderSet.has(entry.path);
          const openTab = !entry.is_dir ? tabs.find((t) => t.path === entry.path) : undefined;
          const tabDirty = openTab && openTab.kind === "text" && openTab.content !== openTab.originalContent;

          if (isRenaming) {
            return (
              <form
                key={entry.path}
                onSubmit={(e) => {
                  e.preventDefault();
                  void commitInlineEdit();
                }}
                style={{ paddingLeft: `${depth * 14 + 10}px` }}
                className="flex items-center gap-1.5 pr-2 py-1"
              >
                {entry.is_dir ? (
                  <MaterialFolderIcon name={entry.name} size={15} />
                ) : (
                  fileIconFor(entry.name)
                )}
                <input
                  autoFocus
                  value={inlineEdit.value}
                  onChange={(e) => setInlineEdit({ ...inlineEdit, value: e.target.value })}
                  onKeyDown={(e) => {
                    if (e.key === "Escape") setInlineEdit(null);
                  }}
                  onFocus={(e) => {
                    const dot = e.currentTarget.value.lastIndexOf(".");
                    e.currentTarget.setSelectionRange(0, dot > 0 ? dot : e.currentTarget.value.length);
                  }}
                  className="h-6 min-w-0 flex-1 rounded border border-[var(--primary)] bg-[var(--background)] px-1.5 text-xs font-mono text-[var(--foreground)] focus:outline-none"
                />
              </form>
            );
          }

          return (
            <div key={entry.path}>
              <div
                role="button"
                tabIndex={0}
                draggable={entry.name !== ".git" && !entry.path.startsWith(".git/")}
                onDragStart={(e) => {
                  e.stopPropagation();
                  setDraggingTreePath(entry.path);
                  e.dataTransfer.setData("application/x-sld-path", entry.path);
                  e.dataTransfer.effectAllowed = "move";
                }}
                onDragEnd={() => {
                  setDraggingTreePath(null);
                  setDragTargetDir(null);
                }}
                onClick={() => (entry.is_dir ? toggleFolder(entry.path) : void openFile(entry.path))}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    if (entry.is_dir) toggleFolder(entry.path);
                    else void openFile(entry.path);
                  } else if (e.key === "F2" && entry.name !== ".git") {
                    e.preventDefault();
                    setInlineEdit({
                      mode: "rename",
                      parentDir: parentDirOf(entry.path),
                      targetPath: entry.path,
                      value: entry.name,
                    });
                  }
                }}
                onContextMenu={(e) => openTreeMenu(e, entry)}
                onDragOver={(e) => {
                  if (entry.is_dir) {
                    e.preventDefault();
                    e.stopPropagation();
                    setDragTargetDir(entry.path);
                  }
                }}
                onDrop={(e) => {
                  if (entry.is_dir) onDropOnDir(e, entry.path);
                }}
                style={{ paddingLeft: `${depth * 14 + 8}px` }}
                className={cn(
                  "group flex items-center gap-1.5 pr-2 py-1 text-xs cursor-pointer select-none transition-colors",
                  isSelected
                    ? "bg-[var(--primary)]/14 text-[var(--foreground)]"
                    : "text-[var(--foreground)]/90 hover:bg-[var(--card-hover)]",
                  dragTargetDir === entry.path && "ring-1 ring-inset ring-blue-400 bg-blue-500/15",
                )}
              >
                {entry.is_dir ? (
                  <>
                    <span className="w-3.5 flex items-center justify-center text-[var(--muted-foreground)] shrink-0">
                      {isLoading ? (
                        <RefreshCw size={10} className="animate-spin" />
                      ) : isExpanded ? (
                        <ChevronDown size={12} />
                      ) : (
                        <ChevronRight size={12} />
                      )}
                    </span>
                    <MaterialFolderIcon name={entry.name} open={isExpanded} size={15} />
                  </>
                ) : (
                  <>
                    <span className="w-3.5 shrink-0" />
                    {fileIconFor(entry.name)}
                  </>
                )}

                <span
                  className={cn(
                    "truncate flex-1",
                    entry.name.startsWith(".") && "text-[var(--muted-foreground)]",
                    gitStyle && gitStyle.badge,
                  )}
                >
                  {entry.name}
                </span>

                {tabDirty && (
                  <span title="Unsaved changes" className="h-1.5 w-1.5 rounded-full bg-amber-400 shrink-0" />
                )}
                {hasDirtyChildren && !isExpanded && (
                  <span title="Contains Git changes" className="h-1.5 w-1.5 rounded-full bg-amber-400/80 shrink-0" />
                )}
                {gitStyle && (
                  <span
                    title={gitStyle.title}
                    className={cn("font-mono text-[10px] font-semibold shrink-0", gitStyle.badge)}
                  >
                    {gitStyle.text}
                  </span>
                )}
                {!entry.is_dir && !gitStyle && (
                  <span className="text-[10px] text-[var(--muted-foreground)]/70 shrink-0 opacity-0 group-hover:opacity-100 transition-opacity">
                    {formatSize(entry.size)}
                  </span>
                )}
              </div>

              {entry.is_dir && isExpanded && renderTreeNodes(entry.path, depth + 1)}
            </div>
          );
        })}

        {dirPath === "" && treeError && (
          <div className="p-3 text-center space-y-2">
            <p className="text-xs text-red-400">{treeError}</p>
            <Button size="sm" variant="secondary" onClick={() => void loadDir("")}>
              Retry
            </Button>
          </div>
        )}

        {dirPath === "" && !treeError && !loadingDirs.has("") && entries.length === 0 && !showInlineHere && (
          <p className="px-3 py-6 text-center text-xs text-[var(--muted-foreground)]">
            Empty project folder.
          </p>
        )}
      </>
    );
  };

  const handleBeforeMount: BeforeMount = useCallback((monaco) => {
    monacoRef.current = monaco;
    defineSldThemes(monaco);
    registerSldAutocomplete(monaco);
  }, []);

  // Keep Monaco theme synced live whenever user toggles Dark / Light mode.
  useEffect(() => {
    if (monacoRef.current) {
      monacoRef.current.editor.setTheme(editorTheme);
    }
  }, [editorTheme]);

  // Drag left/right to resize the Explorer/Search sidebar smoothly.
  const startSidebarResize = useCallback((ev: React.MouseEvent) => {
    ev.preventDefault();
    const startX = ev.clientX;
    const startWidth = sidebarWidth;
    setResizingSidebar(true);
    document.body.style.cursor = "col-resize";
    document.body.style.userSelect = "none";

    let latestWidth = startWidth;
    const onMouseMove = (moveEv: MouseEvent) => {
      const containerW = splitContainerRef.current?.clientWidth ?? 1200;
      const maxAllowed = Math.min(MAX_SIDEBAR_WIDTH, Math.max(MIN_SIDEBAR_WIDTH, Math.floor(containerW * 0.55)));
      latestWidth = Math.max(MIN_SIDEBAR_WIDTH, Math.min(maxAllowed, startWidth + (moveEv.clientX - startX)));
      setSidebarWidth(latestWidth);
    };
    const onMouseUp = () => {
      setResizingSidebar(false);
      document.body.style.cursor = "";
      document.body.style.userSelect = "";
      window.removeEventListener("mousemove", onMouseMove);
      window.removeEventListener("mouseup", onMouseUp);
      try {
        localStorage.setItem(SIDEBAR_WIDTH_KEY, String(latestWidth));
      } catch {
        // Ignore storage errors
      }
    };
    window.addEventListener("mousemove", onMouseMove);
    window.addEventListener("mouseup", onMouseUp);
  }, [sidebarWidth]);

  const handleEditorMount: OnMount = (editor, monaco) => {
    monacoRef.current = monaco;
    defineSldThemes(monaco);
    registerSldAutocomplete(monaco);
    monaco.editor.setTheme(editorTheme);
    editorRef.current = editor;
    editor.onDidChangeCursorPosition((ev) => {
      setCursorPos({ line: ev.position.lineNumber, column: ev.position.column });
    });
    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
      saveRef.current();
    });
    if (activeTab?.pendingReveal) {
      const { line, column } = activeTab.pendingReveal;
      editor.revealLineInCenter(line);
      editor.setPosition({ lineNumber: line, column });
      editor.focus();
    }
  };

  const activeLineCount = useMemo(() => {
    if (!activeTab || activeTab.kind !== "text") return 0;
    if (!activeTab.content) return 0;
    return activeTab.content.split("\n").length;
  }, [activeTab]);

  const activeGitCode = activeTab ? gitFiles[activeTab.path] : undefined;

  return (
    <div
      className={cn(
        "flex flex-col overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--card)]",
        fullscreen ? "fixed inset-3 z-50 shadow-2xl" : "h-[660px]",
      )}
    >
      {/* Hidden file upload input */}
      <input
        ref={fileInputRef}
        type="file"
        multiple
        className="hidden"
        onChange={(e) => {
          if (e.target.files) {
            void handleUpload(uploadDirRef.current, e.target.files);
          }
          e.target.value = "";
        }}
      />

      {/* Main Split Workspace: Sidebar + Resize Handle + Editor */}
      <div ref={splitContainerRef} className="relative flex min-h-0 flex-1">
        {/* Pointer shield while dragging resize handles so Monaco/iframes don't swallow mouse events */}
        {(resizingSidebar || resizingTerminal) && (
          <div className={cn("fixed inset-0 z-40", resizingTerminal ? "cursor-row-resize" : "cursor-col-resize")} />
        )}

        {/* Left Sidebar: Explorer / Search */}
        {!sidebarCollapsed && (
          <div
            style={{ width: `${sidebarWidth}px` }}
            onDragOver={(e) => {
              e.preventDefault();
              if (dragTargetDir === null) setDragTargetDir("");
            }}
            onDragLeave={(e) => {
              if (!e.currentTarget.contains(e.relatedTarget as Node)) {
                setDragTargetDir(null);
              }
            }}
            onDrop={(e) => onDropOnDir(e, "")}
            className={cn(
              "relative flex shrink-0 flex-col overflow-hidden bg-[var(--background)]/40",
              dragTargetDir === "" && "ring-2 ring-inset ring-blue-500/60",
            )}
          >
          {/* Sidebar Mode Switcher (Row 1 — Explorer | Search | Git) */}
          <div className="border-b border-[var(--border)] px-2 py-1.5">
            <div className="grid grid-cols-3 gap-0.5 rounded-lg bg-[var(--muted)]/60 p-0.5">
              <button
                type="button"
                onClick={() => setSidebarMode("explorer")}
                className={cn(
                  "inline-flex items-center justify-center gap-1 rounded-md px-1.5 py-1 text-[11px] font-medium whitespace-nowrap transition-colors",
                  sidebarMode === "explorer"
                    ? "bg-[var(--card)] text-[var(--foreground)] shadow-sm"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                <Folder size={11} className="shrink-0" /> Files
              </button>
              <button
                type="button"
                onClick={() => {
                  setSidebarMode("search");
                  setTimeout(() => contentInputRef.current?.focus(), 0);
                }}
                className={cn(
                  "inline-flex items-center justify-center gap-1 rounded-md px-1.5 py-1 text-[11px] font-medium whitespace-nowrap transition-colors",
                  sidebarMode === "search"
                    ? "bg-[var(--card)] text-[var(--foreground)] shadow-sm"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                <Search size={11} className="shrink-0" /> Search
              </button>
              <button
                type="button"
                onClick={() => {
                  setSidebarMode("git");
                  void gitStatusQuery.refetch();
                }}
                className={cn(
                  "inline-flex items-center justify-center gap-1 rounded-md px-1.5 py-1 text-[11px] font-medium whitespace-nowrap transition-colors",
                  sidebarMode === "git"
                    ? "bg-[var(--card)] text-[var(--foreground)] shadow-sm"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                <GitBranch size={11} className="shrink-0" />
                <span>Git</span>
                {gitChangeCount > 0 && (
                  <span className="rounded-full bg-amber-500/20 px-1 font-mono text-[9px] text-amber-300">
                    {gitChangeCount}
                  </span>
                )}
              </button>
            </div>
          </div>

          {sidebarMode === "explorer" ? (
            <>
              {/* Explorer Action Toolbar (Row 2) */}
              <div className="flex items-center justify-between gap-1 border-b border-[var(--border)]/70 px-2.5 py-1">
                <span className="truncate text-[10px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                  {projectName || "Files"}
                </span>
                <div className="flex items-center gap-0.5 shrink-0">
                  <button
                    type="button"
                    title={`New file in ${currentTargetDir || "root"}`}
                    onClick={() => startInlineCreate("new-file", currentTargetDir)}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <FilePlus size={13} />
                  </button>
                  <button
                    type="button"
                    title={`New folder in ${currentTargetDir || "root"}`}
                    onClick={() => startInlineCreate("new-folder", currentTargetDir)}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <FolderPlus size={13} />
                  </button>
                  <button
                    type="button"
                    title={`Upload files to ${currentTargetDir || "root"}`}
                    onClick={() => {
                      uploadDirRef.current = currentTargetDir;
                      fileInputRef.current?.click();
                    }}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <Upload size={13} className={cn(uploading && "animate-pulse text-blue-400")} />
                  </button>
                  <button
                    type="button"
                    title={showHidden ? "Hide dotfiles" : "Show dotfiles"}
                    onClick={() => setShowHidden((v) => !v)}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    {showHidden ? <Eye size={13} /> : <EyeOff size={13} />}
                  </button>
                  <button
                    type="button"
                    title="Collapse all folders"
                    onClick={() => setExpanded(new Set([""]))}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <FolderMinus size={13} />
                  </button>
                  <button
                    type="button"
                    title="Refresh tree"
                    onClick={() => void refreshTree()}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <RefreshCw size={13} className={cn(loadingDirs.size > 0 && "animate-spin")} />
                  </button>
                </div>
              </div>

              {/* Quick Open trigger */}
              <div className="border-b border-[var(--border)]/70 px-2 py-1.5">
                <button
                  type="button"
                  onClick={() => {
                    setQuickOpenVisible(true);
                    setQuickQuery("");
                    setQuickIdx(0);
                    setTimeout(() => quickInputRef.current?.focus(), 0);
                  }}
                  className="flex w-full items-center justify-between gap-2 rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-1 text-[11px] text-[var(--muted-foreground)] hover:border-blue-500/40 hover:text-[var(--foreground)] transition-colors"
                >
                  <span className="inline-flex items-center gap-1.5 truncate">
                    <Search size={11} /> Quick open file…
                  </span>
                  <kbd className="rounded bg-[var(--muted)] px-1 py-0.5 font-mono text-[10px]">Ctrl+P</kbd>
                </button>
              </div>

              {/* Scrollable Tree */}
              <div
                className="flex-1 overflow-y-auto py-1"
                onContextMenu={(e) => openTreeMenu(e, null)}
              >
                {renderTreeNodes("", 0)}
              </div>

              {/* Drag-drop upload / move hint */}
              {dragTargetDir !== null && (
                <div className="pointer-events-none absolute inset-x-2 bottom-2 rounded-lg border border-blue-400/50 bg-blue-500/20 px-3 py-2 text-center text-xs font-medium text-blue-200 backdrop-blur-sm">
                  {draggingTreePath ? "Drop to move into " : "Drop files to upload to "}
                  <span className="font-mono">{dragTargetDir || "/"}</span>
                </div>
              )}
            </>
          ) : sidebarMode === "git" ? (
            <ProjectFilesGitPanel
              projectId={projectId}
              gitStatus={gitStatusQuery.data}
              isFetching={gitStatusQuery.isFetching}
              onRefresh={() => void gitStatusQuery.refetch()}
              onOpenDiff={(path) => void openFile(path, { diff: true })}
              onTreeChanged={(dirs) => void refreshTree(dirs)}
            />
          ) : (
            /* Find & Replace in Files Sidebar */
            <div className="flex min-h-0 flex-1 flex-col">
              <div className="border-b border-[var(--border)] p-2 space-y-1.5">
                <div className="flex items-center gap-1 rounded-lg border border-[var(--border)] bg-[var(--card)] px-1.5 py-1 focus-within:border-[var(--primary)]/60">
                  <button
                    type="button"
                    title={showReplace ? "Hide Replace" : "Toggle Replace"}
                    onClick={() => setShowReplace((v) => !v)}
                    className={cn(
                      "p-0.5 rounded transition-colors shrink-0",
                      showReplace ? "text-blue-400 bg-blue-500/15" : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                    )}
                  >
                    <Replace size={11} />
                  </button>
                  <input
                    ref={contentInputRef}
                    value={contentQuery}
                    onChange={(e) => setContentQuery(e.target.value)}
                    placeholder="Search across files…"
                    className="min-w-0 flex-1 bg-transparent text-xs text-[var(--foreground)] focus:outline-none"
                  />
                  {contentQuery && (
                    <button
                      type="button"
                      onClick={() => setContentQuery("")}
                      className="text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                    >
                      <X size={11} />
                    </button>
                  )}
                  <button
                    type="button"
                    title="Match case"
                    onClick={() => setContentCase((v) => !v)}
                    className={cn(
                      "rounded px-1 py-0.5 font-mono text-[10px] font-semibold transition-colors",
                      contentCase
                        ? "bg-[var(--primary)] text-white"
                        : "text-[var(--muted-foreground)] hover:bg-[var(--muted)]",
                    )}
                  >
                    Aa
                  </button>
                  <button
                    type="button"
                    title="Match whole word"
                    onClick={() => setContentWholeWord((v) => !v)}
                    className={cn(
                      "rounded px-1 py-0.5 font-mono text-[10px] font-semibold transition-colors",
                      contentWholeWord
                        ? "bg-[var(--primary)] text-white"
                        : "text-[var(--muted-foreground)] hover:bg-[var(--muted)]",
                    )}
                  >
                    ab
                  </button>
                  <button
                    type="button"
                    title="Use regular expression"
                    onClick={() => setContentRegex((v) => !v)}
                    className={cn(
                      "rounded px-1 py-0.5 font-mono text-[10px] font-semibold transition-colors",
                      contentRegex
                        ? "bg-[var(--primary)] text-white"
                        : "text-[var(--muted-foreground)] hover:bg-[var(--muted)]",
                    )}
                  >
                    .*
                  </button>
                </div>

                {showReplace && (
                  <div className="flex items-center gap-1">
                    <input
                      value={replaceText}
                      onChange={(e) => setReplaceText(e.target.value)}
                      placeholder="Replace with…"
                      className="min-w-0 flex-1 rounded-lg border border-[var(--border)] bg-[var(--card)] px-2 py-1 text-xs text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
                    />
                    <Button
                      size="sm"
                      variant="secondary"
                      disabled={!contentQuery.trim() || replacing}
                      loading={replacing}
                      onClick={() => void runReplaceAll()}
                    >
                      All
                    </Button>
                  </div>
                )}

                {showGlobFilters && (
                  <div className="space-y-1">
                    <input
                      value={includeGlob}
                      onChange={(e) => setIncludeGlob(e.target.value)}
                      placeholder="Files to include (e.g. *.php, src/**)"
                      className="w-full rounded-md border border-[var(--border)] bg-[var(--card)] px-2 py-1 font-mono text-[11px] text-[var(--foreground)] focus:outline-none"
                    />
                    <input
                      value={excludeGlob}
                      onChange={(e) => setExcludeGlob(e.target.value)}
                      placeholder="Files to exclude (e.g. tests/**, *.min.js)"
                      className="w-full rounded-md border border-[var(--border)] bg-[var(--card)] px-2 py-1 font-mono text-[11px] text-[var(--foreground)] focus:outline-none"
                    />
                  </div>
                )}

                <div className="flex items-center justify-between text-[10px] text-[var(--muted-foreground)] px-0.5">
                  <span>
                    {contentSearching
                      ? "Searching…"
                      : contentQuery.trim()
                        ? `${contentMatches.length} match${contentMatches.length === 1 ? "" : "es"} in ${groupedMatches.length} file${groupedMatches.length === 1 ? "" : "s"}${contentTruncated ? " (capped)" : ""}`
                        : "Skips node_modules, vendor, .git"}
                  </span>
                  <button
                    type="button"
                    onClick={() => setShowGlobFilters((v) => !v)}
                    className={cn(
                      "hover:text-[var(--foreground)] underline-offset-2",
                      (showGlobFilters || includeGlob || excludeGlob) && "text-blue-400 underline",
                    )}
                  >
                    Filters
                  </button>
                </div>
              </div>

              <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/40">
                {groupedMatches.map(([path, fileHits]) => (
                  <div key={path} className="py-1.5">
                    <button
                      type="button"
                      onClick={() => void openFile(path, { line: fileHits[0].line, column: fileHits[0].column })}
                      className="flex w-full items-center gap-1.5 px-2.5 py-1 text-left text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                    >
                      {fileIconFor(baseName(path))}
                      <span className="truncate flex-1" title={path}>
                        {baseName(path)}
                      </span>
                      <span className="rounded-full bg-[var(--muted)] px-1.5 text-[10px] font-mono text-[var(--muted-foreground)]">
                        {fileHits.length}
                      </span>
                    </button>
                    {parentDirOf(path) && (
                      <div className="px-7 pb-0.5 text-[10px] font-mono text-[var(--muted-foreground)] truncate">
                        {parentDirOf(path)}
                      </div>
                    )}
                    <div className="mt-0.5 space-y-0.5">
                      {fileHits.slice(0, 12).map((hit, idx) => (
                        <button
                          key={`${hit.line}:${hit.column}:${idx}`}
                          type="button"
                          onClick={() => void openFile(path, { line: hit.line, column: hit.column })}
                          className="flex w-full items-baseline gap-2 px-3 py-0.5 text-left font-mono text-[11px] text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-[var(--foreground)]"
                        >
                          <span className="w-7 shrink-0 text-right text-[10px] text-blue-400/80">
                            {hit.line}
                          </span>
                          <span className="truncate">{hit.text.trim()}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                ))}
                {!contentSearching && contentQuery.trim() && contentMatches.length === 0 && (
                  <p className="p-4 text-center text-xs text-[var(--muted-foreground)]">
                    No matches found.
                  </p>
                )}
              </div>
            </div>
          )}
          </div>
        )}

        {/* Draggable Vertical Resize Handle */}
        {!sidebarCollapsed && (
          <div
            role="separator"
            aria-orientation="vertical"
            aria-label="Resize sidebar"
            title="Drag to resize sidebar (double-click to reset)"
            onMouseDown={startSidebarResize}
            onDoubleClick={() => {
              setSidebarWidth(DEFAULT_SIDEBAR_WIDTH);
              try {
                localStorage.setItem(SIDEBAR_WIDTH_KEY, String(DEFAULT_SIDEBAR_WIDTH));
              } catch {
                // Ignore
              }
            }}
            className={cn(
              "group relative z-10 w-1.5 -ml-0.5 shrink-0 cursor-col-resize flex items-center justify-center transition-colors",
              resizingSidebar ? "bg-blue-500/40" : "hover:bg-blue-500/25",
            )}
          >
            <div
              className={cn(
                "h-full w-px transition-colors",
                resizingSidebar
                  ? "bg-blue-400"
                  : "bg-[var(--border)] group-hover:bg-blue-400/80",
              )}
            />
          </div>
        )}

        {/* Right Pane: Tabs + Editor / Diff / Media Preview */}
        <div className="flex min-w-0 flex-1 flex-col">
          {/* Open File Tabs Bar + Global Editor Controls */}
          <div className="flex items-center justify-between gap-1 border-b border-[var(--border)] bg-[var(--background)]/30">
            <button
              type="button"
              onClick={() => setSidebarCollapsed((v) => !v)}
              title={sidebarCollapsed ? "Show sidebar" : "Hide sidebar"}
              className={cn(
                "flex items-center justify-center px-2.5 py-2 border-r border-[var(--border)]/70 transition-colors shrink-0",
                sidebarCollapsed
                  ? "text-blue-400 hover:bg-[var(--card-hover)]"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
              )}
            >
              <PanelLeft size={14} />
            </button>
            <div className="flex min-w-0 flex-1 items-center overflow-x-auto">
              {tabs.map((tab) => {
                const isActive = tab.path === activeTab?.path;
                const dirty = tab.kind === "text" && tab.content !== tab.originalContent;
                return (
                  <div
                    key={tab.path}
                    onClick={() => {
                      // Flush pending auto-save on the outgoing tab when switching tabs.
                      if (
                        autoSave &&
                        activeTab &&
                        activeTab.path !== tab.path &&
                        activeTab.kind === "text" &&
                        !activeTab.conflict &&
                        !activeTab.deletedOnDisk &&
                        activeTab.content !== activeTab.originalContent
                      ) {
                        void saveTab(activeTab, false, { silent: true });
                      }
                      setActivePath(tab.path);
                    }}
                    onMouseDown={(e) => {
                      if (e.button === 1) {
                        e.preventDefault();
                        closeTab(tab.path);
                      }
                    }}
                    title={tab.path}
                    className={cn(
                      "group flex items-center gap-1.5 border-r border-[var(--border)]/70 px-3 py-2 text-xs cursor-pointer shrink-0 max-w-[200px] transition-colors",
                      isActive
                        ? "bg-[var(--card)] text-[var(--foreground)] border-b-2 border-b-[var(--primary)]"
                        : "text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-[var(--foreground)]",
                    )}
                  >
                    {fileIconFor(baseName(tab.path))}
                    <span className="truncate font-mono text-[11px]">{baseName(tab.path)}</span>
                    {dirty && <span className="h-1.5 w-1.5 rounded-full bg-amber-400 shrink-0" />}
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        closeTab(tab.path);
                      }}
                      title="Close tab"
                      className="ml-0.5 rounded p-0.5 opacity-60 hover:bg-[var(--muted)] hover:opacity-100"
                    >
                      <X size={11} />
                    </button>
                  </div>
                );
              })}
              {tabs.length === 0 && (
                <span className="px-3 py-2 text-xs text-[var(--muted-foreground)]">
                  No open files
                </span>
              )}
            </div>

            {/* Right-side editor utilities */}
            <div className="flex items-center gap-1 px-2 py-1 shrink-0">
              {activeTab && activeTab.kind === "text" && (
                <>
                  {isGitRepo && (
                    <>
                      <button
                        type="button"
                        onClick={() => void toggleDiffForActive()}
                        title={activeTab.diffMode ? "Exit Git diff view" : "Compare with Git HEAD"}
                        className={cn(
                          "inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] transition-colors",
                          activeTab.diffMode
                            ? "border-blue-500/50 bg-blue-500/15 text-blue-300"
                            : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                        )}
                      >
                        <GitCompare size={12} />
                        <span className="hidden xl:inline">Diff</span>
                      </button>
                      <button
                        type="button"
                        onClick={toggleBlame}
                        title={blameEnabled ? "Hide inline Git Blame annotations" : "Show inline Git Blame annotations"}
                        className={cn(
                          "inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] transition-colors",
                          blameEnabled
                            ? "border-purple-500/40 bg-purple-500/10 text-purple-300"
                            : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                        )}
                      >
                        <History size={12} />
                        <span className="hidden 2xl:inline">Blame</span>
                      </button>
                    </>
                  )}
                  {(extOf(activeTab.path) === "md" || extOf(activeTab.path) === "mdx") && (
                    <button
                      type="button"
                      onClick={() => setMarkdownPreview((v) => !v)}
                      title={markdownPreview ? "Hide Markdown preview" : "Show live Markdown preview"}
                      className={cn(
                        "inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] transition-colors",
                        markdownPreview
                          ? "border-purple-500/50 bg-purple-500/15 text-purple-300"
                          : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                      )}
                    >
                      <BookOpen size={12} />
                      <span className="hidden xl:inline">Preview</span>
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={formatting}
                    onClick={() => void formatActiveTab()}
                    title="Format document (Shift+Alt+F — json, gofmt, pint, prettier, rubocop)"
                    className="p-1.5 rounded-md border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] disabled:opacity-40 transition-colors"
                  >
                    <Wand2 size={12} className={cn(formatting && "animate-spin text-blue-400")} />
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      if (splitPath) {
                        setSplitPath(null);
                      } else {
                        const other = tabs.find((t) => t.path !== activeTab.path && t.kind === "text");
                        setSplitPath(other?.path ?? activeTab.path);
                        setLivePreviewOpen(false);
                      }
                    }}
                    title={splitPath ? "Close split editor" : "Split editor side-by-side"}
                    className={cn(
                      "p-1.5 rounded-md border transition-colors",
                      splitPath
                        ? "border-blue-500/50 bg-blue-500/15 text-blue-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                    )}
                  >
                    <Columns2 size={12} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setRainbowBrackets((v) => !v)}
                    title={rainbowBrackets ? "Disable Rainbow Brackets" : "Enable Rainbow Brackets"}
                    className={cn(
                      "p-1.5 rounded-md border transition-colors",
                      rainbowBrackets
                        ? "border-amber-400/40 bg-gradient-to-r from-amber-500/15 via-fuchsia-500/15 to-sky-500/15 text-amber-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                    )}
                  >
                    <Braces size={12} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setWordWrap((v) => !v)}
                    title={wordWrap ? "Disable word wrap" : "Enable word wrap"}
                    className={cn(
                      "p-1.5 rounded-md border transition-colors",
                      wordWrap
                        ? "border-blue-500/40 bg-blue-500/10 text-blue-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                    )}
                  >
                    <WrapText size={12} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setFontSize((s) => Math.max(10, s - 1))}
                    title="Decrease font size"
                    className="p-1.5 rounded-md border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <Minus size={11} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setFontSize((s) => Math.min(20, s + 1))}
                    title="Increase font size"
                    className="p-1.5 rounded-md border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <Plus size={11} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setMinimap((v) => !v)}
                    title={minimap ? "Hide minimap" : "Show minimap"}
                    className={cn(
                      "px-1.5 py-1 rounded-md border text-[10px] font-mono transition-colors",
                      minimap
                        ? "border-blue-500/40 bg-blue-500/10 text-blue-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                    )}
                  >
                    Map
                  </button>
                  <div ref={settingsRef} className="relative">
                    <button
                      type="button"
                      onClick={() => setSettingsOpen((v) => !v)}
                      title="Editor Settings (saved locally)"
                      className={cn(
                        "p-1.5 rounded-md border transition-colors",
                        settingsOpen
                          ? "border-[var(--primary)]/50 bg-[var(--primary)]/15 text-[var(--primary)]"
                          : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                      )}
                    >
                      <SlidersHorizontal size={12} />
                    </button>
                    {settingsOpen && (
                      <div className="absolute right-0 top-full z-40 mt-1.5 w-60 rounded-lg border border-[var(--border)] bg-[var(--popover)] p-3 shadow-xl space-y-2.5 text-xs">
                        <div className="font-semibold text-[var(--foreground)]">Editor Settings</div>
                        <div className="flex items-center justify-between">
                          <span className="text-[var(--muted-foreground)]">Tab Size</span>
                          <div className="inline-flex rounded border border-[var(--border)] overflow-hidden">
                            {([2, 4] as const).map((sz) => (
                              <button
                                key={sz}
                                type="button"
                                onClick={() => updateEditorPrefs({ tabSize: sz })}
                                className={cn(
                                  "px-2 py-0.5 font-mono text-[11px]",
                                  tabSize === sz
                                    ? "bg-[var(--primary)] text-white"
                                    : "bg-[var(--card)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                                )}
                              >
                                {sz}
                              </button>
                            ))}
                          </div>
                        </div>
                        <div className="flex items-center justify-between">
                          <span className="text-[var(--muted-foreground)]">Line Numbers</span>
                          <select
                            value={lineNumbers}
                            onChange={(e) =>
                              updateEditorPrefs({
                                lineNumbers: e.target.value as EditorPrefs["lineNumbers"],
                              })
                            }
                            className="rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 text-[11px] text-[var(--foreground)]"
                          >
                            <option value="on">On</option>
                            <option value="relative">Relative</option>
                            <option value="off">Off</option>
                          </select>
                        </div>
                        <div className="flex items-center justify-between">
                          <span className="text-[var(--muted-foreground)]">Whitespace</span>
                          <select
                            value={renderWhitespace}
                            onChange={(e) =>
                              updateEditorPrefs({
                                renderWhitespace: e.target.value as EditorPrefs["renderWhitespace"],
                              })
                            }
                            className="rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 text-[11px] text-[var(--foreground)]"
                          >
                            <option value="none">None</option>
                            <option value="boundary">Boundary</option>
                            <option value="all">All</option>
                          </select>
                        </div>
                        <div className="flex items-center justify-between">
                          <span className="text-[var(--muted-foreground)]">Font Size</span>
                          <span className="font-mono text-[11px] text-[var(--foreground)]">{fontSize}px</span>
                        </div>
                      </div>
                    )}
                  </div>
                </>
              )}

              {activeTab && (
                <>
                  <button
                    type="button"
                    title="Open this file in your configured IDE"
                    onClick={() => {
                      openFileInIDE(projectId, activeTab.path, cursorPos.line).catch((e) =>
                        toastError("Could not open in IDE", (e as Error).message),
                      );
                    }}
                    className="inline-flex items-center gap-1 rounded-md border border-[var(--border)] px-2 py-1 text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
                  >
                    <ExternalLink size={12} />
                    <span className="hidden lg:inline">IDE</span>
                  </button>
                  <a
                    href={v2.rawFileUrl(projectId, activeTab.path, true)}
                    download={baseName(activeTab.path)}
                    title="Download file"
                    className="p-1.5 rounded-md border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
                  >
                    <Download size={12} />
                  </a>
                </>
              )}

              {activeTab && activeTab.kind === "text" && (
                <>
                  <button
                    type="button"
                    onClick={toggleAutoSave}
                    title={
                      autoSave
                        ? "Auto Save is ON (saves 0.9s after typing stops) — click to disable"
                        : "Auto Save is OFF — click to enable"
                    }
                    className={cn(
                      "inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11px] whitespace-nowrap transition-colors",
                      autoSave
                        ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                    )}
                  >
                    <span
                      className={cn(
                        "h-1.5 w-1.5 rounded-full",
                        autoSave ? "bg-emerald-400" : "bg-slate-500",
                      )}
                    />
                    <span className="hidden xl:inline">Auto Save</span>
                  </button>
                  {activeDirty && (
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        setTabs((prev) =>
                          prev.map((t) =>
                            t.path === activeTab.path
                              ? { ...t, content: t.originalContent, conflict: false }
                              : t,
                          ),
                        )
                      }
                    >
                      Discard
                    </Button>
                  )}
                  <Button
                    size="sm"
                    disabled={!activeDirty}
                    loading={savingPath === activeTab.path}
                    onClick={() => void saveTab(activeTab)}
                  >
                    <Save size={13} /> Save
                  </Button>
                </>
              )}

              {project && (
                <>
                  <button
                    type="button"
                    onClick={() => {
                      setLivePreviewOpen((v) => !v);
                      setSplitPath(null);
                    }}
                    title={livePreviewOpen ? "Close Live Reload Preview" : "Open Live Reload & Hot CSS Preview"}
                    className={cn(
                      "inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] whitespace-nowrap transition-colors",
                      livePreviewOpen
                        ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                    )}
                  >
                    <Globe size={12} />
                    <span className="hidden 2xl:inline">Live</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setTerminalOpen((v) => !v)}
                    title={terminalOpen ? "Hide integrated terminal (Ctrl+`)" : "Open integrated terminal (Ctrl+`)"}
                    className={cn(
                      "p-1.5 rounded-md border transition-colors",
                      terminalOpen
                        ? "border-blue-500/50 bg-blue-500/15 text-blue-300"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                    )}
                  >
                    <TerminalIcon size={12} />
                  </button>
                </>
              )}

              <button
                type="button"
                onClick={() => setFullscreen((v) => !v)}
                title={fullscreen ? "Exit fullscreen" : "Expand fullscreen"}
                className="p-1.5 rounded-md border border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
              >
                {fullscreen ? <Minimize2 size={12} /> : <Maximize2 size={12} />}
              </button>
            </div>
          </div>

          {/* Breadcrumb Sub-Bar for Active File */}
          {activeTab && (
            <div className="flex items-center justify-between gap-2 border-b border-[var(--border)]/60 bg-[var(--background)]/20 px-3 py-1 text-[11px]">
              <div className="flex min-w-0 items-center gap-1 font-mono text-[var(--muted-foreground)] overflow-x-auto">
                <button
                  type="button"
                  onClick={() => void revealDirInExplorer("")}
                  title="Show project root in explorer"
                  className="text-[var(--foreground)]/70 hover:text-[var(--foreground)] shrink-0"
                >
                  {projectName || "project"}
                </button>
                {activeTab.path.split("/").map((seg, i, arr) => {
                  const isLast = i === arr.length - 1;
                  const partial = arr.slice(0, i + 1).join("/");
                  return (
                    <span key={partial} className="inline-flex items-center gap-1 shrink-0">
                      <ChevronRight size={11} className="opacity-50" />
                      {isLast ? (
                        <span className="text-[var(--foreground)] font-medium">{seg}</span>
                      ) : (
                        <button
                          type="button"
                          onClick={() => void revealDirInExplorer(partial)}
                          title={`Reveal ${partial} in Explorer`}
                          className="hover:text-[var(--foreground)] hover:underline"
                        >
                          {seg}
                        </button>
                      )}
                    </span>
                  );
                })}
                {activeTab.kind === "text" && activeSymbols.length > 0 && (
                  <span className="inline-flex items-center gap-1 shrink-0">
                    <ChevronRight size={11} className="opacity-50" />
                    <button
                      type="button"
                      onClick={() => {
                        setSymbolPaletteOpen(true);
                        setSymbolQuery("");
                        setSymbolIdx(0);
                        setTimeout(() => symbolInputRef.current?.focus(), 0);
                      }}
                      title="Go to Symbol in File (Ctrl+Shift+O)"
                      className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] bg-[var(--card)] border border-[var(--border)]/70 text-[var(--primary)] hover:bg-[var(--card-hover)]"
                    >
                      <span>{activeSymbolAtCursor?.name ?? `${activeSymbols.length} symbols`}</span>
                    </button>
                  </span>
                )}
              </div>
              <div className="flex items-center gap-2.5 shrink-0">
                {activeTab.kind === "text" && diagnostics.length > 0 && (
                  <button
                    type="button"
                    onClick={() => {
                      const d = diagnostics[diagIdx % diagnostics.length];
                      if (d) {
                        jumpToLine(d.line, d.column);
                        setDiagIdx((i) => (i + 1) % diagnostics.length);
                      }
                    }}
                    title={diagnostics.map((d) => `L${d.line}: ${d.message}`).join("\n")}
                    className="inline-flex items-center gap-1 rounded-full border border-red-500/40 bg-red-500/10 px-2 py-0.5 text-[10px] font-medium text-red-400 hover:bg-red-500/20"
                  >
                    <AlertTriangle size={10} />
                    <span>
                      {diagnostics.length} {diagnostics.length === 1 ? "problem" : "problems"}
                      {diagnosticsChecker ? ` (${diagnosticsChecker})` : ""}
                    </span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={async () => {
                    if (await copyText(activeTab.path)) {
                      setCopiedPath(true);
                      setTimeout(() => setCopiedPath(false), 1500);
                    }
                  }}
                  title="Copy relative path"
                  className="inline-flex items-center gap-1 text-[10px] text-[var(--muted-foreground)] hover:text-[var(--foreground)] shrink-0"
                >
                  {copiedPath ? <Check size={11} className="text-emerald-400" /> : <Copy size={11} />}
                  {copiedPath ? "Copied" : "Copy path"}
                </button>
              </div>
            </div>
          )}

          {/* Deleted-on-Disk Banner */}
          {activeTab?.deletedOnDisk && (
            <div className="flex items-center justify-between gap-2 border-b border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300">
              <span className="inline-flex items-center gap-1.5">
                <AlertTriangle size={14} /> This file was deleted or moved on disk.
              </span>
              <span className="flex gap-1.5">
                {activeTab.kind === "text" && (
                  <Button size="sm" variant="secondary" onClick={() => void saveTab(activeTab, true)}>
                    Save to recreate
                  </Button>
                )}
                <Button size="sm" variant="ghost" onClick={() => closeTab(activeTab.path)}>
                  Close tab
                </Button>
              </span>
            </div>
          )}

          {/* Conflict Warning Banner */}
          {activeTab?.conflict && !activeTab.deletedOnDisk && (
            <div className="flex items-center justify-between gap-2 border-b border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-300">
              <span className="inline-flex items-center gap-1.5">
                <AlertTriangle size={14} /> This file changed on disk since you opened it.
              </span>
              <span className="flex gap-1.5">
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => void openFile(activeTab.path, { forceReload: true })}
                >
                  Reload from disk
                </Button>
                <Button size="sm" variant="danger" onClick={() => void saveTab(activeTab, true)}>
                  Overwrite disk
                </Button>
              </span>
            </div>
          )}

          {/* Active Editor / Diff / Preview Surface */}
          <div className="relative min-h-0 flex-1 bg-[var(--background)]/20">
            {!activeTab && livePreviewOpen && project ? (
              <div className="flex h-full flex-col bg-[var(--card)]">
                <div className="flex items-center gap-1.5 border-b border-[var(--border)] bg-[var(--background)]/40 px-2 py-1 text-[11px]">
                  <span className="h-2 w-2 rounded-full bg-emerald-400 shrink-0" title="Live Reload + Hot CSS active" />
                  <input
                    value={livePreviewPath}
                    onChange={(e) => setLivePreviewPath(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") setLivePreviewKey((k) => k + 1);
                    }}
                    placeholder="/"
                    className="min-w-0 flex-1 rounded border border-[var(--border)] bg-[var(--card)] px-2 py-0.5 font-mono text-[11px] text-[var(--foreground)] focus:outline-none"
                  />
                  <button
                    type="button"
                    title="Reload preview"
                    onClick={() => setLivePreviewKey((k) => k + 1)}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <RefreshCw size={11} />
                  </button>
                  <button
                    type="button"
                    title="Copy Live Reload <script> snippet for direct *.test browser tabs"
                    onClick={async () => {
                      if (await copyText(v2.liveReloadScriptTag(projectId))) {
                        success("Copied Live Reload tag", "Paste before </body> to enable hot reload on direct *.test tabs too");
                      }
                    }}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <Copy size={11} />
                  </button>
                  <a
                    href={v2.livePreviewUrl(projectId, livePreviewPath)}
                    target="_blank"
                    rel="noopener noreferrer"
                    title="Open Live Reload Preview in a full browser tab"
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <ExternalLink size={11} />
                  </a>
                  <button
                    type="button"
                    title="Close Live Preview"
                    onClick={() => setLivePreviewOpen(false)}
                    className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <X size={11} />
                  </button>
                </div>
                <iframe
                  key={`${livePreviewPath}:${livePreviewKey}`}
                  src={v2.livePreviewUrl(projectId, livePreviewPath)}
                  title={`Live Preview: ${project.name}`}
                  className="min-h-0 flex-1 w-full border-0 bg-white"
                />
              </div>
            ) : !activeTab ? (
              <div className="flex h-full flex-col items-center justify-center gap-4 p-8 text-center">
                <div className="rounded-2xl border border-[var(--border)] bg-[var(--background)]/60 p-4">
                  <Sparkles size={24} className="text-blue-400" />
                </div>
                <div className="space-y-1">
                  <p className="text-sm font-medium text-[var(--foreground)]">Project Files Explorer</p>
                  <p className="text-xs text-[var(--muted-foreground)] max-w-sm">
                    Select a file from the tree, right-click to create/rename/delete, drag-and-drop to upload, or use shortcuts below.
                  </p>
                </div>
                <div className="grid grid-cols-2 gap-2 text-xs text-[var(--muted-foreground)]">
                  <button
                    type="button"
                    onClick={() => {
                      setQuickOpenVisible(true);
                      setQuickQuery("");
                      setTimeout(() => quickInputRef.current?.focus(), 0);
                    }}
                    className="flex items-center justify-between gap-3 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2 hover:border-blue-500/40 hover:text-[var(--foreground)] transition-colors"
                  >
                    <span>Quick Open</span>
                    <kbd className="rounded bg-[var(--muted)] px-1.5 py-0.5 font-mono text-[10px]">Ctrl+P</kbd>
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setSidebarMode("search");
                      setTimeout(() => contentInputRef.current?.focus(), 0);
                    }}
                    className="flex items-center justify-between gap-3 rounded-lg border border-[var(--border)] bg-[var(--card)] px-3 py-2 hover:border-blue-500/40 hover:text-[var(--foreground)] transition-colors"
                  >
                    <span>Find in Files</span>
                    <kbd className="rounded bg-[var(--muted)] px-1.5 py-0.5 font-mono text-[10px]">Ctrl+Shift+F</kbd>
                  </button>
                </div>
              </div>
            ) : activeTab.loading ? (
              <div className="flex h-full items-center justify-center gap-2 text-xs text-[var(--muted-foreground)]">
                <RefreshCw size={14} className="animate-spin" /> Loading {activeTab.path}…
              </div>
            ) : activeTab.error ? (
              <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center">
                <AlertTriangle size={22} className="text-red-400" />
                <p className="text-sm text-red-400 max-w-md">{activeTab.error}</p>
                <div className="flex gap-2">
                  <Button size="sm" variant="secondary" onClick={() => void openFile(activeTab.path, { forceReload: true })}>
                    Retry
                  </Button>
                  <a
                    href={v2.rawFileUrl(projectId, activeTab.path, true)}
                    download={baseName(activeTab.path)}
                    className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] px-3 py-1.5 text-xs hover:bg-[var(--card-hover)]"
                  >
                    <Download size={13} /> Download file
                  </a>
                </div>
              </div>
            ) : activeTab.kind === "image" ? (
              <div className="flex h-full flex-col">
                <div className="flex items-center justify-between border-b border-[var(--border)]/60 px-3 py-1.5 text-xs text-[var(--muted-foreground)]">
                  <span>
                    Image preview {imageDims ? `· ${imageDims.w} × ${imageDims.h}px` : ""}{" "}
                    {activeTab.size > 0 ? `· ${formatSize(activeTab.size)}` : ""}
                  </span>
                  <div className="flex items-center gap-1">
                    {(["fit", 100, 150, 200] as const).map((z) => (
                      <button
                        key={String(z)}
                        type="button"
                        onClick={() => setImageZoom(z)}
                        className={cn(
                          "rounded px-2 py-0.5 text-[11px] font-mono transition-colors",
                          imageZoom === z
                            ? "bg-[var(--primary)] text-white"
                            : "hover:bg-[var(--muted)]",
                        )}
                      >
                        {z === "fit" ? "Fit" : `${z}%`}
                      </button>
                    ))}
                  </div>
                </div>
                <div
                  className="flex flex-1 items-center justify-center overflow-auto p-6"
                  style={{
                    backgroundImage:
                      "linear-gradient(45deg, rgba(148,163,184,0.08) 25%, transparent 25%), linear-gradient(-45deg, rgba(148,163,184,0.08) 25%, transparent 25%), linear-gradient(45deg, transparent 75%, rgba(148,163,184,0.08) 75%), linear-gradient(-45deg, transparent 75%, rgba(148,163,184,0.08) 75%)",
                    backgroundSize: "16px 16px",
                    backgroundPosition: "0 0, 0 8px, 8px -8px, -8px 0px",
                  }}
                >
                  <img
                    src={`${v2.rawFileUrl(projectId, activeTab.path)}${activeTab.cacheBust ? `&t=${activeTab.cacheBust}` : ""}`}
                    alt={activeTab.path}
                    onLoad={(e) =>
                      setImageDims({
                        w: e.currentTarget.naturalWidth,
                        h: e.currentTarget.naturalHeight,
                      })
                    }
                    style={
                      imageZoom === "fit"
                        ? undefined
                        : { width: `${imageZoom}%`, maxWidth: "none", maxHeight: "none" }
                    }
                    className={cn(
                      "rounded shadow-lg",
                      imageZoom === "fit" && "max-h-full max-w-full object-contain",
                    )}
                  />
                </div>
              </div>
            ) : activeTab.kind === "pdf" ? (
              <iframe
                src={`${v2.rawFileUrl(projectId, activeTab.path)}${activeTab.cacheBust ? `&t=${activeTab.cacheBust}` : ""}`}
                title={activeTab.path}
                sandbox=""
                className="h-full w-full border-0 bg-white"
              />
            ) : activeTab.kind === "binary" ? (
              <div className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center">
                <div className="rounded-2xl border border-[var(--border)] bg-[var(--background)]/60 p-4">
                  <File size={26} className="text-[var(--muted-foreground)]" />
                </div>
                <p className="font-mono text-sm text-[var(--foreground)]">{activeTab.path}</p>
                <p className="text-xs text-[var(--muted-foreground)]">
                  Binary file{activeTab.size > 0 ? ` · ${formatSize(activeTab.size)}` : ""}
                  {activeTab.modTime ? ` · modified ${formatRelativeTime(activeTab.modTime)}` : ""}
                </p>
                <a
                  href={v2.rawFileUrl(projectId, activeTab.path, true)}
                  download={baseName(activeTab.path)}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--primary)] px-3.5 py-2 text-xs font-medium text-white hover:opacity-90 transition-opacity"
                >
                  <Download size={13} /> Download File
                </a>
              </div>
            ) : activeTab.diffMode ? (
              activeTab.diffLoading ? (
                <div className="flex h-full items-center justify-center gap-2 text-xs text-[var(--muted-foreground)]">
                  <RefreshCw size={14} className="animate-spin" /> Loading Git diff…
                </div>
              ) : (
                <div className="flex h-full flex-col">
                  <div className="flex items-center justify-between border-b border-[var(--border)]/60 bg-blue-500/5 px-3 py-1 text-[11px] text-blue-300">
                    <span>
                      Comparing <span className="font-mono">HEAD</span> vs working copy
                      {activeTab.diffIsNew ? " (new/untracked file)" : ""}
                    </span>
                    <button
                      type="button"
                      onClick={() => void toggleDiffForActive()}
                      className="text-xs underline hover:text-blue-200"
                    >
                      Back to Editor
                    </button>
                  </div>
                  <div className="min-h-0 flex-1">
                    <DiffEditor
                      height="100%"
                      theme={editorTheme}
                      beforeMount={handleBeforeMount}
                      language={languageFor(baseName(activeTab.path))}
                      original={activeTab.diffOriginal ?? ""}
                      modified={activeTab.content}
                      options={{
                        readOnly: true,
                        renderSideBySide: true,
                        fontSize,
                        scrollBeyondLastLine: false,
                        minimap: { enabled: false },
                        bracketPairColorization: {
                          enabled: rainbowBrackets,
                          independentColorPoolPerBracketType: true,
                        },
                      }}
                    />
                  </div>
                </div>
              )
            ) : (
              <div className="flex h-full min-h-0">
                <div className="min-w-0 flex-1 h-full">
                  <Editor
                    height="100%"
                    theme={editorTheme}
                    beforeMount={handleBeforeMount}
                    path={activeTab.path}
                    language={languageFor(baseName(activeTab.path))}
                    value={activeTab.content}
                    onMount={handleEditorMount}
                    onChange={(val) => {
                      const nextVal = val ?? "";
                      setTabs((prev) =>
                        prev.map((t) => (t.path === activeTab.path ? { ...t, content: nextVal } : t)),
                      );
                    }}
                    options={{
                      minimap: { enabled: minimap },
                      fontSize,
                      wordWrap: wordWrap ? "on" : "off",
                      scrollBeyondLastLine: false,
                      smoothScrolling: true,
                      tabSize,
                      lineNumbers,
                      renderWhitespace,
                      automaticLayout: true,
                      matchBrackets: "always",
                      quickSuggestions: { other: "on", comments: false, strings: "on" },
                      suggestOnTriggerCharacters: true,
                      acceptSuggestionOnEnter: "on",
                      acceptSuggestionOnCommitCharacter: true,
                      tabCompletion: "on",
                      snippetSuggestions: "top",
                      wordBasedSuggestions: "allDocuments",
                      parameterHints: { enabled: true },
                      autoClosingBrackets: "always",
                      autoClosingQuotes: "always",
                      autoSurround: "languageDefined",
                      linkedEditing: true,
                      formatOnPaste: true,
                      suggest: {
                        showIcons: true,
                        showSnippets: true,
                        showKeywords: true,
                        showWords: true,
                        preview: true,
                        insertMode: "insert",
                      },
                      bracketPairColorization: {
                        enabled: rainbowBrackets,
                        independentColorPoolPerBracketType: true,
                      },
                      guides: {
                        indentation: true,
                        highlightActiveIndentation: true,
                        bracketPairs: rainbowBrackets ? "active" : false,
                        bracketPairsHorizontal: rainbowBrackets ? "active" : false,
                        highlightActiveBracketPair: rainbowBrackets,
                      },
                    }}
                  />
                </div>

                {/* Live Markdown Split Preview */}
                {markdownPreview &&
                  (extOf(activeTab.path) === "md" || extOf(activeTab.path) === "mdx") && (
                    <div className="w-1/2 min-w-0 border-l border-[var(--border)] bg-[var(--card)] h-full">
                      <MarkdownPreview content={activeTab.content} />
                    </div>
                  )}

                {/* Secondary Side-by-Side Split Editor */}
                {splitPath && !livePreviewOpen && (() => {
                  const secTab = tabs.find((t) => t.path === splitPath && t.kind === "text");
                  if (!secTab) return null;
                  return (
                    <div className="flex w-1/2 min-w-0 flex-col border-l border-[var(--border)] h-full">
                      <div className="flex items-center justify-between gap-2 border-b border-[var(--border)] bg-[var(--background)]/40 px-2 py-1 text-xs">
                        <select
                          aria-label="Split pane file"
                          value={secTab.path}
                          onChange={(e) => setSplitPath(e.target.value)}
                          className="min-w-0 flex-1 rounded bg-transparent font-mono text-[11px] text-[var(--foreground)] focus:outline-none"
                        >
                          {tabs
                            .filter((t) => t.kind === "text")
                            .map((t) => (
                              <option key={t.path} value={t.path} className="bg-[var(--card)] text-[var(--foreground)]">
                                {t.path}
                              </option>
                            ))}
                        </select>
                        <button
                          type="button"
                          onClick={() => setSplitPath(null)}
                          title="Close split editor"
                          className="p-0.5 rounded hover:bg-[var(--muted)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                        >
                          <X size={12} />
                        </button>
                      </div>
                      <div className="min-h-0 flex-1">
                        <Editor
                          height="100%"
                          theme={editorTheme}
                          beforeMount={handleBeforeMount}
                          path={`split://${secTab.path}`}
                          language={languageFor(baseName(secTab.path))}
                          value={secTab.content}
                          onChange={(val) => {
                            const nextVal = val ?? "";
                            setTabs((prev) =>
                              prev.map((t) => (t.path === secTab.path ? { ...t, content: nextVal } : t)),
                            );
                          }}
                          options={{
                            minimap: { enabled: false },
                            fontSize,
                            wordWrap: wordWrap ? "on" : "off",
                            scrollBeyondLastLine: false,
                            smoothScrolling: true,
                            tabSize: 2,
                            automaticLayout: true,
                            matchBrackets: "always",
                            quickSuggestions: { other: "on", comments: false, strings: "on" },
                            wordBasedSuggestions: "allDocuments",
                            bracketPairColorization: {
                              enabled: rainbowBrackets,
                              independentColorPoolPerBracketType: true,
                            },
                          }}
                        />
                      </div>
                    </div>
                  );
                })()}

                {/* Zero-Config Live Reload & Hot CSS Preview Pane */}
                {livePreviewOpen && project && (
                  <div className="flex w-1/2 min-w-0 flex-col border-l border-[var(--border)] h-full bg-[var(--card)]">
                    <div className="flex items-center gap-1.5 border-b border-[var(--border)] bg-[var(--background)]/40 px-2 py-1 text-[11px]">
                      <span className="h-2 w-2 rounded-full bg-emerald-400 shrink-0" title="Live Reload + Hot CSS active" />
                      <input
                        value={livePreviewPath}
                        onChange={(e) => setLivePreviewPath(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") setLivePreviewKey((k) => k + 1);
                        }}
                        placeholder="/"
                        className="min-w-0 flex-1 rounded border border-[var(--border)] bg-[var(--card)] px-2 py-0.5 font-mono text-[11px] text-[var(--foreground)] focus:outline-none"
                      />
                      <button
                        type="button"
                        title="Reload preview"
                        onClick={() => setLivePreviewKey((k) => k + 1)}
                        className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                      >
                        <RefreshCw size={11} />
                      </button>
                      <button
                        type="button"
                        title="Copy Live Reload <script> snippet for direct *.test browser tabs"
                        onClick={async () => {
                          if (await copyText(v2.liveReloadScriptTag(projectId))) {
                            success("Copied Live Reload tag", "Paste before </body> to enable hot reload on direct *.test tabs too");
                          }
                        }}
                        className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                      >
                        <Copy size={11} />
                      </button>
                      <a
                        href={v2.livePreviewUrl(projectId, livePreviewPath)}
                        target="_blank"
                        rel="noopener noreferrer"
                        title="Open Live Reload Preview in a full browser tab"
                        className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                      >
                        <ExternalLink size={11} />
                      </a>
                      <button
                        type="button"
                        title="Close Live Preview"
                        onClick={() => setLivePreviewOpen(false)}
                        className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                      >
                        <X size={11} />
                      </button>
                    </div>
                    <iframe
                      key={`${livePreviewPath}:${livePreviewKey}`}
                      src={v2.livePreviewUrl(projectId, livePreviewPath)}
                      title={`Live Preview: ${project.name}`}
                      className="min-h-0 flex-1 w-full border-0 bg-white"
                    />
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Integrated Resizable Bottom PTY Terminal Drawer (Ctrl+`) */}
          {terminalOpen && project && (
            <>
              <div
                role="separator"
                aria-orientation="horizontal"
                aria-label="Resize terminal drawer"
                title="Drag to resize terminal drawer"
                onMouseDown={startTerminalResize}
                className={cn(
                  "h-1.5 shrink-0 cursor-row-resize flex items-center justify-center border-t border-[var(--border)] transition-colors",
                  resizingTerminal ? "bg-blue-500/40" : "hover:bg-blue-500/25",
                )}
              />
              <div
                style={{ height: `${terminalHeight}px` }}
                className="flex shrink-0 flex-col bg-[var(--background)]/70 px-2 pb-2 pt-1 overflow-hidden"
              >
                <div className="flex items-center justify-between pb-1 px-1 text-[11px] text-[var(--muted-foreground)]">
                  <span className="inline-flex items-center gap-1.5 font-medium text-[var(--foreground)]">
                    <TerminalIcon size={12} className="text-blue-400" />
                    Integrated Terminal
                  </span>
                  <button
                    type="button"
                    onClick={() => setTerminalOpen(false)}
                    title="Close terminal drawer (Ctrl+`)"
                    className="p-0.5 rounded hover:bg-[var(--card-hover)] hover:text-[var(--foreground)]"
                  >
                    <X size={12} />
                  </button>
                </div>
                <div className="min-h-0 flex-1">
                  <Suspense
                    fallback={
                      <div className="flex h-full items-center justify-center text-xs text-[var(--muted-foreground)]">
                        Starting terminal…
                      </div>
                    }
                  >
                    <WebShell
                      project={project}
                      compact
                      onOpenFileInDashboard={(path, line) => void openFile(path, { line, column: 1 })}
                    />
                  </Suspense>
                </div>
              </div>
            </>
          )}
        </div>
      </div>

      {/* Bottom IDE Status Bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border)] bg-[var(--background)]/60 px-3 py-1 text-[11px] text-[var(--muted-foreground)]">
        <div className="flex items-center gap-3">
          <button
            type="button"
            onClick={() => setLiveSyncEnabled((v) => !v)}
            title={
              liveSyncEnabled
                ? "Live disk sync active — changes from your local editor update automatically (click to pause)"
                : "Live disk sync paused — click to resume auto-updates"
            }
            className="inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 hover:bg-[var(--card-hover)] transition-colors"
          >
            <span
              className={cn(
                "h-2 w-2 rounded-full transition-colors",
                liveSyncState === "connected"
                  ? justSynced
                    ? "bg-emerald-300 shadow-[0_0_8px_rgba(52,211,153,0.9)]"
                    : "bg-emerald-400"
                  : liveSyncState === "connecting"
                    ? "bg-amber-400 animate-pulse"
                    : "bg-slate-500",
              )}
            />
            <span
              className={cn(
                "font-mono text-[10px]",
                justSynced
                  ? "text-emerald-300 font-semibold"
                  : liveSyncState === "connected"
                    ? "text-emerald-400/90"
                    : "text-[var(--muted-foreground)]",
              )}
            >
              {justSynced
                ? "Synced"
                : liveSyncState === "connected"
                  ? "Live Sync"
                  : liveSyncState === "connecting"
                    ? "Syncing…"
                    : "Sync Paused"}
            </span>
          </button>

          {activeTab ? (
            <>
              <span className="font-mono text-[var(--foreground)]/80">
                {activeTab.kind === "text" ? languageFor(baseName(activeTab.path)) : activeTab.kind}
              </span>
              {activeTab.kind === "text" && (
                <>
                  <span>
                    Ln {cursorPos.line}, Col {cursorPos.column}
                  </span>
                  <span>{activeLineCount} lines</span>
                </>
              )}
              {activeTab.size > 0 && <span>{formatSize(activeTab.size)}</span>}
              {activeTab.modTime && (
                <span className="hidden sm:inline">{formatRelativeTime(activeTab.modTime)}</span>
              )}
              {activeGitCode && GIT_STATUS_STYLE[activeGitCode] && (
                <span className={cn("font-mono font-medium", GIT_STATUS_STYLE[activeGitCode].badge)}>
                  Git: {GIT_STATUS_STYLE[activeGitCode].title}
                </span>
              )}
              {blameEnabled && activeBlameLine && !activeBlameLine.uncommitted && (
                <button
                  type="button"
                  onClick={() => void openBlameCommit(activeBlameLine.hash)}
                  title={`Inspect commit ${activeBlameLine.short_hash}: ${activeBlameLine.summary}`}
                  className="hidden lg:inline-flex items-center gap-1 font-mono text-[10px] text-purple-400 hover:underline max-w-[260px] truncate"
                >
                  <History size={10} className="shrink-0" />
                  <span className="truncate">
                    {activeBlameLine.short_hash} · {activeBlameLine.author}, {activeBlameLine.relative_date}
                  </span>
                </button>
              )}
              {savingPath === activeTab.path ? (
                <span className="font-mono text-amber-300">Saving…</span>
              ) : autoSavedFlash ? (
                <span className="font-mono text-emerald-400">Auto-saved</span>
              ) : null}
            </>
          ) : (
            <span>Ready · drag files onto tree to upload</span>
          )}
        </div>
        <div className="hidden md:flex items-center gap-3 font-mono text-[10px]">
          <span>Ctrl+` Terminal</span>
          <span>Shift+Alt+F Format</span>
          <span>Ctrl+P Quick Open</span>
          <span>Ctrl+Shift+O Symbols</span>
          <span>Ctrl+Shift+F Find/Replace</span>
          <span>Ctrl+S Save</span>
        </div>
      </div>

      {/* Tree Right-Click Context Menu */}
      {contextMenu && (
        <div
          ref={contextMenuRef}
          style={{ left: contextMenu.x, top: contextMenu.y }}
          onContextMenu={(e) => e.preventDefault()}
          className="fixed z-50 w-52 rounded-xl border border-[var(--border)] bg-[var(--card)]/98 backdrop-blur-md p-1.5 shadow-2xl text-xs"
        >
          <button
            type="button"
            onClick={() => {
              const targetDir = contextMenu.entry
                ? contextMenu.entry.is_dir
                  ? contextMenu.entry.path
                  : parentDirOf(contextMenu.entry.path)
                : "";
              setContextMenu(null);
              startInlineCreate("new-file", targetDir);
            }}
            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
          >
            <FilePlus size={13} className="text-emerald-400" /> New File
          </button>
          <button
            type="button"
            onClick={() => {
              const targetDir = contextMenu.entry
                ? contextMenu.entry.is_dir
                  ? contextMenu.entry.path
                  : parentDirOf(contextMenu.entry.path)
                : "";
              setContextMenu(null);
              startInlineCreate("new-folder", targetDir);
            }}
            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
          >
            <FolderPlus size={13} className="text-blue-400" /> New Folder
          </button>
          <button
            type="button"
            onClick={() => {
              const targetDir = contextMenu.entry
                ? contextMenu.entry.is_dir
                  ? contextMenu.entry.path
                  : parentDirOf(contextMenu.entry.path)
                : "";
              setContextMenu(null);
              uploadDirRef.current = targetDir;
              fileInputRef.current?.click();
            }}
            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
          >
            <Upload size={13} className="text-[var(--muted-foreground)]" /> Upload Here…
          </button>

          {contextMenu.entry && (
            <>
              <div className="my-1 border-t border-[var(--border)]/70" />
              {!contextMenu.entry.is_dir && (
                <>
                  <button
                    type="button"
                    onClick={() => {
                      const entry = contextMenu.entry!;
                      setContextMenu(null);
                      openFileInIDE(projectId, entry.path).catch((e) =>
                        toastError("Could not open in IDE", (e as Error).message),
                      );
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                  >
                    <ExternalLink size={13} className="text-blue-400" /> Open in IDE
                  </button>
                  {isGitRepo && gitFiles[contextMenu.entry.path] && (
                    <button
                      type="button"
                      onClick={() => {
                        const entry = contextMenu.entry!;
                        setContextMenu(null);
                        void openFile(entry.path, { diff: true });
                      }}
                      className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                    >
                      <GitCompare size={13} className="text-amber-400" /> Compare with HEAD
                    </button>
                  )}
                  <a
                    href={v2.rawFileUrl(projectId, contextMenu.entry.path, true)}
                    download={contextMenu.entry.name}
                    onClick={() => setContextMenu(null)}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                  >
                    <Download size={13} className="text-[var(--muted-foreground)]" /> Download
                  </a>
                </>
              )}
              <button
                type="button"
                onClick={async () => {
                  const p = contextMenu.entry!.path;
                  setContextMenu(null);
                  if (await copyText(p)) success("Copied path", p);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
              >
                <Copy size={13} className="text-[var(--muted-foreground)]" /> Copy Path
              </button>

              {contextMenu.entry.name !== ".git" && !contextMenu.entry.path.startsWith(".git/") && (
                <>
                  <div className="my-1 border-t border-[var(--border)]/70" />
                  <button
                    type="button"
                    onClick={() => {
                      const entry = contextMenu.entry!;
                      setContextMenu(null);
                      setInlineEdit({
                        mode: "rename",
                        parentDir: parentDirOf(entry.path),
                        targetPath: entry.path,
                        value: entry.name,
                      });
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                  >
                    <Pencil size={13} className="text-[var(--muted-foreground)]" /> Rename
                  </button>
                  {!contextMenu.entry.is_dir && (
                    <button
                      type="button"
                      onClick={() => {
                        const entry = contextMenu.entry!;
                        setContextMenu(null);
                        void handleDuplicate(entry);
                      }}
                      className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                    >
                      <Copy size={13} className="text-[var(--muted-foreground)]" /> Duplicate
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => {
                      const entry = contextMenu.entry!;
                      setContextMenu(null);
                      setDeleteTarget(entry);
                    }}
                    className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-red-400 hover:bg-red-500/10"
                  >
                    <Trash2 size={13} /> Delete
                  </button>
                </>
              )}
            </>
          )}
        </div>
      )}

      {/* Quick Open Modal (Ctrl+P) */}
      {quickOpenVisible && (
        <div
          onClick={() => setQuickOpenVisible(false)}
          className="fixed inset-0 z-50 flex items-start justify-center bg-black/50 pt-24 px-4 backdrop-blur-[2px]"
        >
          <div
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-xl overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--card)] shadow-2xl"
          >
            <div className="flex items-center gap-2 border-b border-[var(--border)] px-3 py-2.5">
              <Search size={15} className="text-blue-400 shrink-0" />
              <input
                ref={quickInputRef}
                value={quickQuery}
                onChange={(e) => setQuickQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "ArrowDown") {
                    e.preventDefault();
                    setQuickIdx((i) => (quickFiles.length > 0 ? (i + 1) % quickFiles.length : 0));
                  } else if (e.key === "ArrowUp") {
                    e.preventDefault();
                    setQuickIdx((i) =>
                      quickFiles.length > 0 ? (i - 1 + quickFiles.length) % quickFiles.length : 0,
                    );
                  } else if (e.key === "Enter") {
                    e.preventDefault();
                    const picked = quickFiles[quickIdx];
                    if (picked) {
                      setQuickOpenVisible(false);
                      void openFile(picked.path);
                    }
                  } else if (e.key === "Escape") {
                    setQuickOpenVisible(false);
                  }
                }}
                placeholder="Type a filename or path to open…"
                className="flex-1 bg-transparent text-sm text-[var(--foreground)] placeholder:text-[var(--muted-foreground)] focus:outline-none"
              />
              {quickLoading && <RefreshCw size={13} className="animate-spin text-[var(--muted-foreground)]" />}
              <kbd className="rounded bg-[var(--muted)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted-foreground)]">
                Esc
              </kbd>
            </div>
            <div className="max-h-80 overflow-y-auto divide-y divide-[var(--border)]/40">
              {quickFiles.map((f, idx) => (
                <button
                  key={f.path}
                  type="button"
                  onMouseEnter={() => setQuickIdx(idx)}
                  onClick={() => {
                    setQuickOpenVisible(false);
                    void openFile(f.path);
                  }}
                  className={cn(
                    "flex w-full items-center gap-2.5 px-3 py-2 text-left transition-colors",
                    idx === quickIdx ? "bg-[var(--primary)]/14" : "hover:bg-[var(--card-hover)]",
                  )}
                >
                  {fileIconFor(f.name)}
                  <span className="font-mono text-xs font-medium text-[var(--foreground)] shrink-0">
                    {f.name}
                  </span>
                  <span className="truncate font-mono text-[11px] text-[var(--muted-foreground)] flex-1">
                    {parentDirOf(f.path)}
                  </span>
                  {gitFiles[f.path] && GIT_STATUS_STYLE[gitFiles[f.path]] && (
                    <span
                      className={cn(
                        "font-mono text-[10px] font-semibold",
                        GIT_STATUS_STYLE[gitFiles[f.path]].badge,
                      )}
                    >
                      {GIT_STATUS_STYLE[gitFiles[f.path]].text}
                    </span>
                  )}
                  <span className="text-[10px] text-[var(--muted-foreground)] shrink-0">
                    {formatSize(f.size)}
                  </span>
                </button>
              ))}
              {!quickLoading && quickFiles.length === 0 && (
                <p className="p-6 text-center text-xs text-[var(--muted-foreground)]">
                  No matching files.
                </p>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Go-to-Symbol Modal (Ctrl+Shift+O) */}
      {symbolPaletteOpen && activeTab && (
        <div
          onClick={() => setSymbolPaletteOpen(false)}
          className="fixed inset-0 z-50 flex items-start justify-center bg-black/50 pt-24 px-4 backdrop-blur-[2px]"
        >
          <div
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-lg overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--popover)] shadow-2xl"
          >
            <div className="flex items-center gap-2 border-b border-[var(--border)] px-3 py-2">
              <Braces size={14} className="text-[var(--primary)] shrink-0" />
              <input
                ref={symbolInputRef}
                value={symbolQuery}
                onChange={(e) => {
                  setSymbolQuery(e.target.value);
                  setSymbolIdx(0);
                }}
                onKeyDown={(e) => {
                  if (e.key === "ArrowDown") {
                    e.preventDefault();
                    setSymbolIdx((i) => Math.min(Math.max(0, filteredSymbols.length - 1), i + 1));
                  } else if (e.key === "ArrowUp") {
                    e.preventDefault();
                    setSymbolIdx((i) => Math.max(0, i - 1));
                  } else if (e.key === "Enter") {
                    e.preventDefault();
                    const picked = filteredSymbols[symbolIdx];
                    if (picked) {
                      setSymbolPaletteOpen(false);
                      jumpToLine(picked.line, 1);
                    }
                  } else if (e.key === "Escape") {
                    setSymbolPaletteOpen(false);
                  }
                }}
                placeholder={`Go to symbol in ${baseName(activeTab.path)}…`}
                className="flex-1 bg-transparent text-xs text-[var(--foreground)] placeholder:text-[var(--muted-foreground)] focus:outline-none"
              />
              <kbd className="rounded bg-[var(--muted)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted-foreground)]">
                Esc
              </kbd>
            </div>
            <div className="max-h-80 overflow-y-auto divide-y divide-[var(--border)]/40">
              {filteredSymbols.map((sym, idx) => (
                <button
                  key={`${sym.kind}:${sym.name}:${sym.line}`}
                  type="button"
                  onMouseEnter={() => setSymbolIdx(idx)}
                  onClick={() => {
                    setSymbolPaletteOpen(false);
                    jumpToLine(sym.line, 1);
                  }}
                  className={cn(
                    "flex w-full items-center gap-2.5 px-3 py-2 text-left transition-colors",
                    idx === symbolIdx ? "bg-[var(--primary)]/14" : "hover:bg-[var(--card-hover)]",
                  )}
                >
                  <span className="rounded bg-[var(--muted)] px-1.5 py-0.5 font-mono text-[10px] uppercase text-[var(--primary)] shrink-0">
                    {sym.kind}
                  </span>
                  <span className="font-mono text-xs font-medium text-[var(--foreground)] truncate">
                    {sym.name}
                  </span>
                  {sym.detail && (
                    <span className="truncate font-mono text-[10px] text-[var(--muted-foreground)]">
                      {sym.detail}
                    </span>
                  )}
                  <span className="ml-auto font-mono text-[10px] text-[var(--muted-foreground)] shrink-0">
                    :{sym.line}
                  </span>
                </button>
              ))}
              {filteredSymbols.length === 0 && (
                <p className="p-6 text-center text-xs text-[var(--muted-foreground)]">
                  No matching symbols in this file.
                </p>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Blame Commit Diff Modal */}
      <Modal
        isOpen={blameCommitModal !== null}
        onClose={() => setBlameCommitModal(null)}
        title={
          blameCommitModal?.detail
            ? `${blameCommitModal.detail.short_hash} — ${blameCommitModal.detail.subject}`
            : "Commit Details"
        }
        size="xl"
      >
        {blameCommitModal?.loading ? (
          <div className="flex justify-center py-8 text-xs text-[var(--muted-foreground)]">
            Loading commit diff…
          </div>
        ) : blameCommitModal?.error ? (
          <div className="rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-400">
            {blameCommitModal.error}
          </div>
        ) : blameCommitModal?.detail ? (
          <div className="space-y-3 text-xs">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[var(--muted-foreground)]">
              <span>
                Author: <strong className="text-[var(--foreground)]">{blameCommitModal.detail.author}</strong>
              </span>
              <span>{blameCommitModal.detail.relative_date}</span>
              <span className="font-mono">{blameCommitModal.detail.hash}</span>
            </div>
            <pre className="max-h-96 overflow-auto rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 font-mono text-[11px] leading-relaxed">
              {blameCommitModal.detail.diff.split("\n").map((line, i) => (
                <div
                  key={i}
                  className={cn(
                    line.startsWith("+") && !line.startsWith("+++")
                      ? "bg-emerald-500/10 text-emerald-400"
                      : line.startsWith("-") && !line.startsWith("---")
                        ? "bg-red-500/10 text-red-400"
                        : line.startsWith("@@")
                          ? "text-sky-400"
                          : "text-[var(--foreground)]",
                  )}
                >
                  {line || " "}
                </div>
              ))}
            </pre>
          </div>
        ) : null}
      </Modal>

      {/* Delete Confirmation Modal */}
      <Modal
        isOpen={Boolean(deleteTarget)}
        onClose={() => !deleting && setDeleteTarget(null)}
        title={deleteTarget?.is_dir ? "Delete Folder" : "Delete File"}
      >
        <div className="space-y-4">
          <p className="text-sm text-[var(--foreground)]">
            Are you sure you want to permanently delete{" "}
            <span className="font-mono font-semibold text-red-400">{deleteTarget?.path}</span>
            {deleteTarget?.is_dir ? " and everything inside it" : ""}?
          </p>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" disabled={deleting} onClick={() => setDeleteTarget(null)}>
              Cancel
            </Button>
            <Button variant="danger" loading={deleting} onClick={() => void confirmDelete()}>
              <Trash2 size={14} /> Delete
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}

export default ProjectFiles;
