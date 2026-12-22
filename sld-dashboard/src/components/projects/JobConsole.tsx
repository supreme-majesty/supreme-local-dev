import { useEffect, useRef, useState } from "react";
import { CheckCircle2, Loader2, X, XCircle } from "lucide-react";
import { v2, type JobProgress, type JobView } from "@/api/v2";
import { cn } from "@/lib/utils";

interface Props {
  jobId: string;
  title: string;
  onClose: () => void;
  onFinished?: (job: JobView) => void;
}

function formatSize(bytes: number): string {
  if (bytes >= 1 << 30) return `${(bytes / (1 << 30)).toFixed(1)} GB`;
  if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)} MB`;
  return `${Math.ceil(bytes / 1024)} KB`;
}

function ProgressRow({ progress }: { progress: JobProgress }) {
  const { item, done, total, bytes } = progress;
  // Files can appear while copying, so never claim more than 100%.
  const percent = total ? Math.min(100, Math.floor((done / total) * 100)) : undefined;
  return (
    <div className="px-4 py-2 border-b border-[var(--border)] text-xs text-[var(--muted-foreground)] space-y-1.5">
      <div className="flex items-center justify-between gap-4">
        <span className="truncate font-mono text-[var(--foreground)]" title={item}>
          {item}
        </span>
        <span className="shrink-0 tabular-nums">
          {done.toLocaleString()}
          {total ? ` / ${total.toLocaleString()}` : ""} files · {formatSize(bytes)}
          {percent !== undefined ? ` · ${percent}%` : " · counting…"}
        </span>
      </div>
      <div
        role="progressbar"
        aria-label="Job progress"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        className="h-1.5 rounded-full bg-slate-500/20 overflow-hidden"
      >
        <div
          className={cn("h-full rounded-full bg-blue-400 transition-[width]", percent === undefined && "w-full opacity-40 animate-pulse")}
          style={percent === undefined ? undefined : { width: `${percent}%` }}
        />
      </div>
    </div>
  );
}

/** Streams a background job's output live, like a terminal. */
export function JobConsole({ jobId, title, onClose, onFinished }: Props) {
  const [output, setOutput] = useState("");
  const [job, setJob] = useState<JobView | null>(null);
  const [progress, setProgress] = useState<JobProgress | null>(null);
  const bottom = useRef<HTMLDivElement>(null);
  const finished = useRef(onFinished);
  useEffect(() => {
    finished.current = onFinished;
  }, [onFinished]);

  useEffect(() => {
    let cancelled = false;
    queueMicrotask(() => {
      if (cancelled) return;
      setOutput("");
      setJob(null);
      setProgress(null);
    });
    const stop = v2.followJob(
      jobId,
      (text) => setOutput((prev) => prev + text),
      (done) => {
        setJob(done);
        setProgress(null);
        finished.current?.(done);
      },
      setProgress,
    );
    return () => {
      cancelled = true;
      stop();
    };
  }, [jobId]);

  useEffect(() => {
    bottom.current?.scrollIntoView({ block: "end" });
  }, [output]);

  const status = job?.status ?? "running";

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] overflow-hidden">
      <div className="flex items-center justify-between px-4 py-2 border-b border-[var(--border)]">
        <div className="flex items-center gap-2 text-sm font-medium text-[var(--foreground)]">
          {status === "running" && <Loader2 size={16} className="animate-spin text-blue-400" />}
          {status === "succeeded" && <CheckCircle2 size={16} className="text-green-400" />}
          {status === "failed" && <XCircle size={16} className="text-red-400" />}
          {title}
          <span className="text-xs font-normal text-[var(--muted-foreground)]">
            {status === "running" ? "running…" : status}
          </span>
        </div>
        <button
          onClick={onClose}
          className="p-1 rounded text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]"
          aria-label="Close output"
        >
          <X size={16} />
        </button>
      </div>
      {progress && <ProgressRow progress={progress} />}
      <pre
        className={cn(
          "max-h-80 overflow-auto p-4 text-xs leading-relaxed font-mono whitespace-pre-wrap break-words",
          "terminal bg-slate-950 text-slate-200",
        )}
      >
        {output || (status === "running" ? "Waiting for output…" : "")}
        {job?.error && <span className="text-red-400">{`\n✗ ${job.error}`}</span>}
        <div ref={bottom} />
      </pre>
    </div>
  );
}
