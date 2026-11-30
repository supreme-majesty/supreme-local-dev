import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bug, CheckCircle2, Copy, Cpu, Loader2 } from "lucide-react";
import { v2, type AppRuntimeView, type ProjectView } from "@/api/v2";
import { Switch } from "@/components/ui/Switch";
import { JobConsole } from "@/components/projects/JobConsole";
import { useToast } from "@/hooks/useToast";

interface Props {
  project: ProjectView;
  onChanged?: () => void;
}

export function RuntimeCard({ project, onChanged }: Props) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [busyApp, setBusyApp] = useState<string | null>(null);
  const [job, setJob] = useState<{ id: string; title: string } | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [showIdeHelp, setShowIdeHelp] = useState<string | null>(null);

  const { data } = useQuery({
    queryKey: ["v2", "runtime", project.id],
    queryFn: () => v2.projectRuntime(project.id),
    enabled: project.configured,
  });

  const configurableApps = (data?.apps ?? []).filter((a) => a.supports_version || a.supports_xdebug);
  if (!project.configured || configurableApps.length === 0) {
    return null;
  }

  const updateApp = async (app: AppRuntimeView, patch: { version?: string; xdebug?: boolean }, label: string) => {
    setBusyApp(app.name);
    try {
      const res = await v2.setProjectRuntime(project.id, { app: app.name, ...patch });
      queryClient.invalidateQueries({ queryKey: ["v2", "runtime", project.id] });
      queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id] });
      queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
      onChanged?.();
      if (res.job) {
        setJob({ id: res.job.id, title: `${project.name} (${app.name}): ${label}` });
      } else {
        success("Runtime updated", `${app.name}: ${label} (applies on next start)`);
      }
    } catch (e) {
      toastError(`Could not update ${app.name}`, (e as Error).message);
    } finally {
      setBusyApp(null);
    }
  };

  const copySnippet = async (text: string, key: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      setTimeout(() => setCopiedKey(null), 2000);
    } catch {
      /* ignore */
    }
  };

  return (
    <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4 space-y-3">
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)] flex items-center gap-1.5">
          <Cpu size={13} /> Runtime &amp; Debugging
        </h2>
        <span className="text-[11px] text-[var(--muted-foreground)]">
          Updates <code className="font-mono">.sld/config.yaml</code> and reconciles if running
        </span>
      </div>

      <div className="divide-y divide-[var(--border)]">
        {configurableApps.map((app) => {
          const isBusy = busyApp === app.name;
          const vscodeSnippet = JSON.stringify(
            {
              name: `Listen for Xdebug (${project.name})`,
              type: "php",
              request: "launch",
              port: 9003,
              pathMappings: {
                "/app": app.host_path || "${workspaceFolder}",
              },
            },
            null,
            2,
          );

          return (
            <div key={app.name} className="py-3 first:pt-1 last:pb-0 space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-2">
                  <span className="text-sm font-medium text-[var(--foreground)]">{app.name}</span>
                  <span className="text-[11px] font-mono px-1.5 py-0.5 rounded bg-[var(--secondary)] text-[var(--muted-foreground)]">
                    {app.runtime}
                  </span>
                  {isBusy && <Loader2 size={14} className="animate-spin text-blue-400" />}
                </div>

                <div className="flex flex-wrap items-center gap-4">
                  {app.supports_version && app.versions && (
                    <label className="flex items-center gap-2 text-xs text-[var(--muted-foreground)]">
                      <span>Version</span>
                      <select
                        value={app.version || app.versions[app.versions.length - 1]}
                        disabled={isBusy}
                        onChange={(e) => updateApp(app, { version: e.target.value }, `${app.runtime} ${e.target.value}`)}
                        className="rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
                      >
                        {app.versions.map((v) => (
                          <option key={v} value={v}>
                            {app.runtime.toUpperCase()} {v}
                          </option>
                        ))}
                      </select>
                    </label>
                  )}

                  {app.supports_xdebug && (
                    <div className="flex items-center gap-2 text-xs">
                      <Bug size={13} className={app.xdebug ? "text-amber-400" : "text-[var(--muted-foreground)]"} />
                      <span className="text-[var(--foreground)]">Xdebug</span>
                      <Switch
                        checked={app.xdebug}
                        disabled={isBusy}
                        onCheckedChange={(checked) =>
                          updateApp(app, { xdebug: checked }, checked ? "Xdebug enabled" : "Xdebug disabled")
                        }
                      />
                    </div>
                  )}
                </div>
              </div>

              {app.supports_xdebug && app.xdebug && (
                <div className="rounded-md border border-amber-500/25 bg-amber-500/5 px-3 py-2 text-xs space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-amber-300">
                      Xdebug is active on port <code className="font-mono">9003</code> (<code className="font-mono">host.docker.internal</code>).
                      Turn off when not debugging for maximum PHP speed.
                    </span>
                    <button
                      type="button"
                      onClick={() => setShowIdeHelp((cur) => (cur === app.name ? null : app.name))}
                      className="text-blue-400 hover:underline font-medium"
                    >
                      {showIdeHelp === app.name ? "Hide IDE setup" : "VS Code / PhpStorm setup"}
                    </button>
                  </div>
                  {showIdeHelp === app.name && (
                    <div className="space-y-1.5 pt-1">
                      <div className="flex items-center justify-between text-[11px] text-[var(--muted-foreground)]">
                        <span>
                          VS Code <code className="font-mono">.vscode/launch.json</code> (PhpStorm: map{" "}
                          <code className="font-mono">{app.host_path || "project root"}</code> →{" "}
                          <code className="font-mono">/app</code> on port 9003)
                        </span>
                        <button
                          type="button"
                          onClick={() => copySnippet(vscodeSnippet, app.name)}
                          className="inline-flex items-center gap-1 text-blue-400 hover:underline"
                        >
                          {copiedKey === app.name ? (
                            <CheckCircle2 size={12} className="text-emerald-400" />
                          ) : (
                            <Copy size={12} />
                          )}
                          {copiedKey === app.name ? "Copied" : "Copy"}
                        </button>
                      </div>
                      <pre className="rounded border border-[var(--border)] bg-[var(--background)] p-2.5 text-[11px] font-mono text-[var(--foreground)] overflow-x-auto">
                        {vscodeSnippet}
                      </pre>
                    </div>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>

      {job && (
        <JobConsole
          key={job.id}
          jobId={job.id}
          title={job.title}
          onClose={() => setJob(null)}
          onFinished={() => {
            queryClient.invalidateQueries({ queryKey: ["v2", "runtime", project.id] });
            queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id] });
            queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
            onChanged?.();
          }}
        />
      )}
    </div>
  );
}

