import { useMemo, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { Gauge, Play, Loader2, ArrowDownRight, ArrowUpRight, AlertTriangle } from "lucide-react";
import { v2, type BenchmarkResult } from "@/api/v2";
import { cn } from "@/lib/utils";

const METHODS = ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"] as const;
const REQ_PRESETS = [20, 50, 100, 250, 500];
const CONC_PRESETS = [1, 5, 10, 20];

function DeltaBadge({ current, previous, lowerIsBetter = true, unit = "ms" }: { current: number; previous?: number; lowerIsBetter?: boolean; unit?: string }) {
  if (previous === undefined || previous === 0) return null;
  const diff = current - previous;
  if (Math.abs(diff) < 0.1) return null;
  const better = lowerIsBetter ? diff < 0 : diff > 0;
  return (
    <span
      className={cn(
        "inline-flex items-center gap-0.5 text-[11px] font-mono px-1.5 py-0.5 rounded",
        better ? "bg-emerald-500/15 text-emerald-400" : "bg-red-500/15 text-red-400",
      )}
    >
      {diff < 0 ? <ArrowDownRight size={11} /> : <ArrowUpRight size={11} />}
      {diff > 0 ? "+" : ""}
      {diff.toFixed(1)}
      {unit}
    </span>
  );
}

export function BenchmarkRunner() {
  const [searchParams] = useSearchParams();
  const { data: projects = [] } = useQuery({
    queryKey: ["v2", "projects"],
    queryFn: () => v2.projects(),
  });
  const { data: savedReqs = [] } = useQuery({
    queryKey: ["v2", "xray", "requests"],
    queryFn: () => v2.xrayRequests(),
  });

  const domainOptions = useMemo(() => {
    const opts: { host: string; project: string; scheme: "http" | "https"; running: boolean }[] = [];
    for (const p of projects) {
      for (const app of p.apps ?? []) {
        if (!app.domain) continue;
        opts.push({ host: app.domain, project: p.name, scheme: p.tls ? "https" : "http", running: p.status === "running" });
      }
    }
    return opts;
  }, [projects]);

  const [host, setHost] = useState(() => searchParams.get("host") || "");
  const [scheme, setScheme] = useState<"http" | "https" | null>(() => {
    const s = searchParams.get("scheme");
    return s === "https" || s === "http" ? s : null;
  });
  const [method, setMethod] = useState<string>(() => (searchParams.get("method") || "GET").toUpperCase());
  const [uri, setUri] = useState(() => searchParams.get("uri") || "/");
  const [requests, setRequests] = useState(50);
  const [concurrency, setConcurrency] = useState(5);
  const [headersText, setHeadersText] = useState("");
  const [contentType, setContentType] = useState("application/json");
  const [body, setBody] = useState(() => searchParams.get("body") || "");

  const [running, setRunning] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<BenchmarkResult | null>(null);
  const [previous, setPrevious] = useState<BenchmarkResult | null>(null);

  const effectiveHost = host || domainOptions[0]?.host || "";
  const matched = domainOptions.find((d) => d.host === effectiveHost);
  const effectiveScheme: "http" | "https" = scheme ?? matched?.scheme ?? "http";

  const loadFromSaved = (id: string) => {
    const item = savedReqs.find((r) => r.id === id);
    if (!item) return;
    setHost(item.host);
    setScheme(item.scheme === "https" ? "https" : "http");
    setMethod(item.method || "GET");
    setUri(item.uri || "/");
    setContentType(item.content_type || "application/json");
    setBody(item.body || "");
    setHeadersText(
      Object.entries(item.headers ?? {})
        .map(([k, v]) => `${k}: ${v}`)
        .join("\n"),
    );
  };

  const handleRun = async () => {
    if (!effectiveHost) {
      setError("Select a local project domain first.");
      return;
    }
    setRunning(true);
    setError(null);
    try {
      const headers: Record<string, string> = {};
      let hasExplicitCT = false;
      for (const raw of headersText.split("\n")) {
        const line = raw.trim();
        const idx = line.indexOf(":");
        if (idx > 0) {
          const k = line.slice(0, idx).trim();
          headers[k] = line.slice(idx + 1).trim();
          if (k.toLowerCase() === "content-type") hasExplicitCT = true;
        }
      }
      const sendBody = method === "GET" || method === "HEAD" ? undefined : body || undefined;
      const next = await v2.xrayBenchmark({
        host: effectiveHost,
        scheme: effectiveScheme,
        method,
        uri: uri.startsWith("/") ? uri : `/${uri}`,
        content_type: sendBody && !hasExplicitCT ? contentType : undefined,
        headers: Object.keys(headers).length ? headers : undefined,
        body: sendBody,
        requests,
        concurrency,
      });
      if (result) setPrevious(result);
      setResult(next);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setRunning(false);
    }
  };

  const maxBucket = Math.max(1, ...(result?.histogram.map((b) => b.count) ?? [1]));
  const comparablePrev =
    result &&
    previous &&
    previous.host === result.host &&
    previous.method === result.method &&
    previous.uri === result.uri
      ? previous
      : null;

  return (
    <div className="flex-1 flex flex-col gap-4 overflow-y-auto pr-1">
      {/* Controls */}
      <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <Gauge size={16} className="text-amber-400" />
            Local HTTP Load &amp; Benchmark Runner
          </div>
          {savedReqs.length > 0 && (
            <select
              value=""
              onChange={(e) => {
                if (e.target.value) loadFromSaved(e.target.value);
              }}
              className="h-8 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs text-[var(--muted-foreground)]"
            >
              <option value="">Load from Saved API Lab…</option>
              {savedReqs.map((r) => (
                <option key={r.id} value={r.id}>
                  [{r.method}] {r.name} ({r.host}
                  {r.uri})
                </option>
              ))}
            </select>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <select
            value={method}
            onChange={(e) => setMethod(e.target.value)}
            className="h-9 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-bold font-mono"
          >
            {METHODS.map((m) => (
              <option key={m} value={m}>
                {m}
              </option>
            ))}
          </select>

          <select
            value={effectiveScheme}
            onChange={(e) => setScheme(e.target.value === "https" ? "https" : "http")}
            className="h-9 px-2 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--muted-foreground)]"
          >
            <option value="http">http://</option>
            <option value="https">https://</option>
          </select>

          <select
            value={effectiveHost}
            onChange={(e) => {
              setHost(e.target.value);
              const opt = domainOptions.find((d) => d.host === e.target.value);
              if (opt) setScheme(opt.scheme);
            }}
            className="h-9 px-2.5 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono min-w-[180px]"
          >
            {domainOptions.length === 0 && <option value="">No SLD domains found</option>}
            {domainOptions.map((d) => (
              <option key={`${d.project}-${d.host}`} value={d.host}>
                {d.host} ({d.running ? "running" : "stopped"})
              </option>
            ))}
          </select>

          <input
            type="text"
            value={uri}
            onChange={(e) => setUri(e.target.value)}
            placeholder="/api/products"
            className="flex-1 min-w-[160px] h-9 px-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
          />

          <button
            type="button"
            onClick={handleRun}
            disabled={running || !effectiveHost}
            className="flex items-center gap-1.5 h-9 px-4 rounded-lg bg-[var(--primary)] text-primary-foreground text-xs font-semibold hover:opacity-90 disabled:opacity-50"
          >
            {running ? <Loader2 size={14} className="animate-spin" /> : <Play size={14} />}
            {running ? "Running…" : "Run Benchmark"}
          </button>
        </div>

        <div className="flex flex-wrap items-center gap-4 text-xs">
          <div className="flex items-center gap-1.5">
            <span className="text-[var(--muted-foreground)]">Requests:</span>
            {REQ_PRESETS.map((n) => (
              <button
                key={n}
                type="button"
                onClick={() => setRequests(n)}
                className={cn(
                  "px-2.5 py-1 rounded-md border font-mono transition-colors",
                  requests === n
                    ? "bg-[var(--primary)]/15 border-[var(--primary)]/50 text-[var(--primary)] font-semibold"
                    : "bg-[var(--background)] border-[var(--border)] text-[var(--muted-foreground)]",
                )}
              >
                {n}
              </button>
            ))}
          </div>

          <div className="flex items-center gap-1.5">
            <span className="text-[var(--muted-foreground)]">Concurrency:</span>
            {CONC_PRESETS.map((c) => (
              <button
                key={c}
                type="button"
                onClick={() => setConcurrency(c)}
                className={cn(
                  "px-2.5 py-1 rounded-md border font-mono transition-colors",
                  concurrency === c
                    ? "bg-amber-500/15 border-amber-500/50 text-amber-400 font-semibold"
                    : "bg-[var(--background)] border-[var(--border)] text-[var(--muted-foreground)]",
                )}
              >
                {c}×
              </button>
            ))}
          </div>
        </div>

        <details className="text-xs">
          <summary className="cursor-pointer text-[var(--muted-foreground)] hover:text-[var(--foreground)]">
            Optional Headers / Body
          </summary>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3 mt-2">
            <textarea
              rows={3}
              value={headersText}
              onChange={(e) => setHeadersText(e.target.value)}
              placeholder={"Authorization: Bearer ...\nAccept: application/json"}
              className="p-2 rounded-lg bg-[var(--background)] border border-[var(--border)] font-mono text-xs"
            />
            <textarea
              rows={3}
              value={body}
              onChange={(e) => setBody(e.target.value)}
              disabled={method === "GET" || method === "HEAD"}
              placeholder='{"key":"value"}'
              className="p-2 rounded-lg bg-[var(--background)] border border-[var(--border)] font-mono text-xs disabled:opacity-50"
            />
          </div>
        </details>
      </div>

      {error && (
        <div className="rounded-xl border border-red-500/30 bg-red-500/10 px-4 py-3 text-xs text-red-400 flex items-center gap-2">
          <AlertTriangle size={14} /> {error}
        </div>
      )}

      {result && (
        <>
          {/* KPI Cards */}
          <div className="grid grid-cols-2 md:grid-cols-5 gap-3">
            <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-3.5 space-y-1">
              <div className="text-[11px] text-[var(--muted-foreground)] uppercase">Throughput</div>
              <div className="text-xl font-bold font-mono text-blue-400">{result.rps.toFixed(1)} req/s</div>
              <DeltaBadge current={result.rps} previous={comparablePrev?.rps} lowerIsBetter={false} unit=" r/s" />
            </div>
            <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-3.5 space-y-1">
              <div className="text-[11px] text-[var(--muted-foreground)] uppercase">P50 (Median)</div>
              <div className="text-xl font-bold font-mono">{result.p50_ms.toFixed(1)} ms</div>
              <DeltaBadge current={result.p50_ms} previous={comparablePrev?.p50_ms} />
            </div>
            <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-3.5 space-y-1">
              <div className="text-[11px] text-[var(--muted-foreground)] uppercase">P95 Latency</div>
              <div className="text-xl font-bold font-mono text-amber-400">{result.p95_ms.toFixed(1)} ms</div>
              <DeltaBadge current={result.p95_ms} previous={comparablePrev?.p95_ms} />
            </div>
            <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-3.5 space-y-1">
              <div className="text-[11px] text-[var(--muted-foreground)] uppercase">P99 Latency</div>
              <div className="text-xl font-bold font-mono">{result.p99_ms.toFixed(1)} ms</div>
              <DeltaBadge current={result.p99_ms} previous={comparablePrev?.p99_ms} />
            </div>
            <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-3.5 space-y-1">
              <div className="text-[11px] text-[var(--muted-foreground)] uppercase">Success / Failed</div>
              <div className="text-xl font-bold font-mono">
                <span className="text-emerald-400">{result.succeeded}</span>
                <span className="text-[var(--muted-foreground)]"> / </span>
                <span className={result.failed > 0 ? "text-red-400" : "text-[var(--muted-foreground)]"}>
                  {result.failed}
                </span>
              </div>
              <div className="text-[11px] text-[var(--muted-foreground)] font-mono">
                {(result.duration_ms / 1000).toFixed(2)}s total
              </div>
            </div>
          </div>

          {/* Histogram + Status Breakdown */}
          <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
            <div className="lg:col-span-2 bg-[var(--card)] rounded-xl border border-[var(--border)] p-4 space-y-3">
              <div className="flex items-center justify-between text-xs">
                <span className="font-semibold">Latency Distribution</span>
                <span className="font-mono text-[var(--muted-foreground)]">
                  min {result.min_ms}ms · avg {result.avg_ms}ms · max {result.max_ms}ms
                </span>
              </div>
              <div className="space-y-2">
                {result.histogram.map((b) => (
                  <div key={b.label} className="flex items-center gap-3 text-xs font-mono">
                    <span className="w-28 text-right text-[var(--muted-foreground)] shrink-0">{b.label}</span>
                    <div className="flex-1 h-4 bg-[var(--background)] rounded overflow-hidden">
                      <div
                        className="h-full bg-indigo-500/75 rounded transition-all duration-300"
                        style={{ width: `${Math.max(2, (b.count / maxBucket) * 100)}%` }}
                      />
                    </div>
                    <span className="w-10 text-[var(--foreground)] shrink-0">{b.count}</span>
                  </div>
                ))}
              </div>
            </div>

            <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-4 space-y-3">
              <div className="text-xs font-semibold">Status Codes</div>
              <div className="space-y-2">
                {Object.entries(result.status_codes)
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([code, cnt]) => {
                    const num = Number(code);
                    return (
                      <div key={code} className="flex items-center justify-between text-xs font-mono">
                        <span
                          className={cn(
                            "px-2 py-0.5 rounded font-bold",
                            num < 300
                              ? "bg-emerald-500/15 text-emerald-400"
                              : num < 400
                                ? "bg-blue-500/15 text-blue-400"
                                : "bg-red-500/15 text-red-400",
                          )}
                        >
                          HTTP {code}
                        </span>
                        <span>{cnt} reqs</span>
                      </div>
                    );
                  })}
                {result.transport_errors > 0 && (
                  <div className="text-xs text-red-400 pt-2 border-t border-[var(--border)]">
                    {result.transport_errors} transport error(s): {result.sample_error}
                  </div>
                )}
              </div>
            </div>
          </div>
        </>
      )}
    </div>
  );
}

