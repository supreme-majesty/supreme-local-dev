import { useEffect, useState, useRef } from "react";
import {
  Zap,
  Search,
  Trash2,
  Play,
  Pause,
  ChevronRight,
  Activity,
  ArrowUpRight,
  Clock,
  Database,
  Globe,
  AlertTriangle,
  Wifi,
  RotateCw,
  Loader2,
  ChevronDown,
  Radar,
  Bug,
  FlaskConical,
  Gauge,
  GitMerge,
  Server,
} from "lucide-react";
import { useSearchParams } from "react-router-dom";
import { v2 } from "@/api/v2";
import { CaptureInspector } from "@/components/xray/CaptureInspector";
import { DumpsInspector } from "@/components/xray/DumpsInspector";
import { WebhookLab } from "@/components/xray/WebhookLab";
import { BenchmarkRunner } from "@/components/xray/BenchmarkRunner";
import { MockServerPanel } from "@/components/xray/MockServerPanel";
import { TraceWaterfall } from "@/components/xray/TraceWaterfall";
import { cn } from "@/lib/utils";

interface XRayLog {
  id: string;
  time_iso: string;
  remote_addr?: string;
  method: string;
  host: string;
  uri: string;
  scheme?: string;
  status: number;
  latency: string;
  upstream_latency?: string;
  body_bytes: number;
  agent: string;
  source?: "local" | "tunnel";
  public_host?: string;
  content_type?: string;
}

type TrafficFilter = "all" | "local" | "tunnel" | "errors";

interface ReplayResult {
  status: number;
  duration_ms: number;
  content_type: string;
  location?: string;
  body_preview: string;
  truncated?: boolean;
}

interface DBQueryLog {
  id: string;
  event_time: string;
  user_host: string;
  thread_id: number;
  server_id: number;
  command: string;
  argument: string;
}

const STATUS_TEXT: Record<number, string> = {
  200: "OK", 201: "Created", 204: "No Content", 301: "Moved Permanently", 302: "Found", 304: "Not Modified",
  400: "Bad Request", 401: "Unauthorized", 403: "Forbidden", 404: "Not Found", 405: "Method Not Allowed",
  419: "Page Expired", 422: "Unprocessable", 429: "Too Many Requests", 500: "Server Error", 502: "Bad Gateway",
  503: "Unavailable", 504: "Gateway Timeout",
};

