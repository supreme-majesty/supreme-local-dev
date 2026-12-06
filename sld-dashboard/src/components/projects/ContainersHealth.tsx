import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AlertTriangle, Cpu, Play, RefreshCw, RotateCw, Square } from "lucide-react";
import { v2, type ContainerAction, type ContainerHealth, type ProjectView } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";
import { formatBytes, formatCPU } from "@/lib/format";
import { UsageText } from "./UsageText";

interface Props {
  project: ProjectView;
  onChanged: () => void;
}

/**
 * A project's containers with live CPU/memory, restarts, crash loops and the
 * last error line from each log, plus start/stop/restart per container.
 */
export function ContainersHealth({ project, onChanged }: Props) {
  const { error: toastError } = useToast();
  const [pending, setPending] = useState<string | null>(null);
  const hasContainers = (project.services?.length ?? 0) > 0;

  const { data, refetch } = useQuery({
    queryKey: ["v2", "health", project.id],
    queryFn: () => v2.health(project.id),
    enabled: hasContainers,
    refetchInterval: 5000,
  });

  const act = async (name: string, action: ContainerAction) => {
    setPending(name);
    try {
      await v2.containerAction(project.id, name, action);
    } catch (e) {
      toastError(`Could not ${action} ${name}`, (e as Error).message);
    } finally {
      setPending(null);
      onChanged();
      refetch();
    }
  };

  if (!hasContainers) {
    return <p className="text-sm text-[var(--muted-foreground)]">No containers. Start the project to create them.</p>;
  }

  // Until the first health response arrives, show the containers from the project view.
  const containers: ContainerHealth[] =
    data?.containers ??
    (project.services ?? []).map((s) => ({ ...s, restart_count: 0, exit_code: 0 }));

  const problems = containers.filter((c) => c.oom_killed || c.crash_loop || c.problem);

  return (
    <div className="space-y-2">
      {problems.length > 0 && (
        <div className="rounded-md border border-red-500/40 bg-red-500/10 p-3 text-xs text-red-300 space-y-1">
          <div className="font-semibold flex items-center gap-1.5 text-red-400">
            <AlertTriangle size={14} />
            {problems.some((c) => c.oom_killed)
              ? "Out-of-memory (OOM) kill detected"
              : problems.some((c) => c.crash_loop)
                ? "Container crash loop detected"
                : `${problems.length} container issue${problems.length === 1 ? "" : "s"} detected`}
          </div>
          {problems.map((c) => (
            <p key={c.name} className="text-red-200/90">
              <code className="font-mono">{c.name}</code>: {c.problem || (c.oom_killed ? "killed for running out of memory" : "unhealthy")}
              {c.oom_killed && " — raise its Memory cap in Runtime & Debugging below."}
            </p>
          ))}
        </div>
      )}
      {data && <UsageText usage={data.total} />}
      <ul className="divide-y divide-[var(--border)]">
        {containers.map((c) => (
          <ContainerRow key={c.name} projectId={project.id} c={c} pending={pending} onAction={(a) => act(c.name, a)} />
        ))}
      </ul>
    </div>
  );
}

