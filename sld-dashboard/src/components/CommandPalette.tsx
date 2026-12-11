/* eslint-disable @typescript-eslint/no-explicit-any */
import { useState, useEffect, useCallback, useRef } from "react";
import { useNavigate } from "react-router-dom";
import {
  Command,
  Search,
  LayoutDashboard,
  FolderOpen,
  Globe,
  Puzzle,
  Zap,
  Share2,
  Settings,
  Stethoscope,
  RefreshCw,
  ExternalLink,
  Play,
  Square,
  RotateCw,
  ScrollText,
  TerminalSquare,
  Code2,
  Mail,
  Database,
  Layers,
  HardDrive,
  Bug,
  FlaskConical,
  Gauge,
  Server,
  Activity,
  Wrench,
  FileText,
} from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { cn } from "@/lib/utils";
import { v2, type ProjectView, type ProjectAction, type WorkspaceProfile } from "@/api/v2";
import { useEditors, useOpenInEditorMutation } from "@/hooks/use-daemon";
import { useToast } from "@/hooks/useToast";

interface CommandItem {
  id: string;
  label: string;
  description?: string;
  icon: React.ElementType;
  category: "navigation" | "php" | "services" | "projects" | "sites" | "actions";
  action: () => void | Promise<void>;
  keywords?: string[];
}

interface Site {
  name: string;
  domain: string;
  url?: string;
}

