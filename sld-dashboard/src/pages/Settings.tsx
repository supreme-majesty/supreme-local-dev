import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Code,
  Terminal,
  Server,
  Palette,
  Globe,
} from "lucide-react";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
} from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { useAppStore } from "@/stores/useAppStore";
import {
  useSldState,
  usePHPVersions,
  useEditors,
} from "@/hooks/use-daemon";
import { v2 } from "@/api/v2";
import { JobConsole } from "@/components/projects/JobConsole";
import { AutomationSettings } from "@/components/projects/AutomationSettings";
import { SchedulesCard } from "@/components/settings/SchedulesCard";
import { TeamManifestCard } from "@/components/settings/TeamManifestCard";
import { McpSettingsCard } from "@/components/settings/McpSettingsCard";
import { DesktopCompanionCard } from "@/components/settings/DesktopCompanionCard";
import { cn } from "@/lib/utils";
import { ThemeSwitcher } from "@/components/ui/ThemeSwitcher";
import { ManageEditorsModal } from "@/components/EditorSelector";
import { useToast } from "@/hooks/useToast";

function SettingsSection({
  title,
  description,
  icon,
  children,
}: {
  title: string;
  description: string;
  icon: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <Card>
      <CardHeader>
        <div className="flex items-center gap-3">
          <div className="p-2 rounded-lg bg-[var(--primary)]/10 text-[var(--primary)]">
            {icon}
          </div>
          <div>
            <CardTitle className="text-lg">{title}</CardTitle>
            <CardDescription>{description}</CardDescription>
          </div>
        </div>
      </CardHeader>
      <CardContent className="space-y-4 pt-0">{children}</CardContent>
    </Card>
  );
}

function SettingsRow({
  label,
  description,
  children,
}: {
  label: string;
  description?: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex items-center justify-between p-4 rounded-lg bg-[var(--muted)]/30 border border-[var(--border)]">
      <div>
        <p className="font-medium text-[var(--foreground)]">{label}</p>
        {description && (
          <p className="text-sm text-[var(--muted-foreground)]">
            {description}
          </p>
        )}
      </div>
      <div>{children}</div>
    </div>
  );
}

