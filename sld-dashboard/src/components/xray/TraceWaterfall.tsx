import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  Check,
  Code2,
  Copy,
  Database,
  GitMerge,
  Pause,
  Play,
  Sparkles,
  Trash2,
} from "lucide-react";
import { v2, type OtelSpan, type OtelTrace } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const SERVICE_COLORS = [
  "bg-blue-500",
  "bg-emerald-500",
  "bg-purple-500",
  "bg-cyan-500",
  "bg-amber-500",
  "bg-pink-500",
];

function serviceColor(name: string): string {
  let h = 0;
  for (let i = 0; i < name.length; i++) {
    h = (h * 31 + name.charCodeAt(i)) >>> 0;
  }
  return SERVICE_COLORS[h % SERVICE_COLORS.length];
}

function orderSpansDFS(spans: OtelSpan[]): { span: OtelSpan; depth: number }[] {
  const byId = new Map(spans.map((s) => [s.span_id, s]));
  const children = new Map<string, OtelSpan[]>();
  const roots: OtelSpan[] = [];
  for (const s of spans) {
    if (!s.parent_span_id || !byId.has(s.parent_span_id)) {
      roots.push(s);
    } else {
      const list = children.get(s.parent_span_id) ?? [];
      list.push(s);
      children.set(s.parent_span_id, list);
    }
  }
  roots.sort((a, b) => a.start_nano - b.start_nano);
  const ordered: { span: OtelSpan; depth: number }[] = [];
  const visited = new Set<string>();
  const visit = (sp: OtelSpan, depth: number) => {
    if (visited.has(sp.span_id) || depth > 32) return;
    visited.add(sp.span_id);
    ordered.push({ span: sp, depth });
    const kids = (children.get(sp.span_id) ?? []).slice().sort((a, b) => a.start_nano - b.start_nano);
    for (const k of kids) {
      visit(k, depth + 1);
    }
  };
  for (const r of roots) visit(r, 0);
  for (const s of spans) {
    if (!visited.has(s.span_id)) visit(s, 0);
  }
  return ordered;
}

