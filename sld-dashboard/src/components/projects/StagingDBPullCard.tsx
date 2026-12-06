import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Database, Eye, EyeOff, Play, Search, ShieldAlert, ShieldCheck } from "lucide-react";
import {
  v2,
  type DBPullPreviewResponse,
  type JobView,
  type ProjectView,
} from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { JobConsole } from "@/components/projects/JobConsole";
import { useToast } from "@/hooks/useToast";

export function StagingDBPullCard({ project }: { project: ProjectView }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [dsn, setDsn] = useState("");
  const [showDsn, setShowDsn] = useState(false);
  const [maxRows, setMaxRows] = useState(5000);
  const [takeCheckpoint, setTakeCheckpoint] = useState(true);
  const [truncateFirst, setTruncateFirst] = useState(true);

  const [inspecting, setInspecting] = useState(false);
  const [pulling, setPulling] = useState(false);
  const [preview, setPreview] = useState<DBPullPreviewResponse | null>(null);
  const [excludedTables, setExcludedTables] = useState<Record<string, boolean>>({});
  const [ruleOverrides, setRuleOverrides] = useState<Record<string, Record<string, string>>>({});
  const [job, setJob] = useState<{ id: string; title: string } | null>(null);

  const handleInspect = async () => {
    if (!dsn.trim()) {
      toastError("Staging DSN required", "Enter a read-only mysql:// or postgres:// connection string.");
      return;
    }
    setInspecting(true);
    try {
      const res = await v2.previewStagingDBPull(project.id, dsn.trim());
      setPreview(res);
      setExcludedTables({});
      setRuleOverrides({});
      success(
        "Staging schema inspected",
        `${res.total_tables} table(s) · ${res.total_pii_columns} PII column(s) auto-detected.`,
      );
    } catch (e) {
      toastError("Inspection failed", (e as Error).message);
    } finally {
      setInspecting(false);
    }
  };

  const handlePull = async () => {
    if (!preview || !dsn.trim()) return;
    if (
      !window.confirm(
        `Pull up to ${maxRows.toLocaleString()} anonymized rows/table from ${preview.source_db} into local ${preview.local_target?.database || "database"}?`,
      )
    ) {
      return;
    }
    setPulling(true);
    try {
      const excluded = Object.entries(excludedTables)
        .filter(([, v]) => v)
        .map(([k]) => k);
      const started = await v2.executeStagingDBPull(project.id, {
        dsn: dsn.trim(),
        max_rows_per_table: maxRows,
        take_checkpoint: takeCheckpoint,
        truncate_first: truncateFirst,
        exclude_tables: excluded,
        rules: ruleOverrides,
      });
      setJob({ id: started.id, title: `Anonymized Staging Pull (${preview.source_db})` });
    } catch (e) {
      toastError("Could not start DB pull", (e as Error).message);
    } finally {
      setPulling(false);
    }
  };

  const setColumnStrategy = (table: string, col: string, strategy: string) => {
    setRuleOverrides((prev) => ({
      ...prev,
      [table]: { ...(prev[table] || {}), [col]: strategy },
    }));
  };

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3 mt-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Database size={16} className="text-cyan-400" />
          <h2 className="text-sm font-semibold text-[var(--foreground)]">
            Staging-to-Local Anonymized DB Pull
          </h2>
          <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-300">
            <ShieldCheck size={11} /> Zero PII on Disk
          </span>
        </div>
      </div>

      <p className="text-xs text-[var(--muted-foreground)]">
        Connect read-only to a remote staging MySQL/MariaDB or PostgreSQL database, auto-detect PII columns (emails,
        names, phones, passwords, tokens, cards), and stream <code className="font-mono">gofakeit</code>-anonymized rows
        directly into your local project database after taking an automatic safety checkpoint.
      </p>

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex-1 min-w-[260px]">
          <input
            type={showDsn ? "text" : "password"}
            value={dsn}
            onChange={(e) => setDsn(e.target.value)}
            placeholder="mysql://readonly:pass@staging.example.com:3306/app_staging or postgres://…"
            autoComplete="off"
            className="w-full h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] pl-3 pr-8 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          />
          <button
            type="button"
            onClick={() => setShowDsn((v) => !v)}
            className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            title={showDsn ? "Hide DSN" : "Show DSN"}
          >
            {showDsn ? <EyeOff size={13} /> : <Eye size={13} />}
          </button>
        </div>

        <label className="inline-flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
          <span>Max rows/table</span>
          <select
            value={maxRows}
            onChange={(e) => setMaxRows(Number(e.target.value))}
            className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono text-[var(--foreground)]"
          >
            <option value={1000}>1,000</option>
            <option value={5000}>5,000</option>
            <option value={25000}>25,000</option>
            <option value={100000}>100,000</option>
          </select>
        </label>

        <Button size="sm" variant="outline" loading={inspecting} onClick={handleInspect}>
          <Search size={13} /> Inspect Schema &amp; PII
        </Button>
      </div>

      <div className="flex flex-wrap items-center gap-4 text-xs text-[var(--muted-foreground)]">
        <label className="inline-flex items-center gap-1.5 cursor-pointer select-none">
          <input
            type="checkbox"
            checked={takeCheckpoint}
            onChange={(e) => setTakeCheckpoint(e.target.checked)}
            className="rounded border-[var(--border)]"
          />
          Auto-backup local DB checkpoint first
        </label>
        <label className="inline-flex items-center gap-1.5 cursor-pointer select-none">
          <input
            type="checkbox"
            checked={truncateFirst}
            onChange={(e) => setTruncateFirst(e.target.checked)}
            className="rounded border-[var(--border)]"
          />
          Replace existing local tables
        </label>
      </div>

      {job && (
        <JobConsole
          key={job.id}
          jobId={job.id}
          title={job.title}
          onClose={() => setJob(null)}
          onFinished={(done: JobView) => {
            queryClient.invalidateQueries({ queryKey: ["v2", "db", project.id] });
            if (done.status === "succeeded") {
              success("Anonymized staging pull complete", "Local database updated with scrubbed data.");
            } else {
              toastError("Staging pull failed", done.error);
            }
          }}
        />
      )}

      {preview && (
        <div className="rounded-lg border border-[var(--border)] bg-[var(--background)]/50 p-3 space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="space-y-0.5">
              <div className="font-semibold text-[var(--foreground)]">
                {preview.engine.toUpperCase()} {preview.source_host}/{preview.source_db} →{" "}
                {preview.local_target ? (
                  <span className="text-cyan-300 font-mono">
                    {preview.local_target.container}:{preview.local_target.database}
                  </span>
                ) : (
                  <span className="text-amber-400">No running compatible local DB container</span>
                )}
              </div>
              <div className="text-[11px] text-[var(--muted-foreground)]">
                {preview.total_tables} table(s) · {preview.total_pii_columns} auto-detected PII column(s)
              </div>
            </div>

            <Button
              size="sm"
              loading={pulling}
              disabled={!preview.local_target}
              onClick={handlePull}
            >
              <Play size={13} /> Pull &amp; Anonymize Now
            </Button>
          </div>

          <div className="max-h-72 overflow-y-auto divide-y divide-[var(--border)] rounded border border-[var(--border)]">
            {preview.tables.map((t) => {
              const isExcluded = Boolean(excludedTables[t.name]);
              return (
                <div key={t.name} className="p-2.5 space-y-1.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <label className="inline-flex items-center gap-2 font-mono font-medium text-[var(--foreground)] cursor-pointer">
                      <input
                        type="checkbox"
                        checked={!isExcluded}
                        onChange={(e) =>
                          setExcludedTables((prev) => ({ ...prev, [t.name]: !e.target.checked }))
                        }
                        className="rounded border-[var(--border)]"
                      />
                      {t.name}
                      <span className="text-[10px] text-[var(--muted-foreground)]">
                        (~{t.approx_rows.toLocaleString()} rows)
                      </span>
                    </label>
                    {t.pii_count > 0 && (
                      <span className="inline-flex items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 text-[10px] text-amber-300">
                        <ShieldAlert size={10} /> {t.pii_count} PII col(s)
                      </span>
                    )}
                  </div>

                  {!isExcluded && (
                    <div className="flex flex-wrap gap-1.5 pl-5">
                      {t.columns.map((c) => {
                        const activeStrat = ruleOverrides[t.name]?.[c.name] ?? c.strategy;
                        const isPii = activeStrat !== "keep";
                        return (
                          <div
                            key={c.name}
                            className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                              isPii
                                ? "border-amber-500/40 bg-amber-500/10 text-amber-200"
                                : "border-[var(--border)] bg-[var(--card)] text-[var(--muted-foreground)]"
                            }`}
                          >
                            <span>{c.name}</span>
                            <select
                              value={activeStrat}
                              onChange={(e) => setColumnStrategy(t.name, c.name, e.target.value)}
                              className="bg-transparent text-[10px] font-mono focus:outline-none cursor-pointer"
                            >
                              {preview.strategies.map((st) => (
                                <option key={st} value={st} className="bg-[var(--card)] text-[var(--foreground)]">
                                  {st}
                                </option>
                              ))}
                            </select>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </section>
  );
}

