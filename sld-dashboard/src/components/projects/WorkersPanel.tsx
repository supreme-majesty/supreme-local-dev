import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Cog,
  FileText,
  Loader2,
  Play,
  Plus,
  RotateCw,
  Sparkles,
  Square,
  Trash2,
} from "lucide-react";
import { v2, type ContainerAction, type ProjectView, type WorkerSuggestion, type WorkerView } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { Switch } from "@/components/ui/Switch";
import { JobConsole } from "@/components/projects/JobConsole";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface Props {
  project: ProjectView;
  onChanged?: () => void;
  onOpenLogs?: () => void;
}

export function WorkersPanel({ project, onChanged, onOpenLogs }: Props) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const [name, setName] = useState("");
  const [app, setApp] = useState("");
  const [command, setCommand] = useState("");
  const [description, setDescription] = useState("");
  const [autostart, setAutostart] = useState(true);
  const [saving, setSaving] = useState(false);
  const [busyWorker, setBusyWorker] = useState<string | null>(null);
  const [job, setJob] = useState<{ id: string; title: string } | null>(null);

  const { data, isLoading } = useQuery({
    queryKey: ["v2", "workers", project.id],
    queryFn: () => v2.projectWorkers(project.id),
    enabled: project.configured,
    refetchInterval: 8000,
  });

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ["v2", "workers", project.id] });
    queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id] });
    queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
    onChanged?.();
  };

  const workers = data?.workers ?? [];
  const suggested = data?.suggested ?? [];
  const eligibleApps = data?.apps ?? [];

  const upsert = async (payload: {
    name: string;
    app?: string;
    command: string;
    description?: string;
    autostart?: boolean;
  }) => {
    setSaving(true);
    setBusyWorker(payload.name);
    try {
      const res = await v2.saveWorker(project.id, payload);
      refresh();
      if (res.job) {
        setJob({ id: res.job.id, title: `${project.name}: worker ${payload.name}` });
      } else {
        success("Worker saved", `${payload.name} updated in .sld/config.yaml`);
      }
      return true;
    } catch (e) {
      toastError(`Could not save worker ${payload.name}`, (e as Error).message);
      return false;
    } finally {
      setSaving(false);
      setBusyWorker(null);
    }
  };

  const handleAddForm = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanName = name.trim().toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-+|-+$/g, "");
    const cleanCmd = command.trim();
    if (!cleanName || !cleanCmd) return;
    const ok = await upsert({
      name: cleanName,
      app: app || eligibleApps[0] || undefined,
      command: cleanCmd,
      description: description.trim() || undefined,
      autostart,
    });
    if (ok) {
      setName("");
      setCommand("");
      setDescription("");
      setAutostart(true);
    }
  };

  const addSuggestion = (s: WorkerSuggestion) => {
    void upsert({
      name: s.name,
      app: s.app,
      command: s.command,
      description: s.description,
      autostart: true,
    });
  };

  const toggleAutostart = (w: WorkerView, next: boolean) => {
    void upsert({
      name: w.name,
      app: w.app,
      command: w.command,
      description: w.description,
      autostart: next,
    });
  };

  const removeWorker = async (w: WorkerView) => {
    setBusyWorker(w.name);
    try {
      const res = await v2.deleteWorker(project.id, w.name);
      refresh();
      if (res.job) {
        setJob({ id: res.job.id, title: `${project.name}: removing worker ${w.name}` });
      } else {
        success("Worker removed", w.name);
      }
    } catch (e) {
      toastError(`Could not remove worker ${w.name}`, (e as Error).message);
    } finally {
      setBusyWorker(null);
    }
  };

  const controlContainer = async (w: WorkerView, action: ContainerAction) => {
    if (!w.container) return;
    setBusyWorker(w.name);
    try {
      await v2.containerAction(project.id, w.container, action);
      refresh();
    } catch (e) {
      toastError(`Could not ${action} ${w.name}`, (e as Error).message);
    } finally {
      setBusyWorker(null);
    }
  };

  if (!project.configured) {
    return (
      <p className="text-sm text-[var(--muted-foreground)]">
        Set the project up first to manage background workers and schedulers.
      </p>
    );
  }

  if (isLoading) {
    return <p className="text-sm text-[var(--muted-foreground)]">Loading workers…</p>;
  }

  if (data?.needs_upgrade) {
    return (
      <div className="rounded-lg border border-dashed border-amber-500/40 bg-amber-500/5 p-6 text-sm text-amber-300">
        Background workers need a version 2 config. This project's <code className="font-mono">.sld/config.yaml</code>{" "}
        is version 1: open the Config tab and save it as version 2 first.
      </div>
    );
  }

  if (eligibleApps.length === 0) {
    return (
      <div className="rounded-lg border border-dashed border-[var(--border)] bg-[var(--card)] p-6 text-sm text-[var(--muted-foreground)]">
        Background workers are supported on SLD-managed runtimes (PHP, Node, Python, Ruby, Go, Image, Dockerfile).
        For Docker Compose projects, define worker services directly in <code className="font-mono">compose.yaml</code>.
      </div>
    );
  }

  return (
    <div className="space-y-5">
      {job && (
        <JobConsole
          key={job.id}
          jobId={job.id}
          title={job.title}
          onClose={() => setJob(null)}
          onFinished={() => refresh()}
        />
      )}

      {/* Configured Workers */}
      <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)] flex items-center gap-1.5">
            <Cog size={13} /> Configured Workers ({workers.length})
          </h2>
          <span className="text-[11px] text-[var(--muted-foreground)]">
            Defined under <code className="font-mono">workers:</code> in <code className="font-mono">.sld/config.yaml</code>
          </span>
        </div>

        {workers.length === 0 ? (
          <p className="text-sm text-[var(--muted-foreground)] py-2">
            No background workers configured yet. Pick a suggested preset below or add a custom worker command.
          </p>
        ) : (
          <div className="divide-y divide-[var(--border)]">
            {workers.map((w) => {
              const isBusy = busyWorker === w.name;
              const isRunning = w.state === "running";
              return (
                <div key={w.name} className="py-3 first:pt-1 last:pb-0 flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-sm text-[var(--foreground)]">{w.name}</span>
                      <span
                        className={cn(
                          "px-2 py-0.5 rounded-full text-[10px] font-semibold uppercase border",
                          isRunning
                            ? "bg-emerald-500/15 text-emerald-400 border-emerald-500/30"
                            : w.state === "restarting"
                            ? "bg-amber-500/15 text-amber-400 border-amber-500/30"
                            : "bg-slate-500/15 text-slate-300 border-slate-500/30",
                        )}
                      >
                        {w.state}
                      </span>
                      <span className="text-[11px] font-mono px-1.5 py-0.5 rounded bg-[var(--secondary)] text-[var(--muted-foreground)]">
                        app: {w.app}
                      </span>
                      {w.description && (
                        <span className="text-xs text-[var(--muted-foreground)]">· {w.description}</span>
                      )}
                    </div>
                    <p className="text-xs font-mono text-[var(--muted-foreground)] break-all">{w.command}</p>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <label className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)] mr-1">
                      <span>Auto</span>
                      <Switch
                        checked={w.autostart}
                        disabled={isBusy}
                        onCheckedChange={(checked) => toggleAutostart(w, checked)}
                      />
                    </label>

                    {w.container && (
                      <>
                        {isRunning ? (
                          <>
                            <Button
                              size="sm"
                              variant="secondary"
                              disabled={isBusy}
                              onClick={() => controlContainer(w, "restart")}
                              title="Restart worker container"
                            >
                              <RotateCw size={13} />
                            </Button>
                            <Button
                              size="sm"
                              variant="secondary"
                              disabled={isBusy}
                              onClick={() => controlContainer(w, "stop")}
                              title="Stop worker container"
                            >
                              <Square size={13} />
                            </Button>
                          </>
                        ) : (
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={isBusy}
                            onClick={() => controlContainer(w, "start")}
                            title="Start worker container"
                          >
                            <Play size={13} />
                          </Button>
                        )}
                        {onOpenLogs && (
                          <Button size="sm" variant="ghost" onClick={onOpenLogs} title="View logs">
                            <FileText size={13} />
                          </Button>
                        )}
                      </>
                    )}

                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={isBusy}
                      onClick={() => removeWorker(w)}
                      className="text-red-400 hover:bg-red-500/10"
                      title="Remove worker"
                    >
                      {isBusy ? <Loader2 size={13} className="animate-spin" /> : <Trash2 size={13} />}
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Auto-detected suggestions */}
      {suggested.length > 0 && (
        <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
          <h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)] flex items-center gap-1.5">
            <Sparkles size={13} className="text-indigo-400" /> Suggested for this project
          </h2>
          <div className="grid gap-2 sm:grid-cols-2">
            {suggested.map((s) => (
              <div
                key={s.name}
                className="flex items-center justify-between gap-3 rounded-lg border border-[var(--border)] bg-[var(--background)]/60 p-3"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-medium text-[var(--foreground)]">{s.name}</span>
                    <span className="text-xs text-[var(--muted-foreground)] truncate">{s.description}</span>
                  </div>
                  <p className="text-xs font-mono text-[var(--muted-foreground)] truncate mt-0.5">{s.command}</p>
                </div>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={saving}
                  onClick={() => addSuggestion(s)}
                >
                  <Plus size={13} /> Add
                </Button>
              </div>
            ))}
          </div>
        </section>
      )}

      {/* Custom Worker Form */}
      <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
        <h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
          Add Custom Worker
        </h2>
        <form onSubmit={handleAddForm} className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs">
              <span className="font-medium text-[var(--foreground)]">Name</span>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="e.g. queue, scheduler"
                className="mt-1 w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 font-mono text-sm text-[var(--foreground)]"
              />
            </label>
            <label className="block text-xs">
              <span className="font-medium text-[var(--foreground)]">App runtime</span>
              <select
                value={app || eligibleApps[0]}
                onChange={(e) => setApp(e.target.value)}
                className="mt-1 w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 text-sm text-[var(--foreground)]"
              >
                {eligibleApps.map((a) => (
                  <option key={a} value={a}>
                    {a}
                  </option>
                ))}
              </select>
            </label>
            <label className="block text-xs">
              <span className="font-medium text-[var(--foreground)]">Description (optional)</span>
              <input
                type="text"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Queue processor"
                className="mt-1 w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 text-sm text-[var(--foreground)]"
              />
            </label>
          </div>
          <label className="block text-xs">
            <span className="font-medium text-[var(--foreground)]">Command</span>
            <input
              type="text"
              value={command}
              onChange={(e) => setCommand(e.target.value)}
              placeholder="php artisan queue:work --tries=3 --timeout=90"
              className="mt-1 w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 font-mono text-sm text-[var(--foreground)]"
            />
          </label>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex items-center gap-2 text-xs text-[var(--foreground)] cursor-pointer">
              <input
                type="checkbox"
                checked={autostart}
                onChange={(e) => setAutostart(e.target.checked)}
              />
              Start automatically when the project starts
            </label>
            <Button type="submit" size="sm" disabled={saving || !name.trim() || !command.trim()}>
              <Plus size={14} /> {saving ? "Saving…" : "Add Worker"}
            </Button>
          </div>
        </form>
      </section>
    </div>
  );
}

