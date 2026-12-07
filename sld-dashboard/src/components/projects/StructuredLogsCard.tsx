import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertCircle,
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileText,
  Info,
  RefreshCw,
  Search,
  Trash2,
} from "lucide-react";
import { v2, type ProjectView, type StructuredLogEntry } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const levelStyle: Record<string, string> = {
  error: "border-red-500/40 bg-red-500/10 text-red-300",
  warning: "border-amber-500/40 bg-amber-500/10 text-amber-300",
  info: "border-blue-500/40 bg-blue-500/10 text-blue-300",
  debug: "border-slate-500/40 bg-slate-500/10 text-slate-300",
};

export function StructuredLogsCard({ project }: { project: ProjectView }) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [selectedFile, setSelectedFile] = useState("");
  const [level, setLevel] = useState<string>("all");
  const [search, setSearch] = useState("");
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [truncating, setTruncating] = useState(false);

  const { data, isLoading, refetch, isFetching } = useQuery({
    queryKey: ["v2", "project", project.id, "app-logs", selectedFile, level],
    queryFn: () =>
      v2.projectAppLogs(project.id, {
        file: selectedFile || undefined,
        level: level === "all" ? undefined : level,
      }),
    refetchInterval: 5000,
  });

  const files = data?.files ?? [];
  const activeFile = selectedFile || data?.selected_file || "";
  const counts = data?.counts ?? { error: 0, warning: 0, info: 0, debug: 0 };

  const entries = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = data?.entries ?? [];
    if (!q) return list;
    return list.filter((e) =>
      [e.message, e.exception ?? "", e.channel ?? "", e.file ?? "", e.raw ?? ""]
        .join(" ")
        .toLowerCase()
        .includes(q),
    );
  }, [data?.entries, search]);

  const openInEditor = async (path: string, line?: number) => {
    try {
      const res = await fetch("/api/system/open-editor", {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-SLD-Request": "1" },
        body: JSON.stringify({ path, line: line || 0, project: project.id }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(body.error || res.statusText);
      }
      if (body.url) {
        window.location.href = body.url;
      }
      success("Opened in editor", line ? `${path}:${line}` : path);
    } catch (e) {
      toastError("Could not open in IDE", (e as Error).message);
    }
  };

  const truncate = async () => {
    if (!activeFile) return;
    setTruncating(true);
    try {
      await v2.truncateProjectAppLog(project.id, activeFile);
      success("Log cleared", activeFile);
      queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id, "app-logs"] });
    } catch (e) {
      toastError("Could not clear log", (e as Error).message);
    } finally {
      setTruncating(false);
    }
  };

  const renderLevelIcon = (lvl: StructuredLogEntry["level"]) => {
    if (lvl === "error") return <AlertCircle size={13} className="text-red-400 shrink-0" />;
    if (lvl === "warning") return <AlertTriangle size={13} className="text-amber-400 shrink-0" />;
    return <Info size={13} className="text-blue-400 shrink-0" />;
  };

  return (
    <div className="mb-4 rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold text-[var(--foreground)] flex items-center gap-2">
            <FileText size={15} className="text-rose-400" />
            Structured Framework Log Viewer
          </h3>
          <p className="text-xs text-[var(--muted-foreground)]">
            Parses Laravel (<code className="font-mono">storage/logs/*.log</code>), Symfony, Rails &amp; JSON logs with
            stack traces and 1-click IDE jump.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {files.length > 0 && (
            <select
              value={activeFile}
              onChange={(e) => setSelectedFile(e.target.value)}
              className="h-8 rounded-lg border border-[var(--border)] bg-[var(--background)] px-2 text-xs font-mono"
            >
              {files.map((f) => (
                <option key={f.path} value={f.path}>
                  {f.path} ({(f.size / 1024).toFixed(1)} KB)
                </option>
              ))}
            </select>
          )}
          <Button size="sm" variant="ghost" onClick={() => refetch()} disabled={isFetching}>
            <RefreshCw size={12} className={isFetching ? "animate-spin" : ""} /> Refresh
          </Button>
          {activeFile && (
            <Button size="sm" variant="ghost" onClick={truncate} loading={truncating} className="text-red-400">
              <Trash2 size={12} /> Clear Log
            </Button>
          )}
        </div>
      </div>

      {files.length === 0 ? (
        <p className="text-xs text-[var(--muted-foreground)] py-2">
          {isLoading
            ? "Scanning project log directories…"
            : "No framework log files found yet (checked storage/logs, var/log, logs, log)."}
        </p>
      ) : (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              {(
                [
                  ["all", `All (${counts.error + counts.warning + counts.info + counts.debug})`],
                  ["error", `Errors (${counts.error})`],
                  ["warning", `Warnings (${counts.warning})`],
                  ["info", `Info (${counts.info})`],
                  ["debug", `Debug (${counts.debug})`],
                ] as const
              ).map(([k, lbl]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setLevel(k)}
                  className={cn(
                    "px-2.5 py-1 rounded-full border text-[11px] font-medium transition-colors",
                    level === k
                      ? "border-[var(--primary)] bg-[var(--primary)]/15 text-[var(--foreground)]"
                      : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                  )}
                >
                  {lbl}
                </button>
              ))}
            </div>

            <div className="relative">
              <Search size={12} className="absolute left-2.5 top-2 text-[var(--muted-foreground)]" />
              <input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Filter exceptions or stack traces…"
                className="h-7 w-60 rounded-lg border border-[var(--border)] bg-[var(--background)] pl-7 pr-2.5 text-xs"
              />
            </div>
          </div>

          <div className="space-y-2 max-h-[28rem] overflow-y-auto pr-1">
            {entries.length === 0 ? (
              <p className="text-xs text-[var(--muted-foreground)] py-4 text-center">
                No log entries match this filter.
              </p>
            ) : (
              entries.map((entry) => {
                const isOpen = expandedId === entry.id;
                const jumpFile = entry.workspace_file || entry.file;
                return (
                  <div
                    key={entry.id}
                    className="rounded-lg border border-[var(--border)] bg-[var(--background)] overflow-hidden"
                  >
                    <div
                      role="button"
                      tabIndex={0}
                      onClick={() => setExpandedId(isOpen ? null : entry.id)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") setExpandedId(isOpen ? null : entry.id);
                      }}
                      className="px-3 py-2 flex items-start justify-between gap-2 hover:bg-[var(--card-hover)] cursor-pointer"
                    >
                      <div className="flex items-start gap-2 min-w-0">
                        {isOpen ? (
                          <ChevronDown size={14} className="mt-0.5 shrink-0 opacity-70" />
                        ) : (
                          <ChevronRight size={14} className="mt-0.5 shrink-0 opacity-70" />
                        )}
                        {renderLevelIcon(entry.level)}
                        <div className="min-w-0">
                          <p className="text-xs font-medium text-[var(--foreground)] break-words">
                            {entry.message}
                          </p>
                          <div className="flex flex-wrap items-center gap-2 mt-0.5 text-[11px] text-[var(--muted-foreground)]">
                            {entry.timestamp && <span className="font-mono">{entry.timestamp}</span>}
                            {entry.channel && (
                              <span className="px-1.5 py-0.2 rounded bg-[var(--muted)] font-mono text-[10px]">
                                {entry.channel}
                              </span>
                            )}
                            {entry.stack_frames && entry.stack_frames.length > 0 && (
                              <span>{entry.stack_frames.length} stack frames</span>
                            )}
                            {jumpFile && (
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  openInEditor(jumpFile, entry.line);
                                }}
                                className="inline-flex items-center gap-1 text-blue-400 hover:underline font-mono"
                              >
                                {entry.file || jumpFile}
                                {entry.line ? `:${entry.line}` : ""}
                                <ExternalLink size={10} />
                              </button>
                            )}
                          </div>
                        </div>
                      </div>
                      <span
                        className={cn(
                          "px-2 py-0.5 rounded-full border text-[10px] font-semibold uppercase shrink-0",
                          levelStyle[entry.level] || levelStyle.info,
                        )}
                      >
                        {entry.level}
                      </span>
                    </div>

                    {isOpen && (
                      <div className="border-t border-[var(--border)] p-3 space-y-2.5 bg-[var(--card)]/40">
                        {entry.stack_frames && entry.stack_frames.length > 0 && (
                          <div className="space-y-1">
                            <p className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
                              Stack Trace
                            </p>
                            <div className="rounded border border-[var(--border)] bg-[var(--background)] divide-y divide-[var(--border)]/60">
                              {entry.stack_frames.map((frame) => {
                                const isVendor = frame.file.includes("/vendor/") || frame.file.includes("\\vendor\\");
                                return (
                                  <div
                                    key={`${entry.id}-${frame.index}`}
                                    className={cn(
                                      "px-2.5 py-1.5 flex items-center justify-between gap-2 text-[11px] font-mono",
                                      isVendor ? "opacity-60" : "text-[var(--foreground)]",
                                    )}
                                  >
                                    <div className="min-w-0 truncate">
                                      <span className="text-[var(--muted-foreground)] mr-1.5">#{frame.index}</span>
                                      <span className="text-sky-300">{frame.call || "(call)"}</span>
                                    </div>
                                    <button
                                      type="button"
                                      onClick={() => openInEditor(frame.workspace_file || frame.file, frame.line)}
                                      className="inline-flex items-center gap-1 text-blue-400 hover:underline shrink-0"
                                    >
                                      {frame.file}
                                      {frame.line ? `:${frame.line}` : ""}
                                      <ExternalLink size={10} />
                                    </button>
                                  </div>
                                );
                              })}
                            </div>
                          </div>
                        )}
                        {entry.raw && (
                          <pre className="rounded border border-[var(--border)] bg-[var(--background)] p-2.5 text-[11px] font-mono whitespace-pre-wrap break-all max-h-64 overflow-y-auto text-[var(--muted-foreground)]">
                            {entry.raw}
                          </pre>
                        )}
                      </div>
                    )}
                  </div>
                );
              })
            )}
          </div>
        </>
      )}
    </div>
  );
}

