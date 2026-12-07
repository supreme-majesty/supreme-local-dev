import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bug, CheckCircle2, Copy, Cpu, Download, Flame, Loader2, SlidersHorizontal, Trash2 } from "lucide-react";
import { v2, type AppRuntimeView, type ProjectView } from "@/api/v2";
import { JobConsole } from "@/components/projects/JobConsole";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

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
  const [showPhpPanel, setShowPhpPanel] = useState<string | null>(null);
  const [iniDrafts, setIniDrafts] = useState<Record<string, Record<string, string>>>({});
  const [extDrafts, setExtDrafts] = useState<Record<string, string[]>>({});

  const { data } = useQuery({
    queryKey: ["v2", "runtime", project.id],
    queryFn: () => v2.projectRuntime(project.id),
    enabled: project.configured,
  });

  const configurableApps = (data?.apps ?? []).filter(
    (a) => a.supports_version || a.supports_xdebug || a.supports_debug || a.supports_limits,
  );
  const profileFiles = data?.profile_files ?? [];
  if (!project.configured || configurableApps.length === 0) {
    return null;
  }

  const updateApp = async (
    app: AppRuntimeView,
    patch: {
      version?: string;
      xdebug?: boolean;
      debug_mode?: "off" | "debug" | "profile";
      debug_port?: number;
      memory?: string;
      cpus?: number;
      php_ini?: Record<string, string>;
      php_extensions?: string[];
    },
    label: string,
  ) => {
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
          const activeMode = app.debug_mode ?? (app.xdebug ? "debug" : "off");
          const dbgPort = app.debug_port || (app.runtime === "php" ? 9003 : app.runtime === "node" ? 9229 : app.runtime === "python" ? 5678 : 6060);
          const ideSnippet =
            app.runtime === "php"
              ? JSON.stringify(
                  {
                    name: `Listen for Xdebug (${project.name})`,
                    type: "php",
                    request: "launch",
                    port: dbgPort,
                    pathMappings: { "/app": app.host_path || "${workspaceFolder}" },
                  },
                  null,
                  2,
                )
              : app.runtime === "node"
                ? JSON.stringify(
                    {
                      name: `Attach Node Inspect (${project.name})`,
                      type: "node",
                      request: "attach",
                      port: dbgPort,
                      address: "127.0.0.1",
                      localRoot: app.host_path || "${workspaceFolder}",
                      remoteRoot: "/app",
                    },
                    null,
                    2,
                  )
                : app.runtime === "go"
                  ? `# Fetch 30s Go CPU flamegraph profile (when net/http/pprof listens on :${dbgPort}):\ngo tool pprof -http=:8899 http://127.0.0.1:${dbgPort}/debug/pprof/profile?seconds=30`
                  : `# Attach Python debugpy on 127.0.0.1:${dbgPort} (path /app -> ${app.host_path || "workspace"})`;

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

                  {(app.supports_debug || app.supports_xdebug) && (
                    <div className="flex items-center gap-1.5 text-xs">
                      {activeMode === "profile" ? (
                        <Flame size={13} className="text-orange-400" />
                      ) : (
                        <Bug size={13} className={activeMode === "debug" ? "text-amber-400" : "text-[var(--muted-foreground)]"} />
                      )}
                      <span className="text-[var(--muted-foreground)] mr-0.5">Debug</span>
                      <div className="inline-flex rounded-md border border-[var(--border)] bg-[var(--background)] p-0.5">
                        {(["off", "debug", "profile"] as const).map((m) => (
                          <button
                            key={m}
                            type="button"
                            disabled={isBusy}
                            onClick={() =>
                              updateApp(
                                app,
                                { debug_mode: m, ...(app.supports_xdebug ? { xdebug: m !== "off" } : {}) },
                                m === "off" ? "Debugger off" : m === "debug" ? "Debug enabled" : "Profiler enabled",
                              )
                            }
                            className={cn(
                              "px-2 py-0.5 rounded text-[11px] capitalize transition-colors",
                              activeMode === m
                                ? m === "profile"
                                  ? "bg-orange-500/20 text-orange-300 font-medium"
                                  : m === "debug"
                                    ? "bg-amber-500/20 text-amber-300 font-medium"
                                    : "bg-[var(--card-hover)] text-[var(--foreground)] font-medium"
                                : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                            )}
                          >
                            {m}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}

                  {app.supports_limits && (
                    <>
                      <label className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
                        <span>Memory</span>
                        <select
                          value={app.memory || ""}
                          disabled={isBusy}
                          onChange={(e) =>
                            updateApp(
                              app,
                              { memory: e.target.value },
                              e.target.value ? `Memory limit ${e.target.value}` : "Memory unlimited",
                            )
                          }
                          className="rounded-md border border-[var(--border)] bg-[var(--background)] px-2 py-1 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
                        >
                          <option value="">Unlimited</option>
                          {["256m", "512m", "1g", "2g", "4g"].map((m) => (
                            <option key={m} value={m}>
                              {m}
                            </option>
                          ))}
                          {app.memory && !["256m", "512m", "1g", "2g", "4g"].includes(app.memory) && (
                            <option value={app.memory}>{app.memory}</option>
                          )}
                        </select>
                      </label>
                      <label className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
                        <span>CPUs</span>
                        <select
                          value={app.cpus ? String(app.cpus) : "0"}
                          disabled={isBusy}
                          onChange={(e) => {
                            const val = Number(e.target.value);
                            updateApp(app, { cpus: val }, val > 0 ? `CPU limit ${val}` : "CPUs unlimited");
                          }}
                          className="rounded-md border border-[var(--border)] bg-[var(--background)] px-2 py-1 text-xs font-mono text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
                        >
                          <option value="0">Unlimited</option>
                          {[0.5, 1, 2, 4].map((c) => (
                            <option key={c} value={String(c)}>
                              {c} vCPU
                            </option>
                          ))}
                          {app.cpus && ![0.5, 1, 2, 4].includes(app.cpus) ? (
                            <option value={String(app.cpus)}>{app.cpus} vCPU</option>
                          ) : null}
                        </select>
                      </label>
                    </>
                  )}
                  {app.runtime === "php" && (
                    <button
                      type="button"
                      onClick={() => {
                        if (showPhpPanel === app.name) {
                          setShowPhpPanel(null);
                        } else {
                          setIniDrafts((d) => ({ ...d, [app.name]: { ...(app.php_ini ?? {}) } }));
                          setExtDrafts((d) => ({ ...d, [app.name]: [...(app.php_extensions ?? [])] }));
                          setShowPhpPanel(app.name);
                        }
                      }}
                      className={cn(
                        "inline-flex items-center gap-1 px-2 py-1 rounded-md text-xs border transition-colors",
                        showPhpPanel === app.name
                          ? "border-blue-500/40 bg-blue-500/15 text-blue-300"
                          : "border-[var(--border)] bg-[var(--background)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                      )}
                    >
                      <SlidersHorizontal size={12} /> php.ini &amp; Exts
                    </button>
                  )}
                </div>
              </div>

              {app.runtime === "php" && showPhpPanel === app.name && (
                <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 space-y-3 text-xs">
                  <div className="grid grid-cols-2 md:grid-cols-3 gap-2">
                    {[
                      ["memory_limit", "Memory Limit", "512M"],
                      ["upload_max_filesize", "Upload Max", "64M"],
                      ["post_max_size", "Post Max", "64M"],
                      ["max_execution_time", "Max Exec (s)", "120"],
                      ["max_input_vars", "Max Input Vars", "3000"],
                      ["date.timezone", "Timezone", "UTC"],
                    ].map(([key, label, ph]) => (
                      <label key={key} className="space-y-1">
                        <span className="text-[11px] text-[var(--muted-foreground)] block">{label}</span>
                        <input
                          value={iniDrafts[app.name]?.[key] ?? ""}
                          placeholder={ph}
                          onChange={(e) =>
                            setIniDrafts((prev) => ({
                              ...prev,
                              [app.name]: { ...(prev[app.name] ?? {}), [key]: e.target.value },
                            }))
                          }
                          className="w-full h-7 rounded border border-[var(--border)] bg-[var(--card)] px-2 font-mono text-xs"
                        />
                      </label>
                    ))}
                  </div>
                  <div className="space-y-1.5">
                    <span className="text-[11px] text-[var(--muted-foreground)] block">PHP Extensions</span>
                    <div className="flex flex-wrap gap-1.5">
                      {(app.available_php_extensions ?? ["redis", "imagick", "gd", "intl", "bcmath", "zip", "opcache", "exif", "pcntl", "pdo_mysql", "pdo_pgsql"]).map((ext) => {
                        const active = (extDrafts[app.name] ?? []).includes(ext);
                        return (
                          <button
                            key={ext}
                            type="button"
                            onClick={() =>
                              setExtDrafts((prev) => {
                                const cur = prev[app.name] ?? [];
                                return {
                                  ...prev,
                                  [app.name]: cur.includes(ext) ? cur.filter((x) => x !== ext) : [...cur, ext],
                                };
                              })
                            }
                            className={cn(
                              "px-2 py-0.5 rounded-full border font-mono text-[11px] transition-colors",
                              active
                                ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-300"
                                : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                            )}
                          >
                            {active ? "✓ " : "+ "}
                            {ext}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                  <div className="flex justify-end gap-2">
                    <button
                      type="button"
                      onClick={() => setShowPhpPanel(null)}
                      className="px-2.5 py-1 rounded text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                    >
                      Cancel
                    </button>
                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => {
                        updateApp(
                          app,
                          {
                            php_ini: iniDrafts[app.name] ?? {},
                            php_extensions: extDrafts[app.name] ?? [],
                          },
                          "php.ini & extensions updated",
                        );
                        setShowPhpPanel(null);
                      }}
                      className="px-3 py-1 rounded-md text-xs font-medium bg-[var(--primary)] text-[var(--primary-foreground)] disabled:opacity-50"
                    >
                      Save &amp; Apply
                    </button>
                  </div>
                </div>
              )}

              {(app.supports_debug || app.supports_xdebug) && activeMode !== "off" && (
                <div className="rounded-md border border-amber-500/25 bg-amber-500/5 px-3 py-2 text-xs space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-amber-300">
                      {activeMode === "profile" ? "Profiler" : "Debugger"} is active on port{" "}
                      <code className="font-mono">{dbgPort}</code>
                      {app.runtime === "node" && " (chrome://inspect & .sld/profiles/*.cpuprofile)"}
                      {app.runtime === "php" && (activeMode === "profile" ? " (Xdebug debug+profile -> .sld/profiles/)" : " (host.docker.internal)")}
                      {app.runtime === "go" && " (pprof endpoint)"}. Turn off when done for full speed.
                    </span>
                    <button
                      type="button"
                      onClick={() => setShowIdeHelp((cur) => (cur === app.name ? null : app.name))}
                      className="text-blue-400 hover:underline font-medium"
                    >
                      {showIdeHelp === app.name ? "Hide attach snippet" : "IDE / Profiler attach setup"}
                    </button>
                  </div>
                  {showIdeHelp === app.name && (
                    <div className="space-y-1.5 pt-1">
                      <div className="flex items-center justify-between text-[11px] text-[var(--muted-foreground)]">
                        <span>
                          Attach configuration (<code className="font-mono">{app.host_path || "project root"}</code> →{" "}
                          <code className="font-mono">/app</code> on port {dbgPort})
                        </span>
                        <button
                          type="button"
                          onClick={() => copySnippet(ideSnippet, app.name)}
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
                        {ideSnippet}
                      </pre>
                    </div>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>

      {profileFiles.length > 0 && (
        <div className="pt-2 border-t border-[var(--border)] space-y-1.5">
          <p className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
            Captured Profiler Artifacts (.sld/profiles)
          </p>
          <div className="flex flex-wrap gap-1.5">
            {profileFiles.map((f) => (
              <div
                key={f.name}
                className="inline-flex items-center gap-2 rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-1 text-xs font-mono"
              >
                <a
                  href={v2.profileArtifactDownloadUrl(project.id, f.name)}
                  download
                  className="inline-flex items-center gap-1 text-cyan-300 hover:underline"
                >
                  <Download size={12} /> {f.name}
                </a>
                <span className="text-[10px] text-[var(--muted-foreground)]">
                  {(f.size / 1024).toFixed(1)} KB
                </span>
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await v2.deleteProfileArtifact(project.id, f.name);
                      queryClient.invalidateQueries({ queryKey: ["v2", "runtime", project.id] });
                      success("Profile deleted", f.name);
                    } catch (e) {
                      toastError("Could not delete profile", (e as Error).message);
                    }
                  }}
                  title="Delete profile file"
                  className="text-[var(--muted-foreground)] hover:text-red-400"
                >
                  <Trash2 size={11} />
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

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

