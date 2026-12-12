import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CheckCircle2,
  Copy,
  ExternalLink,
  Globe,
  KeyRound,
  Link2,
  Loader2,
  Play,
  Settings2,
  ShieldCheck,
  Square,
  Wifi,
  Radar,
} from "lucide-react";
import { v2, type AppView, type ProjectView } from "@/api/v2";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

// Shape returned by GET /api/share/status.
interface Tunnel {
  site_name: string;
  domain?: string;
  public_url: string; // empty while cloudflared is still connecting
  mode?: "quick" | "named";
  started_at: string;
  connected?: boolean; // false: no connection to Cloudflare (SLD restarts a tunnel down for 30 seconds)
  disconnected_since?: string;
}

/** Shown while a shared tunnel has lost its connection to Cloudflare. */
function Reconnecting({ tunnel }: { tunnel: Tunnel }) {
  const since = tunnel.disconnected_since ? new Date(tunnel.disconnected_since) : null;
  const quick = tunnel.mode !== "named";
  return (
    <span
      className="flex items-center gap-1.5 text-xs text-amber-400"
      title={
        (since ? `Disconnected from Cloudflare since ${since.toLocaleString()}. ` : "Disconnected from Cloudflare. ") +
        "SLD restarts a tunnel that stays down for 30 seconds" +
        (quick ? "; a quick tunnel then gets a new address." : ".")
      }
    >
      <Loader2 size={13} className="animate-spin" /> Reconnecting…{quick ? " (the link will change)" : ""}
    </span>
  );
}

// Shape returned by GET /api/share/configs and PUT /api/share/config.
interface ShareConfig {
  site_name: string;
  app_name?: string;
  domain?: string;
  mode: "quick" | "named";
  public_url?: string;
  has_token: boolean;
  service_url: string;
  capture?: boolean; // request bodies/webhook headers recorded for X-Ray
  has_basic_auth?: boolean;
  basic_auth_user?: string;
  ip_allowlist?: string[];
  custom_headers?: Record<string, string>;
}

interface ShareConfigPayload {
  mode: "quick" | "named";
  public_url: string;
  token: string;
  clear_token?: boolean;
  basic_auth_user?: string;
  basic_auth_pass?: string;
  clear_basic_auth?: boolean;
  ip_allowlist?: string[];
  custom_headers?: Record<string, string>;
}

function appShareKey(projectName: string, appIndex: number, appName: string): string {
  return appIndex === 0 || !appName ? projectName : `${projectName}/${appName}`;
}

async function shareRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`/api/share/${path}`, {
    ...init,
    headers: { "Content-Type": "application/json", ...(init?.headers || {}) },
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || res.statusText);
  return body as T;
}

const isUp = (p: ProjectView) => p.status === "running" || p.status === "partial";

/** Turns webhook body capture on/off for one share, with a link to the captures. */
function CaptureToggle({
  site,
  enabled,
  onToggle,
  compact,
}: {
  site: string;
  enabled: boolean;
  onToggle: (enabled: boolean) => void | Promise<void>;
  compact?: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const size = compact ? 13 : 15;
  return (
    <span className="flex items-center gap-1">
      <button
        onClick={async () => {
          setBusy(true);
          try {
            await onToggle(!enabled);
          } finally {
            setBusy(false);
          }
        }}
        disabled={busy}
        aria-pressed={enabled}
        className={cn(
          "flex items-center gap-1.5 rounded-lg border transition-colors",
          compact ? "px-2.5 py-1.5 text-xs" : "px-3 py-2 text-sm",
          enabled
            ? "border-amber-500/50 bg-amber-500/10 text-amber-400"
            : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
        )}
        title={
          enabled
            ? "Capturing request bodies and webhook signature headers (memory only) — click to stop"
            : "Capture request bodies and webhook signature headers sent through this tunnel, to inspect and replay them in X-Ray"
        }
      >
        {busy ? <Loader2 size={size} className="animate-spin" /> : <Radar size={size} />}
        <span className={compact ? "" : "hidden sm:inline"}>{enabled ? "Capturing" : "Capture"}</span>
      </button>
      {enabled && (
        <Link
          to={`/xray?mode=captures&site=${encodeURIComponent(site)}`}
          className="text-xs text-amber-400 hover:underline px-1"
          title="Open the captured requests in X-Ray"
        >
          View
        </Link>
      )}
    </span>
  );
}

function defaultServiceUrl(name: string): string {
  const slug = name.toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^-+|-+$/g, "") || "site";
  return `http://sld-share-${slug}-proxy:8080`;
}

