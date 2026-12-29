import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertOctagon,
  ChevronDown,
  ChevronRight,
  Copy,
  RefreshCw,
  RotateCcw,
  Search,
  Trash2,
} from "lucide-react";
import { v2, type FailedJobItem, type ProjectView } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface Props {
  project: ProjectView;
}

function prettyPayload(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "(empty payload)";
  if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
    try {
      return JSON.stringify(JSON.parse(trimmed), null, 2);
    } catch {
      return raw;
    }
  }
  return raw;
}

export function FailedJobsPanel({ project }: Props) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [source, setSource] = useState<"all" | "sql" | "redis" | "rabbitmq">("all");
  const [search, setSearch] = useState("");
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);

  const { data, isLoading, isFetching, isError, error, refetch } = useQuery({
    queryKey: ["v2", "failed-jobs", project.id, source],
    queryFn: () => v2.projectFailedJobs(project.id, { source }),
    refetchInterval: 15000,
  });

  const sources = data?.sources ?? [];
  const allJobs = useMemo(() => data?.jobs ?? [], [data?.jobs]);

  const filteredJobs = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return allJobs;
    return allJobs.filter(
      (j) =>
        j.queue.toLowerCase().includes(q) ||
        j.job_name.toLowerCase().includes(q) ||
        j.payload.toLowerCase().includes(q) ||
        (j.exception ?? "").toLowerCase().includes(q) ||
        j.id.toLowerCase().includes(q) ||
        (j.uuid ?? "").toLowerCase().includes(q),
    );
  }, [allJobs, search]);

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ["v2", "failed-jobs", project.id] });
  };

  const handleRetry = async (job: FailedJobItem) => {
    const key = `retry:${job.source}:${job.source_ref}:${job.id}`;
    setBusyKey(key);
    try {
      const res = await v2.retryFailedJob(project.id, {
        source: job.source,
        source_ref: job.source_ref,
        id: job.id,
        uuid: job.uuid,
      });
      success("Job requeued", res.output || `Retried ${job.job_name}`);
      refresh();
    } catch (e) {
      toastError("Retry failed", (e as Error).message);
    } finally {
      setBusyKey(null);
    }
  };

  const handleRetryAllSQL = async () => {
    setBusyKey("retry-all-sql");
    try {
      const res = await v2.retryFailedJob(project.id, { source: "sql", all: true });
      success("Requeued all SQL failed jobs", res.output || "Pushed back onto queue.");
      refresh();
    } catch (e) {
      toastError("Retry all failed", (e as Error).message);
    } finally {
      setBusyKey(null);
    }
  };

  const handleForget = async (job: FailedJobItem) => {
    const key = `forget:${job.source}:${job.source_ref}:${job.id}`;
    setBusyKey(key);
    try {
      await v2.forgetFailedJob(project.id, {
        source: job.source,
        source_ref: job.source_ref,
        id: job.id,
        uuid: job.uuid,
      });
      success("Failed job removed", `${job.job_name} (#${job.id}) deleted.`);
      refresh();
    } catch (e) {
      toastError("Delete failed", (e as Error).message);
    } finally {
      setBusyKey(null);
    }
  };

  const handleFlushSource = async (kind: string, ref: string, label: string) => {
    if (!window.confirm(`Flush all failed jobs in ${label}? This cannot be undone.`)) return;
    const key = `flush:${kind}:${ref}`;
    setBusyKey(key);
    try {
      await v2.flushFailedJobs(project.id, { source: kind, source_ref: ref });
      success("Queue flushed", `Cleared failed jobs from ${label}.`);
      refresh();
    } catch (e) {
      toastError("Flush failed", (e as Error).message);
    } finally {
      setBusyKey(null);
    }
  };

  const copyText = async (label: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      success("Copied", `${label} copied to clipboard.`);
    } catch {
      toastError("Copy failed", "Clipboard unavailable.");
    }
  };

  const hasSQLJobs = allJobs.some((j) => j.source === "sql");

  return (
    <div className="mt-6 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <div className="p-2 rounded-lg bg-red-500/10 text-red-400">
            <AlertOctagon size={18} />
          </div>
          <div>
            <h3 className="text-sm font-semibold text-[var(--foreground)]">
              Failed Jobs &amp; Dead-Letter Queues
            </h3>
            <p className="text-xs text-[var(--muted-foreground)]">
              Inspect, retry, or purge failed jobs from SQL (<code className="font-mono">failed_jobs</code>), Redis (BullMQ/Sidekiq/Horizon), and RabbitMQ DLQs.
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {data?.has_artisan && hasSQLJobs && (
            <Button
              size="sm"
              variant="outline"
              loading={busyKey === "retry-all-sql"}
              onClick={handleRetryAllSQL}
            >
              <RotateCcw size={13} /> Retry All SQL
            </Button>
          )}
          <Button size="sm" variant="outline" loading={isFetching} onClick={() => refetch()}>
            <RefreshCw size={13} /> Refresh
          </Button>
        </div>
      </div>

      {/* Discovered sources summary & quick flush */}
      {sources.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {sources.map((src) => (
            <div
              key={`${src.kind}:${src.ref}`}
              className="inline-flex items-center gap-2 rounded-lg border border-[var(--border)] bg-[var(--background)]/70 px-2.5 py-1 text-xs"
            >
              <span className="font-medium text-[var(--foreground)]">{src.label}</span>
              <span
                className={cn(
                  "px-1.5 py-0.2 rounded-full font-mono text-[11px]",
                  src.count > 0 ? "bg-red-500/15 text-red-300" : "bg-emerald-500/15 text-emerald-300",
                )}
              >
                {src.count}
              </span>
              {src.error && (
                <span className="text-amber-400" title={src.error}>
                  error
                </span>
              )}
              {src.can_flush && src.count > 0 && (
                <button
                  type="button"
                  disabled={busyKey === `flush:${src.kind}:${src.ref}`}
                  onClick={() => handleFlushSource(src.kind, src.ref, src.label)}
                  className="text-red-400 hover:text-red-300 ml-1"
                  title={`Flush ${src.label}`}
                >
                  <Trash2 size={12} />
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      {/* Filter & search bar */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex rounded-lg border border-[var(--border)] bg-[var(--background)] p-0.5 text-xs">
          {(["all", "sql", "redis", "rabbitmq"] as const).map((k) => (
            <button
              key={k}
              type="button"
              onClick={() => setSource(k)}
              className={cn(
                "px-2.5 py-1 rounded-md capitalize transition-colors",
                source === k
                  ? "bg-[var(--primary)]/15 text-[var(--primary)] font-medium"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              {k === "all" ? "All" : k === "sql" ? "SQL" : k === "redis" ? "Redis" : "RabbitMQ"}
            </button>
          ))}
        </div>

        <div className="relative flex-1 min-w-[200px] max-w-sm">
          <Search size={14} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Filter queue, job class, payload, exception…"
            className="w-full h-8 pl-8 pr-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          />
        </div>
      </div>

      {/* Results list */}
      {isError ? (
        <div className="rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-300">
          Failed to inspect failed queues: {(error as Error)?.message || "unknown error"}
        </div>
      ) : isLoading ? (
        <p className="text-xs text-[var(--muted-foreground)] py-4">Scanning failed queues…</p>
      ) : filteredJobs.length === 0 ? (
        <div className="rounded-lg border border-dashed border-[var(--border)] py-6 text-center text-xs text-[var(--muted-foreground)]">
          {sources.length === 0
            ? "No failed-job tables, Redis failed queues, or RabbitMQ DLQs detected for this project."
            : "No failed jobs match the current filter."}
        </div>
      ) : (
        <div className="divide-y divide-[var(--border)] rounded-lg border border-[var(--border)] bg-[var(--background)]/50">
          {filteredJobs.map((job) => {
            const rowKey = `${job.source}:${job.source_ref}:${job.id}`;
            const expanded = expandedKey === rowKey;
            const firstErr = (job.exception ?? "").trim().split("\n")[0] || "";
            return (
              <div key={rowKey} className="p-3 space-y-2">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => setExpandedKey(expanded ? null : rowKey)}
                    className="flex items-start gap-2 text-left min-w-0 flex-1"
                  >
                    <span className="mt-0.5 text-[var(--muted-foreground)]">
                      {expanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="px-1.5 py-0.5 rounded text-[10px] uppercase font-mono border border-[var(--border)] bg-[var(--muted)]/40 text-[var(--muted-foreground)]">
                          {job.source}
                        </span>
                        <span className="text-xs font-semibold text-[var(--foreground)] truncate">
                          {job.job_name}
                        </span>
                        <span className="text-[11px] font-mono text-cyan-300">
                          queue:{job.queue || "default"}
                        </span>
                        <span className="text-[11px] font-mono text-[var(--muted-foreground)]">
                          #{job.id}
                        </span>
                        {job.failed_at && (
                          <span className="text-[11px] text-[var(--muted-foreground)]">
                            · {job.failed_at}
                          </span>
                        )}
                      </div>
                      {firstErr && (
                        <p className="mt-1 text-xs font-mono text-red-300/90 truncate">{firstErr}</p>
                      )}
                    </div>
                  </button>

                  <div className="flex items-center gap-1.5 shrink-0">
                    {job.can_retry && (
                      <Button
                        size="sm"
                        variant="outline"
                        loading={busyKey === `retry:${rowKey}`}
                        onClick={() => handleRetry(job)}
                      >
                        <RotateCcw size={12} /> Retry
                      </Button>
                    )}
                    {job.can_forget && (
                      <Button
                        size="sm"
                        variant="ghost"
                        loading={busyKey === `forget:${rowKey}`}
                        onClick={() => handleForget(job)}
                        title="Forget / delete failed job"
                      >
                        <Trash2 size={13} className="text-red-400" />
                      </Button>
                    )}
                  </div>
                </div>

                {expanded && (
                  <div className="pl-6 space-y-3 pt-1">
                    {job.uuid && (
                      <div className="text-[11px] font-mono text-[var(--muted-foreground)]">
                        UUID: {job.uuid} · Source: {job.source_ref}
                      </div>
                    )}
                    <div className="space-y-1">
                      <div className="flex items-center justify-between">
                        <span className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
                          Payload
                        </span>
                        <button
                          type="button"
                          onClick={() => copyText("Payload", job.payload)}
                          className="inline-flex items-center gap-1 text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                        >
                          <Copy size={11} /> Copy
                        </button>
                      </div>
                      <pre className="rounded-md border border-[var(--border)] bg-[var(--card)] p-2.5 text-[11px] font-mono text-[var(--foreground)] overflow-x-auto max-h-56">
                        {prettyPayload(job.payload)}
                      </pre>
                    </div>
                    {job.exception && (
                      <div className="space-y-1">
                        <div className="flex items-center justify-between">
                          <span className="text-[11px] font-semibold uppercase tracking-wide text-red-400">
                            Exception / Stack Trace
                          </span>
                          <button
                            type="button"
                            onClick={() => copyText("Exception", job.exception ?? "")}
                            className="inline-flex items-center gap-1 text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                          >
                            <Copy size={11} /> Copy
                          </button>
                        </div>
                        <pre className="rounded-md border border-red-500/20 bg-red-950/20 p-2.5 text-[11px] font-mono text-red-200 overflow-x-auto max-h-64 whitespace-pre-wrap break-words">
                          {job.exception}
                        </pre>
                      </div>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