export function CommandPalette() {
  const [isOpen, setIsOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [selectedIndex, setSelectedIndex] = useState(0);
  const [sites, setSites] = useState<Site[]>([]);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { toast } = useToast();
  const [projects, setProjects] = useState<ProjectView[]>([]);
  const [profiles, setProfiles] = useState<WorkspaceProfile[]>([]);
  const [defaultEditorId, setDefaultEditorId] = useState<string>("");
  const { data: editors = [] } = useEditors();
  const openEditor = useOpenInEditorMutation();

  // Fetch sites and projects for dynamic commands
  useEffect(() => {
    if (isOpen) {
      fetch("/api/sites")
        .then((res) => (res.ok ? res.json() : []))
        .then((data) => setSites(Array.isArray(data) ? data : []))
        .catch(console.error);
      v2.projects()
        .then((data) => setProjects(Array.isArray(data) ? data : []))
        .catch(console.error);
      v2.profiles()
        .then((data) => setProfiles(Array.isArray(data?.profiles) ? data.profiles : []))
        .catch(() => undefined);
      v2.settings()
        .then((s) => setDefaultEditorId(s.default_editor || ""))
        .catch(() => undefined);
    }
  }, [isOpen]);

  const runProjectAction = async (project: ProjectView, action: ProjectAction) => {
    const verb = { setup: "Setting up", start: "Starting", stop: "Stopping", restart: "Restarting", destroy: "Removing" }[action];
    try {
      await v2.action(project.id, action);
      toast("info", `${verb} ${project.name}…`, "Progress is shown on the project page.");
    } catch (e) {
      toast("error", `Could not ${action} ${project.name}`, (e as Error).message);
    } finally {
      queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
      queryClient.invalidateQueries({ queryKey: ["v2", "project", project.id] });
    }
  };

  // Define static commands
  const staticCommands: CommandItem[] = [
    // Navigation
    {
      id: "nav-dashboard",
      label: "Go to Dashboard",
      icon: LayoutDashboard,
      category: "navigation",
      action: () => navigate("/"),
      keywords: ["home", "main"],
    },
    {
      id: "nav-projects",
      label: "Go to Projects",
      icon: FolderOpen,
      category: "navigation",
      action: () => navigate("/projects"),
      keywords: ["sites", "folders"],
    },
    {
      id: "nav-domains",
      label: "Go to Domains",
      icon: Globe,
      category: "navigation",
      action: () => navigate("/domains"),
      keywords: ["dns", "hosts"],
    },
    {
      id: "nav-plugins",
      label: "Go to Plugins",
      icon: Puzzle,
      category: "navigation",
      action: () => navigate("/plugins"),
      keywords: ["extensions", "redis", "mailhog"],
    },
    {
      id: "nav-xray",
      label: "Go to X-Ray",
      description: "HTTP Traffic Inspector",
      icon: Zap,
      category: "navigation",
      action: () => navigate("/xray"),
      keywords: ["traffic", "inspector", "logs", "requests"],
    },
    {
      id: "nav-share",
      label: "Go to Share",
      description: "Public tunnels",
      icon: Share2,
      category: "navigation",
      action: () => navigate("/share"),
      keywords: ["tunnel", "cloudflare", "public"],
    },
    {
      id: "nav-settings",
      label: "Go to Settings",
      icon: Settings,
      category: "navigation",
      action: () => navigate("/settings"),
      keywords: ["config", "preferences"],
    },
    {
      id: "nav-doctor",
      label: "Go to Doctor",
      description: "System health check",
      icon: Stethoscope,
      category: "navigation",
      action: () => navigate("/doctor"),
      keywords: ["health", "diagnostics"],
    },
    {
      id: "nav-database",
      label: "Go to Database",
      icon: Database,
      category: "navigation",
      action: () => navigate("/database"),
      keywords: ["db", "mysql", "postgres", "sql", "studio"],
    },
    {
      id: "nav-redis",
      label: "Go to Redis Browser",
      description: "Inspect keys, caches & queues",
      icon: Layers,
      category: "navigation",
      action: () => navigate("/redis"),
      keywords: ["redis", "cache", "queue", "keys", "ttl"],
    },
    {
      id: "nav-storage",
      label: "Go to S3 / MinIO Storage",
      description: "Browse local buckets & objects",
      icon: HardDrive,
      category: "navigation",
      action: () => navigate("/storage"),
      keywords: ["s3", "minio", "storage", "buckets", "files", "uploads"],
    },
    {
      id: "nav-dumps",
      label: "Go to Live Dumps",
      description: "X-Ray debug dump stream",
      icon: Bug,
      category: "navigation",
      action: () => navigate("/xray?mode=dumps"),
      keywords: ["dumps", "ray", "debug", "dd", "var_dump"],
    },
    {
      id: "nav-api-lab",
      label: "Go to Webhook & API Lab",
      description: "Saved requests & signed HMAC webhooks",
      icon: FlaskConical,
      category: "navigation",
      action: () => navigate("/xray?mode=lab"),
      keywords: ["webhook", "stripe", "paystack", "github", "shopify", "hmac", "postman", "api", "lab"],
    },
    {
      id: "nav-bench",
      label: "Go to HTTP Benchmark Runner",
      description: "Concurrent load & P95/P99 latency tests",
      icon: Gauge,
      category: "navigation",
      action: () => navigate("/xray?mode=bench"),
      keywords: ["benchmark", "load", "perf", "latency", "rps", "stress"],
    },
    {
      id: "nav-mocks",
      label: "Go to Local Mock API Server",
      description: "Stub third-party APIs on mock.sld.<tld>",
      icon: Server,
      category: "navigation",
      action: () => navigate("/xray?mode=mocks"),
      keywords: ["mock", "stub", "fake", "stripe", "paystack", "webhook", "api"],
    },
    {
      id: "nav-mail",
      label: "Go to Mail",
      description: "Caught outgoing email",
      icon: Mail,
      category: "navigation",
      action: () => navigate("/mail"),
      keywords: ["inbox", "mailpit", "email", "smtp"],
    },
    {
      id: "nav-logs",
      label: "Go to Logs",
      icon: FileText,
      category: "navigation",
      action: () => navigate("/logs"),
      keywords: ["output", "errors"],
    },
    {
      id: "nav-system",
      label: "Go to System Status",
      icon: Activity,
      category: "navigation",
      action: () => navigate("/system"),
      keywords: ["cpu", "memory", "docker", "resources"],
    },
    {
      id: "nav-setup",
      label: "Go to Setup",
      icon: Wrench,
      category: "navigation",
      action: () => navigate("/setup"),
      keywords: ["dns", "https", "certificate", "router", "install"],
    },

    // Services
    {
      id: "restart-services",
      label: "Restart Router",
      description: "Reload every project route",
      icon: RefreshCw,
      category: "services",
      action: async () => {
        try {
          const res = await fetch("/api/restart", { method: "POST" });
          const body = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(body.error || res.statusText);
          toast("success", "Router restarted", "Project routes have been reloaded.");
        } catch (e) {
          toast("error", "Could not restart router", (e as Error).message);
        }
      },
      keywords: ["reload", "router", "routes"],
    },
  ];

  // Build dynamic site commands
  const siteCommands: CommandItem[] = sites.flatMap((site) => [
    {
      id: `open-${site.name}`,
      label: `Open ${site.name}`,
      description: site.domain,
      icon: ExternalLink,
      category: "sites" as const,
      action: () => {
        window.open(site.url || `http://${site.domain}`, "_blank");
      },
      keywords: ["browser", "visit"],
    },
    {
      id: `share-${site.name}`,
      label: `Share ${site.name}`,
      description: "Create public tunnel",
      icon: Share2,
      category: "sites" as const,
      action: async () => {
        try {
          const res = await fetch("/api/share/start", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ site: site.name }),
          });
          const body = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(body.error || res.statusText);
          toast("success", `${site.name} is shared`, body.message);
          queryClient.invalidateQueries({ queryKey: ["share", "status"] });
          navigate("/share");
        } catch (e) {
          toast("error", `Could not share ${site.name}`, (e as Error).message);
        }
      },
      keywords: ["tunnel", "public"],
    },
    {
      id: `ghost-${site.name}`,
      label: `Fork ${site.name}`,
      description: "Create ghost clone for experimentation",
      icon: FolderOpen,
      category: "actions" as const,
      action: async () => {
        try {
          const res = await fetch("/api/sites");
          if (!res.ok) throw new Error(res.statusText);
          const allSites = await res.json();
          const siteData = Array.isArray(allSites)
            ? allSites.find((s: any) => s.name === site.name)
            : null;
          if (!siteData?.path) {
            throw new Error(`Could not locate path for ${site.name}`);
          }
          const ghostRes = await fetch("/api/projects/ghost", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              source_path: siteData.path,
              database: "fresh",
            }),
          });
          const body = await ghostRes.json().catch(() => ({}));
          if (!ghostRes.ok) throw new Error(body.error || ghostRes.statusText);
          toast("info", `Forking ${site.name}…`, "Ghost clone started.");
          queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
        } catch (e) {
          toast("error", `Could not fork ${site.name}`, (e as Error).message);
        }
      },
      keywords: ["clone", "ghost", "duplicate", "copy"],
    },
  ]);

  // Build per-project lifecycle, logs, shell and editor commands (V2 projects)
  const projectCommands: CommandItem[] = projects
    .filter((p) => p.status !== "undetected" && p.status !== "invalid")
    .flatMap((p) => {
      const where = p.apps?.[0]?.domain || p.folder;
      const live = p.status === "running" || p.status === "partial";
      const cmds: CommandItem[] = [
        {
          id: `project-${p.id}`,
          label: `${p.name}: open project`,
          description: where,
          icon: FolderOpen,
          category: "projects",
          action: () => navigate(`/projects/${encodeURIComponent(p.id)}`),
          keywords: ["details", "overview", p.folder],
        },
      ];
      if (!p.configured) {
        cmds.push({
          id: `setup-${p.id}`,
          label: `Set up ${p.name}`,
          description: "Write .sld/config.yaml",
          icon: Wrench,
          category: "projects",
          action: () => runProjectAction(p, "setup"),
          keywords: ["configure", "init", p.folder],
        });
      } else if (live) {
        cmds.push(
          {
            id: `stop-${p.id}`,
            label: `Stop ${p.name}`,
            description: `${p.running}/${p.containers} containers running`,
            icon: Square,
            category: "projects",
            action: () => runProjectAction(p, "stop"),
            keywords: ["down", "halt", "free memory", p.folder],
          },
          {
            id: `restart-${p.id}`,
            label: `Restart ${p.name}`,
            icon: RotateCw,
            category: "projects",
            action: () => runProjectAction(p, "restart"),
            keywords: ["reload", "reboot", p.folder],
          },
        );
      } else {
        cmds.push({
          id: `start-${p.id}`,
          label: `Start ${p.name}`,
          description: where,
          icon: Play,
          category: "projects",
          action: () => runProjectAction(p, "start"),
          keywords: ["up", "run", "boot", p.folder],
        });
      }
      cmds.push(
        {
          id: `logs-${p.id}`,
          label: `${p.name}: logs`,
          icon: ScrollText,
          category: "projects",
          action: () => navigate(`/projects/${encodeURIComponent(p.id)}?tab=logs`),
          keywords: ["output", "errors", "tail", p.folder],
        },
        {
          id: `shell-${p.id}`,
          label: `${p.name}: shell`,
          description: "Interactive terminal in the app container",
          icon: TerminalSquare,
          category: "projects",
          action: () => navigate(`/projects/${encodeURIComponent(p.id)}?tab=shell`),
          keywords: ["terminal", "console", "exec", "tinker", p.folder],
        },
      );
      if (p.path) {
        const orderedEditors = defaultEditorId
          ? [...editors].sort((a, b) => Number(b.id === defaultEditorId) - Number(a.id === defaultEditorId))
          : editors;
        for (const ed of orderedEditors) {
          cmds.push({
            id: `editor-${ed.id}-${p.id}`,
            label: `Open ${p.name} in ${ed.name}`,
            description: ed.id === defaultEditorId ? `${p.path} (default)` : p.path,
            icon: Code2,
            category: "projects",
            action: () => openEditor.mutate({ path: p.path!, editor: ed.id }),
            keywords: ["editor", "code", "ide", ed.id, p.folder],
          });
        }
      }
      return cmds;
    });

  const profileCommands: CommandItem[] = profiles.map((prof) => ({
    id: `profile-${prof.id}`,
    label: `Switch Profile: ${prof.name}`,
    description: `${prof.projects.length} project(s), ${prof.plugins?.length ?? 0} plugin(s)${prof.stop_others ? " · stops others" : ""}`,
    icon: Layers,
    category: "actions",
    action: async () => {
      try {
        await v2.activateProfile(prof.id);
        toast("info", `Switching to profile "${prof.name}"…`, "Projects are starting in the background.");
        queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
        queryClient.invalidateQueries({ queryKey: ["v2", "profiles"] });
      } catch (e) {
        toast("error", `Could not switch to ${prof.name}`, (e as Error).message);
      }
    },
    keywords: ["profile", "workspace", "stack", "switch", prof.name],
  }));

  const allCommands = [...staticCommands, ...profileCommands, ...projectCommands, ...siteCommands];

  // Filter commands: every word typed must match the label, description or a keyword,
  // so "stop insight" or "logs api" narrow to one command.
  const terms = search.toLowerCase().split(/\s+/).filter(Boolean);
  const filteredCommands = allCommands.filter((cmd) => {
    if (terms.length === 0) return true;
    const haystack = [cmd.label, cmd.description ?? "", ...(cmd.keywords ?? [])].join(" ").toLowerCase();
    return terms.every((t) => haystack.includes(t));
  });

  // Group by category
  const groupedCommands = filteredCommands.reduce((acc, cmd) => {
    if (!acc[cmd.category]) acc[cmd.category] = [];
    acc[cmd.category].push(cmd);
    return acc;
  }, {} as Record<string, CommandItem[]>);

  // Keyboard selection follows the on-screen (grouped) order.
  const orderedCommands = Object.values(groupedCommands).flat();

  const categoryLabels: Record<string, string> = {
    navigation: "Navigation",
    php: "PHP",
    services: "Services",
    projects: "Projects",
    sites: "Sites",
    actions: "Actions",
  };

  // Keyboard shortcut to open
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setIsOpen((prev) => !prev);
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, []);

  // Focus input when opened
  useEffect(() => {
    if (isOpen) {
      setSearch("");
      setSelectedIndex(0);
      setTimeout(() => inputRef.current?.focus(), 50);
    }
  }, [isOpen]);

  // Keyboard navigation
  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === "Escape") {
        setIsOpen(false);
      } else if (e.key === "ArrowDown") {
        e.preventDefault();
        setSelectedIndex((prev) =>
          Math.min(prev + 1, orderedCommands.length - 1)
        );
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        setSelectedIndex((prev) => Math.max(prev - 1, 0));
      } else if (e.key === "Enter" && orderedCommands[selectedIndex]) {
        e.preventDefault();
        executeCommand(orderedCommands[selectedIndex]);
      }
    },
    [orderedCommands, selectedIndex]
  );

  // Execute command
  const executeCommand = async (cmd: CommandItem) => {
    setIsOpen(false);
    await cmd.action();
  };

  // Scroll selected item into view
  useEffect(() => {
    const selected = listRef.current?.querySelector("[data-selected='true']");
    selected?.scrollIntoView({ block: "nearest" });
  }, [selectedIndex]);

  // Reset selection when search changes
  useEffect(() => {
    setSelectedIndex(0);
  }, [search]);

  if (!isOpen) return null;

  let flatIndex = -1;

  return (
    <>
      {/* Backdrop */}
      <div
        className="fixed inset-0 z-50 bg-black/50 backdrop-blur-sm animate-in fade-in duration-200"
        onClick={() => setIsOpen(false)}
      />

      {/* Palette */}
      <div className="fixed inset-0 z-50 flex items-start justify-center pt-[15vh]">
        <div
          className="w-full max-w-xl bg-[var(--card)] rounded-2xl border border-[var(--border)] shadow-2xl overflow-hidden animate-in fade-in slide-in-from-top-4 duration-300"
          onKeyDown={handleKeyDown}
        >
          {/* Search Input */}
          <div className="flex items-center gap-3 px-4 py-3 border-b border-[var(--border)]">
            <Search size={20} className="text-[var(--muted-foreground)]" />
            <input
              ref={inputRef}
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Type a command or search..."
              className="flex-1 bg-transparent text-base outline-none placeholder:text-[var(--muted-foreground)]"
            />
            <kbd className="hidden sm:inline-flex items-center gap-1 px-2 py-0.5 text-[10px] font-medium text-[var(--muted-foreground)] bg-[var(--background)] rounded border border-[var(--border)]">
              ESC
            </kbd>
          </div>

          {/* Commands List */}
          <div ref={listRef} className="max-h-[400px] overflow-y-auto p-2">
            {filteredCommands.length === 0 && (
              <div className="flex flex-col items-center justify-center py-12 text-[var(--muted-foreground)]">
                <Command
                  size={32}
                  strokeWidth={1}
                  className="mb-2 opacity-50"
                />
                <p className="text-sm">No commands found</p>
              </div>
            )}

            {Object.entries(groupedCommands).map(([category, commands]) => (
                <div key={category} className="mb-2">
                  <div className="px-2 py-1.5 text-[10px] font-bold uppercase tracking-wider text-[var(--muted-foreground)]">
                    {categoryLabels[category] || category}
                  </div>
                  {commands.map((cmd) => {
                    flatIndex++;
                    const isSelected = flatIndex === selectedIndex;
                    const Icon = cmd.icon;
                    return (
                      <button
                        key={cmd.id}
                        data-selected={isSelected}
                        onClick={() => executeCommand(cmd)}
                        className={cn(
                          "w-full flex items-center gap-3 px-3 py-2.5 rounded-lg text-left transition-colors",
                          isSelected
                            ? "bg-[var(--primary)] text-[var(--primary-foreground)]"
                            : "hover:bg-[var(--card-hover)]"
                        )}
                      >
                        <Icon size={18} className="flex-shrink-0 opacity-70" />
                        <div className="flex-1 min-w-0">
                          <div className="text-sm font-medium truncate">
                            {cmd.label}
                          </div>
                          {cmd.description && (
                            <div
                              className={cn(
                                "text-xs truncate",
                                isSelected
                                  ? "text-[var(--primary-foreground)]/70"
                                  : "text-[var(--muted-foreground)]"
                              )}
                            >
                              {cmd.description}
                            </div>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
              ))}
          </div>

          {/* Footer */}
          <div className="flex items-center justify-between px-4 py-2 border-t border-[var(--border)] bg-[var(--background)]">
            <div className="flex items-center gap-4 text-[10px] text-[var(--muted-foreground)]">
              <span className="flex items-center gap-1">
                <kbd className="px-1.5 py-0.5 bg-[var(--card)] rounded border border-[var(--border)]">
                  ↑
                </kbd>
                <kbd className="px-1.5 py-0.5 bg-[var(--card)] rounded border border-[var(--border)]">
                  ↓
                </kbd>
                <span>Navigate</span>
              </span>
              <span className="flex items-center gap-1">
                <kbd className="px-1.5 py-0.5 bg-[var(--card)] rounded border border-[var(--border)]">
                  ↵
                </kbd>
                <span>Select</span>
              </span>
            </div>
            <div className="flex items-center gap-1 text-[10px] text-[var(--muted-foreground)]">
              <Command size={12} />
              <span>Command Palette</span>
            </div>
          </div>
        </div>
      </div>
    </>
  );
}