export default function Share() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  // Several projects can be starting or stopping at the same time.
  const [starting, setStarting] = useState<Set<string>>(new Set());
  const [stopping, setStopping] = useState<Set<string>>(new Set());
  const [copied, setCopied] = useState<string | null>(null);
  const [openConfig, setOpenConfig] = useState<string | null>(null);

  const projectsQuery = useQuery({ queryKey: ["v2", "projects"], queryFn: () => v2.projects(), refetchInterval: 15000 });
  const tunnelsQuery = useQuery({
    queryKey: ["share", "status"],
    queryFn: () => shareRequest<Tunnel[]>("status"),
    refetchInterval: 5000,
  });
  const configsQuery = useQuery({
    queryKey: ["share", "configs"],
    queryFn: () => shareRequest<ShareConfig[]>("configs"),
    refetchInterval: 15000,
  });
  const tunnels = useMemo(() => tunnelsQuery.data ?? [], [tunnelsQuery.data]);
  const configsBySite = useMemo(() => {
    const map = new Map<string, ShareConfig>();
    for (const c of configsQuery.data ?? []) map.set(c.site_name, c);
    return map;
  }, [configsQuery.data]);

  const projects = useMemo(() => {
    // SLD only detects dockerized and parked/linked projects.
    const list = projectsQuery.data ?? [];
    // Running projects (the ones that can be shared) first.
    return [...list].sort((a, b) => Number(isUp(b)) - Number(isUp(a)) || a.name.localeCompare(b.name));
  }, [projectsQuery.data]);

  // Collect all valid share keys across projects and their apps so secondary-app
  // tunnels ("<project>/<app>") aren't mistaken for orphans.
  const knownKeys = useMemo(() => {
    const keys = new Set<string>();
    for (const p of projectsQuery.data ?? []) {
      keys.add(p.name);
      (p.apps ?? []).forEach((app, i) => {
        keys.add(appShareKey(p.name, i, app.name));
      });
    }
    return keys;
  }, [projectsQuery.data]);

  // Tunnels whose project is no longer found (renamed, removed, ignored).
  const orphans = tunnels.filter((t) => !knownKeys.has(t.site_name));

  const mark = (set: typeof setStarting, name: string, on: boolean) =>
    set((prev) => {
      const next = new Set(prev);
      if (on) next.add(name);
      else next.delete(name);
      return next;
    });

  const start = async (name: string) => {
    mark(setStarting, name, true);
    try {
      const res = await shareRequest<{ message: string }>("start", { method: "POST", body: JSON.stringify({ site: name }) });
      success(`${name} is shared`, res.message);
    } catch (e) {
      toastError(`Could not share ${name}`, (e as Error).message);
    } finally {
      mark(setStarting, name, false);
      queryClient.invalidateQueries({ queryKey: ["share", "status"] });
    }
  };

  const stop = async (name: string) => {
    mark(setStopping, name, true);
    try {
      await shareRequest("stop", { method: "POST", body: JSON.stringify({ site: name }) });
    } catch (e) {
      toastError(`Could not stop sharing ${name}`, (e as Error).message);
    } finally {
      mark(setStopping, name, false);
      queryClient.invalidateQueries({ queryKey: ["share", "status"] });
    }
  };

  const saveConfig = async (
    name: string,
    payload: ShareConfigPayload,
    restartActive: boolean,
  ) => {
    await shareRequest<ShareConfig>("config", {
      method: "PUT",
      body: JSON.stringify({ site: name, ...payload }),
    });
    await queryClient.invalidateQueries({ queryKey: ["share", "configs"] });
    success(`${name} tunnel settings saved`);
    setOpenConfig(null);
    if (restartActive) {
      await start(name);
    }
  };

  const setCapture = async (name: string, enabled: boolean) => {
    try {
      const res = await shareRequest<{ proxy_restarted: boolean }>("capture", {
        method: "PUT",
        body: JSON.stringify({ site: name, enabled }),
      });
      success(
        enabled ? `Capturing requests to ${name}` : `Stopped capturing ${name}`,
        enabled
          ? "POST/PUT/PATCH/DELETE bodies and webhook signature headers appear in X-Ray → Captures (kept in memory only)."
          : res.proxy_restarted
            ? "Captured requests already in X-Ray are kept until you clear them."
            : undefined,
      );
    } catch (e) {
      toastError(`Could not change capture for ${name}`, (e as Error).message);
    } finally {
      queryClient.invalidateQueries({ queryKey: ["share", "configs"] });
    }
  };

  const copy = async (text: string, key: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(key);
      setTimeout(() => setCopied(null), 2000);
    } catch {
      toastError("Could not copy the URL");
    }
  };

  if (projectsQuery.isLoading || tunnelsQuery.isLoading) {
    return (
      <div className="flex items-center justify-center h-64">
        <Loader2 className="w-8 h-8 animate-spin text-blue-500" />
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center gap-4">
        <div className="w-12 h-12 rounded-xl bg-gradient-to-br from-indigo-500 to-purple-600 flex items-center justify-center shadow-lg">
          <Globe size={28} className="text-white" />
        </div>
        <div>
          <h1 className="text-2xl font-bold">Share Projects</h1>
          <p className="text-sm text-[var(--muted-foreground)]">
            Give a running project a public HTTPS URL — quick temporary links or a permanent Cloudflare Tunnel for callbacks &amp; webhooks
          </p>
        </div>
      </div>

      {(projectsQuery.error || tunnelsQuery.error) && (
        <p className="text-sm text-red-400">
          {((projectsQuery.error || tunnelsQuery.error) as Error).message}
        </p>
      )}

      {tunnels.length > 0 && (
        <div className="bg-gradient-to-r from-emerald-500/10 to-teal-500/10 border border-emerald-500/20 rounded-xl p-4">
          <div className="flex items-center gap-3">
            <div className="w-10 h-10 rounded-lg bg-emerald-500/20 flex items-center justify-center">
              <Wifi size={20} className="text-emerald-500" />
            </div>
            <div>
              <h3 className="font-semibold text-emerald-500">
                {tunnels.length} active tunnel{tunnels.length > 1 ? "s" : ""}
              </h3>
              <p className="text-sm text-[var(--muted-foreground)]">
                Anyone with these HTTPS URLs (including Paystack / Stripe callbacks and webhooks) can reach the projects until you stop sharing
              </p>
            </div>
          </div>
        </div>
      )}

      <div className="grid gap-4">
        {projects.length === 0 && orphans.length === 0 && (
          <div className="bg-[var(--card)] rounded-xl border border-[var(--border)] p-12 text-center">
            <Globe size={48} className="mx-auto text-[var(--muted-foreground)] opacity-50 mb-4" />
            <h3 className="text-lg font-semibold mb-2">No projects to share</h3>
            <p className="text-sm text-[var(--muted-foreground)]">
              Start a project on the <Link to="/projects" className="text-blue-400 hover:underline">Projects</Link> page
              first.
            </p>
          </div>
        )}

        {projects.map((p) =>
          p.apps && p.apps.length > 1 ? (
            <MultiAppShareCard
              key={p.id || p.name}
              project={p}
              apps={p.apps}
              tunnels={tunnels}
              configsBySite={configsBySite}
              running={isUp(p)}
              starting={starting}
              stopping={stopping}
              copiedKey={copied}
              openConfig={openConfig}
              onToggleConfig={(key) => setOpenConfig((cur) => (cur === key ? null : key))}
              onSaveConfig={saveConfig}
              onCapture={setCapture}
              onStart={start}
              onStop={stop}
              onCopy={copy}
            />
          ) : (
            <ShareCard
              key={p.id || p.name}
              name={p.name}
              subtitle={p.apps?.[0]?.domain ?? p.folder}
              tunnel={tunnels.find((t) => t.site_name === p.name)}
              config={configsBySite.get(p.name) ?? {
                site_name: p.name,
                mode: "quick",
                has_token: false,
                service_url: defaultServiceUrl(p.name),
              }}
              running={isUp(p)}
              projectId={p.id}
              starting={starting.has(p.name)}
              stopping={stopping.has(p.name)}
              copiedKey={copied}
              configOpen={openConfig === p.name}
              onToggleConfig={() => setOpenConfig((cur) => (cur === p.name ? null : p.name))}
              onSaveConfig={(payload, restart) => saveConfig(p.name, payload, restart)}
              onCapture={(enabled) => setCapture(p.name, enabled)}
              onStart={() => start(p.name)}
              onStop={() => stop(p.name)}
              onCopy={copy}
            />
          ),
        )}
        {orphans.map((t) => (
          <ShareCard
            key={`orphan-${t.site_name}`}
            name={t.site_name}
            subtitle="Project no longer found"
            tunnel={t}
            running={false}
            starting={false}
            stopping={stopping.has(t.site_name)}
            copiedKey={copied}
            configOpen={false}
            onToggleConfig={() => undefined}
            onSaveConfig={async () => undefined}
            onCapture={() => undefined}
            onStart={() => undefined}
            onStop={() => stop(t.site_name)}
            onCopy={copy}
          />
        ))}
      </div>

      <div className="bg-blue-500/5 border border-blue-500/20 rounded-xl p-4">
        <h4 className="font-semibold text-blue-500 mb-2">How it works</h4>
        <ul className="text-sm text-[var(--muted-foreground)] space-y-1">
          <li>• <strong>Quick tunnel</strong> (default): zero setup — generates a temporary <code className="text-xs px-1 py-0.5 rounded bg-[var(--secondary)]">https://…trycloudflare.com</code> URL</li>
          <li>• <strong>Stable URL</strong> (Configure): attach your own Cloudflare Tunnel token so the project always uses the same <code className="text-xs px-1 py-0.5 rounded bg-[var(--secondary)]">https://dev.yourdomain.com</code> URL — ideal for Paystack / Stripe callbacks &amp; webhooks</li>
          <li>• SLD forwards <code className="text-xs px-1 py-0.5 rounded bg-[var(--secondary)]">X-Forwarded-Host</code> and <code className="text-xs px-1 py-0.5 rounded bg-[var(--secondary)]">X-Forwarded-Proto: https</code> and rewrites local URLs automatically</li>
          <li>• Tunnels keep running until you stop them, even when you leave this page</li>
        </ul>
      </div>
    </div>
  );
}

