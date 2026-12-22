import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Archive,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  CloudDownload,
  Copy,
  GitBranch,
  GitCommitHorizontal,
  History,
  KeyRound,
  Loader2,
  Minus,
  Play,
  Plus,
  RefreshCw,
  Sparkles,
  Trash2,
  Undo2,
} from "lucide-react";
import {
  ApiError,
  v2,
  type FileGitStatusResponse,
  type GitCommitDetail,
} from "@/api/v2";
import { MaterialFileIcon } from "@/components/projects/MaterialFileIcons";
import { Button } from "@/components/ui/Button";
import { Modal } from "@/components/ui/Modal";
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

type GitSubTab = "changes" | "history" | "stashes";

export function ProjectFilesGitPanel({
  projectId,
  gitStatus,
  isFetching,
  onRefresh,
  onOpenDiff,
  onTreeChanged,
}: Props) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [subTab, setSubTab] = useState<GitSubTab>("changes");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [syncing, setSyncing] = useState<"fetch" | "pull" | "push" | null>(null);
  const [generating, setGenerating] = useState(false);
  const [branchMenuOpen, setBranchMenuOpen] = useState(false);
  const [newBranchName, setNewBranchName] = useState("");
  const [stashMessage, setStashMessage] = useState("");
  const [stashUntracked, setStashUntracked] = useState(true);
  const [commitModal, setCommitModal] = useState<{
    loading: boolean;
    detail?: GitCommitDetail;
    error?: string;
  } | null>(null);
  const [authModalOpen, setAuthModalOpen] = useState(false);
  const [authMode, setAuthMode] = useState<"https" | "ssh">("https");
  const [authHost, setAuthHost] = useState("github.com");
  const [authUsername, setAuthUsername] = useState("");
  const [authToken, setAuthToken] = useState("");
  const [authSaving, setAuthSaving] = useState(false);
  const [sshImportKey, setSshImportKey] = useState("");
  const [sshShowImport, setSshShowImport] = useState(false);
  const [sshCopied, setSshCopied] = useState(false);
  const [pendingSyncAfterAuth, setPendingSyncAfterAuth] = useState<"fetch" | "pull" | "push" | null>(null);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const branchMenuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!branchMenuOpen) return;
    const onDown = (e: MouseEvent) => {
      if (branchMenuRef.current && !branchMenuRef.current.contains(e.target as Node)) {
        setBranchMenuOpen(false);
      }
    };
    window.addEventListener("mousedown", onDown);
    return () => window.removeEventListener("mousedown", onDown);
  }, [branchMenuOpen]);

  const branchesQuery = useQuery({
    queryKey: ["project-git-branches", projectId],
    queryFn: () => v2.gitBranches(projectId),
    enabled: Boolean(gitStatus?.is_git && branchMenuOpen),
    staleTime: 10_000,
  });

  const logQuery = useQuery({
    queryKey: ["project-git-log", projectId],
    queryFn: () => v2.gitLog(projectId, 30),
    enabled: Boolean(gitStatus?.is_git && subTab === "history"),
    staleTime: 5_000,
  });

  const stashesQuery = useQuery({
    queryKey: ["project-git-stashes", projectId],
    queryFn: () => v2.gitStashes(projectId),
    enabled: Boolean(gitStatus?.is_git && subTab === "stashes"),
    staleTime: 5_000,
  });

  const credsQuery = useQuery({
    queryKey: ["sld-git-credentials"],
    queryFn: () => v2.gitCredentials(),
    enabled: authModalOpen,
    staleTime: 5_000,
  });

  const sshKeyQuery = useQuery({
    queryKey: ["sld-git-ssh-key"],
    queryFn: () => v2.gitSSHKey(),
    enabled: authModalOpen,
    staleTime: 5_000,
  });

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
  const ahead = gitStatus.ahead ?? 0;
  const behind = gitStatus.behind ?? 0;
  const hasRemote = Boolean(gitStatus.has_remote);

  const invalidateGit = () => {
    onRefresh();
    void queryClient.invalidateQueries({ queryKey: ["project-git-log", projectId] });
    void queryClient.invalidateQueries({ queryKey: ["project-git-stashes", projectId] });
    void queryClient.invalidateQueries({ queryKey: ["project-git-branches", projectId] });
  };

  const runAction = async (fn: () => Promise<void>, refreshDirs?: string[]) => {
    setBusy(true);
    try {
      await fn();
      invalidateGit();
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
      success("Committed", res.hash ? `${res.hash} — ${msg.split("\n")[0]}` : msg.split("\n")[0]);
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

  const handleSync = async (kind: "fetch" | "pull" | "push") => {
    if (busy || syncing) return;
    setSyncing(kind);
    try {
      if (kind === "fetch") {
        await v2.gitFetch(projectId);
        success("Fetched", "Remote refs updated");
      } else if (kind === "pull") {
        const res = await v2.gitPull(projectId);
        success("Pulled", res.output || "Branch is up to date");
        onTreeChanged([""]);
      } else {
        const res = await v2.gitPush(projectId);
        success("Pushed", res.set_upstream ? "Branch published & pushed" : res.output || "Pushed to remote");
      }
      invalidateGit();
    } catch (e) {
      if (e instanceof ApiError && e.authRequired) {
        setAuthMode(e.protocol === "ssh" ? "ssh" : "https");
        setAuthHost(e.host || "github.com");
        setAuthToken("");
        setPendingSyncAfterAuth(kind);
        setAuthModalOpen(true);
        return;
      }
      toastError(`Git ${kind} failed`, (e as Error).message);
    } finally {
      setSyncing(null);
    }
  };

  const handleSaveGitAuth = async () => {
    const tok = authToken.trim();
    if (!tok) {
      toastError("Token required", "Enter a Personal Access Token for this Git host.");
      return;
    }
    setAuthSaving(true);
    try {
      const saved = await v2.saveGitCredential({
        host: authHost.trim() || "github.com",
        username: authUsername.trim() || undefined,
        token: tok,
      });
      setAuthToken("");
      void queryClient.invalidateQueries({ queryKey: ["sld-git-credentials"] });
      success("Git credentials saved", `Connected ${saved.host} as ${saved.username}`);
      const retryKind = pendingSyncAfterAuth;
      setPendingSyncAfterAuth(null);
      setAuthModalOpen(false);
      if (retryKind) {
        void handleSync(retryKind);
      }
    } catch (e) {
      toastError("Could not save Git credentials", (e as Error).message);
    } finally {
      setAuthSaving(false);
    }
  };

  const handleCheckout = async (branch: string, create = false) => {
    const trimmed = branch.trim();
    if (!trimmed) return;
    setBranchMenuOpen(false);
    await runAction(async () => {
      await v2.gitCheckout(projectId, trimmed, create);
      setNewBranchName("");
      success(create ? "Created branch" : "Switched branch", trimmed);
    }, [""]);
  };

  const openCommitDetail = async (hash: string) => {
    setCommitModal({ loading: true });
    try {
      const detail = await v2.gitCommitDetail(projectId, hash);
      setCommitModal({ loading: false, detail });
    } catch (e) {
      setCommitModal({ loading: false, error: (e as Error).message });
    }
  };

  const handleStash = async (
    action: "push" | "pop" | "apply" | "drop",
    ref?: string,
  ) => {
    if (action === "drop" && !window.confirm(`Drop ${ref || "latest stash"}? This cannot be undone.`)) {
      return;
    }
    await runAction(
      async () => {
        await v2.gitStashAction(projectId, {
          action,
          ref,
          message: action === "push" ? stashMessage.trim() : undefined,
          include_untracked: action === "push" ? stashUntracked : undefined,
        });
        if (action === "push") setStashMessage("");
        success("Stash updated", `git stash ${action}${ref ? ` ${ref}` : ""}`);
      },
      [""],
    );
  };

  const textareaRows = message.includes("\n")
    ? Math.min(6, Math.max(3, message.split("\n").length))
    : 2;

  const isDisabled = busy || syncing !== null;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Branch Switcher + Remote Sync Actions */}
      <div className="flex items-center justify-between gap-1 border-b border-[var(--border)]/70 px-2 py-1.5 text-[11px]">
        <div ref={branchMenuRef} className="relative min-w-0 flex-1">
          <button
            type="button"
            disabled={isDisabled}
            onClick={() => setBranchMenuOpen((v) => !v)}
            title="Switch or create Git branch"
            className="inline-flex max-w-full items-center gap-1 rounded px-1.5 py-0.5 font-mono text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
          >
            <GitBranch size={12} className="text-purple-400 shrink-0" />
            <span className="truncate">{gitStatus.branch || "HEAD"}</span>
            <ChevronDown size={11} className="shrink-0 opacity-60" />
          </button>

          {branchMenuOpen && (
            <div className="absolute left-0 top-full z-50 mt-1 w-60 rounded-lg border border-[var(--border)] bg-[var(--card)] p-2 shadow-2xl space-y-2">
              <div className="flex gap-1">
                <input
                  value={newBranchName}
                  onChange={(e) => setNewBranchName(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && newBranchName.trim()) {
                      e.preventDefault();
                      void handleCheckout(newBranchName, true);
                    }
                  }}
                  placeholder="New branch name…"
                  className="min-w-0 flex-1 rounded border border-[var(--border)] bg-[var(--card)] px-2 py-1 text-[11px] text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
                />
                <button
                  type="button"
                  disabled={!newBranchName.trim() || isDisabled}
                  onClick={() => void handleCheckout(newBranchName, true)}
                  title="Create & checkout branch"
                  className="rounded border border-[var(--border)] bg-[var(--card)] px-2 py-1 text-[11px] font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)] disabled:opacity-40"
                >
                  <Plus size={12} />
                </button>
              </div>
              <div className="max-h-48 overflow-y-auto space-y-0.5">
                {branchesQuery.isLoading ? (
                  <div className="py-3 text-center text-[11px] text-[var(--muted-foreground)]">
                    Loading branches…
                  </div>
                ) : (
                  <>
                    {(branchesQuery.data?.local ?? []).map((b) => (
                      <button
                        key={`local:${b}`}
                        type="button"
                        onClick={() => void handleCheckout(b, false)}
                        className={cn(
                          "flex w-full items-center justify-between rounded px-2 py-1 text-left font-mono text-[11px] hover:bg-[var(--card-hover)]",
                          b === gitStatus.branch
                            ? "bg-[var(--primary)]/10 text-[var(--primary)] font-semibold"
                            : "text-[var(--foreground)]",
                        )}
                      >
                        <span className="truncate">{b}</span>
                        {b === gitStatus.branch && <Check size={11} className="shrink-0" />}
                      </button>
                    ))}
                    {(branchesQuery.data?.remote ?? []).length > 0 && (
                      <>
                        <div className="px-2 pt-1.5 pb-0.5 text-[10px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                          Remote
                        </div>
                        {(branchesQuery.data?.remote ?? []).map((b) => (
                          <button
                            key={`remote:${b}`}
                            type="button"
                            onClick={() => void handleCheckout(b, false)}
                            className="flex w-full items-center justify-between rounded px-2 py-1 text-left font-mono text-[11px] text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-[var(--foreground)]"
                          >
                            <span className="truncate">{b}</span>
                          </button>
                        ))}
                      </>
                    )}
                  </>
                )}
              </div>
            </div>
          )}
        </div>

        <div className="flex items-center gap-0.5 shrink-0">
          {hasRemote && (
            <>
              <button
                type="button"
                disabled={isDisabled}
                onClick={() => void handleSync("fetch")}
                title="Git Fetch (--prune)"
                className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] disabled:opacity-40"
              >
                {syncing === "fetch" ? (
                  <Loader2 size={12} className="animate-spin text-[var(--primary)]" />
                ) : (
                  <CloudDownload size={12} />
                )}
              </button>
              <button
                type="button"
                disabled={isDisabled}
                onClick={() => void handleSync("pull")}
                title={behind > 0 ? `Git Pull (${behind} behind)` : "Git Pull"}
                className={cn(
                  "inline-flex items-center gap-0.5 rounded px-1 py-1 hover:bg-[var(--card-hover)] disabled:opacity-40",
                  behind > 0
                    ? "text-sky-400 font-semibold"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                {syncing === "pull" ? (
                  <Loader2 size={12} className="animate-spin text-[var(--primary)]" />
                ) : (
                  <ArrowDown size={12} />
                )}
                {behind > 0 && <span className="text-[10px] font-mono">{behind}</span>}
              </button>
              <button
                type="button"
                disabled={isDisabled}
                onClick={() => void handleSync("push")}
                title={ahead > 0 ? `Git Push (${ahead} ahead)` : "Git Push"}
                className={cn(
                  "inline-flex items-center gap-0.5 rounded px-1 py-1 hover:bg-[var(--card-hover)] disabled:opacity-40",
                  ahead > 0
                    ? "text-emerald-400 font-semibold"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                {syncing === "push" ? (
                  <Loader2 size={12} className="animate-spin text-[var(--primary)]" />
                ) : (
                  <ArrowUp size={12} />
                )}
                {ahead > 0 && <span className="text-[10px] font-mono">{ahead}</span>}
              </button>
              <button
                type="button"
                disabled={isDisabled}
                onClick={() => {
                  setPendingSyncAfterAuth(null);
                  setAuthModalOpen(true);
                }}
                title="Git Remote Credentials (Personal Access Token)"
                className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] disabled:opacity-40"
              >
                <KeyRound size={12} />
              </button>
            </>
          )}
          <button
            type="button"
            onClick={invalidateGit}
            title="Refresh Git status"
            className="p-1 rounded hover:bg-[var(--card-hover)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
          >
            <RefreshCw size={12} className={cn(isFetching && "animate-spin")} />
          </button>
        </div>
      </div>

      {/* Sub-tabs: Changes / History / Stashes */}
      <div className="grid grid-cols-3 border-b border-[var(--border)]/70 bg-[var(--card)]/40 text-[11px]">
        {(
          [
            { id: "changes", label: "Changes", badge: totalChanges > 0 ? totalChanges : undefined },
            { id: "history", label: "History", icon: History },
            { id: "stashes", label: "Stashes", icon: Archive },
          ] as const
        ).map((tab) => (
          <button
            key={tab.id}
            type="button"
            onClick={() => setSubTab(tab.id)}
            className={cn(
              "flex items-center justify-center gap-1 py-1.5 font-medium border-b-2 transition-colors",
              subTab === tab.id
                ? "border-[var(--primary)] text-[var(--foreground)]"
                : "border-transparent text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
            )}
          >
            <span>{tab.label}</span>
            {"badge" in tab && tab.badge !== undefined && (
              <span className="rounded-full bg-[var(--primary)]/15 px-1.5 text-[10px] font-mono text-[var(--primary)]">
                {tab.badge}
              </span>
            )}
          </button>
        ))}
      </div>

      {subTab === "changes" && (
        <>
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
                disabled={totalChanges === 0 || isDisabled || generating}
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
            <div className="flex items-center gap-1.5">
              <Button
                size="sm"
                className="flex-1 justify-center"
                disabled={!message.trim() || totalChanges === 0 || isDisabled || generating}
                loading={busy}
                onClick={() => void commit()}
              >
                <GitCommitHorizontal size={13} />
                {stagedEntries.length > 0
                  ? `Commit Staged (${stagedEntries.length})`
                  : `Commit All (${unstagedEntries.length})`}
              </Button>
              {totalChanges > 0 && (
                <button
                  type="button"
                  disabled={isDisabled}
                  onClick={() => void handleStash("push")}
                  title="Stash all changes (including untracked)"
                  className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-[var(--border)] bg-[var(--card)] text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-[var(--foreground)] disabled:opacity-40"
                >
                  <Archive size={13} />
                </button>
              )}
            </div>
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
                {stagedEntries.length > 0 && (
                  <div className="py-1.5">
                    <div className="flex items-center justify-between px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider text-emerald-400">
                      <span>Staged ({stagedEntries.length})</span>
                      <button
                        type="button"
                        disabled={isDisabled}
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
                          disabled={isDisabled}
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

                {unstagedEntries.length > 0 && (
                  <div className="py-1.5">
                    <div className="flex items-center justify-between px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider text-amber-400">
                      <span>Changes ({unstagedEntries.length})</span>
                      <button
                        type="button"
                        disabled={isDisabled}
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
                          disabled={isDisabled}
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
                          disabled={isDisabled}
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
        </>
      )}

      {subTab === "history" && (
        <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/40">
          {logQuery.isLoading ? (
            <div className="flex justify-center py-8">
              <Loader2 size={16} className="animate-spin text-[var(--muted-foreground)]" />
            </div>
          ) : (logQuery.data?.commits ?? []).length === 0 ? (
            <div className="p-6 text-center text-xs text-[var(--muted-foreground)]">
              No commits yet
            </div>
          ) : (
            (logQuery.data?.commits ?? []).map((c) => (
              <button
                key={c.hash}
                type="button"
                onClick={() => void openCommitDetail(c.hash)}
                className="w-full px-2.5 py-2 text-left hover:bg-[var(--card-hover)] transition-colors space-y-0.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate text-xs font-medium text-[var(--foreground)]">
                    {c.subject}
                  </span>
                  <span className="shrink-0 font-mono text-[10px] text-[var(--primary)]">
                    {c.short_hash}
                  </span>
                </div>
                <div className="flex items-center justify-between text-[10px] text-[var(--muted-foreground)]">
                  <span className="truncate">{c.author}</span>
                  <span className="shrink-0">{c.relative_date}</span>
                </div>
              </button>
            ))
          )}
        </div>
      )}

      {subTab === "stashes" && (
        <div className="flex min-h-0 flex-1 flex-col">
          <div className="border-b border-[var(--border)]/70 p-2 space-y-1.5">
            <input
              value={stashMessage}
              onChange={(e) => setStashMessage(e.target.value)}
              placeholder="Optional stash message…"
              className="w-full rounded-lg border border-[var(--border)] bg-[var(--card)] px-2 py-1 text-xs text-[var(--foreground)] placeholder:text-[var(--muted-foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
            />
            <div className="flex items-center justify-between gap-2">
              <label className="inline-flex items-center gap-1.5 text-[11px] text-[var(--muted-foreground)] select-none cursor-pointer">
                <input
                  type="checkbox"
                  checked={stashUntracked}
                  onChange={(e) => setStashUntracked(e.target.checked)}
                  className="rounded border-[var(--border)]"
                />
                Include untracked
              </label>
              <Button
                size="sm"
                variant="secondary"
                disabled={totalChanges === 0 || isDisabled}
                onClick={() => void handleStash("push")}
              >
                <Archive size={12} />
                Stash
              </Button>
            </div>
          </div>
          <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/40">
            {stashesQuery.isLoading ? (
              <div className="flex justify-center py-8">
                <Loader2 size={16} className="animate-spin text-[var(--muted-foreground)]" />
              </div>
            ) : (stashesQuery.data?.stashes ?? []).length === 0 ? (
              <div className="p-6 text-center text-xs text-[var(--muted-foreground)]">
                No saved stashes
              </div>
            ) : (
              (stashesQuery.data?.stashes ?? []).map((st) => (
                <div
                  key={st.ref}
                  className="px-2.5 py-2 space-y-1 hover:bg-[var(--card-hover)]"
                >
                  <div className="flex items-center justify-between gap-1.5">
                    <span className="font-mono text-[10px] font-semibold text-purple-400">
                      {st.ref}
                    </span>
                    <span className="text-[10px] text-[var(--muted-foreground)]">
                      {st.relative_date}
                    </span>
                  </div>
                  <p className="text-xs text-[var(--foreground)] truncate" title={st.message}>
                    {st.message}
                  </p>
                  <div className="flex items-center gap-1 pt-0.5">
                    <button
                      type="button"
                      disabled={isDisabled}
                      onClick={() => void handleStash("pop", st.ref)}
                      title="Pop stash (apply and remove)"
                      className="inline-flex items-center gap-1 rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 text-[10px] text-emerald-400 hover:bg-emerald-500/10"
                    >
                      <Play size={10} /> Pop
                    </button>
                    <button
                      type="button"
                      disabled={isDisabled}
                      onClick={() => void handleStash("apply", st.ref)}
                      title="Apply stash (keep in list)"
                      className="inline-flex items-center gap-1 rounded border border-[var(--border)] bg-[var(--card)] px-1.5 py-0.5 text-[10px] text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                    >
                      Apply
                    </button>
                    <button
                      type="button"
                      disabled={isDisabled}
                      onClick={() => void handleStash("drop", st.ref)}
                      title="Drop stash permanently"
                      className="ml-auto inline-flex items-center rounded p-1 text-[var(--muted-foreground)] hover:bg-red-500/15 hover:text-red-400"
                    >
                      <Trash2 size={11} />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {/* Git Remote Credentials Modal */}
      <Modal
        isOpen={authModalOpen}
        onClose={() => {
          if (!authSaving) {
            setAuthModalOpen(false);
            setPendingSyncAfterAuth(null);
          }
        }}
        title="Git Remote Authentication"
        size="md"
      >
        <div className="space-y-3 text-xs">
          <div className="grid grid-cols-2 rounded-lg border border-[var(--border)] bg-[var(--background)] p-0.5">
            <button
              type="button"
              onClick={() => setAuthMode("https")}
              className={cn(
                "rounded-md py-1.5 text-xs font-medium transition-colors",
                authMode === "https"
                  ? "bg-[var(--primary)] text-white"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              HTTPS Token (PAT)
            </button>
            <button
              type="button"
              onClick={() => setAuthMode("ssh")}
              className={cn(
                "rounded-md py-1.5 text-xs font-medium transition-colors",
                authMode === "ssh"
                  ? "bg-[var(--primary)] text-white"
                  : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
              )}
            >
              SSH Key (git@…)
            </button>
          </div>

          {authMode === "https" ? (
            <>
              <p className="text-[var(--muted-foreground)] leading-relaxed">
                For <code className="font-mono">https://</code> remotes, save a Personal Access Token with{" "}
                <strong className="text-[var(--foreground)]">Contents: Read &amp; write</strong>. Stored in
                SLD&apos;s state volume (mode <code className="font-mono">0600</code>) and never sent back.
              </p>
              <div className="space-y-2">
                <label className="block space-y-1">
                  <span className="text-[11px] font-medium text-[var(--foreground)]">Git Host</span>
                  <input
                    value={authHost}
                    onChange={(e) => setAuthHost(e.target.value)}
                    placeholder="github.com"
                    className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 text-xs text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
                  />
                </label>
                <label className="block space-y-1">
                  <span className="text-[11px] font-medium text-[var(--foreground)]">
                    Username <span className="text-[var(--muted-foreground)]">(optional for GitHub PAT)</span>
                  </span>
                  <input
                    value={authUsername}
                    onChange={(e) => setAuthUsername(e.target.value)}
                    placeholder="x-access-token"
                    className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 text-xs text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
                  />
                </label>
                <label className="block space-y-1">
                  <span className="flex items-center justify-between text-[11px] font-medium text-[var(--foreground)]">
                    <span>Personal Access Token</span>
                    <a
                      href="https://github.com/settings/tokens?type=beta"
                      target="_blank"
                      rel="noreferrer"
                      className="text-[10px] font-normal text-[var(--primary)] hover:underline"
                    >
                      Create GitHub token ↗
                    </a>
                  </span>
                  <input
                    type="password"
                    value={authToken}
                    onChange={(e) => setAuthToken(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" && authToken.trim()) {
                        e.preventDefault();
                        void handleSaveGitAuth();
                      }
                    }}
                    placeholder="ghp_… / github_pat_…"
                    className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-2.5 py-1.5 font-mono text-xs text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
                  />
                </label>
              </div>

              {(credsQuery.data?.credentials ?? []).length > 0 && (
                <div className="space-y-1 pt-1 border-t border-[var(--border)]/60">
                  <div className="text-[10px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                    Saved Hosts
                  </div>
                  <div className="divide-y divide-[var(--border)]/40 rounded-lg border border-[var(--border)] bg-[var(--background)]/50">
                    {(credsQuery.data?.credentials ?? []).map((c) => (
                      <div key={c.host} className="flex items-center justify-between px-2.5 py-1.5">
                        <span className="font-mono text-[11px] text-[var(--foreground)]">
                          {c.host} <span className="text-[var(--muted-foreground)]">({c.username})</span>
                        </span>
                        <button
                          type="button"
                          onClick={async () => {
                            try {
                              await v2.deleteGitCredential(c.host);
                              void queryClient.invalidateQueries({ queryKey: ["sld-git-credentials"] });
                              success("Removed credentials", c.host);
                            } catch (e) {
                              toastError("Could not remove credentials", (e as Error).message);
                            }
                          }}
                          title="Remove saved credentials"
                          className="p-1 rounded text-[var(--muted-foreground)] hover:bg-red-500/15 hover:text-red-400"
                        >
                          <Trash2 size={12} />
                        </button>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              <div className="flex justify-end gap-2 pt-1">
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={authSaving}
                  onClick={() => {
                    setAuthModalOpen(false);
                    setPendingSyncAfterAuth(null);
                  }}
                >
                  Cancel
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  loading={authSaving}
                  disabled={!authToken.trim()}
                  onClick={() => void handleSaveGitAuth()}
                >
                  <KeyRound size={12} />
                  {pendingSyncAfterAuth ? `Save & ${pendingSyncAfterAuth}` : "Save Token"}
                </Button>
              </div>
            </>
          ) : (
            <div className="space-y-3">
              <p className="text-[var(--muted-foreground)] leading-relaxed">
                For <code className="font-mono">git@github.com:…</code> remotes, generate an Ed25519 SSH
                keypair inside SLD and add the public key to your Git provider (or import an existing
                private key).
              </p>

              {sshKeyQuery.data?.exists ? (
                <div className="space-y-2 rounded-lg border border-[var(--border)] bg-[var(--background)]/60 p-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold text-emerald-400">Managed SSH Key Active</span>
                    <a
                      href="https://github.com/settings/ssh/new"
                      target="_blank"
                      rel="noreferrer"
                      className="text-[10px] text-[var(--primary)] hover:underline"
                    >
                      Add to GitHub ↗
                    </a>
                  </div>
                  {sshKeyQuery.data.fingerprint && (
                    <div className="font-mono text-[10px] text-[var(--muted-foreground)] truncate">
                      {sshKeyQuery.data.fingerprint}
                    </div>
                  )}
                  {sshKeyQuery.data.public_key && (
                    <div className="space-y-1.5">
                      <textarea
                        readOnly
                        rows={3}
                        value={sshKeyQuery.data.public_key}
                        className="w-full resize-none rounded border border-[var(--border)] bg-[var(--card)] p-2 font-mono text-[10px] text-[var(--foreground)]"
                      />
                      <div className="flex items-center gap-2">
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={async () => {
                            try {
                              await navigator.clipboard.writeText(sshKeyQuery.data?.public_key || "");
                              setSshCopied(true);
                              setTimeout(() => setSshCopied(false), 1800);
                            } catch {
                              toastError("Copy failed", "Select and copy the public key manually.");
                            }
                          }}
                        >
                          {sshCopied ? <Check size={12} className="text-emerald-400" /> : <Copy size={12} />}
                          {sshCopied ? "Copied!" : "Copy Public Key"}
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          disabled={authSaving}
                          onClick={async () => {
                            if (!window.confirm("Delete SLD's managed SSH key?")) return;
                            setAuthSaving(true);
                            try {
                              await v2.deleteGitSSHKey();
                              void queryClient.invalidateQueries({ queryKey: ["sld-git-ssh-key"] });
                              success("SSH key deleted");
                            } catch (e) {
                              toastError("Could not delete SSH key", (e as Error).message);
                            } finally {
                              setAuthSaving(false);
                            }
                          }}
                        >
                          <Trash2 size={12} className="text-red-400" />
                          Delete
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              ) : (
                <div className="space-y-2">
                  <div className="flex flex-wrap gap-2">
                    <Button
                      size="sm"
                      variant="primary"
                      loading={authSaving}
                      onClick={async () => {
                        setAuthSaving(true);
                        try {
                          await v2.saveGitSSHKey({ action: "generate", comment: "sld@local" });
                          void queryClient.invalidateQueries({ queryKey: ["sld-git-ssh-key"] });
                          success("SSH key generated", "Copy the public key and add it to GitHub/GitLab.");
                        } catch (e) {
                          toastError("Could not generate SSH key", (e as Error).message);
                        } finally {
                          setAuthSaving(false);
                        }
                      }}
                    >
                      <KeyRound size={12} /> Generate Ed25519 Key
                    </Button>
                    <Button
                      size="sm"
                      variant="secondary"
                      onClick={() => setSshShowImport((v) => !v)}
                    >
                      {sshShowImport ? "Hide Import" : "Import Private Key"}
                    </Button>
                  </div>
                  {sshShowImport && (
                    <div className="space-y-2 pt-1">
                      <textarea
                        rows={4}
                        value={sshImportKey}
                        onChange={(e) => setSshImportKey(e.target.value)}
                        placeholder="-----BEGIN OPENSSH PRIVATE KEY-----&#10;…"
                        className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] p-2 font-mono text-[10px] text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
                      />
                      <Button
                        size="sm"
                        variant="primary"
                        loading={authSaving}
                        disabled={!sshImportKey.trim()}
                        onClick={async () => {
                          setAuthSaving(true);
                          try {
                            await v2.saveGitSSHKey({ action: "import", private_key: sshImportKey });
                            setSshImportKey("");
                            setSshShowImport(false);
                            void queryClient.invalidateQueries({ queryKey: ["sld-git-ssh-key"] });
                            success("SSH key imported");
                          } catch (e) {
                            toastError("Could not import SSH key", (e as Error).message);
                          } finally {
                            setAuthSaving(false);
                          }
                        }}
                      >
                        Save Private Key
                      </Button>
                    </div>
                  )}
                </div>
              )}

              <div className="flex justify-end gap-2 pt-1">
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => {
                    setAuthModalOpen(false);
                    setPendingSyncAfterAuth(null);
                  }}
                >
                  Close
                </Button>
                {pendingSyncAfterAuth && sshKeyQuery.data?.exists && (
                  <Button
                    size="sm"
                    variant="primary"
                    onClick={() => {
                      const retry = pendingSyncAfterAuth;
                      setPendingSyncAfterAuth(null);
                      setAuthModalOpen(false);
                      void handleSync(retry);
                    }}
                  >
                    Retry {pendingSyncAfterAuth}
                  </Button>
                )}
              </div>
            </div>
          )}
        </div>
      </Modal>

      {/* Commit Detail Modal */}
      <Modal
        isOpen={commitModal !== null}
        onClose={() => setCommitModal(null)}
        title={
          commitModal?.detail
            ? `${commitModal.detail.short_hash} — ${commitModal.detail.subject}`
            : "Commit Details"
        }
        size="xl"
      >
        {commitModal?.loading ? (
          <div className="flex justify-center py-10">
            <Loader2 size={20} className="animate-spin text-[var(--muted-foreground)]" />
          </div>
        ) : commitModal?.error ? (
          <div className="rounded-lg border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-400">
            {commitModal.error}
          </div>
        ) : commitModal?.detail ? (
          <div className="space-y-3 text-xs">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[var(--muted-foreground)]">
              <span>
                Author: <strong className="text-[var(--foreground)]">{commitModal.detail.author}</strong>
              </span>
              <span>{commitModal.detail.relative_date}</span>
              <span className="font-mono">{commitModal.detail.hash}</span>
            </div>
            {commitModal.detail.body && (
              <pre className="whitespace-pre-wrap rounded-lg border border-[var(--border)] bg-[var(--card)] p-2.5 text-xs text-[var(--foreground)]">
                {commitModal.detail.body}
              </pre>
            )}
            {commitModal.detail.files.length > 0 && (
              <div className="space-y-1">
                <div className="text-[10px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                  Changed Files ({commitModal.detail.files.length})
                </div>
                <div className="max-h-32 overflow-y-auto rounded-lg border border-[var(--border)] bg-[var(--card)] divide-y divide-[var(--border)]/40">
                  {commitModal.detail.files.map((f) => (
                    <div key={`${f.status}:${f.path}`} className="flex items-center gap-2 px-2.5 py-1 font-mono text-[11px]">
                      <span className={cn("font-semibold w-3", BADGE_COLOR[f.status] ?? "text-amber-400")}>
                        {f.status}
                      </span>
                      <span className="truncate text-[var(--foreground)]">{f.path}</span>
                    </div>
                  ))}
                </div>
              </div>
            )}
            <div className="space-y-1">
              <div className="flex items-center justify-between text-[10px] font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
                <span>Patch Diff</span>
                {commitModal.detail.truncated && (
                  <span className="text-amber-400">Truncated to 128 KB</span>
                )}
              </div>
              <pre className="max-h-80 overflow-auto rounded-lg border border-[var(--border)] bg-[var(--card)] p-2.5 font-mono text-[11px] leading-relaxed">
                {commitModal.detail.diff.split("\n").map((line, i) => (
                  <div
                    key={i}
                    className={cn(
                      line.startsWith("+") && !line.startsWith("+++")
                        ? "bg-emerald-500/10 text-emerald-400"
                        : line.startsWith("-") && !line.startsWith("---")
                          ? "bg-red-500/10 text-red-400"
                          : line.startsWith("@@")
                            ? "text-sky-400"
                            : "text-[var(--foreground)]",
                    )}
                  >
                    {line || " "}
                  </div>
                ))}
              </pre>
            </div>
          </div>
        ) : null}
      </Modal>
    </div>
  );
}
