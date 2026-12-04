import { useState, useEffect } from "react";
import { Modal } from "@/components/ui/Modal";

import {
  Loader2,
  Plus,
  Folder,
  LayoutGrid,
  HardDrive,
  Search,
  Trash2,
} from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { v2 } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import {
  useDirectories,
  useSldState,
  useCreateProjectMutation,
  useTemplates,
} from "@/hooks/use-daemon";

export interface CreatedProjectJob {
  jobId?: string;
  name: string;
  type: string;
}

interface CreateProjectModalProps {
  isOpen: boolean;
  onClose: () => void;
  onCreated: (created?: CreatedProjectJob) => void;
}

function normalizePath(p: string): string {
  const clean = p.replace(/\/+$/, "");
  return clean || "/";
}

function isWithinWorkspace(dir: string, workspaces: string[]): boolean {
  const norm = normalizePath(dir);
  return workspaces.some((ws) => {
    const w = normalizePath(ws);
    return norm === w || norm.startsWith(w + "/");
  });
}

function isWorkspaceRoot(dir: string, workspaces: string[]): boolean {
  const norm = normalizePath(dir);
  return workspaces.some((ws) => normalizePath(ws) === norm);
}

export function CreateProjectModal({
  isOpen,
  onClose,
  onCreated,
}: CreateProjectModalProps) {
  const [name, setName] = useState("");
  const [type, setType] = useState("laravel");
  const [repository, setRepository] = useState("");
  const [startAfter, setStartAfter] = useState(true);

  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [confirmDeleteBp, setConfirmDeleteBp] = useState<string | null>(null);
  const { data: templates = [] } = useTemplates();

  // Location Management
  const [targetDir, setTargetDir] = useState("");
  const [locationMode, setLocationMode] = useState<"parked" | "custom">(
    "parked"
  );
  const [isBrowserOpen, setIsBrowserOpen] = useState(false);

  const { data: state } = useSldState();
  const workspaces = state?.paths || [];
  const tld = state?.tld || "localhost";

  const createProjectMutation = useCreateProjectMutation();
  const error = createProjectMutation.error?.message;
  const isLoading = createProjectMutation.isPending;

  // Initialize Default Location & clear stale error on open
  useEffect(() => {
    if (isOpen) {
      createProjectMutation.reset();
      if (workspaces.length > 0 && locationMode === "parked") {
        if (!workspaces.includes(targetDir)) {
          setTargetDir(workspaces[0]);
        }
      } else if (workspaces.length === 0 && locationMode === "parked") {
        setLocationMode("custom");
      }
    }
    // Only re-run when modal opens or workspaces change to initialize state
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isOpen, workspaces]);

  const canBrowse =
    locationMode === "custom" &&
    isBrowserOpen &&
    (workspaces.length === 0 || isWithinWorkspace(targetDir, workspaces));

  const { data: directories = [] } = useDirectories(
    canBrowse ? targetDir || undefined : undefined
  );

  const canGoUp =
    targetDir.length > 0 &&
    !isWorkspaceRoot(targetDir, workspaces) &&
    (workspaces.length === 0 || isWithinWorkspace(targetDir, workspaces));

  const previewDomain = name
    ? `${name.toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-+|-+$/g, "")}.${tld}`
    : "";

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmedName = name.trim();
    if (!trimmedName) return;

    createProjectMutation.mutate(
      {
        type,
        name: trimmedName,
        directory: targetDir.trim(),
        repository: type === "custom" ? repository.trim() : undefined,
        start_after: startAfter,
      },
      {
        onSuccess: (res) => {
          onCreated({ jobId: res?.job_id, name: trimmedName, type });
          onClose();
          setName("");
          setRepository("");
          setType("laravel");
          setStartAfter(true);
          if (workspaces.length > 0) {
            setLocationMode("parked");
            setTargetDir(workspaces[0]);
          } else {
            setTargetDir("");
          }
          setIsBrowserOpen(false);
        },
      }
    );
  };

  return (
    <Modal
      isOpen={isOpen}
      onClose={onClose}
      title="Create New Project"
      footer={
        <div className="flex justify-end gap-3">
          <button
            type="button"
            onClick={onClose}
            className="px-4 py-2 rounded-lg text-sm font-medium hover:bg-[var(--muted)] transition-colors"
            disabled={isLoading}
          >
            Cancel
          </button>
          <button
            onClick={handleSubmit}
            disabled={
              isLoading ||
              !name.trim() ||
              (type === "custom" && !repository.trim()) ||
              (locationMode === "parked" && !targetDir)
            }
            className="flex items-center gap-2 px-4 py-2 rounded-lg bg-[var(--primary)] hover:bg-[var(--primary)]/90 text-white text-sm font-medium transition-colors shadow-lg shadow-[var(--primary)]/20 disabled:opacity-50 disabled:cursor-not-allowed"
          >
            {isLoading ? (
              <>
                <Loader2 className="animate-spin w-4 h-4" /> Creating...
              </>
            ) : (
              <>
                <Plus className="w-4 h-4" /> Create Project
              </>
            )}
          </button>
        </div>
      }
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        {error && (
          <div className="p-3 bg-red-500/10 text-red-500 text-sm rounded-lg border border-red-500/20">
            {error}
          </div>
        )}

        {/* Project Name */}
        <div className="space-y-2">
          <label className="text-sm font-medium text-[var(--foreground)]">
            Project Name
          </label>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value.replace(/\s+/g, "-"))}
            placeholder="my-awesome-project"
            className="w-full px-3 py-2 rounded-lg bg-[var(--background)] border border-[var(--border)] focus:outline-none focus:ring-2 focus:ring-[var(--primary)] text-sm font-mono"
            autoFocus
          />
          <p className="text-xs text-[var(--muted-foreground)]">
            Folder name inside your workspace.
            {previewDomain && (
              <>
                {" "}
                Domain:{" "}
                <code className="px-1 py-0.5 rounded bg-[var(--secondary)] text-[var(--foreground)]">
                  {previewDomain}
                </code>
              </>
            )}
          </p>
        </div>

        {/* Location Selection */}
        <div className="space-y-3">
          <div className="flex items-center justify-between">
            <label className="text-sm font-medium text-[var(--foreground)]">
              Installation Location
            </label>
          </div>

          {/* Mode Switch */}
          <div className="flex gap-1 p-1 bg-[var(--muted)]/50 rounded-lg w-full sm:w-fit">
            <button
              type="button"
              onClick={() => {
                setLocationMode("parked");
                if (workspaces.length > 0) setTargetDir(workspaces[0]);
                setIsBrowserOpen(false);
              }}
              className={`flex-1 sm:flex-none px-3 py-1.5 text-xs font-medium rounded-md transition-all flex items-center justify-center gap-2 ${
                locationMode === "parked"
                  ? "bg-[var(--background)] shadow-sm text-[var(--foreground)] ring-1 ring-black/5 dark:ring-white/10"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              }`}
              disabled={workspaces.length === 0}
              title={
                workspaces.length === 0
                  ? "No workspace folders found"
                  : "Install directly in a workspace folder"
              }
            >
              <LayoutGrid size={14} /> Workspace
            </button>
            <button
              type="button"
              onClick={() => {
                setLocationMode("custom");
                if (workspaces.length > 0 && !isWithinWorkspace(targetDir, workspaces)) {
                  setTargetDir(workspaces[0]);
                }
              }}
              className={`flex-1 sm:flex-none px-3 py-1.5 text-xs font-medium rounded-md transition-all flex items-center justify-center gap-2 ${
                locationMode === "custom"
                  ? "bg-[var(--background)] shadow-sm text-[var(--foreground)] ring-1 ring-black/5 dark:ring-white/10"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              }`}
            >
              <HardDrive size={14} /> Subfolder
            </button>
          </div>

          {/* Workspace Mode UI */}
          {locationMode === "parked" && (
            <div className="relative">
              <Folder className="absolute left-3 top-2.5 w-4 h-4 text-[var(--muted-foreground)]" />
              <select
                value={targetDir}
                onChange={(e) => setTargetDir(e.target.value)}
                className="w-full pl-9 pr-8 py-2 rounded-lg bg-[var(--background)] border border-[var(--border)] text-sm appearance-none focus:outline-none focus:ring-2 focus:ring-[var(--primary)] text-[var(--foreground)]"
              >
                {workspaces.map((p) => (
                  <option key={p} value={p}>
                    {p}
                  </option>
                ))}
              </select>
              <div className="absolute right-3 top-3 pointer-events-none">
                <svg
                  className="w-4 h-4 text-[var(--muted-foreground)]"
                  fill="none"
                  stroke="currentColor"
                  viewBox="0 0 24 24"
                >
                  <path
                    strokeLinecap="round"
                    strokeLinejoin="round"
                    strokeWidth={2}
                    d="M19 9l-7 7-7-7"
                  />
                </svg>
              </div>
            </div>
          )}

          {/* Subfolder Mode UI */}
          {locationMode === "custom" && (
            <div className="space-y-2 animate-in fade-in zoom-in-95 duration-200">
              <div className="flex gap-2">
                <input
                  type="text"
                  value={targetDir}
                  onChange={(e) => setTargetDir(e.target.value)}
                  placeholder={workspaces[0] || "/workspace"}
                  className="flex-1 px-3 py-2 rounded-lg bg-[var(--background)] border border-[var(--border)] focus:outline-none focus:ring-2 focus:ring-[var(--primary)] text-sm font-mono"
                />
                <button
                  type="button"
                  onClick={() => {
                    if (!isBrowserOpen && workspaces.length > 0 && !isWithinWorkspace(targetDir, workspaces)) {
                      setTargetDir(workspaces[0]);
                    }
                    setIsBrowserOpen(!isBrowserOpen);
                  }}
                  className={`px-3 py-2 rounded-lg border flex items-center gap-2 text-sm font-medium transition-colors ${
                    isBrowserOpen
                      ? "bg-[var(--muted)] border-[var(--border)]"
                      : "bg-[var(--background)] border-[var(--border)] hover:bg-[var(--muted)]"
                  }`}
                >
                  <Search className="w-4 h-4" />{" "}
                  {isBrowserOpen ? "Hide" : "Browse"}
                </button>
              </div>

              {/* Directory Browser (clamped to mounted workspaces) */}
              {isBrowserOpen && (
                <div className="p-3 rounded-lg border border-[var(--border)] bg-[var(--muted)]/20 animate-in slide-in-from-top-2 duration-200">
                  <div className="flex flex-wrap gap-2">
                    {canGoUp && (
                      <button
                        type="button"
                        onClick={() => {
                          const isAbsolute = targetDir.startsWith("/");
                          const parts = targetDir.split("/").filter(Boolean);
                          parts.pop();
                          const next = isAbsolute ? "/" + parts.join("/") : parts.join("/");
                          if (workspaces.length === 0 || isWithinWorkspace(next, workspaces)) {
                            setTargetDir(next);
                          }
                        }}
                        className="flex items-center gap-1 text-xs px-2 py-1 bg-[var(--background)] hover:bg-[var(--background)]/80 rounded border border-[var(--border)] font-mono shadow-sm"
                        title="Go to parent directory"
                      >
                        <Folder className="w-3 h-3 rotate-90" /> ..
                      </button>
                    )}

                    {workspaces.map((ws) => (
                      <button
                        key={ws}
                        type="button"
                        onClick={() => setTargetDir(ws)}
                        className="flex items-center gap-1 text-xs px-2 py-1 bg-[var(--background)] hover:bg-[var(--background)]/80 rounded border border-[var(--border)] font-mono shadow-sm opacity-80 hover:opacity-100"
                        title={`Go to workspace ${ws}`}
                      >
                        {ws}
                      </button>
                    ))}

                    {directories.map((dir: string) => (
                      <button
                        key={dir}
                        type="button"
                        onClick={() => {
                          const cleanCurrent = targetDir?.endsWith("/")
                            ? targetDir.slice(0, -1)
                            : targetDir;
                          setTargetDir(
                            cleanCurrent ? `${cleanCurrent}/${dir}` : dir
                          );
                        }}
                        className="flex items-center gap-1 text-xs px-2 py-1 bg-[var(--background)] hover:bg-[var(--background)]/80 rounded border border-[var(--border)] shadow-sm"
                      >
                        <Folder size={10} /> {dir}
                      </button>
                    ))}

                    {directories.length === 0 && (
                      <span className="text-xs text-[var(--muted-foreground)] italic">
                        No subdirectories found
                      </span>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>

        {/* Project Type */}
        <div className="space-y-2">
          <label className="text-sm font-medium text-[var(--foreground)]">
            Project Type
          </label>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            {templates.map((t) => {
              const isBlueprint = t.id.startsWith("blueprint:");
              const bpId = isBlueprint ? t.id.slice("blueprint:".length) : "";
              return (
                <div
                  key={t.id}
                  role="button"
                  tabIndex={0}
                  onClick={() => {
                    setType(t.id);
                    setStartAfter(t.id !== "custom");
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      setType(t.id);
                      setStartAfter(t.id !== "custom");
                    }
                  }}
                  className={`flex items-center justify-between px-3 py-2.5 rounded-lg border text-sm transition-all text-left cursor-pointer ${
                    type === t.id
                      ? "border-[var(--primary)] bg-[var(--primary)]/5 ring-1 ring-[var(--primary)]"
                      : "border-[var(--border)] hover:border-[var(--primary)]/50 hover:bg-[var(--muted)]/50"
                  }`}
                >
                  <div className="flex items-center min-w-0">
                    <div
                      className={`w-2 h-2 rounded-full mr-2 shrink-0 ${
                        type === t.id
                          ? "bg-[var(--primary)]"
                          : "bg-[var(--muted-foreground)]/30"
                      }`}
                    />
                    <div className="flex flex-col min-w-0">
                      <span className="flex items-center gap-1.5 truncate">
                        <span className="truncate">{t.name}</span>
                        {isBlueprint && (
                          <span className="text-[9px] uppercase tracking-wider px-1.5 py-0.5 rounded bg-indigo-500/15 text-indigo-300 border border-indigo-500/30 shrink-0">
                            Blueprint
                          </span>
                        )}
                      </span>
                      <span className="text-[10px] text-[var(--muted-foreground)] line-clamp-1">
                        {t.description}
                      </span>
                    </div>
                  </div>
                  {isBlueprint && (
                    confirmDeleteBp === bpId ? (
                      <span className="flex items-center gap-1 ml-1 shrink-0" onClick={(e) => e.stopPropagation()}>
                        <button
                          type="button"
                          onClick={async () => {
                            try {
                              await v2.deleteBlueprint(bpId);
                              if (type === t.id) setType("laravel");
                              queryClient.invalidateQueries({ queryKey: ["templates"] });
                              queryClient.invalidateQueries({ queryKey: ["v2", "blueprints"] });
                              success("Blueprint deleted", t.name);
                            } catch (e) {
                              toastError("Could not delete blueprint", (e as Error).message);
                            } finally {
                              setConfirmDeleteBp(null);
                            }
                          }}
                          className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-red-500/20 text-red-400 hover:bg-red-500/30"
                        >
                          Delete
                        </button>
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteBp(null)}
                          className="px-1 py-0.5 rounded text-[10px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                        >
                          Cancel
                        </button>
                      </span>
                    ) : (
                      <button
                        type="button"
                        title="Delete blueprint"
                        onClick={(e) => {
                          e.stopPropagation();
                          setConfirmDeleteBp(bpId);
                        }}
                        className="p-1 rounded text-[var(--muted-foreground)] hover:text-red-400 hover:bg-red-500/10 shrink-0 ml-1"
                      >
                        <Trash2 size={12} />
                      </button>
                    )
                  )}
                </div>
              );
            })}
          </div>
        </div>

        {/* Repository Input (Custom) */}
        {type === "custom" && (
          <div className="space-y-2 animate-in fade-in zoom-in-95 duration-200">
            <label className="text-sm font-medium text-[var(--foreground)]">
              Git Repository URL
            </label>
            <input
              type="text"
              value={repository}
              onChange={(e) => setRepository(e.target.value)}
              placeholder="https://github.com/username/repo.git"
              className="w-full px-3 py-2 rounded-lg bg-[var(--background)] border border-[var(--border)] focus:outline-none focus:ring-2 focus:ring-[var(--primary)] text-sm font-mono"
            />
          </div>
        )}

        {/* Auto-start toggle */}
        <label className="flex items-center gap-2.5 pt-1 text-sm text-[var(--foreground)] cursor-pointer select-none">
          <input
            type="checkbox"
            checked={startAfter}
            onChange={(e) => setStartAfter(e.target.checked)}
            className="rounded border-[var(--border)]"
          />
          <span>
            Start project automatically after creating
            <span className="block text-xs text-[var(--muted-foreground)]">
              Sets up containers and serves {previewDomain || `your-project.${tld}`} immediately
            </span>
          </span>
        </label>
      </form>
    </Modal>
  );
}