export function TraceWaterfall({ search }: { search: string }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [paused, setPaused] = useState(false);
  const [serviceFilter, setServiceFilter] = useState("");
  const [selectedTraceId, setSelectedTraceId] = useState<string | null>(null);
  const [selectedSpanId, setSelectedSpanId] = useState<string | null>(null);
  const [showSetup, setShowSetup] = useState(false);
  const [sendingSample, setSendingSample] = useState(false);
  const [copied, setCopied] = useState(false);

  const { data, isLoading, isError, error } = useQuery({
    queryKey: ["v2", "otel", "traces", serviceFilter],
    queryFn: () => v2.otelTraces({ service: serviceFilter || undefined, limit: 60 }),
    refetchInterval: paused ? false : 2500,
  });

  const traces = useMemo(() => data?.traces ?? [], [data?.traces]);
  const filteredTraces = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return traces;
    return traces.filter(
      (t) =>
        t.trace_id.toLowerCase().includes(q) ||
        t.root_name.toLowerCase().includes(q) ||
        t.services.some((s) => s.toLowerCase().includes(q)) ||
        t.spans.some((sp) => sp.name.toLowerCase().includes(q) || (sp.db_statement ?? "").toLowerCase().includes(q)),
    );
  }, [traces, search]);

  const activeTrace: OtelTrace | null =
    filteredTraces.find((t) => t.trace_id === selectedTraceId) ?? filteredTraces[0] ?? null;

  const orderedSpans = useMemo(() => (activeTrace ? orderSpansDFS(activeTrace.spans) : []), [activeTrace]);
  const selectedSpan: OtelSpan | null =
    orderedSpans.find((item) => item.span.span_id === selectedSpanId)?.span ?? orderedSpans[0]?.span ?? null;

  const handleSample = async () => {
    setSendingSample(true);
    try {
      const res = await v2.sampleOtelTrace();
      setSelectedTraceId(res.trace_id);
      queryClient.invalidateQueries({ queryKey: ["v2", "otel"] });
      success("Sample OTel trace captured", `Trace ${res.trace_id.slice(0, 12)}…`);
    } catch (e) {
      toastError("Failed to create sample trace", (e as Error).message);
    } finally {
      setSendingSample(false);
    }
  };

  const handleClear = async () => {
    try {
      await v2.clearOtelTraces();
      setSelectedTraceId(null);
      setSelectedSpanId(null);
      queryClient.invalidateQueries({ queryKey: ["v2", "otel"] });
    } catch (e) {
      toastError("Clear failed", (e as Error).message);
    }
  };

  const ingestUrl = data?.ingest_url ?? "http://host.docker.internal:2025/api/otel/v1/traces";
  const otelKey = data?.otel_key ?? "";
  const envSnippet = `# Configure any OpenTelemetry SDK in your SLD app container:
OTEL_EXPORTER_OTLP_PROTOCOL=http/json
OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=${ingestUrl}
OTEL_EXPORTER_OTLP_HEADERS="X-SLD-Otel-Key=${otelKey}"
OTEL_SERVICE_NAME=my-app`;

  const copyEnv = async () => {
    try {
      await navigator.clipboard.writeText(envSnippet);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      toastError("Copy failed", "Clipboard unavailable.");
    }
  };

  return (
    <div className="flex-1 flex flex-col gap-3 overflow-hidden">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2 px-1">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <select
            value={serviceFilter}
            onChange={(e) => setServiceFilter(e.target.value)}
            className="h-8 rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 text-xs text-[var(--foreground)]"
          >
            <option value="">All services ({data?.services.length ?? 0})</option>
            {(data?.services ?? []).map((svc) => (
              <option key={svc} value={svc}>
                {svc}
              </option>
            ))}
          </select>
          <span className="text-[var(--muted-foreground)]">
            {data?.total_traces ?? 0} trace(s) · {data?.total_spans ?? 0} span(s)
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" loading={sendingSample} onClick={handleSample}>
            <Sparkles size={13} /> Send Sample Trace
          </Button>
          <Button size="sm" variant="outline" onClick={() => setShowSetup((v) => !v)}>
            <Code2 size={13} /> OTLP Setup
          </Button>
          <button
            type="button"
            onClick={() => setPaused((p) => !p)}
            className={cn(
              "inline-flex items-center gap-1.5 h-8 px-3 rounded-lg text-xs font-medium",
              paused ? "bg-amber-500/15 text-amber-300" : "bg-emerald-500/15 text-emerald-300",
            )}
          >
            {paused ? <Play size={13} /> : <Pause size={13} />}
            {paused ? "Resume" : "Live"}
          </button>
          <button
            type="button"
            onClick={handleClear}
            title="Clear traces"
            className="p-2 rounded-lg text-[var(--muted-foreground)] hover:text-red-400 hover:bg-red-500/10"
          >
            <Trash2 size={15} />
          </button>
        </div>
      </div>

      {showSetup && (
        <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-3 space-y-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-semibold text-[var(--foreground)]">
              OTLP/HTTP JSON Collector Endpoint
            </span>
            <button
              type="button"
              onClick={copyEnv}
              className="inline-flex items-center gap-1 text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            >
              {copied ? <Check size={12} /> : <Copy size={12} />} {copied ? "Copied" : "Copy .env vars"}
            </button>
          </div>
          <pre className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 text-xs font-mono text-[var(--foreground)] overflow-x-auto">
            {envSnippet}
          </pre>
        </div>
      )}

      {/* Split Pane: Trace List + Waterfall + Span Inspector */}
      <div className="flex-1 grid grid-cols-1 lg:grid-cols-[320px_1fr] gap-3 overflow-hidden min-h-0">
        {/* Left: Traces List */}
        <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] flex flex-col overflow-hidden min-h-0">
          <div className="px-3 py-2 border-b border-[var(--border)] bg-[var(--background)] text-[10px] font-bold uppercase tracking-wider text-[var(--muted-foreground)]">
            Recent Traces
          </div>
          <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]">
            {isError ? (
              <p className="p-4 text-xs text-red-400">
                Could not load traces: {(error as Error)?.message || "unknown error"}
              </p>
            ) : isLoading ? (
              <p className="p-4 text-xs text-[var(--muted-foreground)]">Loading traces…</p>
            ) : filteredTraces.length === 0 ? (
              <div className="p-6 text-center space-y-2 text-xs text-[var(--muted-foreground)]">
                <GitMerge size={28} className="mx-auto opacity-40" />
                <p>No OpenTelemetry traces yet.</p>
                <p>Click <strong>Send Sample Trace</strong> or point any OTel SDK to SLD&apos;s OTLP endpoint.</p>
              </div>
            ) : (
              filteredTraces.map((tr) => {
                const selected = activeTrace?.trace_id === tr.trace_id;
                return (
                  <button
                    key={tr.trace_id}
                    type="button"
                    onClick={() => {
                      setSelectedTraceId(tr.trace_id);
                      setSelectedSpanId(null);
                    }}
                    className={cn(
                      "w-full text-left p-3 space-y-1.5 transition-colors hover:bg-[var(--card-hover)]",
                      selected && "bg-[var(--card-hover)] border-l-2 border-l-blue-500",
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold text-[var(--foreground)] truncate">
                        {tr.root_name || tr.trace_id.slice(0, 12)}
                      </span>
                      <span className="text-xs font-mono text-cyan-300 shrink-0">
                        {tr.duration_ms.toFixed(1)} ms
                      </span>
                    </div>
                    <div className="flex flex-wrap items-center gap-1.5 text-[10px]">
                      {tr.services.map((svc) => (
                        <span key={svc} className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-[var(--background)] border border-[var(--border)] font-mono">
                          <span className={cn("w-1.5 h-1.5 rounded-full", serviceColor(svc))} />
                          {svc}
                        </span>
                      ))}
                      <span className="text-[var(--muted-foreground)]">{tr.span_count} spans</span>
                      {tr.sql_count > 0 && (
                        <span className="text-blue-300">{tr.sql_count} SQL</span>
                      )}
                      {tr.error_count > 0 && (
                        <span className="text-red-400 font-semibold">{tr.error_count} err</span>
                      )}
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </div>

        {/* Right: Waterfall + Selected Span Detail */}
        {activeTrace ? (
          <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] flex flex-col overflow-hidden min-h-0">
            <div className="px-4 py-2.5 border-b border-[var(--border)] bg-[var(--background)] flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0">
                <p className="text-sm font-semibold text-[var(--foreground)] truncate">
                  {activeTrace.root_name}
                </p>
                <p className="text-[11px] font-mono text-[var(--muted-foreground)]">
                  Trace {activeTrace.trace_id} · {activeTrace.span_count} spans · {activeTrace.duration_ms.toFixed(1)} ms
                </p>
              </div>
              <div className="flex items-center gap-2 text-xs">
                {activeTrace.error_count > 0 && (
                  <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-red-500/15 text-red-300 border border-red-500/30">
                    <AlertCircle size={12} /> {activeTrace.error_count} error span(s)
                  </span>
                )}
              </div>
            </div>

            {/* Waterfall Timeline */}
            <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/60">
              {orderedSpans.map(({ span: sp, depth }) => {
                const totalDur = Math.max(activeTrace.duration_ms, 0.1);
                const offsetMs =
                  activeTrace.start_nano > 0 && sp.start_nano >= activeTrace.start_nano
                    ? (sp.start_nano - activeTrace.start_nano) / 1e6
                    : 0;
                const leftPct = Math.min(98, Math.max(0, (offsetMs / totalDur) * 100));
                const widthPct = Math.min(100 - leftPct, Math.max(1.5, (sp.duration_ms / totalDur) * 100));
                const isSelected = selectedSpan?.span_id === sp.span_id;

                return (
                  <button
                    key={sp.span_id}
                    type="button"
                    onClick={() => setSelectedSpanId(sp.span_id)}
                    className={cn(
                      "w-full grid grid-cols-[minmax(220px,38%)_1fr_72px] gap-3 items-center px-3 py-2 text-left hover:bg-[var(--card-hover)] transition-colors",
                      isSelected && "bg-[var(--card-hover)]",
                    )}
                  >
                    <div
                      className="flex items-center gap-1.5 min-w-0"
                      style={{ paddingLeft: `${Math.min(depth, 6) * 14}px` }}
                    >
                      <span className={cn("w-2 h-2 rounded-full shrink-0", sp.status === "error" ? "bg-red-500" : serviceColor(sp.service))} />
                      <span className="text-[11px] font-mono text-[var(--muted-foreground)] shrink-0">
                        {sp.service}
                      </span>
                      <span className="text-xs text-[var(--foreground)] truncate">{sp.name}</span>
                      {sp.db_statement && <Database size={11} className="text-blue-400 shrink-0" />}
                    </div>

                    <div className="relative h-4 rounded bg-[var(--background)] border border-[var(--border)]/60 overflow-hidden">
                      <div
                        className={cn(
                          "absolute top-0.5 bottom-0.5 rounded-sm",
                          sp.status === "error" ? "bg-red-500" : serviceColor(sp.service),
                        )}
                        style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                      />
                    </div>

                    <div className="text-right text-[11px] font-mono text-[var(--muted-foreground)]">
                      {sp.duration_ms.toFixed(1)} ms
                    </div>
                  </button>
                );
              })}
            </div>

            {/* Selected Span Details Drawer */}
            {selectedSpan && (
              <div className="border-t border-[var(--border)] bg-[var(--background)] p-3 max-h-56 overflow-y-auto space-y-2 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="font-semibold text-[var(--foreground)]">
                    {selectedSpan.service} · {selectedSpan.name}
                  </span>
                  <span className="font-mono text-[11px] text-[var(--muted-foreground)]">
                    span:{selectedSpan.span_id} · kind:{selectedSpan.kind} · {selectedSpan.duration_ms.toFixed(2)} ms
                  </span>
                </div>
                {selectedSpan.status === "error" && selectedSpan.status_message && (
                  <p className="text-red-300 font-mono text-[11px]">
                    Error: {selectedSpan.status_message}
                  </p>
                )}
                {selectedSpan.db_statement && (
                  <pre className="rounded border border-[var(--border)] bg-[var(--card)] p-2 font-mono text-[11px] text-cyan-200 overflow-x-auto">
                    {selectedSpan.db_statement}
                  </pre>
                )}
                {selectedSpan.attributes && Object.keys(selectedSpan.attributes).length > 0 && (
                  <div className="flex flex-wrap gap-1.5">
                    {Object.entries(selectedSpan.attributes).map(([k, v]) => (
                      <span
                        key={k}
                        className="px-2 py-0.5 rounded border border-[var(--border)] bg-[var(--card)] font-mono text-[11px]"
                      >
                        <span className="text-[var(--muted-foreground)]">{k}=</span>
                        <span className="text-[var(--foreground)]">{v}</span>
                      </span>
                    ))}
                  </div>
                )}
                {selectedSpan.events && selectedSpan.events.length > 0 && (
                  <div className="space-y-1">
                    {selectedSpan.events.map((ev, idx) => (
                      <div key={idx} className="rounded border border-red-500/20 bg-red-950/20 p-2 font-mono text-[11px] text-red-200">
                        {ev.name} (+{ev.time_ms.toFixed(1)}ms) {ev.attributes ? JSON.stringify(ev.attributes) : ""}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        ) : (
          <div className="rounded-xl border border-[var(--border)] bg-[var(--card)] flex items-center justify-center p-8 text-xs text-[var(--muted-foreground)]">
            Select a trace on the left to inspect its span waterfall.
          </div>
        )}
      </div>
    </div>
  );
}

