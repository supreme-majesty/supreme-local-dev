import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  AlertTriangle,
  Database,
  Flame,
  Play,
  RefreshCw,
  RotateCcw,
  Search,
  Square,
  Zap,
} from "lucide-react";
import { v2, type ProjectView } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface Props {
  project: ProjectView;
}

export function SQLProfilerCard({ project }: Props) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [toggling, setToggling] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [explainSQL, setExplainSQL] = useState("");
  const [explaining, setExplaining] = useState(false);
  const [explainPlan, setExplainPlan] = useState<string | null>(null);

  const { data, isLoading, isFetching, isError, error, refetch } = useQuery({
    queryKey: ["v2", "sql-profiler", project.id],
    queryFn: () => v2.projectSQLProfile(project.id),
    refetchInterval: 15000,
  });

  const handleToggleCapture = async () => {
    if (!data) return;
    setToggling(true);
    try {
      const next = !data.general_log_on;
      const res = await v2.toggleProjectSQLCapture(project.id, next);
      success(
        next ? "Live SQL capture enabled" : "Live SQL capture paused",
        res.message || "MySQL general_log table capture updated.",
      );
      queryClient.invalidateQueries({ queryKey: ["v2", "sql-profiler", project.id] });
    } catch (e) {
      toastError("Toggle failed", (e as Error).message);
    } finally {
      setToggling(false);
    }
  };

  const handleReset = async () => {
    setResetting(true);
    try {
      await v2.resetProjectSQLProfile(project.id);
      success("Profiler counters reset", "Cleared previous digests and query log entries.");
      queryClient.invalidateQueries({ queryKey: ["v2", "sql-profiler", project.id] });
    } catch (e) {
      toastError("Reset failed", (e as Error).message);
    } finally {
      setResetting(false);
    }
  };

  const runExplain = async (sqlToExplain?: string) => {
    const q = (sqlToExplain ?? explainSQL).trim();
    if (!q) return;
    setExplainSQL(q);
    setExplaining(true);
    setExplainPlan(null);
    try {
      const res = await v2.explainProjectSQL(project.id, q);
      setExplainPlan(res.plan || "(empty plan)");
    } catch (e) {
      toastError("EXPLAIN failed", (e as Error).message);
    } finally {
      setExplaining(false);
    }
  };

  const digests = data?.digests ?? [];
  const nPlusOne = data?.n_plus_one ?? [];
  const indexHints = data?.index_hints ?? [];

  return (
    <div className="mt-6 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <div className="p-2 rounded-lg bg-amber-500/10 text-amber-400">
            <Flame size={18} />
          </div>
          <div>
            <h3 className="text-sm font-semibold text-[var(--foreground)]">
              SQL Query &amp; N+1 Profiler
            </h3>
            <p className="text-xs text-[var(--muted-foreground)]">
              Query fingerprints, slow-query percentiles, missing indexes, and N+1 burst alerts across{" "}
              {data?.engine ? `${data.engine} (${data.database || "default"})` : "project database & OTel DB spans"}.
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {data?.available && data.engine !== "postgres" && (
            <Button
              size="sm"
              variant={data.general_log_on ? "primary" : "outline"}
              loading={toggling}
              onClick={handleToggleCapture}
            >
              {data.general_log_on ? <Square size={12} /> : <Play size={12} />}
              {data.general_log_on ? "Stop Live Capture" : "Start Live Capture"}
            </Button>
          )}
          {data?.available && (
            <Button size="sm" variant="outline" loading={resetting} onClick={handleReset}>
              <RotateCcw size={12} /> Reset Stats
            </Button>
          )}
          <Button size="sm" variant="outline" loading={isFetching} onClick={() => refetch()}>
            <RefreshCw size={12} /> Refresh
          </Button>
        </div>
      </div>

      {/* Summary metrics */}
      {data && (
        <div className="grid grid-cols-2 sm:grid-cols-5 gap-2">
          <StatPill label="Fingerprints" value={String(data.summary.unique_fingerprints)} />
          <StatPill label="Executions" value={String(data.summary.total_executions)} />
          <StatPill
            label="Slow Queries"
            value={String(data.summary.slow_queries)}
            warn={data.summary.slow_queries > 0}
          />
          <StatPill
            label="N+1 Alerts"
            value={String(data.summary.n_plus_one_count)}
            danger={data.summary.n_plus_one_count > 0}
          />
          <StatPill
            label="Slowest Avg"
            value={`${data.summary.slowest_avg_ms.toFixed(1)} ms`}
            warn={data.summary.slowest_avg_ms >= 50}
          />
        </div>
      )}

      {data?.note && (
        <p className="text-xs text-[var(--muted-foreground)] rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-2">
          {data.note}
        </p>
      )}

      {/* N+1 Alerts */}
      {nPlusOne.length > 0 && (
        <div className="space-y-2">
          <p className="text-xs font-semibold text-red-400 flex items-center gap-1.5">
            <AlertTriangle size={14} /> N+1 Query Bursts Detected ({nPlusOne.length})
          </p>
          <div className="space-y-2">
            {nPlusOne.map((a, i) => (
              <div
                key={i}
                className="rounded-lg border border-red-500/30 bg-red-500/10 p-3 space-y-1.5 text-xs"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="font-semibold text-red-300">
                    {a.count}x in {a.window_label} ({a.total_ms.toFixed(1)} ms total)
                  </span>
                  <span className="px-1.5 py-0.5 rounded uppercase text-[10px] font-mono bg-red-500/20 text-red-200">
                    {a.severity}
                  </span>
                </div>
                <pre className="font-mono text-[11px] text-[var(--foreground)] bg-[var(--background)]/80 p-2 rounded overflow-x-auto">
                  {a.fingerprint}
                </pre>
                <p className="text-red-200/90">{a.suggestion}</p>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Missing Index Hints */}
      {indexHints.length > 0 && (
        <div className="space-y-2">
          <p className="text-xs font-semibold text-amber-400 flex items-center gap-1.5">
            <Zap size={14} /> Full Table Scan / Missing Index Hints ({indexHints.length})
          </p>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
            {indexHints.map((h, i) => (
              <div
                key={i}
                className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-2.5 text-xs space-y-1"
              >
                <p className="font-mono font-semibold text-amber-200 truncate" title={h.target}>
                  {h.target}
                </p>
                <p className="text-amber-300/90">{h.detail}</p>
                <p className="text-[var(--muted-foreground)]">{h.suggestion}</p>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Digest Table */}
      {isError ? (
        <div className="rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-300">
          Failed to inspect SQL profiler: {(error as Error)?.message || "unknown error"}
        </div>
      ) : isLoading ? (
        <p className="text-xs text-[var(--muted-foreground)]">Loading SQL profile…</p>
      ) : digests.length === 0 ? (
        <div className="rounded-lg border border-dashed border-[var(--border)] py-6 text-center text-xs text-[var(--muted-foreground)] space-y-1">
          <Database size={22} className="mx-auto opacity-50" />
          <p>No application SQL digests recorded yet.</p>
          <p>Run queries against the project DB or enable Live Capture above.</p>
        </div>
      ) : (
        <div className="rounded-lg border border-[var(--border)] overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-[var(--background)] text-[10px] uppercase tracking-wider text-[var(--muted-foreground)] border-b border-[var(--border)]">
              <tr>
                <th className="px-3 py-2">Query Fingerprint</th>
                <th className="px-2 py-2 text-right">Calls</th>
                <th className="px-2 py-2 text-right">Avg</th>
                <th className="px-2 py-2 text-right">Max</th>
                <th className="px-2 py-2 text-right">Rows</th>
                <th className="px-2 py-2 text-right">Source</th>
                <th className="px-2 py-2 text-right">EXPLAIN</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border)]/60">
              {digests.slice(0, 25).map((d, idx) => (
                <tr key={idx} className="hover:bg-[var(--card-hover)]">
                  <td className="px-3 py-2 font-mono text-[11px] max-w-md">
                    <div className="truncate text-[var(--foreground)]" title={d.example_query || d.fingerprint}>
                      {d.fingerprint}
                    </div>
                  </td>
                  <td className="px-2 py-2 text-right font-mono">{d.count}</td>
                  <td className={cn("px-2 py-2 text-right font-mono", d.is_slow ? "text-amber-300 font-semibold" : "")}>
                    {d.avg_ms.toFixed(1)}ms
                  </td>
                  <td className="px-2 py-2 text-right font-mono">{d.max_ms.toFixed(1)}ms</td>
                  <td className="px-2 py-2 text-right font-mono text-[var(--muted-foreground)]">
                    {d.rows_examined}
                  </td>
                  <td className="px-2 py-2 text-right font-mono text-[10px] text-[var(--muted-foreground)]">
                    {d.source}
                  </td>
                  <td className="px-2 py-2 text-right">
                    {d.example_query && /^select\b/i.test(d.example_query.trim()) ? (
                      <button
                        type="button"
                        onClick={() => runExplain(d.example_query)}
                        className="text-[11px] text-blue-400 hover:underline font-mono"
                      >
                        EXPLAIN
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => setExplainSQL(d.example_query || d.fingerprint)}
                        className="text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)] font-mono"
                      >
                        Edit
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {/* Interactive EXPLAIN Runner */}
      {data?.available && (
        <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 space-y-2">
          <div className="flex items-center justify-between text-xs">
            <span className="font-medium text-[var(--foreground)] flex items-center gap-1.5">
              <Activity size={13} className="text-blue-400" /> Safe EXPLAIN Plan Inspector (Read-Only)
            </span>
          </div>
          <div className="flex flex-wrap gap-2">
            <div className="relative flex-1 min-w-[220px]">
              <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
              <input
                value={explainSQL}
                onChange={(e) => setExplainSQL(e.target.value)}
                placeholder="SELECT * FROM orders WHERE user_id = 42"
                className="w-full h-8 pl-8 pr-3 rounded-lg border border-[var(--border)] bg-[var(--card)] font-mono text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
              />
            </div>
            <Button size="sm" loading={explaining} disabled={!explainSQL.trim()} onClick={() => runExplain()}>
              Run EXPLAIN
            </Button>
          </div>
          {explainPlan && (
            <pre className="rounded border border-[var(--border)] bg-[var(--card)] p-2.5 text-[11px] font-mono text-cyan-200 overflow-x-auto max-h-48">
              {explainPlan}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}

function StatPill({
  label,
  value,
  warn,
  danger,
}: {
  label: string;
  value: string;
  warn?: boolean;
  danger?: boolean;
}) {
  return (
    <div
      className={cn(
        "rounded-lg border px-3 py-2",
        danger
          ? "border-red-500/30 bg-red-500/10"
          : warn
            ? "border-amber-500/30 bg-amber-500/10"
            : "border-[var(--border)] bg-[var(--background)]/60",
      )}
    >
      <p className="text-[10px] uppercase tracking-wider text-[var(--muted-foreground)]">{label}</p>
      <p
        className={cn(
          "text-sm font-semibold font-mono",
          danger ? "text-red-300" : warn ? "text-amber-300" : "text-[var(--foreground)]",
        )}
      >
        {value}
      </p>
    </div>
  );
}

