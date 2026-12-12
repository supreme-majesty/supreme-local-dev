import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, GitBranch, Loader2, Plus } from "lucide-react";
import { v2 } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface Props {
  projectId: string;
  branch: string;
  detached?: boolean;
}

/** The project's Git branch, as a menu to switch branches or create one. */
export function GitBranchSwitcher({ projectId, branch, detached }: Props) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const menu = useRef<HTMLDivElement>(null);

  const { data, isLoading, error } = useQuery({
    queryKey: ["v2", "git-branches", projectId],
    queryFn: () => v2.gitBranches(projectId),
    enabled: open,
  });

  useEffect(() => {
    if (!open) return;
    const close = (e: MouseEvent) => {
      if (menu.current && !menu.current.contains(e.target as Node)) setOpen(false);
    };
    const esc = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", esc);
    return () => {
      document.removeEventListener("mousedown", close);
      document.removeEventListener("keydown", esc);
    };
  }, [open]);

  const current = data?.current ?? branch;
  const name = filter.trim();
  const matches = (b: string) => b.toLowerCase().includes(name.toLowerCase());
  const local = (data?.local ?? []).filter(matches);
  const remote = (data?.remote ?? []).filter(matches);
  const exists = Boolean(data && [...data.local, ...data.remote].includes(name));

  const checkout = async (target: string, create = false) => {
    setBusy(target);
    try {
      await v2.gitCheckout(projectId, target, create);
      success(create ? "Branch created" : "Branch switched", target);
      setOpen(false);
      setFilter("");
      queryClient.invalidateQueries({ queryKey: ["v2", "git-branches", projectId] });
      queryClient.invalidateQueries({ queryKey: ["v2", "project", projectId] });
      queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
    } catch (e) {
      toastError(create ? "Could not create the branch" : "Could not switch branches", (e as Error).message);
    } finally {
      setBusy(null);
    }
  };

  const item = (b: string, hint?: string) => (
    <button
      key={b}
      type="button"
      disabled={busy !== null || b === current}
      onClick={() => checkout(b)}
      className={cn(
        "w-full flex items-center gap-2 px-3 py-1.5 text-left text-xs font-mono rounded-md",
        b === current ? "text-cyan-300" : "text-[var(--foreground)] hover:bg-[var(--card-hover)]",
      )}
    >
      {busy === b ? (
        <Loader2 size={12} className="animate-spin shrink-0" />
      ) : b === current ? (
        <Check size={12} className="shrink-0" />
      ) : (
        <span className="w-3 shrink-0" />
      )}
      <span className="truncate">{b}</span>
      {hint && <span className="ml-auto shrink-0 font-sans text-[10px] text-[var(--muted-foreground)]">{hint}</span>}
    </button>
  );

  return (
    <div className="relative" ref={menu}>
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-haspopup="menu"
        aria-expanded={open}
        className="inline-flex items-center gap-1 text-xs px-2 py-0.5 rounded-full border border-cyan-500/30 bg-cyan-500/10 text-cyan-300 font-mono hover:bg-cyan-500/20"
        title={detached ? `Detached HEAD at ${branch}: switch or create a branch` : "Switch or create a Git branch"}
      >
        <GitBranch size={12} /> {current}
        <ChevronDown size={12} />
      </button>
      {open && (
        <div
          role="menu"
          className="absolute z-40 mt-1 w-72 rounded-lg border border-[var(--border)] bg-[var(--card)] shadow-xl p-2 space-y-2"
        >
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (name && !exists) checkout(name, true);
            }}
          >
            <input
              autoFocus
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="Find or create a branch…"
              className="w-full h-8 px-2.5 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
            />
          </form>
          {data && data.changes > 0 && (
            <p className="px-1 text-[11px] text-amber-300">
              {data.changes} file{data.changes === 1 ? "" : "s"} with uncommitted changes: they move to the other
              branch, unless it changes them too (then Git refuses and nothing is lost).
            </p>
          )}
          {isLoading && (
            <p className="flex items-center gap-2 px-1 text-xs text-[var(--muted-foreground)]">
              <Loader2 size={12} className="animate-spin" /> Loading branches…
            </p>
          )}
          {error && <p className="px-1 text-xs text-red-400">{(error as Error).message}</p>}
          {name && data && !exists && (
            <button
              type="button"
              disabled={busy !== null}
              onClick={() => checkout(name, true)}
              className="w-full flex items-center gap-2 px-3 py-1.5 text-left text-xs rounded-md text-[var(--foreground)] hover:bg-[var(--card-hover)]"
            >
              {busy === name ? <Loader2 size={12} className="animate-spin" /> : <Plus size={12} />}
              <span>
                Create <span className="font-mono">{name}</span> from <span className="font-mono">{current}</span>
              </span>
            </button>
          )}
          {data && (
            <div className="max-h-64 overflow-y-auto">
              {local.map((b) => item(b))}
              {remote.length > 0 && (
                <p className="px-3 pt-2 pb-1 text-[10px] uppercase tracking-wide text-[var(--muted-foreground)]">
                  Remote only
                </p>
              )}
              {remote.map((b) => item(b, "remote"))}
              {local.length + remote.length === 0 && !name && (
                <p className="px-1 text-xs text-[var(--muted-foreground)]">No branches yet.</p>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
