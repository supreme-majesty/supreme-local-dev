import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Layers, Plus, Play, Trash2, Camera, Loader2, Check, X } from "lucide-react";
import { v2, type ProjectView, type WorkspaceProfile } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const AVAILABLE_PLUGINS = [
  { id: "redis", label: "Redis" },
  { id: "mailpit", label: "Mailpit" },
  { id: "postgres", label: "PostgreSQL" },
  { id: "minio", label: "MinIO" },
  { id: "meilisearch", label: "Meilisearch" },
  { id: "rabbitmq", label: "RabbitMQ" },
  { id: "soketi", label: "Soketi" },
];

export function ProfilesBar({
  projects,
  onJobStarted,
}: {
  projects: ProjectView[];
  onJobStarted: (jobId: string, title: string) => void;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const { data } = useQuery({
    queryKey: ["v2", "profiles"],
    queryFn: v2.profiles,
  });

  const profiles = data?.profiles ?? [];
  const activeId = data?.active_id;
  const configured = projects.filter((p) => p.configured && p.id);
  const runningCount = configured.filter((p) => p.status === "running" || p.status === "partial").length;

  const [editorOpen, setEditorOpen] = useState(false);
  const [name, setName] = useState("");
  const [selectedProjects, setSelectedProjects] = useState<string[]>([]);
  const [selectedPlugins, setSelectedPlugins] = useState<string[]>([]);
  const [stopOthers, setStopOthers] = useState(true);
  const [saving, setSaving] = useState(false);
  const [activatingId, setActivatingId] = useState<string | null>(null);

  const toggleItem = (list: string[], id: string) =>
    list.includes(id) ? list.filter((x) => x !== id) : [...list, id];

  const handleCaptureRunning = async () => {
    const label = window.prompt("Name for this workspace profile (captures all running projects & plugins):");
    if (!label || !label.trim()) return;
    setSaving(true);
    try {
      const saved = await v2.saveProfile({
        name: label.trim(),
        capture_running: true,
        stop_others: true,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "profiles"] });
      success("Profile saved", `${saved.name} (${saved.projects.length} projects, ${saved.plugins?.length ?? 0} plugins)`);
    } catch (e) {
      toastError("Could not capture stack", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleSaveManual = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setSaving(true);
    try {
      const saved = await v2.saveProfile({
        name: name.trim(),
        projects: selectedProjects,
        plugins: selectedPlugins,
        stop_others: stopOthers,
      });
      queryClient.invalidateQueries({ queryKey: ["v2", "profiles"] });
      success("Profile saved", saved.name);
      setEditorOpen(false);
      setName("");
      setSelectedProjects([]);
      setSelectedPlugins([]);
    } catch (err) {
      toastError("Could not save profile", (err as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleActivate = async (prof: WorkspaceProfile) => {
    setActivatingId(prof.id);
    try {
      const job = await v2.activateProfile(prof.id);
      onJobStarted(job.id, `Switching to profile "${prof.name}"`);
      queryClient.invalidateQueries({ queryKey: ["v2", "profiles"] });
    } catch (err) {
      toastError("Could not activate profile", (err as Error).message);
    } finally {
      setActivatingId(null);
    }
  };

  const handleDelete = async (prof: WorkspaceProfile, e: React.MouseEvent) => {
    e.stopPropagation();
    try {
      await v2.deleteProfile(prof.id);
      queryClient.invalidateQueries({ queryKey: ["v2", "profiles"] });
    } catch (err) {
      toastError("Could not delete profile", (err as Error).message);
    }
  };

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)]">
      <div className="flex flex-wrap items-center justify-between gap-2 px-3 py-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <span className="inline-flex items-center gap-1.5 text-xs font-medium text-[var(--muted-foreground)] shrink-0">
            <Layers size={13} className="text-indigo-400" />
            Workspace Profiles:
          </span>

          {profiles.length === 0 ? (
            <span className="text-xs text-[var(--muted-foreground)]">
              Save named multi-project stacks to switch clients or microservices in one click
            </span>
          ) : (
            profiles.map((p) => {
              const isActive = activeId === p.id;
              const isActivating = activatingId === p.id;
              return (
                <div
                  key={p.id}
                  className={cn(
                    "group inline-flex items-center gap-1.5 pl-2.5 pr-1.5 py-1 rounded-full border text-xs transition-colors",
                    isActive
                      ? "bg-indigo-500/15 border-indigo-500/40 text-indigo-300"
                      : "bg-[var(--background)] border-[var(--border)] text-[var(--foreground)] hover:border-[var(--primary)]/50",
                  )}
                >
                  <button
                    type="button"
                    disabled={isActivating}
                    onClick={() => handleActivate(p)}
                    className="inline-flex items-center gap-1.5 font-medium"
                    title={`${p.projects.length} project(s), ${p.plugins?.length ?? 0} plugin(s)${p.stop_others ? " · stops others" : ""}`}
                  >
                    {isActivating ? (
                      <Loader2 size={11} className="animate-spin" />
                    ) : isActive ? (
                      <Check size={11} />
                    ) : (
                      <Play size={11} />
                    )}
                    <span>{p.name}</span>
                    <span className="text-[10px] opacity-65">
                      ({p.projects.length}p{p.plugins?.length ? `+${p.plugins.length}s` : ""})
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={(e) => handleDelete(p, e)}
                    className="p-0.5 rounded-full text-[var(--muted-foreground)] hover:text-red-400 opacity-60 group-hover:opacity-100"
                    title="Delete profile"
                  >
                    <Trash2 size={11} />
                  </button>
                </div>
              );
            })
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {runningCount > 0 && (
            <button
              type="button"
              onClick={handleCaptureRunning}
              disabled={saving}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--foreground)] hover:bg-[var(--muted)]"
              title="Snapshot all currently running projects and shared plugins"
            >
              <Camera size={12} /> Save Running ({runningCount})
            </button>
          )}
          <button
            type="button"
            onClick={() => setEditorOpen((v) => !v)}
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--foreground)] hover:bg-[var(--muted)]"
          >
            {editorOpen ? <X size={12} /> : <Plus size={12} />}
            {editorOpen ? "Close" : "New Profile"}
          </button>
        </div>
      </div>

      {editorOpen && (
        <form onSubmit={handleSaveManual} className="border-t border-[var(--border)] p-3 bg-[var(--background)]/40 space-y-3">
          <div className="flex flex-wrap items-center gap-3">
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Profile name (e.g. Client B, Microservices)"
              required
              className="flex-1 min-w-[220px] h-8 px-3 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs text-[var(--foreground)]"
            />
            <label className="inline-flex items-center gap-1.5 text-xs text-[var(--foreground)] cursor-pointer">
              <input
                type="checkbox"
                checked={stopOthers}
                onChange={(e) => setStopOthers(e.target.checked)}
                className="accent-[var(--primary)]"
              />
              Stop other running projects when switching
            </label>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                Projects ({selectedProjects.length})
              </div>
              <div className="flex flex-wrap gap-1.5 max-h-28 overflow-y-auto">
                {configured.length === 0 ? (
                  <span className="text-xs text-[var(--muted-foreground)]">No configured projects</span>
                ) : (
                  configured.map((p) => {
                    const checked = selectedProjects.includes(p.id);
                    return (
                      <button
                        key={p.id}
                        type="button"
                        onClick={() => setSelectedProjects((cur) => toggleItem(cur, p.id))}
                        className={cn(
                          "px-2.5 py-1 rounded-md border text-xs transition-colors",
                          checked
                            ? "bg-[var(--primary)]/15 border-[var(--primary)]/50 text-[var(--primary)] font-medium"
                            : "bg-[var(--card)] border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                        )}
                      >
                        {p.name}
                      </button>
                    );
                  })
                )}
              </div>
            </div>

            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                Shared Plugins ({selectedPlugins.length})
              </div>
              <div className="flex flex-wrap gap-1.5">
                {AVAILABLE_PLUGINS.map((pl) => {
                  const checked = selectedPlugins.includes(pl.id);
                  return (
                    <button
                      key={pl.id}
                      type="button"
                      onClick={() => setSelectedPlugins((cur) => toggleItem(cur, pl.id))}
                      className={cn(
                        "px-2.5 py-1 rounded-md border text-xs transition-colors",
                        checked
                          ? "bg-emerald-500/15 border-emerald-500/50 text-emerald-400 font-medium"
                          : "bg-[var(--card)] border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                      )}
                    >
                      {pl.label}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>

          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setEditorOpen(false)}
              className="px-3 py-1 rounded-md text-xs text-[var(--muted-foreground)]"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={saving || !name.trim() || (selectedProjects.length === 0 && selectedPlugins.length === 0)}
              className="inline-flex items-center gap-1.5 px-3 py-1 rounded-md bg-[var(--primary)] text-primary-foreground text-xs font-semibold disabled:opacity-50"
            >
              {saving && <Loader2 size={12} className="animate-spin" />}
              Save Profile
            </button>
          </div>
        </form>
      )}
    </div>
  );
}

