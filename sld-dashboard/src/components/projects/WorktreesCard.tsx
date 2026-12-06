import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, GitBranch, Loader2, Plus, Trash2 } from "lucide-react";
import { v2, type JobView, type ProjectView } from "@/api/v2";
import { JobConsole } from "@/components/projects/JobConsole";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

export function WorktreesCard({ project }: { project: ProjectView }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();

  const wtQuery = useQuery({
    queryKey: ["v2", "worktrees", project.id],
    queryFn: () => v2.projectWorktrees(project.id),
    refetchInterval: 15000,
  });

  const [branch, setBranch] = useState("");
  const [createNew, setCreateNew] = useState(false);
  const [creating, setCreating] = useState(false);
  const [job, setJob] = useState<{ id: string; title: string } | null>(null);
  const [confirmSlug, setConfirmSlug] = useState<string | null>(null);
  const confirmTimerRef = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (confirmTimerRef.current !== null) window.clearTimeout(confirmTimerRef.current);
    },
    [],
  );

  const data = wtQuery.data;
  if (wtQuery.isLoading || !data) return null;
  if (!data.supported && !data.is_worktree) return null;

  if (data.is_worktree) {
    return (
      <section className="rounded-lg border border-cyan-500/30 bg-cyan-500/5 px-4 py-2.5 flex flex-wrap items-center justify-between gap-2 text-xs text-cyan-200">
        <div className="flex items-center gap-2">
          <GitBranch size={14} className="text-cyan-400 shrink-0" />
          <span>
            This project is an isolated <strong>Git Worktree Preview</strong>
            {data.parent_name ? (
              <>
                {" "}of <strong>{data.parent_name}</strong>
              </>
            ) : null}
            . Tear it down from the parent project&apos;s Overview page when finished.
          </span>
        </div>
        {data.parent_id && (
          <Link
            to={`/projects/${data.parent_id}`}
            className="rounded-md border border-cyan-500/40 bg-cyan-500/15 px-2.5 py-1 font-medium text-cyan-200 hover:bg-cyan-500/25"
          >
            Back to {data.parent_name || "Parent Project"}
          </Link>
        )}
      </section>
    );
  }

  const availableBranches = (data.branches ?? []).filter(
    (b) => b !== data.current_branch && !(data.worktrees ?? []).some((w) => w.branch === b),
  );

  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ["v2", "worktrees", project.id] });
    queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    const target = branch.trim() || (!createNew ? availableBranches[0] || "" : "");
    if (!target) return;
    setCreating(true);
    try {
      const res = await v2.createWorktree(project.id, {
        branch: target,
        create_branch: createNew,
        start: true,
      });
      setBranch("");
      refresh();
      if (res.job) {
        setJob({ id: res.job.id, title: `Starting worktree preview (${res.worktree.branch})` });
      } else {
        success("Worktree preview created", res.worktree.domain);
      }
    } catch (err) {
      toastError("Could not create worktree preview", (err as Error).message);
    } finally {
      setCreating(false);
    }
  };

  const handleDelete = async (slug: string, wtBranch: string) => {
    if (confirmSlug !== slug) {
      setConfirmSlug(slug);
      if (confirmTimerRef.current !== null) window.clearTimeout(confirmTimerRef.current);
      confirmTimerRef.current = window.setTimeout(() => {
        confirmTimerRef.current = null;
        setConfirmSlug(null);
      }, 4000);
      return;
    }
    if (confirmTimerRef.current !== null) {
      window.clearTimeout(confirmTimerRef.current);
      confirmTimerRef.current = null;
    }
    setConfirmSlug(null);
    try {
      const started = await v2.deleteWorktree(project.id, slug);
      setJob({ id: started.id, title: `Tearing down preview (${wtBranch})` });
    } catch (err) {
      toastError("Could not remove worktree", (err as Error).message);
    }
  };

  const onJobDone = (done: JobView) => {
    refresh();
    if (done.status === "succeeded") success("Done", job?.title);
    else toastError("Worktree job failed", done.error);
  };

  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <GitBranch size={16} className="text-cyan-400" />
          <h2 className="text-sm font-semibold text-[var(--foreground)]">Git Worktree Preview Environments</h2>
          {(data.worktrees?.length ?? 0) > 0 && (
            <span className="rounded-full border border-cyan-500/30 bg-cyan-500/10 px-2 py-0.5 text-[10px] font-mono text-cyan-300">
              {data.worktrees.length} active
            </span>
          )}
        </div>
        <label className="inline-flex items-center gap-1.5 text-xs text-[var(--muted-foreground)] cursor-pointer select-none">
          <input type="checkbox" checked={createNew} onChange={(e) => { setCreateNew(e.target.checked); setBranch(""); }} />
          Create new branch
        </label>
      </div>

      <p className="text-xs text-[var(--muted-foreground)]">
        Spin up another branch side-by-side in an isolated worktree on its own subdomain (e.g.{" "}
        <code className="font-mono">feat-auth.{project.apps?.[0]?.domain || `${project.name}.test`}</code>) without switching your
        current working tree.
      </p>

      <form onSubmit={handleCreate} className="flex flex-wrap items-center gap-2">
        {createNew ? (
          <input
            type="text"
            value={branch}
            onChange={(e) => setBranch(e.target.value)}
            placeholder="New branch name (e.g. feat/dark-mode)"
            required
            className="flex-1 min-w-[200px] h-8 px-2.5 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs font-mono"
          />
        ) : (
          <select
            value={branch || availableBranches[0] || ""}
            onChange={(e) => setBranch(e.target.value)}
            disabled={availableBranches.length === 0}
            className="flex-1 min-w-[200px] h-8 px-2.5 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs font-mono"
          >
            {availableBranches.length === 0 ? (
              <option value="">No other local branches — check &ldquo;Create new branch&rdquo;</option>
            ) : (
              availableBranches.map((b) => (
                <option key={b} value={b}>
                  {b}
                </option>
              ))
            )}
          </select>
        )}
        <button
          type="submit"
          disabled={creating || (!createNew && availableBranches.length === 0) || (createNew && !branch.trim())}
          className="inline-flex items-center gap-1.5 h-8 px-3 rounded-md bg-cyan-600 text-white text-xs font-medium hover:bg-cyan-500 disabled:opacity-50"
        >
          {creating ? <Loader2 size={12} className="animate-spin" /> : <Plus size={13} />}
          Launch Preview
        </button>
      </form>

      {job && (
        <JobConsole key={job.id} jobId={job.id} title={job.title} onClose={() => setJob(null)} onFinished={onJobDone} />
      )}

      {(data.worktrees?.length ?? 0) > 0 && (
        <div className="rounded-md border border-[var(--border)] divide-y divide-[var(--border)]/60">
          {data.worktrees.map((wt) => (
            <div key={wt.slug} className="px-3 py-2 flex flex-wrap items-center justify-between gap-2 text-xs">
              <div className="flex flex-wrap items-center gap-2 min-w-0">
                <span className="inline-flex items-center gap-1 font-mono font-semibold text-cyan-300">
                  <GitBranch size={12} /> {wt.branch}
                </span>
                <span
                  className={cn(
                    "px-1.5 py-0.5 rounded-full text-[10px] font-medium",
                    wt.status === "running"
                      ? "bg-emerald-500/15 text-emerald-300"
                      : "bg-slate-500/15 text-slate-300",
                  )}
                >
                  {wt.status}
                </span>
                <a
                  href={wt.url}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 font-mono text-blue-400 hover:underline truncate"
                >
                  {wt.domain} <ExternalLink size={11} />
                </a>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                {wt.project_id && (
                  <Link
                    to={`/projects/${wt.project_id}`}
                    className="px-2 py-1 rounded border border-[var(--border)] bg-[var(--background)] hover:bg-[var(--card-hover)] text-[11px]"
                  >
                    Open Project
                  </Link>
                )}
                <button
                  type="button"
                  onClick={() => handleDelete(wt.slug, wt.branch)}
                  className={cn(
                    "inline-flex items-center gap-1 px-2 py-1 rounded border text-[11px] transition-colors",
                    confirmSlug === wt.slug
                      ? "border-red-500 bg-red-600 text-white font-semibold"
                      : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-red-400 hover:bg-red-500/10",
                  )}
                >
                  <Trash2 size={11} />
                  {confirmSlug === wt.slug ? "Confirm Tear Down?" : "Tear Down"}
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

