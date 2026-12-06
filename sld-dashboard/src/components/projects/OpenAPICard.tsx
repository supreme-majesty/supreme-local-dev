import { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { BookOpen, FlaskConical, Gauge, Loader2, Radar, Search } from "lucide-react";
import { v2, type OpenAPIEndpoint, type ProjectView } from "@/api/v2";
import { cn } from "@/lib/utils";

const METHOD_BADGE: Record<string, string> = {
  GET: "bg-emerald-500/15 text-emerald-400",
  POST: "bg-blue-500/15 text-blue-400",
  PUT: "bg-amber-500/15 text-amber-400",
  PATCH: "bg-orange-500/15 text-orange-400",
  DELETE: "bg-red-500/15 text-red-400",
};

export function OpenAPICard({ project }: { project: ProjectView }) {
  const navigate = useNavigate();
  const [probeLive, setProbeLive] = useState(false);
  const [filter, setFilter] = useState("");
  const [selectedTag, setSelectedTag] = useState<string>("");

  const { data, isLoading, isFetching } = useQuery({
    queryKey: ["v2", "openapi", project.id, probeLive],
    queryFn: () => v2.projectOpenAPI(project.id, probeLive),
    staleTime: 30000,
  });

  const tags = useMemo(() => {
    const set = new Set<string>();
    for (const ep of data?.endpoints ?? []) {
      for (const t of ep.tags ?? []) set.add(t);
    }
    return Array.from(set).sort();
  }, [data?.endpoints]);

  const filtered = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return (data?.endpoints ?? []).filter((ep) => {
      if (selectedTag && !(ep.tags ?? []).includes(selectedTag)) return false;
      if (!q) return true;
      return (
        ep.path.toLowerCase().includes(q) ||
        ep.method.toLowerCase().includes(q) ||
        (ep.summary || "").toLowerCase().includes(q)
      );
    });
  }, [data?.endpoints, filter, selectedTag]);

  const openIn = (mode: "lab" | "bench", ep: OpenAPIEndpoint) => {
    const params = new URLSearchParams({
      mode,
      method: ep.method,
      uri: ep.path.replace(/\{[^}]+\}/g, "1"),
    });
    if (data?.host) params.set("host", data.host);
    if (data?.scheme) params.set("scheme", data.scheme);
    if (ep.sample_body && ep.sample_body.length <= 4096 && ep.method !== "GET" && ep.method !== "HEAD") {
      params.set("body", ep.sample_body);
    }
    navigate(`/xray?${params.toString()}`);
  };

  const isRunning = project.status === "running" || project.status === "partial";

  if (isLoading) return null;

  if (!data?.found) {
    return (
      <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] px-4 py-3 flex flex-wrap items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-2 text-[var(--muted-foreground)]">
          <BookOpen size={15} className="text-indigo-400" />
          <span>
            <strong className="text-[var(--foreground)]">OpenAPI / Swagger Explorer:</strong> No local{" "}
            <code className="font-mono">openapi.yaml</code> / <code className="font-mono">swagger.json</code> detected yet.
          </span>
        </div>
        {isRunning && !probeLive && (
          <button
            type="button"
            disabled={isFetching}
            onClick={() => setProbeLive(true)}
            className="inline-flex items-center gap-1.5 rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1 text-xs text-[var(--foreground)] hover:bg-[var(--card-hover)]"
          >
            {isFetching ? <Loader2 size={12} className="animate-spin" /> : <Radar size={12} />}
            Probe live /openapi.json
          </button>
        )}
      </section>
    );
  }

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <BookOpen size={16} className="text-indigo-400 shrink-0" />
          <h2 className="text-sm font-semibold text-[var(--foreground)] truncate">
            {data.title || "OpenAPI Explorer"}
            {data.version && <span className="ml-1.5 text-xs font-mono text-[var(--muted-foreground)]">v{data.version}</span>}
          </h2>
          <span className="rounded-full border border-indigo-500/30 bg-indigo-500/10 px-2 py-0.5 text-[10px] font-mono text-indigo-300">
            {data.endpoints.length} endpoints
          </span>
        </div>
        <span className="text-[11px] font-mono text-[var(--muted-foreground)] truncate max-w-xs" title={data.source}>
          {data.source}
        </span>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex-1 min-w-[180px]">
          <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
          <input
            type="text"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder="Filter endpoints by path, method, or summary…"
            className="w-full h-8 pl-8 pr-3 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs"
          />
        </div>
        {tags.length > 0 && (
          <select
            value={selectedTag}
            onChange={(e) => setSelectedTag(e.target.value)}
            className="h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs"
          >
            <option value="">All tags ({tags.length})</option>
            {tags.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
        )}
      </div>

      <div className="rounded-md border border-[var(--border)] divide-y divide-[var(--border)]/60 max-h-72 overflow-y-auto">
        {filtered.length === 0 ? (
          <div className="p-4 text-center text-xs text-[var(--muted-foreground)]">No matching endpoints.</div>
        ) : (
          filtered.map((ep) => (
            <div
              key={`${ep.method}-${ep.path}`}
              className="px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-xs hover:bg-[var(--card-hover)]"
            >
              <div className="flex items-center gap-2 min-w-0 flex-1">
                <span
                  className={cn(
                    "px-1.5 py-0.5 rounded font-mono text-[10px] font-bold shrink-0 w-14 text-center",
                    METHOD_BADGE[ep.method] || "bg-slate-500/15 text-slate-300",
                  )}
                >
                  {ep.method}
                </span>
                <span className={cn("font-mono text-[var(--foreground)] truncate", ep.deprecated && "line-through opacity-60")}>
                  {ep.path}
                </span>
                {ep.summary && (
                  <span className="text-[var(--muted-foreground)] truncate hidden sm:inline">· {ep.summary}</span>
                )}
              </div>
              <div className="flex items-center gap-1 shrink-0">
                <button
                  type="button"
                  onClick={() => openIn("lab", ep)}
                  className="inline-flex items-center gap-1 px-2 py-1 rounded border border-[var(--border)] bg-[var(--background)] text-[11px] hover:text-blue-400 hover:border-blue-500/40"
                  title="Open in X-Ray API Lab"
                >
                  <FlaskConical size={11} /> API Lab
                </button>
                <button
                  type="button"
                  onClick={() => openIn("bench", ep)}
                  className="inline-flex items-center gap-1 px-2 py-1 rounded border border-[var(--border)] bg-[var(--background)] text-[11px] hover:text-amber-400 hover:border-amber-500/40"
                  title="Load in X-Ray Benchmark Runner"
                >
                  <Gauge size={11} /> Bench
                </button>
              </div>
            </div>
          ))
        )}
      </div>
    </section>
  );
}

