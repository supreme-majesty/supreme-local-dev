import { useRef, useState } from "react";
import {
  Check,
  GitBranch,
  GitCommitHorizontal,
  Loader2,
  Minus,
  Plus,
  RefreshCw,
  Sparkles,
  Undo2,
} from "lucide-react";
import { v2, type FileGitStatusResponse } from "@/api/v2";
import { MaterialFileIcon } from "@/components/projects/MaterialFileIcons";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

interface Props {
  projectId: string;
  gitStatus?: FileGitStatusResponse;
  isFetching?: boolean;
  onRefresh: () => void;
  onOpenDiff: (path: string) => void;
  onTreeChanged: (dirs?: string[]) => void;
}

const BADGE_COLOR: Record<string, string> = {
  M: "text-amber-400",
  A: "text-emerald-400",
  U: "text-emerald-400",
  D: "text-red-400",
  R: "text-cyan-400",
};

function baseName(p: string) {
  const i = p.lastIndexOf("/");
  return i >= 0 ? p.slice(i + 1) : p;
}

function parentDir(p: string) {
  const i = p.lastIndexOf("/");
  return i >= 0 ? p.slice(0, i) : "";
}

export function ProjectFilesGitPanel({
  projectId,
  gitStatus,
  isFetching,
  onRefresh,
  onOpenDiff,
  onTreeChanged,
}: Props) {
  const { success, error: toastError } = useToast();
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [generating, setGenerating] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  if (!gitStatus?.is_git) {
    return (
      <div className="p-4 text-center text-xs text-[var(--muted-foreground)] space-y-1">
        <GitBranch size={18} className="mx-auto opacity-50" />
        <p>Not a Git repository.</p>
      </div>
    );
  }

  const stagedEntries = Object.entries(gitStatus.staged ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const unstagedEntries = Object.entries(gitStatus.unstaged ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const totalChanges = stagedEntries.length + unstagedEntries.length;

  const runAction = async (fn: () => Promise<void>, refreshDirs?: string[]) => {
    setBusy(true);
    try {
      await fn();
      onRefresh();
      if (refreshDirs) onTreeChanged(refreshDirs);
    } catch (e) {
      toastError("Git action failed", (e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const commit = async () => {
    const msg = message.trim();
    if (!msg) return;
    await runAction(async () => {
      const stageAll = stagedEntries.length === 0;
      const res = await v2.gitCommit(projectId, msg, stageAll);
      setMessage("");
      success("Committed", res.hash ? `${res.hash} — ${msg}` : msg);
    });
  };

  const generateMessage = async () => {
    if (totalChanges === 0 || busy || generating) return;
    setGenerating(true);
    try {
      const res = await v2.gitGenerateCommitMessage(projectId);
      setMessage(res.message);
      requestAnimationFrame(() => {
        const el = textareaRef.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
      });
    } catch (e) {
      toastError("Could not generate commit message", (e as Error).message);
    } finally {
      setGenerating(false);
    }
  };

  const textareaRows = message.includes("\n")
    ? Math.min(6, Math.max(3, message.split("\n").length))
    : 2;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Branch + Refresh */}
      <div className="flex items-center justify-between gap-2 border-b border-[var(--border)]/70 px-2.5 py-1.5 text-[11px]">
        <span className="inline-flex items-center gap-1.5 font-mono text-[var(--foreground)] truncate">
          <GitBranch size={12} className="text-purple-400 shrink-0" />
          <span className="truncate">{gitStatus.branch || "HEAD"}</span>
        </span>
        <button
          type="button"
          onClick={onRefresh}
          title="Refresh Git status"
          className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
        >
          <RefreshCw size={12} className={cn(isFetching && "animate-spin")} />
        </button>
      </div>

      {/* Quick Commit Form */}
      <div className="border-b border-[var(--border)]/70 p-2 space-y-1.5">
        <div className="relative">
          <textarea
            ref={textareaRef}
            rows={textareaRows}
            value={message}
            onChange={(e) => setMessage(e.target.value)}
            onKeyDown={(e) => {
              if ((e.ctrlKey || e.metaKey) && e.key === "Enter" && message.trim() && totalChanges > 0) {
                e.preventDefault();
                void commit();
              }
            }}
            placeholder={
              stagedEntries.length > 0
                ? "Commit staged changes… (Ctrl+Enter)"
                : "Commit all changes… (Ctrl+Enter)"
            }
            className="w-full resize-none rounded-lg border border-[var(--border)] bg-[var(--card)] pl-2 pr-8 py-1.5 text-xs text-[var(--foreground)] placeholder:text-[var(--muted-foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
          />
          <button
            type="button"
            disabled={totalChanges === 0 || busy || generating}
            onClick={() => void generateMessage()}
            title={
              totalChanges === 0
                ? "No changes to summarize"
                : stagedEntries.length > 0
                  ? "Generate commit message from staged changes"
                  : "Generate commit message from all changes"
            }
            aria-label="Generate commit message"
            className={cn(
              "absolute right-1.5 top-1.5 inline-flex h-6 w-6 items-center justify-center rounded-md transition-colors",
              "text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-[var(--primary)]",
              "disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:bg-transparent disabled:hover:text-[var(--muted-foreground)]",
            )}
          >
            {generating ? (
              <Loader2 size={13} className="animate-spin text-[var(--primary)]" />
            ) : (
              <Sparkles size={13} />
            )}
          </button>
        </div>
        <Button
          size="sm"
          className="w-full justify-center"
          disabled={!message.trim() || totalChanges === 0 || busy || generating}
          loading={busy}
          onClick={() => void commit()}
        >
          <GitCommitHorizontal size={13} />
          {stagedEntries.length > 0
            ? `Commit Staged (${stagedEntries.length})`
            : `Commit All (${unstagedEntries.length})`}
        </Button>
      </div>

      {/* Changes List */}
      <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/40">
        {totalChanges === 0 ? (
          <div className="p-6 text-center text-xs text-[var(--muted-foreground)] space-y-1">
            <Check size={18} className="mx-auto text-emerald-400" />
            <p>Working tree clean</p>
          </div>
        ) : (
          <>
            {/* Staged Changes */}
            {stagedEntries.length > 0 && (
              <div className="py-1.5">
                <div className="flex items-center justify-between px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider text-emerald-400">
                  <span>Staged ({stagedEntries.length})</span>
                  <button
                    type="button"
                    disabled={busy}
                    title="Unstage all"
                    onClick={() => void runAction(() => v2.gitUnstage(projectId, { all: true }).then(() => undefined))}
                    className="p-0.5 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <Minus size={11} />
                  </button>
                </div>
                {stagedEntries.map(([path, code]) => (
                  <div
                    key={`staged:${path}`}
                    className="group flex items-center gap-1.5 px-2.5 py-1 text-xs hover:bg-[var(--card-hover)]"
                  >
                    <button
                      type="button"
                      onClick={() => onOpenDiff(path)}
                      title={`Compare ${path} with HEAD`}
                      className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                    >
                      <MaterialFileIcon name={baseName(path)} size={14} />
                      <span className="truncate text-[var(--foreground)]">{baseName(path)}</span>
                      {parentDir(path) && (
                        <span className="truncate text-[10px] text-[var(--muted-foreground)]">
                          {parentDir(path)}
                        </span>
                      )}
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      title="Unstage file"
                      onClick={() =>
                        void runAction(() => v2.gitUnstage(projectId, { paths: [path] }).then(() => undefined))
                      }
                      className="p-0.5 rounded opacity-0 group-hover:opacity-100 hover:bg-[var(--muted)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                    >
                      <Minus size={11} />
                    </button>
                    <span className={cn("font-mono text-[10px] font-semibold shrink-0", BADGE_COLOR[code] ?? "text-amber-400")}>
                      {code}
                    </span>
                  </div>
                ))}
              </div>
            )}

            {/* Unstaged / Untracked Changes */}
            {unstagedEntries.length > 0 && (
              <div className="py-1.5">
                <div className="flex items-center justify-between px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider text-amber-400">
                  <span>Changes ({unstagedEntries.length})</span>
                  <button
                    type="button"
                    disabled={busy}
                    title="Stage all changes"
                    onClick={() => void runAction(() => v2.gitStage(projectId, { all: true }).then(() => undefined))}
                    className="p-0.5 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                  >
                    <Plus size={11} />
                  </button>
                </div>
                {unstagedEntries.map(([path, code]) => (
                  <div
                    key={`unstaged:${path}`}
                    className="group flex items-center gap-1.5 px-2.5 py-1 text-xs hover:bg-[var(--card-hover)]"
                  >
                    <button
                      type="button"
                      onClick={() => onOpenDiff(path)}
                      title={`Compare ${path} with HEAD`}
                      className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
                    >
                      <MaterialFileIcon name={baseName(path)} size={14} />
                      <span className="truncate text-[var(--foreground)]">{baseName(path)}</span>
                      {parentDir(path) && (
                        <span className="truncate text-[10px] text-[var(--muted-foreground)]">
                          {parentDir(path)}
                        </span>
                      )}
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      title={code === "U" ? "Delete untracked file" : "Discard changes"}
                      onClick={() => {
                        if (
                          !window.confirm(
                            code === "U"
                              ? `Delete untracked file ${path}?`
                              : `Discard all uncommitted changes in ${path}?`,
                          )
                        ) {
                          return;
                        }
                        void runAction(
                          () => v2.gitDiscard(projectId, path).then(() => undefined),
                          [parentDir(path)],
                        );
                      }}
                      className="p-0.5 rounded opacity-0 group-hover:opacity-100 hover:bg-red-500/15 text-[var(--muted-foreground)] hover:text-red-400"
                    >
                      <Undo2 size={11} />
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      title="Stage file"
                      onClick={() =>
                        void runAction(() => v2.gitStage(projectId, { paths: [path] }).then(() => undefined))
                      }
                      className="p-0.5 rounded opacity-0 group-hover:opacity-100 hover:bg-[var(--muted)] text-[var(--muted-foreground)] hover:text-emerald-400"
                    >
                      <Plus size={11} />
                    </button>
                    <span className={cn("font-mono text-[10px] font-semibold shrink-0", BADGE_COLOR[code] ?? "text-amber-400")}>
                      {code}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}

