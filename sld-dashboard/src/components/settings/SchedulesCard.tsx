import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Clock,
  Plus,
  Play,
  Trash2,
  Loader2,
  CheckCircle2,
  AlertCircle,
  HardDrive,
  Database,
  Terminal,
  X,
} from "lucide-react";
import { v2, type ScheduleItem } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const CRON_PRESETS = [
  { label: "Every 15 minutes", cron: "*/15 * * * *" },
  { label: "Every hour", cron: "0 * * * *" },
  { label: "Daily at 2:00 AM", cron: "0 2 * * *" },
  { label: "Weekly (Sunday 3:00 AM)", cron: "0 3 * * 0" },
];

function formatRelative(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

function kindMeta(kind: ScheduleItem["kind"]) {
  switch (kind) {
    case "docker_prune":
      return { label: "Safe Docker Cleanup", icon: HardDrive, color: "text-blue-400 bg-blue-500/10" };
    case "db_checkpoint":
      return { label: "DB Checkpoint", icon: Database, color: "text-emerald-400 bg-emerald-500/10" };
    case "project_task":
      return { label: "Project Task", icon: Terminal, color: "text-purple-400 bg-purple-500/10" };
  }
}

export function SchedulesCard() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const { data: schedules = [], isLoading } = useQuery({
    queryKey: ["v2", "schedules"],
    queryFn: v2.schedules,
    refetchInterval: (q) => (q.state.data?.some((s) => s.last_status === "running") ? 2000 : 30000),
  });
  const { data: projects = [] } = useQuery({
    queryKey: ["v2", "projects"],
    queryFn: () => v2.projects(),
  });

  const configuredProjects = projects.filter((p) => p.configured && p.id);

  const [showForm, setShowForm] = useState(false);
  const [name, setName] = useState("");
  const [cron, setCron] = useState("0 3 * * 0");
  const [kind, setKind] = useState<ScheduleItem["kind"]>("docker_prune");
  const [projectId, setProjectId] = useState("");
  const [command, setCommand] = useState("php artisan schedule:run");
  const [label, setLabel] = useState("");
  const [pruneDangling, setPruneDangling] = useState(true);
  const [pruneCache, setPruneCache] = useState(true);
  const [pruneStopped, setPruneStopped] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [runningId, setRunningId] = useState<string | null>(null);

  const projectNameById = (id?: string) => configuredProjects.find((p) => p.id === id)?.name || id || "";

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    try {
      const targetProject = projectId || configuredProjects[0]?.id || "";
      await v2.createSchedule({
        name: name.trim() || kindMeta(kind).label,
        enabled: true,
        cron: cron.trim(),
        kind,
        project_id: kind === "docker_prune" ? undefined : targetProject,
        command: kind === "project_task" ? command.trim() : undefined,
        label: kind === "db_checkpoint" ? label.trim() || undefined : undefined,
        prune_options:
          kind === "docker_prune"
            ? { dangling_images: pruneDangling, build_cache: pruneCache, stopped_containers: pruneStopped }
            : undefined,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "schedules"] });
      success("Schedule created", name.trim() || kindMeta(kind).label);
      setShowForm(false);
      setName("");
      setLabel("");
    } catch (err) {
      toastError("Could not create schedule", (err as Error).message);
    } finally {
      setSubmitting(false);
    }
  };

  const handleToggle = async (sc: ScheduleItem) => {
    try {
      await v2.updateSchedule(sc.id, { enabled: !sc.enabled });
      queryClient.invalidateQueries({ queryKey: ["v2", "schedules"] });
    } catch (err) {
      toastError("Could not update schedule", (err as Error).message);
    }
  };

  const handleRunNow = async (sc: ScheduleItem) => {
    setRunningId(sc.id);
    try {
      await v2.runScheduleNow(sc.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "schedules"] });
      success("Scheduled job started", sc.name);
    } catch (err) {
      toastError("Could not start job", (err as Error).message);
    } finally {
      setRunningId(null);
    }
  };

  const handleDelete = async (sc: ScheduleItem) => {
    try {
      await v2.deleteSchedule(sc.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "schedules"] });
    } catch (err) {
      toastError("Could not delete schedule", (err as Error).message);
    }
  };

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)]">
      <div className="flex items-center justify-between gap-2 px-4 py-3 border-b border-[var(--border)]">
        <div className="flex items-center gap-2">
          <Clock size={16} className="text-emerald-400" />
          <div>
            <h2 className="text-sm font-semibold text-[var(--foreground)]">Scheduled Jobs &amp; Auto-Maintenance</h2>
            <p className="text-xs text-[var(--muted-foreground)]">
              Run recurring database checkpoints, project tasks, or safe Docker cleanups on a cron schedule
            </p>
          </div>
        </div>
        <button
          type="button"
          onClick={() => setShowForm((v) => !v)}
          className="flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-[var(--primary)] text-primary-foreground hover:opacity-90 transition-opacity"
        >
          {showForm ? <X size={13} /> : <Plus size={13} />}
          {showForm ? "Close" : "Add Schedule"}
        </button>
      </div>

      {showForm && (
        <form onSubmit={handleCreate} className="p-4 border-b border-[var(--border)] bg-[var(--muted)]/20 space-y-3">
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block text-xs font-medium text-[var(--muted-foreground)] mb-1">Name</label>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Weekly Safe Cleanup"
                required
                className="w-full h-9 px-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)]"
              />
            </div>

            <div>
              <label className="block text-xs font-medium text-[var(--muted-foreground)] mb-1">Job Type</label>
              <select
                value={kind}
                onChange={(e) => setKind(e.target.value as ScheduleItem["kind"])}
                className="w-full h-9 px-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)]"
              >
                <option value="docker_prune">Safe Docker Cleanup</option>
                <option value="db_checkpoint">Database Checkpoint</option>
                <option value="project_task">Project Task / Command</option>
              </select>
            </div>

            <div>
              <label className="block text-xs font-medium text-[var(--muted-foreground)] mb-1">
                Cron Schedule (5 fields, server time)
              </label>
              <div className="flex gap-1.5">
                <input
                  type="text"
                  value={cron}
                  onChange={(e) => setCron(e.target.value)}
                  placeholder="0 3 * * 0"
                  required
                  className="flex-1 h-9 px-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] font-mono text-xs text-[var(--foreground)]"
                />
                <select
                  aria-label="Cron preset"
                  value=""
                  onChange={(e) => {
                    if (e.target.value) setCron(e.target.value);
                  }}
                  className="h-9 px-2 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--muted-foreground)]"
                >
                  <option value="">Presets…</option>
                  {CRON_PRESETS.map((p) => (
                    <option key={p.cron} value={p.cron}>
                      {p.label}
                    </option>
                  ))}
                </select>
              </div>
            </div>
          </div>

          {kind === "docker_prune" && (
            <div className="flex flex-wrap items-center gap-4 text-xs text-[var(--foreground)] pt-1">
              <label className="flex items-center gap-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  checked={pruneDangling}
                  onChange={(e) => setPruneDangling(e.target.checked)}
                  className="accent-[var(--primary)]"
                />
                Dangling images
              </label>
              <label className="flex items-center gap-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  checked={pruneCache}
                  onChange={(e) => setPruneCache(e.target.checked)}
                  className="accent-[var(--primary)]"
                />
                Build cache
              </label>
              <label className="flex items-center gap-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  checked={pruneStopped}
                  onChange={(e) => setPruneStopped(e.target.checked)}
                  className="accent-[var(--primary)]"
                />
                Stopped SLD containers
              </label>
              <span className="text-[var(--muted-foreground)]">(Named volumes are never pruned.)</span>
            </div>
          )}

          {kind !== "docker_prune" && (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-medium text-[var(--muted-foreground)] mb-1">Project</label>
                <select
                  value={projectId || configuredProjects[0]?.id || ""}
                  onChange={(e) => setProjectId(e.target.value)}
                  className="w-full h-9 px-2.5 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)]"
                >
                  {configuredProjects.length === 0 && <option value="">No configured projects</option>}
                  {configuredProjects.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </div>

              {kind === "project_task" ? (
                <div>
                  <label className="block text-xs font-medium text-[var(--muted-foreground)] mb-1">
                    Task Name or Command
                  </label>
                  <input
                    type="text"
                    value={command}
                    onChange={(e) => setCommand(e.target.value)}
                    placeholder="php artisan schedule:run"
                    required
                    className="w-full h-9 px-3 rounded-lg border border-[var(--border)] bg-[var(--background)] font-mono text-xs text-[var(--foreground)]"
                  />
                </div>
              ) : (
                <div>
                  <label className="block text-xs font-medium text-[var(--muted-foreground)] mb-1">
                    Checkpoint Label (optional)
                  </label>
                  <input
                    type="text"
                    value={label}
                    onChange={(e) => setLabel(e.target.value)}
                    placeholder="nightly backup"
                    className="w-full h-9 px-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-sm text-[var(--foreground)]"
                  />
                </div>
              )}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={() => setShowForm(false)}
              className="px-3 py-1.5 rounded-lg text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={
                submitting ||
                (kind !== "docker_prune" && configuredProjects.length === 0) ||
                (kind === "docker_prune" && !pruneDangling && !pruneCache && !pruneStopped)
              }
              className="flex items-center gap-1.5 px-4 py-1.5 rounded-lg text-xs font-semibold bg-[var(--primary)] text-primary-foreground disabled:opacity-50"
            >
              {submitting && <Loader2 size={13} className="animate-spin" />}
              Create Schedule
            </button>
          </div>
        </form>
      )}

      <div className="divide-y divide-[var(--border)]">
        {isLoading ? (
          <div className="px-4 py-6 text-xs text-[var(--muted-foreground)]">Loading schedules…</div>
        ) : schedules.length === 0 ? (
          <div className="px-4 py-6 text-xs text-[var(--muted-foreground)]">
            No scheduled jobs yet. Add one to automate nightly database checkpoints, Laravel{" "}
            <code className="font-mono">schedule:run</code>, or weekly Docker build-cache cleanup.
          </div>
        ) : (
          schedules.map((sc) => {
            const meta = kindMeta(sc.kind);
            const Icon = meta.icon;
            const isRunning = sc.last_status === "running" || runningId === sc.id;
            return (
              <div key={sc.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={cn("inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium", meta.color)}>
                      <Icon size={11} /> {meta.label}
                    </span>
                    <span className={cn("text-sm font-medium", sc.enabled ? "text-[var(--foreground)]" : "text-[var(--muted-foreground)] line-through")}>
                      {sc.name}
                    </span>
                    <code className="px-1.5 py-0.5 rounded bg-[var(--muted)] text-[11px] font-mono text-[var(--muted-foreground)]">
                      {sc.cron}
                    </code>
                  </div>
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-[var(--muted-foreground)]">
                    {sc.project_id && <span>Project: {projectNameById(sc.project_id)}</span>}
                    {sc.command && <code className="font-mono text-[11px]">{sc.command}</code>}
                    <span>Next: {sc.enabled ? formatRelative(sc.next_run_at) : "Paused"}</span>
                    {sc.last_run_at && (
                      <span className="inline-flex items-center gap-1">
                        {sc.last_status === "succeeded" ? (
                          <CheckCircle2 size={12} className="text-emerald-400" />
                        ) : sc.last_status === "failed" ? (
                          <AlertCircle size={12} className="text-red-400" />
                        ) : (
                          <Loader2 size={12} className="animate-spin text-blue-400" />
                        )}
                        Last: {formatRelative(sc.last_run_at)}
                        {sc.last_summary && ` — ${sc.last_summary}`}
                      </span>
                    )}
                  </div>
                  {sc.last_error && (
                    <p className="text-xs text-red-400 truncate max-w-2xl" title={sc.last_error}>
                      Error: {sc.last_error}
                    </p>
                  )}
                </div>

                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => handleRunNow(sc)}
                    disabled={isRunning}
                    className="flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-medium hover:bg-[var(--muted)] disabled:opacity-50"
                    title="Run now"
                  >
                    {isRunning ? <Loader2 size={12} className="animate-spin" /> : <Play size={12} />}
                    Run
                  </button>
                  <label className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)] cursor-pointer px-1">
                    <input
                      type="checkbox"
                      checked={sc.enabled}
                      onChange={() => handleToggle(sc)}
                      className="h-4 w-4 accent-[var(--primary)]"
                    />
                  </label>
                  <button
                    type="button"
                    onClick={() => handleDelete(sc)}
                    className="p-1.5 rounded-lg text-[var(--muted-foreground)] hover:text-red-400 hover:bg-red-500/10"
                    title="Delete schedule"
                  >
                    <Trash2 size={14} />
                  </button>
                </div>
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}