function ContainerRow({
  projectId,
  c,
  pending,
  onAction,
}: {
  projectId: string;
  c: ContainerHealth;
  pending: string | null;
  onAction: (a: ContainerAction) => void;
}) {
  const [showTop, setShowTop] = useState(false);
  const running = c.state === "running";
  const topQuery = useQuery({
    queryKey: ["v2", "top", projectId, c.name],
    queryFn: () => v2.containerTop(projectId, c.name),
    enabled: showTop && running,
    refetchInterval: 4000,
  });
  const memPct = c.usage && c.usage.mem_limit > 0 ? (c.usage.mem_bytes / c.usage.mem_limit) * 100 : 0;
  return (
    <li className="py-2 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="min-w-0 truncate font-mono text-xs text-[var(--foreground)]">{c.name}</span>
        <span className="flex flex-wrap items-center gap-2 text-xs text-[var(--muted-foreground)]">
          {c.app ? `${c.app} · ` : ""}
          {c.service}
          {c.usage && (
            <span className="tabular-nums" title={`Memory limit ${formatBytes(c.usage.mem_limit)}`}>
              {formatCPU(c.usage.cpu_percent)} CPU · {formatBytes(c.usage.mem_bytes)}
              {memPct >= 80 && <span className="text-amber-400"> ({Math.round(memPct)}% of limit)</span>}
            </span>
          )}
          {c.restart_count > 0 && (
            <span title="Times Docker restarted this container">↻ {c.restart_count}</span>
          )}
          {/* Docker keeps the last healthcheck result after a stop; it only means something while running. */}
          {running && c.health && c.health !== "healthy" && (
            <span className={c.health === "unhealthy" ? "text-red-400" : "text-[var(--muted-foreground)]"}>{c.health}</span>
          )}
          <span
            className={cn(
              "rounded-full border px-2 py-0.5",
              c.problem
                ? "border-red-500/30 bg-red-500/15 text-red-400"
                : running
                  ? "border-green-500/30 bg-green-500/15 text-green-400"
                  : "border-slate-500/30 bg-slate-500/15 text-slate-300",
            )}
          >
            {c.crash_loop ? "crash loop" : c.state}
          </span>
          <span className="flex items-center">
            {running || c.state === "restarting" ? (
              <>
                {running && (
                  <IconAction
                    label={`Inspect live processes (docker top) in ${c.name}`}
                    disabled={pending !== null}
                    onClick={() => setShowTop((v) => !v)}
                  >
                    <Cpu size={13} className={showTop ? "text-cyan-400" : undefined} />
                  </IconAction>
                )}
                <IconAction label={`Restart ${c.name}`} disabled={pending !== null} onClick={() => onAction("restart")}>
                  <RotateCw size={13} className={pending === c.name ? "animate-spin" : undefined} />
                </IconAction>
                <IconAction label={`Stop ${c.name}`} disabled={pending !== null} onClick={() => onAction("stop")}>
                  <Square size={13} />
                </IconAction>
              </>
            ) : (
              <IconAction label={`Start ${c.name}`} disabled={pending !== null} onClick={() => onAction("start")}>
                <Play size={13} className={pending === c.name ? "animate-pulse" : undefined} />
              </IconAction>
            )}
          </span>
        </span>
      </div>
      {c.problem && (
        <p className="mt-1 flex items-center gap-1 text-xs text-red-400">
          <AlertTriangle size={12} className="flex-shrink-0" /> {c.problem}
        </p>
      )}
      {c.last_error && (
        <p
          className="mt-1 truncate terminal rounded bg-slate-950/90 px-2 py-1 font-mono text-[11px] text-amber-300"
          title={c.last_error.line}
        >
          {c.last_error.time && (
            <span className="mr-2 text-[var(--muted-foreground)]">{new Date(c.last_error.time).toLocaleTimeString()}</span>
          )}
          {c.last_error.line}
        </p>
      )}
      {showTop && running && (
        <div className="mt-2 rounded-md border border-[var(--border)] bg-[var(--background)]/70 p-2.5 space-y-2 text-xs">
          <div className="flex items-center justify-between">
            <span className="font-semibold text-[var(--foreground)] flex items-center gap-1.5">
              <Cpu size={12} className="text-cyan-400" />
              Live Processes ({topQuery.data?.processes.length ?? 0})
            </span>
            <button
              type="button"
              onClick={() => topQuery.refetch()}
              className="inline-flex items-center gap-1 text-[11px] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            >
              <RefreshCw size={11} className={topQuery.isFetching ? "animate-spin" : undefined} /> Refresh
            </button>
          </div>
          {topQuery.isLoading ? (
            <p className="text-[var(--muted-foreground)]">Reading container processes…</p>
          ) : topQuery.error ? (
            <p className="text-red-400">{(topQuery.error as Error).message}</p>
          ) : topQuery.data && !topQuery.data.supported ? (
            <p className="text-[var(--muted-foreground)]">Process inspection is not supported by this Docker runtime.</p>
          ) : (topQuery.data?.processes.length ?? 0) === 0 ? (
            <p className="text-[var(--muted-foreground)]">No running processes reported.</p>
          ) : (
            <div className="overflow-x-auto max-h-52 overflow-y-auto">
              <table className="w-full font-mono text-[11px]">
                <thead className="text-left text-[10px] uppercase text-[var(--muted-foreground)] border-b border-[var(--border)]">
                  <tr>
                    {topQuery.data!.titles.map((t, i) => (
                      <th key={i} className="py-1 pr-3 font-medium whitespace-nowrap">
                        {t}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border)]/40">
                  {topQuery.data!.processes.map((row, ri) => (
                    <tr key={ri}>
                      {row.map((cell, ci) => (
                        <td
                          key={ci}
                          className={cn(
                            "py-1 pr-3 align-top",
                            ci === row.length - 1 ? "break-all text-[var(--foreground)]" : "whitespace-nowrap text-[var(--muted-foreground)]",
                          )}
                        >
                          {cell}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </li>
  );
}

function IconAction({
  label,
  disabled,
  onClick,
  children,
}: {
  label: string;
  disabled?: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      title={label}
      aria-label={label}
      disabled={disabled}
      onClick={onClick}
      className="rounded p-1 text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-[var(--foreground)] disabled:opacity-40"
    >
      {children}
    </button>
  );
}
