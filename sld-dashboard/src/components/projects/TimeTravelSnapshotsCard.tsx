import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Camera, Database, FileCode, HardDrive, History, RotateCcw, Server, Trash2 } from "lucide-react";
import { v2, type ProjectView, type TimeTravelSnapshot } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";

function formatBytes(n: number) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

export function TimeTravelSnapshotsCard({
  project,
  onRestored,
}: {
  project: ProjectView;
  onRestored?: () => void;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [label, setLabel] = useState("");
  const [creating, setCreating] = useState(false);
  const [busySnap, setBusySnap] = useState<string | null>(null);

  const { data, isLoading, isError, error } = useQuery({
    queryKey: ["v2", "snapshots", project.id],
    queryFn: () => v2.projectSnapshots(project.id),
  });

  const snapshots = data?.snapshots ?? [];

  const handleCapture = async () => {
    setCreating(true);
    try {
      const snap = await v2.createProjectSnapshot(project.id, {
        label: label.trim() || undefined,
      });
      setLabel("");
      queryClient.invalidateQueries({ queryKey: ["v2", "snapshots", project.id] });
      success("Time-Travel Snapshot captured", `${snap.label} (${formatBytes(snap.size_bytes)})`);
    } catch (e) {
      toastError("Snapshot failed", (e as Error).message);
    } finally {
      setCreating(false);
    }
  };

  const handleRestore = async (snap: TimeTravelSnapshot) => {
    if (!window.confirm(`Restore "${snap.label}"? Current DB, Redis keys, MinIO objects, and .env will be rolled back.`)) {
      return;
    }
    setBusySnap(`restore:${snap.id}`);
    try {
      const res = await v2.restoreProjectSnapshot(project.id, snap.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "db", project.id] });
      queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id] });
      onRestored?.();
      const summary = res.restored.join(" · ") || "Snapshot restored.";
      const warnSuffix = res.warnings && res.warnings.length > 0 ? ` (${res.warnings.join("; ")})` : "";
      success("Time-Travel Restore complete", summary + warnSuffix);
    } catch (e) {
      toastError("Restore failed", (e as Error).message);
    } finally {
      setBusySnap(null);
    }
  };

  const handleDelete = async (snap: TimeTravelSnapshot) => {
    setBusySnap(`del:${snap.id}`);
    try {
      await v2.deleteProjectSnapshot(project.id, snap.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "snapshots", project.id] });
      success("Snapshot deleted", snap.label);
    } catch (e) {
      toastError("Delete failed", (e as Error).message);
    } finally {
      setBusySnap(null);
    }
  };

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <History size={16} className="text-purple-400" />
          <h2 className="text-sm font-semibold text-[var(--foreground)]">Full-Stack Time-Travel Snapshots</h2>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <input
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            placeholder="Before billing migration…"
            className="h-8 w-48 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
          />
          <Button size="sm" loading={creating} onClick={handleCapture}>
            <Camera size={13} /> Capture Snapshot
          </Button>
        </div>
      </div>

      <p className="text-xs text-[var(--muted-foreground)]">
        Atomically captures <code className="font-mono">.env</code>, <code className="font-mono">.sld/config.yaml</code>, SQL database dump, Redis keys, and MinIO bucket objects into one restorable point in time.
      </p>

      {isError ? (
        <p className="text-xs text-red-400">
          Failed to load snapshots: {(error as Error)?.message || "unknown error"}
        </p>
      ) : isLoading ? (
        <p className="text-xs text-[var(--muted-foreground)]">Loading snapshots…</p>
      ) : snapshots.length === 0 ? (
        <p className="text-xs text-[var(--muted-foreground)] italic">
          No snapshots captured yet.
        </p>
      ) : (
        <div className="divide-y divide-[var(--border)] rounded-lg border border-[var(--border)] bg-[var(--background)]/50">
          {snapshots.map((snap) => (
            <div key={snap.id} className="flex flex-wrap items-center justify-between gap-3 p-3 text-xs">
              <div className="min-w-0 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-[var(--foreground)]">{snap.label}</span>
                  <span className="font-mono text-[10px] text-[var(--muted-foreground)]">
                    {new Date(snap.created_at).toLocaleString()} · {formatBytes(snap.size_bytes)}
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-1.5 text-[10px]">
                  {snap.has_env && (
                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-[var(--border)] bg-[var(--card)]">
                      <FileCode size={10} /> .env
                    </span>
                  )}
                  {snap.has_config && (
                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-[var(--border)] bg-[var(--card)]">
                      <FileCode size={10} /> config.yaml
                    </span>
                  )}
                  {snap.has_db && (
                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-cyan-500/30 bg-cyan-500/10 text-cyan-300">
                      <Database size={10} /> {snap.db_engine}:{snap.db_name}
                    </span>
                  )}
                  {snap.has_redis && (
                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-red-500/30 bg-red-500/10 text-red-300">
                      <Server size={10} /> Redis ({snap.redis_keys ?? 0} keys)
                    </span>
                  )}
                  {snap.has_storage && (
                    <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded border border-purple-500/30 bg-purple-500/10 text-purple-300">
                      <HardDrive size={10} /> S3:{snap.storage_bucket} ({snap.storage_objects ?? 0})
                    </span>
                  )}
                </div>
              </div>

              <div className="flex items-center gap-1.5 shrink-0">
                <Button
                  size="sm"
                  variant="outline"
                  loading={busySnap === `restore:${snap.id}`}
                  disabled={busySnap !== null}
                  onClick={() => handleRestore(snap)}
                >
                  <RotateCcw size={12} /> Restore
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  loading={busySnap === `del:${snap.id}`}
                  disabled={busySnap !== null}
                  onClick={() => handleDelete(snap)}
                  title="Delete snapshot"
                >
                  <Trash2 size={13} className="text-red-400" />
                </Button>
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

