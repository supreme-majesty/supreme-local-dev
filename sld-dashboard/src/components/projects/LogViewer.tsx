import { useEffect, useMemo, useRef, useState } from "react";
import { Pause, Play, RefreshCw, Search, X } from "lucide-react";
import { v2, type ProjectView } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { cn } from "@/lib/utils";

interface Props {
  project: ProjectView;
  onClose: () => void;
}

const MAX_CHARS = 400_000; // keep the browser responsive on chatty containers
const ERROR_RE = /\b(error|exception|fatal|panic|traceback|uncaught|critical|sqlstate\[)\b/i;
const WARN_RE = /\b(warn|warning|deprecated|notice)\b/i;

const TAG_COLORS = [
  "text-sky-400",
  "text-emerald-400",
  "text-violet-400",
  "text-amber-400",
  "text-pink-400",
  "text-cyan-400",
];

function tagColor(tag: string): string {
  let h = 0;
  for (let i = 0; i < tag.length; i++) h = (h * 31 + tag.charCodeAt(i)) >>> 0;
  return TAG_COLORS[h % TAG_COLORS.length];
}

/** Shows (and follows) single-container or merged multi-container logs with live search & severity filters. */
export function LogViewer({ project, onClose }: Props) {
  const targets = (project.services ?? []).map((s) =>
    !s.service.startsWith("worker-") && s.app && s.service !== "nginx" ? s.app : s.service,
  );
  const unique = Array.from(new Set(targets.length ? targets : (project.apps ?? []).map((a) => a.name)));
  const canMerge = (project.services?.length ?? 0) > 1;
  const [target, setTarget] = useState(canMerge ? "all" : (unique[0] ?? ""));
  const [follow, setFollow] = useState(true);
  const [text, setText] = useState("");
  const [container, setContainer] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [severity, setSeverity] = useState<"all" | "error" | "warn">("all");
  const [reloadKey, setReloadKey] = useState(0);
  const bottom = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const abort = new AbortController();
    queueMicrotask(() => {
      if (abort.signal.aborted) return;
      setText("");
      setError("");
    });
    v2.logs(
      project.id,
      { target, tail: 300, follow, signal: abort.signal },
      (chunk) => setText((prev) => (prev + chunk).slice(-MAX_CHARS)),
    )
      .then(setContainer)
      .catch((e: Error) => {
        if (e.name !== "AbortError") setError(e.message);
      });
    return () => abort.abort();
  }, [project.id, target, follow, reloadKey]);

  const lines = useMemo(() => {
    if (!text) return [];
    const q = search.trim().toLowerCase();
    return text
      .split("\n")
      .filter((line) => {
        if (!line) return false;
        if (severity === "error" && !ERROR_RE.test(line)) return false;
        if (severity === "warn" && !WARN_RE.test(line) && !ERROR_RE.test(line)) return false;
        if (q && !line.toLowerCase().includes(q)) return false;
        return true;
      });
  }, [text, search, severity]);

  useEffect(() => {
    if (follow) bottom.current?.scrollIntoView({ block: "end" });
  }, [lines.length, follow]);

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] overflow-hidden">
      <div className="flex flex-wrap items-center gap-2 justify-between px-4 py-2 border-b border-[var(--border)]">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="font-medium text-[var(--foreground)]">Logs · {project.name}</span>
          <select
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 text-xs text-[var(--foreground)]"
            aria-label="Container"
          >
            {canMerge && <option value="all">All containers (merged)</option>}
            {unique.map((t) => (
              <option key={t} value={t}>
                {t}
              </option>
            ))}
          </select>
          {container && <span className="text-xs text-[var(--muted-foreground)]">{container}</span>}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <div className="relative">
            <Search size={12} className="absolute left-2 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Filter logs…"
              className="h-7 w-40 pl-6 pr-2 rounded-md border border-[var(--border)] bg-[var(--background)] text-xs text-[var(--foreground)]"
            />
          </div>
          <div className="flex items-center rounded-md border border-[var(--border)] bg-[var(--background)] p-0.5 text-[11px]">
            {(["all", "error", "warn"] as const).map((lvl) => (
              <button
                key={lvl}
                type="button"
                onClick={() => setSeverity(lvl)}
                className={cn(
                  "px-2 py-0.5 rounded capitalize transition-colors",
                  severity === lvl
                    ? lvl === "error"
                      ? "bg-red-500/20 text-red-400"
                      : lvl === "warn"
                        ? "bg-amber-500/20 text-amber-400"
                        : "bg-[var(--primary)] text-[var(--primary-foreground)]"
                    : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                {lvl === "all" ? "All" : lvl === "error" ? "Errors" : "Warn+"}
              </button>
            ))}
          </div>
          <Button size="sm" variant="ghost" onClick={() => setFollow((f) => !f)} title={follow ? "Pause" : "Follow"}>
            {follow ? <Pause size={14} /> : <Play size={14} />}
            {follow ? "Pause" : "Follow"}
          </Button>
          <Button size="sm" variant="ghost" onClick={() => setReloadKey((k) => k + 1)} title="Reload">
            <RefreshCw size={14} />
          </Button>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label="Close logs">
            <X size={14} />
          </Button>
        </div>
      </div>

      <div className="h-96 overflow-auto p-4 text-xs leading-relaxed font-mono terminal bg-slate-950 text-slate-200 space-y-0.5">
        {error ? (
          <span className="text-red-400">{error}</span>
        ) : lines.length === 0 ? (
          <span className="text-slate-500">
            {text ? "No log lines match the current filter." : "No output yet."}
          </span>
        ) : (
          lines.map((line, i) => {
            const match = target === "all" ? /^(\[[^\]]+\])\s?(.*)$/.exec(line) : null;
            const isErr = ERROR_RE.test(line);
            const isWarn = !isErr && WARN_RE.test(line);
            return (
              <div
                key={i}
                className={cn(
                  "whitespace-pre-wrap break-words",
                  isErr ? "text-red-300" : isWarn ? "text-amber-300" : "text-slate-200",
                )}
              >
                {match ? (
                  <>
                    <span className={cn("font-semibold mr-1.5", tagColor(match[1]))}>{match[1]}</span>
                    <span>{match[2]}</span>
                  </>
                ) : (
                  line
                )}
              </div>
            );
          })
        )}
        <div ref={bottom} />
      </div>
    </div>
  );
}
