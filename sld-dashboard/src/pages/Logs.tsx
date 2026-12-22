import { useEffect, useMemo, useState, useRef } from "react";
import {
  Search,
  Trash2,
  Play,
  Pause,
  ChevronDown,
  ChevronRight,
  Activity,
  Terminal,
  AlertTriangle,
  Braces,
  Layers,
  Loader2,
  RefreshCw,
} from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/Button";

/** A container whose logs can be read (SLD's services, share tunnels, project containers). */
interface LogSource {
  container: string;
  label: string;
  group: string;
  state: string;
}

type LogLevel = "debug" | "info" | "warning" | "error" | "unknown";

interface LogEntry {
  id: string;
  level: LogLevel;
  message: string;
  timestamp: string;
  group?: string;
  label?: string;
  container?: string;
}

interface LogSearchResponse {
  containers_scanned: number;
  total: number;
  matches: {
    container: string;
    group: string;
    label: string;
    timestamp: string;
    level: LogLevel;
    message: string;
  }[];
}

const COLORS: Record<LogLevel, string> = {
  error: "text-red-500 bg-red-500/10 border-red-500/20",
  warning: "text-amber-500 bg-amber-500/10 border-amber-500/20",
  info: "text-blue-500 bg-blue-500/10 border-blue-500/20",
  debug: "text-purple-500 bg-purple-500/10 border-purple-500/20",
  unknown: "text-gray-500 bg-gray-500/10 border-gray-500/20",
};

const MAX_LINES = 1000;