export default function XRay() {
  const [searchParams, setSearchParams] = useSearchParams();
  const captureSite = searchParams.get("site") || undefined;
  const modeParam = searchParams.get("mode");
  const mode: "http" | "database" | "captures" | "dumps" | "lab" | "bench" | "mocks" | "traces" =
    modeParam === "captures" ||
    modeParam === "database" ||
    modeParam === "dumps" ||
    modeParam === "lab" ||
    modeParam === "bench" ||
    modeParam === "mocks" ||
    modeParam === "traces"
      ? modeParam
      : "http";
  const setMode = (next: "http" | "database" | "captures" | "dumps" | "lab" | "bench" | "mocks" | "traces") => {
    if (next === "http") {
      setSearchParams({});
    } else if (next === "database" || next === "dumps" || next === "lab" || next === "bench" || next === "mocks" || next === "traces") {
      setSearchParams({ mode: next });
    } else {
      const nextParams: Record<string, string> = { mode: "captures" };
      if (captureSite) nextParams.site = captureSite;
      setSearchParams(nextParams);
    }
  };
  const [logs, setLogs] = useState<XRayLog[]>([]);
  const [dbLogs, setDbLogs] = useState<DBQueryLog[]>([]);
  const [isPaused, setIsPaused] = useState(false);
  const [search, setSearch] = useState("");
  const [trafficFilter, setTrafficFilter] = useState<TrafficFilter>("all");
  const [methodFilter, setMethodFilter] = useState<"ALL" | "POST">("ALL");
  const [selectedLog, setSelectedLog] = useState<XRayLog | null>(null);
  const [selectedDbLog, setSelectedDbLog] = useState<DBQueryLog | null>(null);
  const [dbError, setDbError] = useState<string | null>(null);

  // Replay panel state
  const [showReplayOptions, setShowReplayOptions] = useState(false);
  const [replayBody, setReplayBody] = useState("");
  const [replayHeadersText, setReplayHeadersText] = useState("");
  const [replaying, setReplaying] = useState(false);
  const [replayResult, setReplayResult] = useState<ReplayResult | null>(null);
  const [replayError, setReplayError] = useState<string | null>(null);

  const ws = useRef<WebSocket | null>(null);
  const paused = useRef(false);
  const logContainerRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    paused.current = isPaused;
  }, [isPaused]);

  // One connection for the page; pausing only stops adding entries.
  useEffect(() => {
    const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const socket = new WebSocket(`${protocol}//${window.location.host}/api/ws`);

    socket.onmessage = (event) => {
      if (paused.current) return;
      const message = JSON.parse(event.data);
      if (message.type === "xray:log") {
        setLogs((prev) => [{ ...message.data, id: Math.random().toString(36).slice(2, 11) }, ...prev].slice(0, 100));
      } else if (message.type === "database:query") {
        setDbLogs((prev) => [message.data, ...prev].slice(0, 100));
      }
    };
    ws.current = socket;
    return () => socket.close();
  }, []);

  // The database's query log is on only while this view asks for it.
  useEffect(() => {
    if (mode !== "database") return;
    let cancelled = false;
    const beat = () =>
      fetch("/api/xray/queries/watch", { method: "POST" })
        .then(async (res) => {
          if (cancelled) return;
          if (res.ok) setDbError(null);
          else setDbError((await res.json().catch(() => ({}))).error || res.statusText);
        })
        .catch((e) => !cancelled && setDbError((e as Error).message));
    beat();
    const timer = setInterval(beat, 20000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [mode]);

  useEffect(() => {
    setReplayResult(null);
    setReplayError(null);
    setShowReplayOptions(false);
    setReplayBody("");
    setReplayHeadersText("");
  }, [selectedLog?.id]);

  const handleReplay = async (log: XRayLog) => {
    setReplaying(true);
    setReplayError(null);
    setReplayResult(null);
    try {
      const headers: Record<string, string> = {};
      for (const rawLine of replayHeadersText.split("\n")) {
        const line = rawLine.trim();
        if (!line) continue;
        const idx = line.indexOf(":");
        if (idx > 0) {
          headers[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
        }
      }
      const res = await v2.xrayReplay({
        host: log.host,
        method: log.method,
        uri: log.uri,
        scheme: log.scheme || "http",
        public_host: log.public_host,
        content_type: log.content_type || (replayBody.trim().startsWith("{") ? "application/json" : undefined),
        body: replayBody || undefined,
        headers: Object.keys(headers).length > 0 ? headers : undefined,
      });
      setReplayResult(res);
    } catch (e) {
      setReplayError((e as Error).message);
    } finally {
      setReplaying(false);
    }
  };

  const tunnelCount = logs.filter((l) => l.source === "tunnel").length;
  const errorCount = logs.filter((l) => l.status >= 400).length;

  const filteredLogs = logs.filter((log) => {
    if (trafficFilter === "tunnel" && log.source !== "tunnel") return false;
    if (trafficFilter === "local" && log.source === "tunnel") return false;
    if (trafficFilter === "errors" && log.status < 400) return false;
    if (methodFilter === "POST" && log.method !== "POST") return false;
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return (
      log.host.toLowerCase().includes(q) ||
      (log.public_host || "").toLowerCase().includes(q) ||
      log.uri.toLowerCase().includes(q) ||
      log.method.toLowerCase().includes(q)
    );
  });

  const filteredDbLogs = dbLogs.filter(
    (log) =>
      log.argument.toLowerCase().includes(search.toLowerCase()) ||
      log.user_host.toLowerCase().includes(search.toLowerCase())
  );

  const clearLogs = () => {
    if (mode === "http") setLogs([]);
    else setDbLogs([]);
  };

  return (
    <div className="flex flex-col h-[calc(100vh-var(--topbar-height)-2rem)] space-y-4">
      {/* Header / Toolbar */}
      <div className="bg-[var(--card)] p-4 rounded-xl border border-[var(--border)] shadow-sm space-y-3 shrink-0">
        {/* Top Row: Title + Search + Controls */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            <div className="w-10 h-10 rounded-lg bg-blue-500/10 flex items-center justify-center text-blue-500 shrink-0">
              <Zap size={22} fill="currentColor" />
            </div>
            <div className="min-w-0">
              <h1 className="text-xl font-bold leading-tight truncate">X-Ray Profiler</h1>
              <p className="text-xs sm:text-sm text-[var(--muted-foreground)] truncate">
                {mode === "http"
                  ? "Real-time HTTP traffic monitoring"
                  : mode === "captures"
                    ? "Webhook payloads captured on Share tunnels"
                    : mode === "dumps"
                      ? "Live debug dumps streamed from local apps"
                      : mode === "lab"
                        ? "Saved local API requests & signed HMAC webhook tester"
                        : mode === "bench"
                          ? "Concurrent HTTP load & latency benchmark runner"
                          : mode === "mocks"
                            ? "Local Mock API server routes and hit log"
                            : mode === "traces"
                              ? "OpenTelemetry local trace collector & span waterfall"
                              : "Real-time Database Query Watcher"}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2 flex-wrap sm:flex-nowrap shrink-0">
            {/* Search */}
            <div className="relative group">
              <Search
                className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)] group-focus-within:text-blue-500 transition-colors pointer-events-none"
                size={15}
              />
              <input
                type="text"
                placeholder="Search traffic..."
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                className="h-9 pl-9 pr-3 bg-[var(--background)] border border-[var(--border)] rounded-lg text-sm w-56 sm:w-64 focus:outline-none focus:ring-2 focus:ring-blue-500/20 transition-all"
              />
            </div>

            {mode !== "captures" && mode !== "dumps" && mode !== "lab" && mode !== "bench" && mode !== "mocks" && mode !== "traces" && (
              <>
                <div className="h-6 w-px bg-[var(--border)] mx-0.5 hidden sm:block" />

                {/* Controls */}
                <button
                  onClick={() => setIsPaused(!isPaused)}
                  className={cn(
                    "inline-flex items-center gap-1.5 h-9 px-3 rounded-lg text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
                    isPaused
                      ? "bg-amber-500/10 text-amber-500 hover:bg-amber-500/20"
                      : "bg-emerald-500/10 text-emerald-500 hover:bg-emerald-500/20"
                  )}
                >
                  {isPaused ? (
                    <Play size={15} fill="currentColor" />
                  ) : (
                    <Pause size={15} fill="currentColor" />
                  )}
                  {isPaused ? "Resume" : "Live"}
                </button>

                <button
                  onClick={clearLogs}
                  className="inline-flex items-center justify-center h-9 w-9 text-[var(--muted-foreground)] hover:text-red-500 hover:bg-red-500/10 rounded-lg shrink-0 transition-colors"
                  title="Clear logs"
                >
                  <Trash2 size={18} />
                </button>
              </>
            )}
          </div>
        </div>

        {/* Bottom Row: Mode Switcher */}
        <div className="flex items-center gap-1 overflow-x-auto bg-[var(--background)] border border-[var(--border)] rounded-lg p-1 w-full">
          <button
            onClick={() => setMode("http")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "http" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
          >
            <Globe size={14} className="shrink-0" /> HTTP
          </button>
          <button
            onClick={() => setMode("database")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "database" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
          >
            <Database size={14} className="shrink-0" /> Queries
          </button>
          <button
            onClick={() => setMode("captures")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "captures" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
            title="Full request bodies and webhook headers captured on Share tunnels"
          >
            <Radar size={14} className="shrink-0" /> Captures
          </button>
          <button
            onClick={() => setMode("dumps")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "dumps" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
            title="Live variable & payload dumps sent from your apps"
          >
            <Bug size={14} className="shrink-0" /> Dumps
          </button>
          <button
            onClick={() => setMode("lab")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "lab" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
            title="Send signed HMAC webhooks and manage saved local API requests"
          >
            <FlaskConical size={14} className="shrink-0" /> API Lab
          </button>
          <button
            onClick={() => setMode("bench")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "bench" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
            title="Run concurrent HTTP load & latency benchmarks against local project domains"
          >
            <Gauge size={14} className="shrink-0" /> Bench
          </button>
          <button
            onClick={() => setMode("mocks")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "mocks" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
            title="Stub local third-party APIs on mock.sld.<tld> and inspect incoming calls"
          >
            <Server size={14} className="shrink-0" /> Mocks
          </button>
          <button
            onClick={() => setMode("traces")}
            className={cn(
              "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md text-sm font-medium whitespace-nowrap shrink-0 transition-colors",
              mode === "traces" ? "bg-[var(--primary)] text-primary-foreground shadow-sm" : "text-[var(--muted-foreground)] hover:text-foreground hover:bg-[var(--card-hover)]"
            )}
            title="Inspect distributed OpenTelemetry traces and span waterfalls"
          >
            <GitMerge size={14} className="shrink-0" /> Traces
          </button>
        </div>
      </div>

      {mode === "http" && (
        <div className="flex flex-wrap items-center justify-between gap-2 px-1">
          <div className="flex flex-wrap items-center gap-1.5">
            {(
              [
                { id: "all", label: "All traffic", count: logs.length },
                { id: "local", label: "Local", count: logs.length - tunnelCount },
                { id: "tunnel", label: "Tunnel / Webhooks", count: tunnelCount },
                { id: "errors", label: "Errors (4xx/5xx)", count: errorCount },
              ] as const
            ).map((pill) => (
              <button
                key={pill.id}
                type="button"
                onClick={() => setTrafficFilter(pill.id)}
                className={cn(
                  "flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors",
                  trafficFilter === pill.id
                    ? pill.id === "tunnel"
                      ? "bg-emerald-500/15 text-emerald-400 border-emerald-500/40"
                      : pill.id === "errors"
                      ? "bg-red-500/15 text-red-400 border-red-500/40"
                      : "bg-[var(--primary)]/15 text-[var(--primary)] border-[var(--primary)]/40"
                    : "bg-[var(--card)] text-[var(--muted-foreground)] border-[var(--border)] hover:text-[var(--foreground)]"
                )}
              >
                {pill.id === "tunnel" && <Wifi size={12} />}
                <span>{pill.label}</span>
                <span className="px-1.5 py-0.2 rounded-full text-[10px] bg-[var(--background)]">
                  {pill.count}
                </span>
              </button>
            ))}
          </div>

          <div className="flex items-center gap-1 bg-[var(--card)] border border-[var(--border)] rounded-lg p-0.5 text-xs">
            {(["ALL", "POST"] as const).map((m) => (
              <button
                key={m}
                type="button"
                onClick={() => setMethodFilter(m)}
                className={cn(
                  "px-2.5 py-1 rounded-md font-medium transition-colors",
                  methodFilter === m
                    ? "bg-[var(--primary)] text-primary-foreground"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                )}
              >
                {m === "ALL" ? "All methods" : "POST only"}
              </button>
            ))}
          </div>
        </div>
      )}

      <div className="flex-1 flex gap-4 overflow-hidden">
        {mode === "captures" ? (
          <CaptureInspector site={captureSite} search={search} />
        ) : mode === "dumps" ? (
          <DumpsInspector search={search} />
        ) : mode === "lab" ? (
          <WebhookLab search={search} />
        ) : mode === "bench" ? (
          <BenchmarkRunner />
        ) : mode === "mocks" ? (
          <MockServerPanel search={search} />
        ) : mode === "traces" ? (
          <TraceWaterfall search={search} />
        ) : mode === "http" ? (
          <>
            {/* Main Log List */}
            <div className="flex-1 bg-[var(--card)] rounded-xl border border-[var(--border)] shadow-sm overflow-hidden flex flex-col">
              <div className="grid grid-cols-[100px_80px_1fr_80px_100px] gap-4 px-4 py-3 bg-[var(--background)] border-b border-[var(--border)] text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                <div>Time</div>
                <div>Method</div>
                <div>Request</div>
                <div className="text-center">Status</div>
                <div className="text-right">Latency</div>
              </div>

              <div className="flex-1 overflow-y-auto" ref={logContainerRef}>
                {filteredLogs.length === 0 ? (
                  <div className="h-full flex flex-col items-center justify-center text-[var(--muted-foreground)] opacity-50 space-y-4">
                    <Activity size={48} strokeWidth={1} />
                    <p>Waiting for traffic...</p>
                  </div>
                ) : (
                  filteredLogs.map((log) => (
                    <div
                      key={log.id}
                      onClick={() => setSelectedLog(log)}
                      className={cn(
                        "grid grid-cols-[100px_80px_1fr_80px_100px] gap-4 px-4 py-3 border-b border-[var(--border)] items-center cursor-pointer transition-colors hover:bg-[var(--card-hover)] animate-in fade-in slide-in-from-top-2 duration-300",
                        selectedLog?.id === log.id &&
                          "bg-[var(--card-hover)] border-l-2 border-l-blue-500"
                      )}
                    >
                      <div className="text-[11px] text-[var(--muted-foreground)] font-mono">
                        {new Date(log.time_iso).toLocaleTimeString([], {
                          hour12: false,
                          hour: "2-digit",
                          minute: "2-digit",
                          second: "2-digit",
                        })}
                      </div>
                      <div>
                        <span
                          className={cn(
                            "px-2 py-0.5 rounded-md text-[10px] font-bold uppercase",
                            log.method === "GET"
                              ? "bg-blue-500/10 text-blue-500"
                              : log.method === "POST"
                              ? "bg-emerald-500/10 text-emerald-500"
                              : "bg-amber-500/10 text-amber-500"
                          )}
                        >
                          {log.method}
                        </span>
                      </div>
                      <div className="flex flex-col min-w-0">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <span className="text-sm font-medium truncate">
                            {log.host}
                          </span>
                          {log.source === "tunnel" && (
                            <span
                              className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-semibold bg-emerald-500/15 text-emerald-400 flex-shrink-0"
                              title={log.public_host ? `Via tunnel: ${log.public_host}` : "Via public Share tunnel"}
                            >
                              <Wifi size={10} />
                              Tunnel
                            </span>
                          )}
                        </div>
                        <span className="text-xs text-[var(--muted-foreground)] truncate font-mono">
                          {log.uri}
                        </span>
                      </div>
                      <div className="flex justify-center">
                        <span
                          className={cn(
                            "px-2 py-0.5 rounded-full text-[11px] font-bold",
                            log.status < 300
                              ? "bg-emerald-500/10 text-emerald-500"
                              : log.status < 400
                              ? "bg-blue-500/10 text-blue-500"
                              : "bg-red-500/10 text-red-500"
                          )}
                        >
                          {log.status}
                        </span>
                      </div>
                      <div className="text-right text-[11px] font-mono text-[var(--muted-foreground)]">
                        {Number(log.latency).toFixed(3)}s
                      </div>
                    </div>
                  ))
                )}
              </div>
            </div>

            {/* Detail Panel */}
            {selectedLog && (
              <div className="w-96 bg-[var(--card)] rounded-xl border border-[var(--border)] shadow-lg animate-in slide-in-from-right-4 duration-300 flex flex-col">
                <div className="p-4 border-b border-[var(--border)] flex items-center justify-between">
                  <h2 className="font-bold flex items-center gap-2">
                    <ArrowUpRight size={18} className="text-blue-500" />
                    Request Details
                  </h2>
                  <button
                    onClick={() => setSelectedLog(null)}
                    className="p-1 hover:bg-[var(--card-hover)] rounded"
                  >
                    <ChevronRight size={20} />
                  </button>
                </div>

                <div className="flex-1 overflow-y-auto p-4 space-y-6">
                  <div className="space-y-3">
                    <div className="flex flex-col gap-1">
                      <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                        Full URL
                      </span>
                      <div className="p-2 bg-[var(--background)] rounded-lg text-xs break-all font-mono border border-[var(--border)]">
                        {selectedLog.scheme || "http"}://{selectedLog.host}
                        {selectedLog.uri}
                      </div>
                    </div>

                    <div className="grid grid-cols-2 gap-4">
                      <div className="flex flex-col gap-1">
                        <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                          Status
                        </span>
                        <div className="text-sm font-bold flex items-center gap-2">
                          <span
                            className={cn(
                              "w-2 h-2 rounded-full",
                              selectedLog.status < 300
                                ? "bg-emerald-500"
                                : selectedLog.status < 400
                                ? "bg-blue-500"
                                : "bg-red-500"
                            )}
                          />
                          {selectedLog.status} {STATUS_TEXT[selectedLog.status] ?? ""}
                        </div>
                      </div>
                      <div className="flex flex-col gap-1 text-right">
                        <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                          Latency
                        </span>
                        <div className="text-sm font-bold flex items-center gap-1 justify-end">
                          <Clock
                            size={14}
                            className="text-[var(--muted-foreground)]"
                          />
                          {Number(selectedLog.latency).toFixed(3)}s
                        </div>
                      </div>
                    </div>
                  </div>

                  <div className="space-y-2">
                    <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                      Metadata
                    </span>
                    <div className="space-y-2">
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">Source</span>
                        <span className={cn("font-mono", selectedLog.source === "tunnel" && "text-emerald-400")}>
                          {selectedLog.source === "tunnel" ? "Public tunnel" : "Local"}
                        </span>
                      </div>
                      {selectedLog.public_host && (
                        <div className="flex justify-between text-xs py-1 border-b border-[var(--border)] gap-2">
                          <span className="text-[var(--muted-foreground)]">Public Host</span>
                          <span className="font-mono text-emerald-400 truncate">{selectedLog.public_host}</span>
                        </div>
                      )}
                      {selectedLog.content_type && (
                        <div className="flex justify-between text-xs py-1 border-b border-[var(--border)] gap-2">
                          <span className="text-[var(--muted-foreground)]">Content-Type</span>
                          <span className="font-mono truncate">{selectedLog.content_type}</span>
                        </div>
                      )}
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">
                          IP Address
                        </span>
                        <span className="font-mono">{selectedLog.remote_addr || "—"}</span>
                      </div>
                      {selectedLog.upstream_latency && (
                        <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                          <span className="text-[var(--muted-foreground)]">Time in the app</span>
                          <span className="font-mono">{Number(selectedLog.upstream_latency).toFixed(3)}s</span>
                        </div>
                      )}
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">
                          Payload Size
                        </span>
                        <span className="font-mono">
                          {selectedLog.body_bytes} bytes
                        </span>
                      </div>
                    </div>
                  </div>

                  <div className="space-y-2">
                    <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                      User Agent
                    </span>
                    <div className="p-3 bg-[var(--background)] rounded-lg text-xs leading-relaxed text-[var(--muted-foreground)] border border-[var(--border)]">
                      {selectedLog.agent || "—"}
                    </div>
                  </div>

                  {/* Replay Request */}
                  <div className="space-y-2.5 pt-2 border-t border-[var(--border)]">
                    <div className="flex items-center justify-between">
                      <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                        Replay Request
                      </span>
                      <button
                        type="button"
                        onClick={() => setShowReplayOptions((v) => !v)}
                        className="flex items-center gap-1 text-[11px] text-blue-400 hover:underline"
                      >
                        <ChevronDown
                          size={12}
                          className={cn("transition-transform", showReplayOptions && "rotate-180")}
                        />
                        {showReplayOptions ? "Hide payload / headers" : "Custom body / headers"}
                      </button>
                    </div>

                    {showReplayOptions && (
                      <div className="space-y-2">
                        <label className="block">
                          <span className="text-[11px] text-[var(--muted-foreground)]">
                            Headers (one <code className="font-mono">Name: Value</code> per line)
                          </span>
                          <textarea
                            rows={2}
                            value={replayHeadersText}
                            onChange={(e) => setReplayHeadersText(e.target.value)}
                            placeholder="X-Paystack-Signature: ..."
                            className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-2 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:border-blue-500"
                          />
                        </label>
                        <label className="block">
                          <span className="text-[11px] text-[var(--muted-foreground)]">
                            Body (optional — e.g. webhook JSON payload)
                          </span>
                          <textarea
                            rows={4}
                            value={replayBody}
                            onChange={(e) => setReplayBody(e.target.value)}
                            placeholder='{"event":"charge.success"}'
                            className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-2 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:border-blue-500"
                          />
                        </label>
                      </div>
                    )}

                    <button
                      type="button"
                      disabled={replaying}
                      onClick={() => handleReplay(selectedLog)}
                      className="w-full flex items-center justify-center gap-2 px-3 py-2 rounded-lg text-xs font-semibold bg-blue-500/15 text-blue-400 border border-blue-500/30 hover:bg-blue-500/25 disabled:opacity-50 transition-colors"
                    >
                      {replaying ? (
                        <Loader2 size={14} className="animate-spin" />
                      ) : (
                        <RotateCw size={14} />
                      )}
                      {replaying ? "Replaying…" : `Replay ${selectedLog.method} ${selectedLog.uri}`}
                    </button>

                    {replayError && (
                      <p className="text-xs text-red-400 break-words">{replayError}</p>
                    )}

                    {replayResult && (
                      <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 space-y-2 text-xs">
                        <div className="flex items-center justify-between">
                          <span
                            className={cn(
                              "font-bold",
                              replayResult.status < 300
                                ? "text-emerald-400"
                                : replayResult.status < 400
                                ? "text-blue-400"
                                : "text-red-400"
                            )}
                          >
                            HTTP {replayResult.status} {STATUS_TEXT[replayResult.status] ?? ""}
                          </span>
                          <span className="font-mono text-[var(--muted-foreground)]">
                            {replayResult.duration_ms}ms
                          </span>
                        </div>
                        {replayResult.location && (
                          <div className="text-[11px] font-mono text-[var(--muted-foreground)] break-all">
                            Location: {replayResult.location}
                          </div>
                        )}
                        {replayResult.body_preview && (
                          <pre className="max-h-40 overflow-auto rounded bg-[var(--card)] p-2 text-[11px] font-mono text-[var(--foreground)] whitespace-pre-wrap break-words border border-[var(--border)]">
                            {replayResult.body_preview}
                            {replayResult.truncated ? "\n… (truncated)" : ""}
                          </pre>
                        )}
                      </div>
                    )}
                  </div>
                </div>

                <div className="p-4 bg-[var(--background)] border-t border-[var(--border)] rounded-b-xl">
                  <p className="text-[10px] text-center text-[var(--muted-foreground)]">
                    From the SLD router&apos;s access log
                  </p>
                </div>
              </div>
            )}
          </>
        ) : (
          <>
            {/* Database Query List */}
            <div className="flex-1 bg-[var(--card)] rounded-xl border border-[var(--border)] shadow-sm overflow-hidden flex flex-col">
              <div className="grid grid-cols-[100px_80px_120px_1fr] gap-4 px-4 py-3 bg-[var(--background)] border-b border-[var(--border)] text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                <div>Time</div>
                <div>Thread</div>
                <div>User/Host</div>
                <div>Query</div>
              </div>

              <div className="flex-1 overflow-y-auto" ref={logContainerRef}>
                {dbError && (
                  <div className="m-4 flex items-start gap-2 rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-sm text-red-400">
                    <AlertTriangle size={16} className="mt-0.5 flex-shrink-0" /> {dbError}
                  </div>
                )}
                {filteredDbLogs.length === 0 ? (
                  <div className="h-full flex flex-col items-center justify-center text-[var(--muted-foreground)] opacity-50 space-y-4">
                    <Database size={48} strokeWidth={1} />
                    <p>Waiting for database queries...</p>
                    <p className="text-xs">Queries on SLD&apos;s shared database server; logging stops a minute after you leave this view.</p>
                  </div>
                ) : (
                  filteredDbLogs.map((log) => (
                    <div
                      key={log.id}
                      onClick={() => setSelectedDbLog(log)}
                      className={cn(
                        "grid grid-cols-[100px_80px_120px_1fr] gap-4 px-4 py-3 border-b border-[var(--border)] items-center cursor-pointer transition-colors hover:bg-[var(--card-hover)] animate-in fade-in slide-in-from-top-2 duration-300",
                        selectedDbLog?.id === log.id &&
                          "bg-[var(--card-hover)] border-l-2 border-l-blue-500"
                      )}
                    >
                      <div className="text-[11px] text-[var(--muted-foreground)] font-mono">
                        {new Date(log.event_time).toLocaleTimeString([], {
                          hour12: false,
                          hour: "2-digit",
                          minute: "2-digit",
                          second: "2-digit",
                        })}
                      </div>
                      <div className="text-xs text-[var(--muted-foreground)]">
                        {log.thread_id}
                      </div>
                      <div className="text-xs text-[var(--muted-foreground)] truncate">
                        {log.user_host}
                      </div>
                      <div className="text-xs font-mono truncate text-[var(--primary)]">
                        {log.argument}
                      </div>
                    </div>
                  ))
                )}
              </div>
            </div>

            {/* DB Detail Panel */}
            {selectedDbLog && (
              <div className="w-[400px] bg-[var(--card)] rounded-xl border border-[var(--border)] shadow-lg animate-in slide-in-from-right-4 duration-300 flex flex-col">
                <div className="p-4 border-b border-[var(--border)] flex items-center justify-between">
                  <h2 className="font-bold flex items-center gap-2">
                    <Database size={18} className="text-blue-500" />
                    Query Details
                  </h2>
                  <button
                    onClick={() => setSelectedDbLog(null)}
                    className="p-1 hover:bg-[var(--card-hover)] rounded"
                  >
                    <ChevronRight size={20} />
                  </button>
                </div>

                <div className="flex-1 overflow-y-auto p-4 space-y-6">
                  <div className="space-y-3">
                    <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                      Raw SQL Query
                    </span>
                    <div className="p-3 bg-[var(--background)] rounded-lg text-sm font-mono border border-[var(--border)] overflow-x-auto whitespace-pre-wrap text-[var(--foreground)]">
                      {selectedDbLog.argument}
                    </div>
                  </div>

                  <div className="space-y-2">
                    <span className="text-[10px] uppercase tracking-wider font-bold text-[var(--muted-foreground)]">
                      Metadata
                    </span>
                    <div className="space-y-2">
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">
                          Thread ID
                        </span>
                        <span className="font-mono">{selectedDbLog.thread_id}</span>
                      </div>
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">
                          Server ID
                        </span>
                        <span className="font-mono">{selectedDbLog.server_id}</span>
                      </div>
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">
                          Command
                        </span>
                        <span className="font-mono">{selectedDbLog.command}</span>
                      </div>
                      <div className="flex justify-between text-xs py-1 border-b border-[var(--border)]">
                        <span className="text-[var(--muted-foreground)]">
                          User / Host
                        </span>
                        <span className="font-mono text-right">{selectedDbLog.user_host}</span>
                      </div>
                    </div>
                  </div>
                </div>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