function ShareCard({
  name,
  subtitle,
  tunnel,
  config,
  running,
  projectId,
  starting,
  stopping,
  copiedKey,
  configOpen,
  onToggleConfig,
  onSaveConfig,
  onCapture,
  onStart,
  onStop,
  onCopy,
}: {
  name: string;
  subtitle: string;
  tunnel?: Tunnel;
  config?: ShareConfig;
  running: boolean;
  projectId?: string;
  starting: boolean;
  stopping: boolean;
  copiedKey: string | null;
  configOpen: boolean;
  onToggleConfig: () => void;
  onCapture: (enabled: boolean) => void | Promise<void>;
  onSaveConfig: (
    payload: { mode: "quick" | "named"; public_url: string; token: string; clear_token?: boolean },
    restartActive: boolean,
  ) => Promise<void>;
  onStart: () => void;
  onStop: () => void;
  onCopy: (url: string, key: string) => void;
}) {
  const active = Boolean(tunnel);
  const effectiveMode = tunnel?.mode || config?.mode || "quick";
  const isNamed = effectiveMode === "named";

  return (
    <div
      className={cn(
        "bg-[var(--card)] rounded-xl border p-5 transition-all duration-300",
        active ? "border-emerald-500/50 shadow-lg shadow-emerald-500/5" : "border-[var(--border)]",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-4 min-w-0">
          <div
            className={cn(
              "w-12 h-12 flex-shrink-0 rounded-xl flex items-center justify-center",
              active ? "bg-emerald-500/10 text-emerald-500" : "bg-[var(--card-hover)] text-[var(--muted-foreground)]",
            )}
          >
            <Link2 size={24} />
          </div>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-semibold truncate">{name}</h3>
              {active && (
                <span className="flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-bold uppercase bg-emerald-500/10 text-emerald-500">
                  <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                  Live
                </span>
              )}
              {isNamed && (
                <span className="flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-semibold uppercase bg-indigo-500/15 text-indigo-400">
                  <ShieldCheck size={11} />
                  Stable URL
                </span>
              )}
              {!active && !running && projectId && (
                <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-slate-500/15 text-slate-300">
                  Stopped
                </span>
              )}
            </div>
            <p className="text-sm text-[var(--muted-foreground)] truncate">
              {subtitle}
              {!active && config?.mode === "named" && config.public_url && (
                <span className="ml-2 text-xs text-indigo-400 font-mono">→ {config.public_url}</span>
              )}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2.5">
          {active && !tunnel?.public_url && (
            <span className="flex items-center gap-2 text-xs text-[var(--muted-foreground)]">
              <Loader2 size={14} className="animate-spin" /> Connecting…
            </span>
          )}
          {active && tunnel?.public_url && tunnel.connected === false && <Reconnecting tunnel={tunnel} />}
          {active && tunnel?.public_url && (
            <div className="flex items-center gap-2 bg-[var(--background)] rounded-lg px-3 py-2 border border-[var(--border)]">
              <span
                className={cn(
                  "text-sm font-mono max-w-[280px] truncate",
                  tunnel.connected === false ? "text-[var(--muted-foreground)] line-through" : "text-emerald-500",
                )}
              >
                {tunnel.public_url}
              </span>
              <button
                onClick={() => onCopy(tunnel.public_url, `url:${name}`)}
                className="p-1.5 rounded-md hover:bg-[var(--card-hover)]"
                title="Copy URL"
              >
                {copiedKey === `url:${name}` ? (
                  <CheckCircle2 size={16} className="text-emerald-500" />
                ) : (
                  <Copy size={16} className="text-[var(--muted-foreground)]" />
                )}
              </button>
              <a
                href={tunnel.public_url}
                target="_blank"
                rel="noopener noreferrer"
                className="p-1.5 rounded-md hover:bg-[var(--card-hover)]"
                title="Open in new tab"
              >
                <ExternalLink size={16} className="text-[var(--muted-foreground)]" />
              </a>
            </div>
          )}

          {config && <CaptureToggle site={name} enabled={Boolean(config.capture)} onToggle={onCapture} />}

          {config && (
            <button
              onClick={onToggleConfig}
              className={cn(
                "flex items-center gap-1.5 px-3 py-2 rounded-lg text-sm border transition-colors",
                configOpen
                  ? "border-indigo-500/50 bg-indigo-500/10 text-indigo-400"
                  : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
              )}
              title="Configure quick or stable Cloudflare tunnel"
            >
              <Settings2 size={15} />
              <span className="hidden sm:inline">Configure</span>
            </button>
          )}

          {active ? (
            <button
              onClick={onStop}
              disabled={stopping}
              className={cn(
                "flex items-center gap-2 px-4 py-2 rounded-lg font-medium text-sm bg-red-500/10 text-red-500 hover:bg-red-500/20",
                stopping && "opacity-50 cursor-not-allowed",
              )}
            >
              {stopping ? <Loader2 size={16} className="animate-spin" /> : <Square size={16} />}
              {stopping ? "Stopping..." : "Stop"}
            </button>
          ) : running ? (
            <button
              onClick={onStart}
              disabled={starting}
              className={cn(
                "flex items-center gap-2 px-4 py-2 rounded-lg font-medium text-sm bg-blue-500/10 text-blue-500 hover:bg-blue-500/20",
                starting && "opacity-50 cursor-not-allowed",
              )}
            >
              {starting ? <Loader2 size={16} className="animate-spin" /> : <Play size={16} />}
              {starting ? "Starting..." : "Share"}
            </button>
          ) : projectId ? (
            <Link
              to={`/projects/${encodeURIComponent(projectId)}`}
              className="px-4 py-2 rounded-lg text-sm text-[var(--muted-foreground)] border border-[var(--border)] hover:text-[var(--foreground)]"
              title="Only running projects can be shared"
            >
              Start it to share
            </Link>
          ) : null}
        </div>
      </div>

      {configOpen && config && (
        <TunnelConfigPanel
          config={config}
          active={active}
          copiedKey={copiedKey}
          onCopy={onCopy}
          onCancel={onToggleConfig}
          onSave={onSaveConfig}
        />
      )}
    </div>
  );
}

function MultiAppShareCard({
  project,
  apps,
  tunnels,
  configsBySite,
  running,
  starting,
  stopping,
  copiedKey,
  openConfig,
  onToggleConfig,
  onSaveConfig,
  onCapture,
  onStart,
  onStop,
  onCopy,
}: {
  project: ProjectView;
  apps: AppView[];
  tunnels: Tunnel[];
  configsBySite: Map<string, ShareConfig>;
  running: boolean;
  starting: Set<string>;
  stopping: Set<string>;
  copiedKey: string | null;
  openConfig: string | null;
  onToggleConfig: (key: string) => void;
  onCapture: (key: string, enabled: boolean) => void | Promise<void>;
  onSaveConfig: (
    key: string,
    payload: { mode: "quick" | "named"; public_url: string; token: string; clear_token?: boolean },
    restartActive: boolean,
  ) => Promise<void>;
  onStart: (key: string) => void;
  onStop: (key: string) => void;
  onCopy: (url: string, key: string) => void;
}) {
  const anyActive = apps.some((app, i) =>
    tunnels.some((t) => t.site_name === appShareKey(project.name, i, app.name)),
  );

  return (
    <div
      className={cn(
        "bg-[var(--card)] rounded-xl border p-5 space-y-4 transition-all duration-300",
        anyActive ? "border-emerald-500/50 shadow-lg shadow-emerald-500/5" : "border-[var(--border)]",
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-3 min-w-0">
          <div
            className={cn(
              "w-10 h-10 flex-shrink-0 rounded-xl flex items-center justify-center",
              anyActive ? "bg-emerald-500/10 text-emerald-500" : "bg-[var(--card-hover)] text-[var(--muted-foreground)]",
            )}
          >
            <Link2 size={20} />
          </div>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-semibold truncate">{project.name}</h3>
              <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-indigo-500/10 text-indigo-400">
                {apps.length} apps
              </span>
              {!running && (
                <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-slate-500/15 text-slate-300">
                  Stopped
                </span>
              )}
            </div>
            <p className="text-xs text-[var(--muted-foreground)]">
              Share each app independently — e.g. expose only an API app for webhooks
            </p>
          </div>
        </div>
        {!running && project.id && (
          <Link
            to={`/projects/${encodeURIComponent(project.id)}`}
            className="px-3.5 py-1.5 rounded-lg text-xs text-[var(--muted-foreground)] border border-[var(--border)] hover:text-[var(--foreground)]"
          >
            Start project to share
          </Link>
        )}
      </div>

      <div className="divide-y divide-[var(--border)] rounded-lg border border-[var(--border)] bg-[var(--background)]/40">
        {apps.map((app, i) => {
          const key = appShareKey(project.name, i, app.name);
          const tunnel = tunnels.find((t) => t.site_name === key);
          const cfg: ShareConfig = configsBySite.get(key) ?? {
            site_name: key,
            app_name: app.name,
            domain: app.domain,
            mode: "quick",
            has_token: false,
            service_url: defaultServiceUrl(key),
          };
          const active = Boolean(tunnel);
          const isNamed = (tunnel?.mode || cfg.mode) === "named";
          const isStarting = starting.has(key);
          const isStopping = stopping.has(key);
          const isOpen = openConfig === key;

          return (
            <div key={key} className="p-3.5">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium text-[var(--foreground)]">{app.name}</span>
                    <span className="text-[11px] font-mono px-1.5 py-0.5 rounded bg-[var(--secondary)] text-[var(--muted-foreground)]">
                      {app.runtime}
                    </span>
                    {active && (
                      <span className="flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-bold uppercase bg-emerald-500/10 text-emerald-500">
                        <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse" />
                        Live
                      </span>
                    )}
                    {isNamed && (
                      <span className="flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-semibold uppercase bg-indigo-500/15 text-indigo-400">
                        <ShieldCheck size={11} />
                        Stable URL
                      </span>
                    )}
                  </div>
                  <p className="text-xs font-mono text-[var(--muted-foreground)] truncate mt-0.5">
                    {app.domain}
                    {!active && cfg.mode === "named" && cfg.public_url && (
                      <span className="ml-2 text-indigo-400">→ {cfg.public_url}</span>
                    )}
                  </p>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  {active && !tunnel?.public_url && (
                    <span className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
                      <Loader2 size={13} className="animate-spin" /> Connecting…
                    </span>
                  )}
                  {active && tunnel?.public_url && tunnel.connected === false && <Reconnecting tunnel={tunnel} />}
                  {active && tunnel?.public_url && (
                    <div className="flex items-center gap-1.5 bg-[var(--background)] rounded-lg px-2.5 py-1.5 border border-[var(--border)]">
                      <span
                        className={cn(
                          "text-xs font-mono max-w-[240px] truncate",
                          tunnel.connected === false ? "text-[var(--muted-foreground)] line-through" : "text-emerald-500",
                        )}
                      >
                        {tunnel.public_url}
                      </span>
                      <button
                        onClick={() => onCopy(tunnel.public_url, `url:${key}`)}
                        className="p-1 rounded hover:bg-[var(--card-hover)]"
                        title="Copy URL"
                      >
                        {copiedKey === `url:${key}` ? (
                          <CheckCircle2 size={14} className="text-emerald-500" />
                        ) : (
                          <Copy size={14} className="text-[var(--muted-foreground)]" />
                        )}
                      </button>
                      <a
                        href={tunnel.public_url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="p-1 rounded hover:bg-[var(--card-hover)]"
                        title="Open in new tab"
                      >
                        <ExternalLink size={14} className="text-[var(--muted-foreground)]" />
                      </a>
                    </div>
                  )}

                  <CaptureToggle
                    site={key}
                    enabled={Boolean(cfg.capture)}
                    onToggle={(enabled) => onCapture(key, enabled)}
                    compact
                  />

                  <button
                    onClick={() => onToggleConfig(key)}
                    className={cn(
                      "flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border transition-colors",
                      isOpen
                        ? "border-indigo-500/50 bg-indigo-500/10 text-indigo-400"
                        : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                    )}
                    title="Configure quick or stable Cloudflare tunnel for this app"
                  >
                    <Settings2 size={13} />
                    Configure
                  </button>

                  {active ? (
                    <button
                      onClick={() => onStop(key)}
                      disabled={isStopping}
                      className={cn(
                        "flex items-center gap-1.5 px-3 py-1.5 rounded-lg font-medium text-xs bg-red-500/10 text-red-500 hover:bg-red-500/20",
                        isStopping && "opacity-50 cursor-not-allowed",
                      )}
                    >
                      {isStopping ? <Loader2 size={14} className="animate-spin" /> : <Square size={14} />}
                      {isStopping ? "Stopping..." : "Stop"}
                    </button>
                  ) : running ? (
                    <button
                      onClick={() => onStart(key)}
                      disabled={isStarting}
                      className={cn(
                        "flex items-center gap-1.5 px-3 py-1.5 rounded-lg font-medium text-xs bg-blue-500/10 text-blue-500 hover:bg-blue-500/20",
                        isStarting && "opacity-50 cursor-not-allowed",
                      )}
                    >
                      {isStarting ? <Loader2 size={14} className="animate-spin" /> : <Play size={14} />}
                      {isStarting ? "Starting..." : "Share"}
                    </button>
                  ) : null}
                </div>
              </div>

              {isOpen && (
                <TunnelConfigPanel
                  config={cfg}
                  active={active}
                  copiedKey={copiedKey}
                  onCopy={onCopy}
                  onCancel={() => onToggleConfig(key)}
                  onSave={(payload, restart) => onSaveConfig(key, payload, restart)}
                />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

function TunnelConfigPanel({
  config,
  active,
  copiedKey,
  onCopy,
  onCancel,
  onSave,
}: {
  config: ShareConfig;
  active: boolean;
  copiedKey: string | null;
  onCopy: (text: string, key: string) => void;
  onCancel: () => void;
  onSave: (
    payload: ShareConfigPayload,
    restartActive: boolean,
  ) => Promise<void>;
}) {
  const [mode, setMode] = useState<"quick" | "named">(config.mode || "quick");
  const [publicUrl, setPublicUrl] = useState(config.public_url || "");
  const [token, setToken] = useState("");
  const [clearToken, setClearToken] = useState(false);
  const [basicUser, setBasicUser] = useState(config.basic_auth_user || "");
  const [basicPass, setBasicPass] = useState("");
  const [clearBasicAuth, setClearBasicAuth] = useState(false);
  const [ipAllowText, setIpAllowText] = useState((config.ip_allowlist ?? []).join(", "));
  const [headersText, setHeadersText] = useState(
    Object.entries(config.custom_headers ?? {})
      .map(([k, v]) => `${k}: ${v}`)
      .join("\n"),
  );
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const submit = async (restartActive: boolean) => {
    setErr(null);
    setSaving(true);
    try {
      const ip_allowlist = ipAllowText
        .split(/[\s,]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      const custom_headers: Record<string, string> = {};
      for (const line of headersText.split("\n")) {
        const trimmed = line.trim();
        if (!trimmed) continue;
        const idx = trimmed.indexOf(":");
        if (idx <= 0) {
          throw new Error(`Invalid custom header line "${trimmed}" (use Header-Name: value)`);
        }
        custom_headers[trimmed.slice(0, idx).trim()] = trimmed.slice(idx + 1).trim();
      }
      await onSave(
        {
          mode,
          public_url: publicUrl,
          token,
          clear_token: clearToken,
          basic_auth_user: clearBasicAuth ? "" : basicUser.trim(),
          basic_auth_pass: clearBasicAuth ? "" : basicPass,
          clear_basic_auth: clearBasicAuth,
          ip_allowlist,
          custom_headers,
        },
        restartActive,
      );
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const svcCopyKey = `svc:${config.site_name}`;

  return (
    <div className="mt-4 pt-4 border-t border-[var(--border)] space-y-4">
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          onClick={() => { setMode("quick"); setErr(null); }}
          className={cn(
            "px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors",
            mode === "quick"
              ? "border-blue-500/60 bg-blue-500/15 text-blue-400"
              : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          )}
        >
          Quick tunnel (random trycloudflare.com)
        </button>
        <button
          type="button"
          onClick={() => { setMode("named"); setClearToken(false); setErr(null); }}
          className={cn(
            "px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors",
            mode === "named"
              ? "border-indigo-500/60 bg-indigo-500/15 text-indigo-400"
              : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
          )}
        >
          Stable URL (Cloudflare Tunnel token)
        </button>
      </div>

      {mode === "named" ? (
        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs">
              <span className="font-medium text-[var(--foreground)]">Public HTTPS URL</span>
              <input
                type="url"
                value={publicUrl}
                onChange={(e) => setPublicUrl(e.target.value)}
                placeholder="https://pos-dev.yourdomain.com"
                className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-2 text-sm font-mono text-[var(--foreground)]"
              />
            </label>
            <label className="block text-xs">
              <span className="font-medium text-[var(--foreground)] flex items-center gap-1.5">
                <KeyRound size={12} /> Cloudflare Tunnel Token
                {config.has_token && !clearToken && (
                  <span className="text-[10px] font-normal text-emerald-400">(saved)</span>
                )}
              </span>
              <input
                type="password"
                value={token}
                onChange={(e) => { setToken(e.target.value); setClearToken(false); }}
                placeholder={config.has_token && !clearToken ? "Saved — leave blank to keep" : "Paste eyJhIjoi… token"}
                autoComplete="off"
                className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-2 text-sm font-mono text-[var(--foreground)]"
              />
            </label>
          </div>

          <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 space-y-2 text-xs text-[var(--muted-foreground)]">
            <div className="font-medium text-[var(--foreground)]">
              Cloudflare Zero Trust setup (one-time)
            </div>
            <ol className="list-decimal list-inside space-y-1">
              <li>
                In <strong>Cloudflare Zero Trust → Networks → Tunnels</strong>, create a Cloudflared tunnel and copy its token above.
              </li>
              <li>
                Add a <strong>Public Hostname</strong> matching the URL above and set its <strong>Service</strong> to <code className="px-1 py-0.5 rounded bg-[var(--secondary)] text-[var(--foreground)]">HTTP</code> with this URL:
              </li>
            </ol>
            <div className="flex items-center justify-between gap-2 rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5">
              <code className="font-mono text-[var(--foreground)] truncate">{config.service_url}</code>
              <button
                type="button"
                onClick={() => onCopy(config.service_url, svcCopyKey)}
                className="flex items-center gap-1 text-xs text-blue-400 hover:underline flex-shrink-0"
              >
                {copiedKey === svcCopyKey ? <CheckCircle2 size={13} className="text-emerald-500" /> : <Copy size={13} />}
                {copiedKey === svcCopyKey ? "Copied" : "Copy"}
              </button>
            </div>
          </div>
        </div>
      ) : (
        <div className="text-xs text-[var(--muted-foreground)] space-y-2">
          <p>
            Quick mode starts a free <code className="px-1 py-0.5 rounded bg-[var(--secondary)]">trycloudflare.com</code> tunnel with no Cloudflare account needed. The URL changes whenever you restart sharing.
          </p>
          {config.has_token && (
            <label className="flex items-center gap-2 text-[var(--foreground)]">
              <input
                type="checkbox"
                checked={clearToken}
                onChange={(e) => setClearToken(e.target.checked)}
              />
              Also forget saved Cloudflare tunnel token
            </label>
          )}
        </div>
      )}

      <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 space-y-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 text-xs font-medium text-[var(--foreground)]">
            <ShieldCheck size={14} className="text-emerald-400" />
            Access Gate &amp; Traffic Policy
            <span className="text-[10px] font-normal px-1.5 py-0.5 rounded bg-emerald-500/15 text-emerald-300">
              ngrok Pro-Style
            </span>
          </div>
          {config.has_basic_auth && !clearBasicAuth && (
            <span className="text-[11px] text-emerald-400">Basic Auth active ({config.basic_auth_user})</span>
          )}
        </div>

        <div className="grid gap-3 sm:grid-cols-2">
          <label className="block text-xs">
            <span className="text-[var(--muted-foreground)]">Basic Auth Username (optional)</span>
            <input
              value={basicUser}
              onChange={(e) => {
                setBasicUser(e.target.value);
                setClearBasicAuth(false);
              }}
              placeholder="client-demo"
              className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-xs font-mono"
            />
          </label>
          <label className="block text-xs">
            <span className="text-[var(--muted-foreground)]">Basic Auth Password</span>
            <input
              type="password"
              value={basicPass}
              onChange={(e) => {
                setBasicPass(e.target.value);
                setClearBasicAuth(false);
              }}
              placeholder={config.has_basic_auth && !clearBasicAuth ? "Saved — leave blank to keep" : "Set password"}
              autoComplete="new-password"
              className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-xs font-mono"
            />
          </label>
        </div>

        {config.has_basic_auth && (
          <label className="flex items-center gap-2 text-xs text-[var(--muted-foreground)]">
            <input
              type="checkbox"
              checked={clearBasicAuth}
              onChange={(e) => setClearBasicAuth(e.target.checked)}
            />
            Remove Basic Auth protection
          </label>
        )}

        <div className="grid gap-3 sm:grid-cols-2">
          <label className="block text-xs">
            <span className="text-[var(--muted-foreground)]">IP / CIDR Allowlist (comma-separated)</span>
            <input
              value={ipAllowText}
              onChange={(e) => setIpAllowText(e.target.value)}
              placeholder="203.0.113.10, 198.51.100.0/24"
              className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-xs font-mono"
            />
          </label>
          <label className="block text-xs">
            <span className="text-[var(--muted-foreground)]">Custom Upstream Headers (one per line)</span>
            <textarea
              value={headersText}
              onChange={(e) => setHeadersText(e.target.value)}
              rows={2}
              placeholder="X-Preview-Reviewer: client"
              className="mt-1 w-full rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-xs font-mono"
            />
          </label>
        </div>
      </div>

      {err && <p className="text-xs text-red-400">{err}</p>}

      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          disabled={saving}
          onClick={() => submit(false)}
          className="px-3.5 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-500 disabled:opacity-50"
        >
          {saving ? "Saving…" : "Save"}
        </button>
        {active && (
          <button
            type="button"
            disabled={saving}
            onClick={() => submit(true)}
            className="px-3.5 py-1.5 rounded-lg text-xs font-medium bg-emerald-600 text-white hover:bg-emerald-500 disabled:opacity-50"
          >
            {saving ? "Applying…" : "Save & Restart Tunnel"}
          </button>
        )}
        <button
          type="button"
          disabled={saving}
          onClick={onCancel}
          className="px-3 py-1.5 rounded-lg text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
        >
          Cancel
        </button>
      </div>
    </div>
  );
}