function levelOf(line: string): LogLevel {
  const l = line.toLowerCase();
  if (/\b(error|err|fatal|crit(ical)?|emerg(ency)?|alert|exception|panic)\b|"level"\s*:\s*"error"|\.error:/.test(l)) return "error";
  if (/\b(warn(ing)?)\b|"level"\s*:\s*"warn|\.warning:/.test(l)) return "warning";
  if (/\b(debug|trace)\b|"level"\s*:\s*"debug"/.test(l)) return "debug";
  if (/\b(info|notice)\b|"level"\s*:\s*"info"|\.info:/.test(l)) return "info";
  return "unknown";
}

const ESC_CHAR = String.fromCharCode(27);
const ANSI_RE = new RegExp(`${ESC_CHAR}\\[[0-9;]*[a-zA-Z]`, "g");

function stripAnsi(s: string): string {
  return s.replace(ANSI_RE, "");
}

// tryParseJSON detects a JSON object/array log line (or JSON suffix after a prefix).
function tryParseJSON(message: string): unknown | null {
  const trimmed = stripAnsi(message).trim();
  if (!trimmed) return null;
  if ((trimmed.startsWith("{") && trimmed.endsWith("}")) || (trimmed.startsWith("[") && trimmed.endsWith("]"))) {
    try {
      return JSON.parse(trimmed);
    } catch {
      return null;
    }
  }
  const brace = trimmed.indexOf("{");
  if (brace > 0 && trimmed.endsWith("}")) {
    try {
      return JSON.parse(trimmed.slice(brace));
    } catch {
      return null;
    }
  }
  return null;
}

let lineCounter = 0;

function parseLine(raw: string): LogEntry {
  const space = raw.indexOf(" ");
  const ts = space > 0 ? raw.slice(0, space) : "";
  const valid = ts && !Number.isNaN(Date.parse(ts));
  const message = stripAnsi(valid ? raw.slice(space + 1) : raw);
  return {
    id: `l${++lineCounter}`,
    level: levelOf(message),
    message,
    timestamp: valid ? ts : new Date().toISOString(),
  };
}

function LogRow({ log }: { log: LogEntry }) {
  const [expanded, setExpanded] = useState(false);
  const parsedJSON = useMemo(() => tryParseJSON(log.message), [log.message]);

  return (
    <div className="hover:bg-[var(--card-hover)] px-2 py-1 -mx-2 rounded space-y-1">
      <div className="flex gap-3 items-start">
        <div className="text-[var(--muted-foreground)] shrink-0 w-[108px] text-xs pt-0.5 tabular-nums">
          {log.timestamp
            ? new Date(log.timestamp).toLocaleTimeString([], {
                hour12: false,
                hour: "2-digit",
                minute: "2-digit",
                second: "2-digit",
                fractionalSecondDigits: 3,
              })
            : "—"}
        </div>
        {log.group && (
          <span
            className="shrink-0 max-w-[150px] truncate px-1.5 py-0.5 rounded bg-indigo-500/10 border border-indigo-500/20 text-indigo-300 text-[10px] font-sans"
            title={`${log.group} / ${log.label || log.container}`}
          >
            {log.group}/{log.label}
          </span>
        )}
        <div
          className={cn(
            "uppercase text-[10px] font-bold px-1.5 py-0.5 rounded h-fit shrink-0 w-16 text-center select-none border",
            COLORS[log.level] || COLORS.unknown,
          )}
        >
          {log.level}
        </div>
        {parsedJSON !== null && (
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className={cn(
              "inline-flex items-center gap-0.5 shrink-0 px-1.5 py-0.5 rounded text-[10px] border transition-colors",
              expanded
                ? "border-cyan-500/40 bg-cyan-500/15 text-cyan-300"
                : "border-[var(--border)] bg-[var(--background)] text-[var(--muted-foreground)] hover:text-cyan-300",
            )}
            title={expanded ? "Collapse JSON" : "Pretty-print JSON log"}
          >
            {expanded ? <ChevronDown size={10} /> : <ChevronRight size={10} />}
            <Braces size={10} />
          </button>
        )}
        <div className="break-all whitespace-pre-wrap flex-1 text-[var(--foreground)] opacity-90 text-xs leading-5">
          {log.message}
        </div>
      </div>
      {expanded && parsedJSON !== null && (
        <pre className="ml-6 p-2.5 rounded-md border border-cyan-500/25 bg-[var(--background)] text-[11px] text-cyan-100 overflow-x-auto max-h-72 overflow-y-auto">
          {JSON.stringify(parsedJSON, null, 2)}
        </pre>
      )}
    </div>
  );
}

export default function Logs() {
  const [viewMode, setViewMode] = useState<"stream" | "search">("stream");
  const [activeSource, setActiveSource] = useState<string | null>(null);
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [isPaused, setIsPaused] = useState(false);
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [useRegex, setUseRegex] = useState(false);

  useEffect(() => {
    const id = window.setTimeout(() => setDebouncedSearch(search), 350);
    return () => window.clearTimeout(id);
  }, [search]);

  const localRegexErr = useMemo(() => {
    if (!useRegex || !search.trim()) return null;
    try {
      new RegExp(search.trim(), "i");
      return null;
    } catch (err) {
      return (err as Error).message;
    }
  }, [search, useRegex]);
  const [levelFilter, setLevelFilter] = useState<"all" | "error" | "warning" | "info" | "debug">("all");
  const [searchScope, setSearchScope] = useState<"all" | "projects" | "sld">("all");
  const [streamError, setStreamError] = useState<string | null>(null);

  const paused = useRef(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const shouldAutoScroll = useRef(true);

  const sourcesQuery = useQuery({
    queryKey: ["v2", "log-sources"],
    queryFn: async () => {
      const res = await fetch("/api/v2/logs/sources");
      const body = await res.json();
      if (!res.ok) throw new Error(body.error || res.statusText);
      return body as LogSource[];
    },
    refetchInterval: 15000,
  });
  const sources = useMemo(() => sourcesQuery.data ?? [], [sourcesQuery.data]);
  const groups = useMemo(() => {
    const byGroup = new Map<string, LogSource[]>();
    for (const s of sources) byGroup.set(s.group, [...(byGroup.get(s.group) ?? []), s]);
    return [...byGroup.entries()];
  }, [sources]);
  const active = sources.find((s) => s.container === activeSource);

  useEffect(() => {
    if (!activeSource && sources.length > 0) setActiveSource(sources[0].container);
  }, [sources, activeSource]);

  useEffect(() => {
    paused.current = isPaused;
  }, [isPaused]);

  // Live stream for Single Stream mode
  useEffect(() => {
    if (viewMode !== "stream" || !activeSource) return;
    const controller = new AbortController();
    setLogs([]);
    setStreamError(null);
    (async () => {
      try {
        const res = await fetch(
          `/api/v2/logs/stream?container=${encodeURIComponent(activeSource)}&tail=300&follow=1`,
          { signal: controller.signal },
        );
        if (!res.ok || !res.body) {
          const body = await res.json().catch(() => ({}));
          throw new Error(body.error || res.statusText);
        }
        const reader = res.body.getReader();
        const decoder = new TextDecoder();
        let pending = "";
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          pending += decoder.decode(value, { stream: true });
          const lines = pending.split("\n");
          pending = lines.pop() ?? "";
          if (paused.current) continue;
          const entries = lines.filter((l) => l.trim() !== "").map(parseLine);
          if (entries.length) setLogs((prev) => [...prev, ...entries].slice(-MAX_LINES));
        }
      } catch (e) {
        if (!controller.signal.aborted) setStreamError((e as Error).message);
      }
    })();
    return () => controller.abort();
  }, [activeSource, viewMode]);

  // Cross-project search query (debounced & skipped while regex is invalid)
  const crossQuery = useQuery({
    queryKey: ["v2", "log-search", debouncedSearch, useRegex, levelFilter, searchScope],
    queryFn: async () => {
      const p = new URLSearchParams();
      if (debouncedSearch.trim()) p.set("q", debouncedSearch.trim());
      if (useRegex) p.set("regex", "1");
      if (levelFilter !== "all") p.set("level", levelFilter);
      if (searchScope !== "all") p.set("scope", searchScope);
      p.set("tail", "200");
      const res = await fetch(`/api/v2/logs/search?${p}`);
      const body = await res.json();
      if (!res.ok) throw new Error(body.error || res.statusText);
      return body as LogSearchResponse;
    },
    enabled: viewMode === "search" && !localRegexErr,
    refetchInterval: viewMode === "search" && !isPaused && !localRegexErr ? 6000 : false,
  });

  useEffect(() => {
    if (viewMode === "stream" && shouldAutoScroll.current && scrollRef.current) {
      scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    }
  }, [logs, viewMode]);

  const handleScroll = (e: React.UIEvent<HTMLDivElement>) => {
    const { scrollTop, scrollHeight, clientHeight } = e.currentTarget;
    shouldAutoScroll.current = scrollHeight - scrollTop - clientHeight < 50;
  };

  const regexErr = localRegexErr;
  const filteredStreamLogs = useMemo(() => {
    if (localRegexErr) return [] as LogEntry[];
    const re = useRegex && search.trim() ? new RegExp(search.trim(), "i") : null;
    const q = search.trim().toLowerCase();
    return logs.filter((log) => {
      if (levelFilter !== "all" && log.level !== levelFilter) return false;
      if (!q) return true;
      return re ? re.test(log.message) : log.message.toLowerCase().includes(q);
    });
  }, [logs, search, useRegex, levelFilter, localRegexErr]);

  const crossLogs: LogEntry[] = useMemo(
    () =>
      (crossQuery.data?.matches ?? []).map((m, i) => ({
        id: `cs-${i}-${m.container}-${m.timestamp}`,
        level: m.level,
        message: m.message,
        timestamp: m.timestamp,
        group: m.group,
        label: m.label,
        container: m.container,
      })),
    [crossQuery.data],
  );

  const displayedLogs = viewMode === "stream" ? filteredStreamLogs : crossLogs;

  return (
    <div className="flex flex-col h-[calc(100vh-var(--topbar-height)-2rem)] space-y-3">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3 bg-[var(--card)] p-4 rounded-xl border border-[var(--border)] shadow-sm">
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-lg bg-purple-500/10 flex items-center justify-center text-purple-500">
            <Terminal size={22} />
          </div>
          <div>
            <h1 className="text-xl font-bold">System &amp; Cross-Project Logs</h1>
            <p className="text-xs text-[var(--muted-foreground)]">
              Live container streams, multi-project log search, severity filters, and JSON pretty-printing
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {/* Mode toggle */}
          <div className="flex bg-[var(--background)] border border-[var(--border)] rounded-lg p-0.5 text-xs">
            <button
              type="button"
              onClick={() => setViewMode("stream")}
              className={cn(
                "px-2.5 py-1.5 rounded-md font-medium transition-colors flex items-center gap-1.5",
                viewMode === "stream" ? "bg-[var(--primary)] text-primary-foreground" : "text-[var(--muted-foreground)]",
              )}
            >
              <Terminal size={13} /> Live Stream
            </button>
            <button
              type="button"
              onClick={() => setViewMode("search")}
              className={cn(
                "px-2.5 py-1.5 rounded-md font-medium transition-colors flex items-center gap-1.5",
                viewMode === "search" ? "bg-[var(--primary)] text-primary-foreground" : "text-[var(--muted-foreground)]",
              )}
            >
              <Layers size={13} /> Cross-Project Search
            </button>
          </div>

          {viewMode === "stream" ? (
            <div className="relative">
              <select
                value={activeSource || ""}
                onChange={(e) => setActiveSource(e.target.value)}
                className="appearance-none pl-3 pr-8 py-1.5 bg-[var(--background)] border border-[var(--border)] rounded-lg text-xs font-medium cursor-pointer min-w-[200px]"
                aria-label="Log source"
              >
                {sources.length === 0 && <option value="">No containers</option>}
                {groups.map(([group, items]) => (
                  <optgroup key={group} label={group}>
                    {items.map((s) => (
                      <option key={s.container} value={s.container}>
                        {s.label}
                        {s.state !== "running" ? ` (${s.state})` : ""}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </select>
              <ChevronDown
                size={13}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)] pointer-events-none"
              />
            </div>
          ) : (
            <select
              value={searchScope}
              onChange={(e) => setSearchScope(e.target.value as "all" | "projects" | "sld")}
              className="px-2.5 py-1.5 bg-[var(--background)] border border-[var(--border)] rounded-lg text-xs font-medium"
            >
              <option value="all">All running containers</option>
              <option value="projects">Projects only</option>
              <option value="sld">SLD &amp; plugins only</option>
            </select>
          )}

          {/* Search + Regex toggle */}
          <div className="relative flex items-center">
            <Search
              className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]"
              size={14}
            />
            <input
              type="text"
              placeholder={useRegex ? "Regex pattern…" : "Search logs…"}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              className={cn(
                "pl-8 pr-10 py-1.5 bg-[var(--background)] border rounded-lg text-xs w-56 focus:outline-none focus:ring-2 focus:ring-purple-500/20",
                regexErr ? "border-red-500" : "border-[var(--border)]",
              )}
            />
            <button
              type="button"
              onClick={() => setUseRegex((v) => !v)}
              title="Toggle Regular Expression matching"
              className={cn(
                "absolute right-1.5 px-1.5 py-0.5 rounded font-mono text-[11px] font-bold transition-colors",
                useRegex ? "bg-purple-500/20 text-purple-300" : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              .*
            </button>
          </div>

          <Button
            variant="secondary"
            size="sm"
            onClick={() => setIsPaused(!isPaused)}
            className={cn("gap-1.5", isPaused && "text-amber-500 bg-amber-500/10 hover:bg-amber-500/20")}
          >
            {isPaused ? <Play size={14} /> : <Pause size={14} />}
            {isPaused ? "Resume" : "Pause"}
          </Button>

          {viewMode === "stream" ? (
            <Button variant="ghost" size="sm" onClick={() => setLogs([])} title="Clear logs" className="w-8 px-0">
              <Trash2 size={15} />
            </Button>
          ) : (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => crossQuery.refetch()}
              title="Re-scan running containers"
              className="w-8 px-0"
            >
              <RefreshCw size={15} className={crossQuery.isFetching ? "animate-spin" : undefined} />
            </Button>
          )}
        </div>
      </div>

      {/* Level filter bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 px-1 text-xs">
        <div className="flex items-center gap-1.5">
          {(["all", "error", "warning", "info", "debug"] as const).map((lvl) => (
            <button
              key={lvl}
              type="button"
              onClick={() => setLevelFilter(lvl)}
              className={cn(
                "px-2.5 py-1 rounded-md border uppercase text-[10px] font-bold transition-colors",
                levelFilter === lvl
                  ? lvl === "error"
                    ? "bg-red-500/15 text-red-400 border-red-500/40"
                    : lvl === "warning"
                      ? "bg-amber-500/15 text-amber-400 border-amber-500/40"
                      : "bg-[var(--primary)]/15 text-[var(--primary)] border-[var(--primary)]/40"
                  : "bg-[var(--card)] text-[var(--muted-foreground)] border-[var(--border)] hover:text-[var(--foreground)]",
              )}
            >
              {lvl}
            </button>
          ))}
        </div>
        <div className="text-[var(--muted-foreground)] font-mono text-[11px] flex items-center gap-2">
          {viewMode === "search" && crossQuery.data && (
            <span>
              {crossQuery.data.total} match{crossQuery.data.total === 1 ? "" : "es"} across{" "}
              {crossQuery.data.containers_scanned} container{crossQuery.data.containers_scanned === 1 ? "" : "s"}
            </span>
          )}
          {viewMode === "stream" && <span>{displayedLogs.length} lines</span>}
        </div>
      </div>

      {/* Log Console */}
      <div className="flex-1 bg-[var(--card)] rounded-xl border border-[var(--border)] shadow-sm overflow-hidden flex flex-col font-mono text-sm relative">
        <div ref={scrollRef} onScroll={handleScroll} className="flex-1 overflow-y-auto p-4 space-y-0.5">
          {(streamError || regexErr || sourcesQuery.error || (viewMode === "search" && crossQuery.error)) && (
            <div className="mb-3 flex items-start gap-2 rounded-lg border border-red-500/30 bg-red-500/10 p-3 font-sans text-xs text-red-400">
              <AlertTriangle size={15} className="mt-0.5 flex-shrink-0" />
              {regexErr ||
                streamError ||
                (viewMode === "search" && crossQuery.error ? (crossQuery.error as Error).message : "") ||
                (sourcesQuery.error as Error)?.message}
            </div>
          )}

          {viewMode === "search" && crossQuery.isLoading ? (
            <div className="h-full flex flex-col items-center justify-center text-[var(--muted-foreground)] gap-2 font-sans text-sm">
              <Loader2 size={24} className="animate-spin text-purple-400" />
              Searching logs across running containers…
            </div>
          ) : displayedLogs.length === 0 ? (
            <div className="h-full flex flex-col items-center justify-center text-[var(--muted-foreground)] opacity-50 space-y-3 font-sans text-sm">
              <Activity size={44} strokeWidth={1} />
              <p>
                {viewMode === "search"
                  ? "No matching log lines across running containers."
                  : sourcesQuery.isLoading
                    ? "Loading log sources..."
                    : active
                      ? `Waiting for logs from ${active.group} / ${active.label}...`
                      : "No containers to show logs for."}
              </p>
            </div>
          ) : (
            displayedLogs.map((log) => <LogRow key={log.id} log={log} />)
          )}
        </div>

        {isPaused && (
          <div className="absolute top-4 right-8 bg-amber-500 text-white text-xs font-bold px-3 py-1 rounded-full shadow-lg animate-pulse flex items-center gap-2 pointer-events-none">
            <Pause size={12} fill="currentColor" />
            PAUSED
          </div>
        )}
      </div>
    </div>
  );
}