export default function Settings() {
  const queryClient = useQueryClient();
  const { themePreference, setTheme } = useAppStore();
  const { data: state, isLoading: isStateLoading } = useSldState();
  const { data: sys } = useQuery({ queryKey: ["v2", "system"], queryFn: v2.system });
  const { data: settings } = useQuery({ queryKey: ["v2", "settings"], queryFn: v2.settings });
  const { data: phpVersions, isLoading: isVersionsLoading } = usePHPVersions();
  const { data: editors = [] } = useEditors();
  const { success, error: toastError } = useToast();

  const [savingEditor, setSavingEditor] = useState(false);
  const [manageEditorsOpen, setManageEditorsOpen] = useState(false);

  const activeTld = sys?.tld || state?.tld || "localhost";
  const [tldInput, setTldInput] = useState(activeTld);
  const [updateProjects, setUpdateProjects] = useState(true);
  const [restartRunning, setRestartRunning] = useState(true);
  const [savingTld, setSavingTld] = useState(false);
  const [tldError, setTldError] = useState<string | null>(null);
  const [tldJob, setTldJob] = useState<{ id: string; title: string } | null>(null);

  useEffect(() => {
    setTldInput(activeTld);
  }, [activeTld]);

  const normalizedTld = tldInput.trim().toLowerCase().replace(/^\.+|\.+$/g, "");
  const tldChanged = normalizedTld.length > 0 && normalizedTld !== activeTld;

  const handleApplyTld = async (target?: string) => {
    const next = (target ?? normalizedTld).trim().toLowerCase().replace(/^\.+|\.+$/g, "");
    if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(next)) {
      setTldError("Enter a valid TLD label (letters, digits, hyphens — e.g. test, localhost, local).");
      return;
    }
    setTldError(null);
    setSavingTld(true);
    try {
      const job = await v2.setTLD(next, updateProjects, restartRunning);
      setTldInput(next);
      setTldJob({ id: job.id, title: `Switching TLD to .${next}` });
    } catch (e) {
      setTldError((e as Error).message);
    } finally {
      setSavingTld(false);
    }
  };

  const handleDefaultEditorChange = async (editorId: string) => {
    setSavingEditor(true);
    try {
      const updated = await v2.updateSettings({ default_editor: editorId });
      queryClient.setQueryData(["v2", "settings"], updated);
      const label = editors.find((e) => e.id === editorId)?.name || "Ask every time";
      success("Default editor updated", label);
    } catch (e) {
      toastError("Could not save default editor", (e as Error).message);
    } finally {
      setSavingEditor(false);
    }
  };

  if (isStateLoading) {
    return (
      <div className="flex items-center justify-center h-64">
        <div className="animate-spin rounded-full h-8 w-8 border-b-2 border-[var(--primary)] text-[var(--primary)]"></div>
      </div>
    );
  }

  return (
    <div className="space-y-6 animate-fade-in">
      {/* Page Header */}
      <div>
        <h1 className="text-2xl font-bold gradient-text">Settings</h1>
        <p className="text-[var(--muted-foreground)]">
          Configure Supreme Local Dev — changes save automatically
        </p>
      </div>

      {/* Editor & Workflow */}
      <SettingsSection
        title="Editor & Workflow"
        description="Default code editor for one-click opening from Projects and the Command Palette"
        icon={<Code size={20} />}
      >
        <SettingsRow
          label="Default Code Editor"
          description="Choose an editor to open projects in one click (hold Shift on the Projects page to pick a different editor)"
        >
          <select
            value={settings?.default_editor ?? ""}
            disabled={savingEditor || !settings}
            onChange={(e) => handleDefaultEditorChange(e.target.value)}
            className="h-9 min-w-[200px] rounded-lg border border-[var(--border)] bg-[var(--input)] px-3 text-sm text-[var(--foreground)] focus:outline-none focus:border-[var(--ring)]"
          >
            <option value="">Ask every time</option>
            {settings?.default_editor &&
              !editors.some((ed) => ed.id === settings.default_editor) && (
                <option value={settings.default_editor}>
                  {settings.default_editor} (not enabled)
                </option>
              )}
            {editors.map((ed) => (
              <option key={ed.id} value={ed.id}>
                {ed.name}
              </option>
            ))}
          </select>
        </SettingsRow>
        <SettingsRow
          label="Installed Editors & IDEs"
          description="Control which editors appear in Project Details, Projects, and the Command Palette"
        >
          <div className="flex flex-wrap items-center justify-end gap-2 max-w-md">
            <div className="flex flex-wrap justify-end gap-1">
              {editors.slice(0, 5).map((ed) => (
                <span
                  key={ed.id}
                  className="px-2 py-0.5 rounded-md text-xs bg-[var(--muted)] text-[var(--foreground)]"
                >
                  {ed.name}
                </span>
              ))}
              {editors.length > 5 && (
                <span className="px-2 py-0.5 rounded-md text-xs bg-[var(--muted)] text-[var(--muted-foreground)]">
                  +{editors.length - 5} more
                </span>
              )}
            </div>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => setManageEditorsOpen(true)}
            >
              Manage Editors
            </Button>
          </div>
        </SettingsRow>
      </SettingsSection>

      <ManageEditorsModal
        isOpen={manageEditorsOpen}
        onClose={() => setManageEditorsOpen(false)}
      />

      {/* Persisted Automation & Auto-Sleep */}
      <AutomationSettings />

      {/* Scheduled Jobs & Auto-Maintenance */}
      <SchedulesCard />

      {/* Team Onboarding Manifest (sld.team.yaml) */}
      <TeamManifestCard />

      {/* Local MCP Server (AI Agent Bridge) */}
      <McpSettingsCard />

      {/* PHP Settings */}
      <SettingsSection
        title="PHP Configuration"
        description="Manage PHP versions and settings"
        icon={<Terminal size={20} />}
      >
        <SettingsRow
          label="PHP Versions"
          description="Each project picks its own version (apps.<name>.version in .sld/config.yaml)"
        >
          <div className="flex flex-wrap items-center gap-2">
            {isVersionsLoading ? (
              <div className="h-7 w-32 bg-[var(--muted)] animate-pulse rounded-lg" />
            ) : (
              (phpVersions || []).map((v) => (
                <span
                  key={v}
                  className="px-2.5 py-1 rounded-md text-xs font-mono bg-[var(--muted)] text-[var(--foreground)]"
                >
                  PHP {v}
                </span>
              ))
            )}
          </div>
        </SettingsRow>
      </SettingsSection>

      {/* Server Settings */}
      <SettingsSection
        title="Server"
        description="Router ports and local domain TLD"
        icon={<Server size={20} />}
      >
        <SettingsRow label="HTTP / HTTPS Ports" description="Router ports (change on the Setup page)">
          <span className="px-3 py-1.5 rounded-lg bg-[var(--input)] border border-[var(--border)] text-[var(--foreground)] font-mono text-sm">
            {sys?.http_port ?? state?.port ?? "80"} / {sys?.https_port ?? "443"}
          </span>
        </SettingsRow>
        <div className="p-4 rounded-lg bg-[var(--muted)]/30 border border-[var(--border)] space-y-3">
          <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
            <div>
              <p className="font-medium text-[var(--foreground)] flex items-center gap-1.5">
                <Globe size={15} className="text-[var(--primary)]" />
                TLD Domain
              </p>
              <p className="text-sm text-[var(--muted-foreground)]">
                Top-level domain for local sites (currently <code className="font-mono">*.{activeTld}</code>).
                Switching updates router certificates and wildcard DNS.
              </p>
            </div>
            <div className="flex items-center gap-2">
              <div className="flex items-center gap-1">
                <span className="text-[var(--muted-foreground)] font-mono">.</span>
                <input
                  type="text"
                  value={tldInput}
                  onChange={(e) => {
                    setTldInput(e.target.value);
                    setTldError(null);
                  }}
                  placeholder="test"
                  className={cn(
                    "w-28 px-3 py-1.5 rounded-lg text-sm",
                    "bg-[var(--input)] border border-[var(--border)]",
                    "text-[var(--foreground)] font-mono",
                    "focus:outline-none focus:border-[var(--ring)]"
                  )}
                />
              </div>
              <Button
                size="sm"
                variant="primary"
                disabled={savingTld || !tldChanged}
                onClick={() => handleApplyTld()}
              >
                {savingTld ? "Applying…" : "Apply TLD"}
              </Button>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-xs">
            <span className="text-[var(--muted-foreground)]">Presets:</span>
            {(["test", "localhost"] as const).map((preset) => (
              <button
                key={preset}
                type="button"
                onClick={() => {
                  setTldInput(preset);
                  setTldError(null);
                }}
                className={cn(
                  "px-2.5 py-1 rounded-md font-mono border transition-colors",
                  normalizedTld === preset
                    ? "bg-[var(--primary)]/15 border-[var(--primary)]/40 text-[var(--primary)]"
                    : "bg-[var(--card)] border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                )}
              >
                .{preset}
              </button>
            ))}
          </div>

          <div className="flex flex-col sm:flex-row sm:items-center gap-3 text-xs text-[var(--muted-foreground)]">
            <label className="flex items-center gap-2 cursor-pointer text-[var(--foreground)]">
              <input
                type="checkbox"
                checked={updateProjects}
                onChange={(e) => setUpdateProjects(e.target.checked)}
              />
              Rewrite existing project <code className="font-mono">.sld/config.yaml</code> domains to <code className="font-mono">.{normalizedTld || activeTld}</code>
            </label>
            <label className="flex items-center gap-2 cursor-pointer text-[var(--foreground)]">
              <input
                type="checkbox"
                checked={restartRunning}
                onChange={(e) => setRestartRunning(e.target.checked)}
              />
              Restart running projects
            </label>
          </div>

          {normalizedTld === "dev" && (
            <p className="text-xs text-amber-400">
              Note: <code className="font-mono">.dev</code> is HSTS-preloaded by browsers — HTTPS works once SLD&apos;s CA certificate is trusted (see Setup), while plain <code className="font-mono">http://</code> is blocked by Chrome/Firefox.
            </p>
          )}
          {normalizedTld !== "localhost" && normalizedTld !== activeTld && normalizedTld.length > 0 && (
            <p className="text-xs text-[var(--muted-foreground)]">
              After switching to <code className="font-mono">.{normalizedTld}</code>, run the one-time split-DNS command shown on the <strong>Setup</strong> page so your OS resolves <code className="font-mono">*.{normalizedTld}</code>.
            </p>
          )}
          {tldError && <p className="text-xs text-red-400">{tldError}</p>}
        </div>
      </SettingsSection>

      {/* UI Settings */}
      <SettingsSection
        title="Appearance"
        description="Customize the dashboard appearance"
        icon={<Palette size={20} />}
      >
        <SettingsRow
          label="Theme"
          description={
            themePreference === "system"
              ? "Follows your system setting"
              : "Choose light or dark mode, or follow your system"
          }
        >
          <ThemeSwitcher value={themePreference} onChange={setTheme} />
        </SettingsRow>
      </SettingsSection>

      <DesktopCompanionCard />

      {/* About */}
      <Card>
        <div className="text-center py-6">
          <div className="w-16 h-16 mx-auto mb-4 rounded-2xl bg-gradient-to-br from-blue-500 to-indigo-600 flex items-center justify-center">
            <span className="text-white text-2xl font-bold">S</span>
          </div>
          <h3 className="text-xl font-bold text-[var(--foreground)]">
            Supreme Local Dev
          </h3>
          <p className="text-[var(--muted-foreground)] text-sm">
            Version {__APP_VERSION__}
          </p>
          <p className="text-[var(--muted-foreground)] text-xs mt-2">
            High-performance local development environment
          </p>
        </div>
      </Card>
      {tldJob && (
        <JobConsole
          jobId={tldJob.id}
          title={tldJob.title}
          onClose={() => setTldJob(null)}
          onFinished={() => {
            queryClient.invalidateQueries({ queryKey: ["v2", "system"] });
            queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
            queryClient.invalidateQueries({ queryKey: ["sites"] });
            queryClient.invalidateQueries({ queryKey: ["state"] });
          }}
        />
      )}
    </div>
  );
}
