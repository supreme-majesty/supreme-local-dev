import { useState } from "react";
import { Switch } from "@/components/ui/Switch";
import {
  Puzzle,
  Download,
  ExternalLink,
  RefreshCw,
  ActivitySquare,
  FileCode,
  Copy,
  Check,
} from "lucide-react";
import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { cn } from "@/lib/utils";
import {
  usePlugins,
  useTogglePluginMutation,
  useInstallPluginMutation,
  usePluginHealth,
} from "@/hooks/use-daemon";
import { type Plugin } from "@/api/daemon";
import { PluginLogsModal } from "@/components/dashboard/PluginLogsModal";

function PluginCard({ plugin }: { plugin: Plugin }) {
  const toggleMutation = useTogglePluginMutation();
  const installMutation = useInstallPluginMutation();

  const loading = toggleMutation.isPending || installMutation.isPending;
  const isRunning = plugin.status === "running";

  const handleToggle = () => {
    toggleMutation.mutate({ id: plugin.id, enabled: !isRunning });
  };

  const handleInstall = () => {
    installMutation.mutate(plugin.id);
  };

  // Map ID to icon (since backend doesn't send emojis yet)
  const icons: Record<string, string> = {
    redis: "🔴",
    mailpit: "📬",
    postgres: "🐘",
    minio: "📦",
    meilisearch: "🔍",
    rabbitmq: "🐇",
    soketi: "🔌",
  };

  const { data: health } = usePluginHealth(plugin.id);
  const [showLogs, setShowLogs] = useState(false);
  const [showEnv, setShowEnv] = useState(false);
  const [copied, setCopied] = useState(false);

  const copyEnv = async () => {
    if (!plugin.env) return;
    try {
      await navigator.clipboard.writeText(plugin.env);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      /* clipboard unavailable: the snippet stays visible to copy by hand */
    }
  };

  return (
    <>
      <div
        className={cn(
          "p-5 rounded-xl border transition-all duration-200",
          isRunning
            ? "bg-gradient-to-br from-blue-500/5 to-indigo-500/5 border-blue-500/20"
            : "bg-[var(--card)] border-[var(--border)] hover:border-[var(--muted-foreground)]/30"
        )}
      >
        <div className="flex items-start justify-between mb-4">
          <div className="flex items-center gap-3">
            <span className="text-2xl">{icons[plugin.id] || "🧩"}</span>
            <div>
              <div className="flex items-center gap-2">
                <h3 className="font-semibold text-[var(--foreground)]">
                  {plugin.name}
                </h3>
                {plugin.status === "installing" && (
                  <span className="text-xs text-blue-400 animate-pulse">
                    Installing...
                  </span>
                )}
                {isRunning && health && (
                  <div
                    className={cn(
                      "w-2 h-2 rounded-full",
                      health.healthy ? "bg-green-500" : "bg-red-500"
                    )}
                    title={
                      health.message ||
                      (health.healthy ? "Healthy" : "Unhealthy")
                    }
                  />
                )}
              </div>

              <p className="text-xs text-[var(--muted-foreground)] font-mono">
                v{plugin.version}
              </p>
            </div>
          </div>

          {plugin.installed ? (
            <Switch
              checked={isRunning}
              onCheckedChange={handleToggle}
              loading={loading}
            />
          ) : (
            <Button
              size="sm"
              variant="secondary"
              onClick={handleInstall}
              loading={loading}
            >
              <Download size={14} />
              Install
            </Button>
          )}
        </div>
        <p className="text-sm text-[var(--muted-foreground)] mb-4 min-h-10">
          {plugin.description}
        </p>
        <div className="flex items-center gap-2">
          {plugin.installed && (
            <button
              onClick={() => setShowLogs(true)}
              className={cn(
                "flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm",
                "bg-[var(--muted)]/50 text-[var(--muted-foreground)]",
                "hover:bg-[var(--muted)] hover:text-[var(--foreground)]",
                "transition-colors duration-200"
              )}
            >
              <ActivitySquare size={14} />
              Logs
            </button>
          )}

          {plugin.env && (
            <button
              onClick={() => setShowEnv((v) => !v)}
              aria-expanded={showEnv}
              className={cn(
                "flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm",
                "bg-[var(--muted)]/50 text-[var(--muted-foreground)]",
                "hover:bg-[var(--muted)] hover:text-[var(--foreground)]",
                "transition-colors duration-200"
              )}
            >
              <FileCode size={14} />
              .env
            </button>
          )}

          {plugin.ui_url && isRunning && (
            <a
              href={plugin.ui_url}
              target="_blank"
              rel="noreferrer"
              title={plugin.ui_url}
              className={cn(
                "flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-sm",
                "bg-[var(--primary)]/10 text-[var(--primary)]",
                "hover:bg-[var(--primary)]/20",
                "transition-colors duration-200"
              )}
            >
              <ExternalLink size={14} />
              {plugin.ui_label || "Open UI"}
            </a>
          )}
        </div>

        {showEnv && plugin.env && (
          <div className="mt-3 rounded-lg border border-[var(--border)] bg-[var(--muted)]/30">
            <div className="flex items-center justify-between px-3 py-1.5 border-b border-[var(--border)]">
              <span className="text-xs text-[var(--muted-foreground)]">
                Paste into your project's <code className="font-mono">.env</code>
                {plugin.host && (
                  <>
                    {" "}· host <code className="font-mono">{plugin.host}</code>
                  </>
                )}
              </span>
              <button
                onClick={copyEnv}
                className="flex items-center gap-1 text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              >
                {copied ? <Check size={12} /> : <Copy size={12} />}
                {copied ? "Copied" : "Copy"}
              </button>
            </div>
            <pre className="px-3 py-2 text-xs font-mono overflow-x-auto whitespace-pre">{plugin.env}</pre>
          </div>
        )}
      </div>

      <PluginLogsModal
        isOpen={showLogs}
        onClose={() => setShowLogs(false)}
        pluginId={plugin.id}
        pluginName={plugin.name}
      />
    </>
  );
}

export default function Plugins() {
  const { data: plugins = [], isLoading, refetch } = usePlugins();

  const enabledCount = plugins.filter((p) => p.status === "running").length;

  if (isLoading) {
    return (
      <div className="flex items-center justify-center h-64">
        <div className="animate-spin rounded-full h-8 w-8 border-b-2 border-[var(--primary)] text-[var(--primary)]"></div>
      </div>
    );
  }

  return (
    <div className="space-y-6 animate-fade-in">
      {/* Page Header */}
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-4">
        <div>
          <h1 className="text-2xl font-bold gradient-text">Plugins</h1>
          <p className="text-[var(--muted-foreground)]">
            {enabledCount} active services
          </p>
        </div>
        <Button variant="secondary" onClick={() => refetch()}>
          <RefreshCw size={16} />
          Refresh
        </Button>
      </div>

      {/* Plugin Grid */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        {plugins.map((plugin) => (
          <PluginCard key={plugin.id} plugin={plugin} />
        ))}
      </div>

      {plugins.length === 0 && (
        <Card>
          <div className="text-center py-10 text-[var(--muted-foreground)]">
            No plugins found. Is the daemon running?
          </div>
        </Card>
      )}

      {/* Coming Soon Notice */}
      <Card>
        <div className="text-center py-6">
          <Puzzle
            size={32}
            className="mx-auto mb-3 text-[var(--muted-foreground)] opacity-50"
          />
          <p className="text-[var(--muted-foreground)]">
            More plugins coming soon!
          </p>
        </div>
      </Card>
    </div>
  );
}
