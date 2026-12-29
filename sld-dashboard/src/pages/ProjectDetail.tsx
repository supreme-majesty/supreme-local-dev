import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useParams, useSearchParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import Editor from "@monaco-editor/react";
import {
  AlertTriangle,
  ArrowLeft,
  Eye,
  EyeOff,
  ExternalLink,
  FilePlus,
  History,
  Mail,
  Play,
  Plus,
  RotateCw,
  Save,
  Settings2,
  Square,
  Trash2,
} from "lucide-react";
import {
  ApiError,
  v2,
  type EnvVar,
  type JobView,
  type ProjectAction,
  type ProjectView,
} from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { Modal } from "@/components/ui/Modal";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/Tabs";
import { JobConsole } from "@/components/projects/JobConsole";
import { LogViewer } from "@/components/projects/LogViewer";
import { TasksPanel } from "@/components/projects/TasksPanel";
import { WorkersPanel } from "@/components/projects/WorkersPanel";
import { FailedJobsPanel } from "@/components/projects/FailedJobsPanel";
import { DatabaseBranches } from "@/components/projects/DatabaseBranches";
import { DBStudioProCard } from "@/components/projects/DBStudioProCard";
import { SQLProfilerCard } from "@/components/projects/SQLProfilerCard";
import { StagingDBPullCard } from "@/components/projects/StagingDBPullCard";
import { StructuredLogsCard } from "@/components/projects/StructuredLogsCard";
import { ReplCard } from "@/components/projects/ReplCard";
import { EnvVaultCard } from "@/components/projects/EnvVaultCard";
import { ContainersHealth } from "@/components/projects/ContainersHealth";
import { RuntimeCard } from "@/components/projects/RuntimeCard";
import { TeamChecklistCard } from "@/components/projects/TeamChecklistCard";
import { ChaosCard } from "@/components/projects/ChaosCard";
import { OpenAPICard } from "@/components/projects/OpenAPICard";
import { WorktreesCard } from "@/components/projects/WorktreesCard";
import { GitBranchSwitcher } from "@/components/projects/GitBranchSwitcher";
import { ProjectBundleCard } from "@/components/projects/ProjectBundleCard";
import { TimeTravelSnapshotsCard } from "@/components/projects/TimeTravelSnapshotsCard";
import { BugReportCard } from "@/components/projects/BugReportCard";
import { EnvProfilesBar } from "@/components/projects/EnvProfilesBar";
import { OpenInEditorControl } from "@/components/EditorSelector";
import { registerSldAutocomplete } from "@/components/projects/monacoAutocomplete";
import { CaTrustNotice, HttpsSwitch } from "@/components/projects/HttpsCard";
import { useSetHttps } from "@/hooks/use-https";
import { usePlugins } from "@/hooks/use-daemon";
import { useToast } from "@/hooks/useToast";
import { useTheme } from "@/hooks/useTheme";
import { cn } from "@/lib/utils";

const WebShell = lazy(() => import("@/components/projects/WebShell"));
const ProjectFiles = lazy(() => import("@/components/projects/ProjectFiles"));

type Tab = "overview" | "tasks" | "workers" | "shell" | "database" | "config" | "files" | "env" | "logs";
const TABS: readonly Tab[] = ["overview", "tasks", "workers", "shell", "database", "config", "files", "env", "logs"];
const isTab = (v: string | null): v is Tab => !!v && (TABS as readonly string[]).includes(v);

const actionLabels: Record<ProjectAction, string> = {
  setup: "Setting up",
  start: "Starting",
  stop: "Stopping",
  restart: "Restarting",
  destroy: "Removing",
};

export default function ProjectDetail() {
  const { id = "" } = useParams();
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [searchParams] = useSearchParams();
  const locationKey = useLocation().key;
  const tabParam = searchParams.get("tab");
  const [tab, setTab] = useState<Tab>(isTab(tabParam) ? tabParam : "overview");
  // Deep links (?tab=logs from the command palette) also switch tabs when already
  // on the page: every navigation has a new location key.
  const [syncedLocation, setSyncedLocation] = useState(locationKey);
  if (syncedLocation !== locationKey) {
    setSyncedLocation(locationKey);
    if (isTab(tabParam)) setTab(tabParam);
  }
  const [job, setJob] = useState<{ id: string; title: string } | null>(null);
  const [filesOpenTarget, setFilesOpenTarget] = useState<{ path: string; line?: number; nonce: number } | null>(null);
  const [blueprintOpen, setBlueprintOpen] = useState(false);
  const [blueprintName, setBlueprintName] = useState("");
  const [blueprintDesc, setBlueprintDesc] = useState("");
  const [savingBlueprint, setSavingBlueprint] = useState(false);

  const { data, isLoading, error } = useQuery({
    queryKey: ["v2", "project", id],
    queryFn: () => v2.project(id),
    refetchInterval: job ? 3000 : 15000,
  });
  const project = data?.project;

  const refresh = useCallback(() => {
    queryClient.invalidateQueries({ queryKey: ["v2", "project", id] });
    queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
  }, [queryClient, id]);

  const run = async (action: ProjectAction) => {
    if (!project) return;
    try {
      const started = await v2.action(project.id, action);
      setJob({ id: started.id, title: `${actionLabels[action]} ${project.name}` });
      refresh();
    } catch (e) {
      if (e instanceof ApiError && e.status === 409 && e.jobId) {
        setJob({ id: e.jobId, title: `${project.name} (operation in progress)` });
        return;
      }
      toastError(`Could not ${action} ${project.name}`, (e as Error).message);
    }
  };

  const onJobFinished = (done: JobView) => {
    refresh();
    if (done.status === "succeeded") success("Done", job?.title);
    else toastError("Operation failed", done.error);
  };

  if (isLoading) return <p className="text-sm text-[var(--muted-foreground)]">Loading project…</p>;
  if (error || !project) {
    return (
      <div className="space-y-3">
        <BackLink />
        <p className="text-sm text-red-400">Could not load this project: {(error as Error)?.message ?? "not found"}</p>
      </div>
    );
  }

  const isUp = project.status === "running" || project.status === "partial";
  const busy = Boolean(project.job_id);

  return (
    <div className="space-y-5 max-w-6xl">
      <BackLink />
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-2xl font-semibold text-[var(--foreground)] truncate">{project.name}</h1>
            {project.git_branch && project.id && (
              <GitBranchSwitcher projectId={project.id} branch={project.git_branch} detached={project.git_detached} />
            )}
          </div>
          <p className="text-sm text-[var(--muted-foreground)]">
            {project.folder} · <StatusText project={project} />
          </p>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {project.path && (
            <OpenInEditorControl projectPath={project.path} projectName={project.name} />
          )}
          <Link
            to={`/mail?q=${encodeURIComponent(project.name)}`}
            className="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg text-xs font-medium text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] border border-[var(--border)] transition-colors"
            title="View emails captured for this project"
          >
            <Mail size={14} /> Mail
          </Link>
          {!project.configured && project.status !== "undetected" && (
            <Button size="sm" onClick={() => run("setup")} disabled={busy}>
              <Settings2 size={14} /> Set up
            </Button>
          )}
          {project.configured && !isUp && (
            <Button size="sm" onClick={() => run("start")} disabled={busy}>
              <Play size={14} /> Start
            </Button>
          )}
          {project.configured && (
            <Button
              size="sm"
              variant="ghost"
              disabled={savingBlueprint}
              title="Save this project's .sld/config.yaml & sanitized .env.example as a reusable starter blueprint in New Project"
              onClick={() => {
                setBlueprintName(`${project.name} Starter`);
                setBlueprintDesc("");
                setBlueprintOpen(true);
              }}
            >
              <FilePlus size={14} /> Save Blueprint
            </Button>
          )}
          {project.configured && isUp && (
            <>
              <Button size="sm" variant="secondary" onClick={() => run("restart")} disabled={busy}>
                <RotateCw size={14} /> Restart
              </Button>
              <Button size="sm" variant="secondary" onClick={() => run("stop")} disabled={busy}>
                <Square size={14} /> Stop
              </Button>
            </>
          )}
        </div>
      </div>

      {job && (
        <JobConsole key={job.id} jobId={job.id} title={job.title} onClose={() => setJob(null)} onFinished={onJobFinished} />
      )}

      <Tabs value={tab} onValueChange={(v) => setTab(v as Tab)}>
        <TabsList>
          <TabsTrigger value="overview">Overview</TabsTrigger>
          <TabsTrigger value="tasks">Tasks</TabsTrigger>
          <TabsTrigger value="workers">Workers</TabsTrigger>
          <TabsTrigger value="shell" disabled={project.running === 0}>
            Shell
          </TabsTrigger>
          <TabsTrigger value="database">Database</TabsTrigger>
          <TabsTrigger value="config">Config</TabsTrigger>
          <TabsTrigger value="files">Files</TabsTrigger>
          <TabsTrigger value="env">Environment</TabsTrigger>
          <TabsTrigger value="logs">
            Logs
          </TabsTrigger>
        </TabsList>

        <TabsContent value="overview" className="mt-4">
          <Overview project={project} onChanged={refresh} />
        </TabsContent>
        <TabsContent value="tasks" className="mt-4">
          <TasksPanel project={project} />
          <ReplCard project={project} />
        </TabsContent>
        <TabsContent value="workers" className="mt-4">
          <WorkersPanel
            project={project}
            onChanged={refresh}
            onOpenLogs={() => setTab("logs")}
          />
          <FailedJobsPanel project={project} />
        </TabsContent>
        <TabsContent value="shell" className="mt-4">
          {tab === "shell" && (
            <Suspense
              fallback={
                <div className="flex items-center justify-center h-64 text-sm text-[var(--muted-foreground)]">
                  Loading terminal…
                </div>
              }
            >
              <WebShell
                project={project}
                onOpenFileInDashboard={(path, line) => {
                  setFilesOpenTarget({ path, line, nonce: Date.now() });
                  setTab("files");
                }}
              />
            </Suspense>
          )}
        </TabsContent>
        <TabsContent value="database" className="mt-4">
          <DatabaseBranches project={project} onRestart={isUp ? () => run("restart") : undefined} />
          <DBStudioProCard project={project} />
          <SQLProfilerCard project={project} />
          <StagingDBPullCard project={project} />
        </TabsContent>
        <TabsContent value="config" className="mt-4">
          <ConfigEditor
            project={project}
            config={data?.config}
            onSaved={refresh}
            onRestart={isUp ? () => run("restart") : undefined}
            onSetup={() => run("setup")}
          />
        </TabsContent>
        <TabsContent value="files" className="mt-4">
          <Suspense
            fallback={
              <div className="flex h-[660px] items-center justify-center rounded-xl border border-[var(--border)] bg-[var(--card)] text-xs text-[var(--muted-foreground)]">
                Loading files explorer…
              </div>
            }
          >
            <ProjectFiles
              projectId={project.id}
              projectName={project.name}
              project={project}
              openTarget={filesOpenTarget}
              onConfigSaved={refresh}
            />
          </Suspense>
        </TabsContent>
        <TabsContent value="env" className="mt-4">
          <EnvVaultCard projectId={project.id} onApplied={refresh} />
          <EnvProfilesBar projectId={project.id} onRestart={isUp ? () => run("restart") : undefined} />
          <EnvEditor projectId={project.id} onRestart={isUp ? () => run("restart") : undefined} />
        </TabsContent>
        <TabsContent value="logs" className="mt-4">
          <StructuredLogsCard project={project} />
          <LogViewer project={project} onClose={() => setTab("overview")} />
        </TabsContent>
      </Tabs>

      <Modal
        isOpen={blueprintOpen}
        onClose={() => !savingBlueprint && setBlueprintOpen(false)}
        title="Save Project Blueprint"
        footer={
          <div className="flex justify-end gap-2">
            <Button size="sm" variant="ghost" disabled={savingBlueprint} onClick={() => setBlueprintOpen(false)}>
              Cancel
            </Button>
            <Button
              size="sm"
              loading={savingBlueprint}
              disabled={!blueprintName.trim()}
              onClick={async () => {
                setSavingBlueprint(true);
                try {
                  const bp = await v2.createBlueprint({
                    project_id: project.id,
                    name: blueprintName.trim(),
                    description: blueprintDesc.trim() || undefined,
                  });
                  queryClient.invalidateQueries({ queryKey: ["templates"] });
                  queryClient.invalidateQueries({ queryKey: ["v2", "blueprints"] });
                  success("Blueprint saved", `“${bp.name}” is now available in New Project.`);
                  setBlueprintOpen(false);
                } catch (e) {
                  toastError("Could not save blueprint", (e as Error).message);
                } finally {
                  setSavingBlueprint(false);
                }
              }}
            >
              Save Blueprint
            </Button>
          </div>
        }
      >
        <div className="space-y-3 text-sm">
          <p className="text-xs text-[var(--muted-foreground)]">
            Captures <code className="font-mono">.sld/config.yaml</code> (name &amp; domain parameterized) and a sanitized{" "}
            <code className="font-mono">.env.example</code> (secrets &amp; URL passwords stripped) so you can reuse this stack in{" "}
            <strong>New Project</strong>.
          </p>
          <label className="block space-y-1">
            <span className="text-xs font-medium text-[var(--foreground)]">Blueprint name</span>
            <input
              value={blueprintName}
              onChange={(e) => setBlueprintName(e.target.value)}
              placeholder="Laravel SaaS Starter"
              className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-2 text-sm text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
              autoFocus
            />
          </label>
          <label className="block space-y-1">
            <span className="text-xs font-medium text-[var(--foreground)]">Description (optional)</span>
            <input
              value={blueprintDesc}
              onChange={(e) => setBlueprintDesc(e.target.value)}
              placeholder="PHP 8.3 + Redis + Queue worker"
              className="w-full rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-2 text-sm text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
            />
          </label>
        </div>
      </Modal>
    </div>
  );
}

function BackLink() {
  return (
    <Link
      to="/projects"
      className="inline-flex items-center gap-1 text-sm text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
    >
      <ArrowLeft size={14} /> Projects
    </Link>
  );
}

function StatusText({ project }: { project: ProjectView }) {
  const labels: Record<ProjectView["status"], string> = {
    running: "running",
    partial: `${project.running} of ${project.containers} containers running`,
    stopped: "stopped",
    "not-configured": "not set up",
    undetected: "stack not recognised",
    invalid: "config error",
  };
  return <span>{labels[project.status]}</span>;
}

// ---------------------------------------------------------------- overview

function Overview({ project, onChanged }: { project: ProjectView; onChanged: () => void }) {
  const isUp = project.status === "running" || project.status === "partial";
  const apps = project.apps ?? [];
  return (
    <div className="space-y-4">
      {project.problems && project.problems.length > 0 && (
        <Section title="Problems">
          <ul className="space-y-1">
            {project.problems.map((msg) => (
              <li key={msg} className="flex gap-1.5 text-sm text-amber-400">
                <AlertTriangle size={14} className="mt-0.5 flex-shrink-0" /> {msg}
              </li>
            ))}
          </ul>
        </Section>
      )}
      <HttpsSection project={project} />
      <RuntimeCard project={project} onChanged={onChanged} />
      <ChaosCard project={project} />
      <WorktreesCard project={project} />
      <OpenAPICard project={project} />
      <ProjectBundleCard project={project} onImported={onChanged} />
      <TimeTravelSnapshotsCard project={project} onRestored={onChanged} />
      <BugReportCard project={project} />
      <TeamChecklistCard project={project} />
      <Section title="Apps">
        {apps.length === 0 ? (
          <p className="text-sm text-[var(--muted-foreground)]">No apps configured yet.</p>
        ) : (
          <table className="w-full text-sm">
            <thead className="text-left text-xs text-[var(--muted-foreground)]">
              <tr>
                <th className="py-1 font-medium">App</th>
                <th className="py-1 font-medium">Runtime</th>
                <th className="py-1 font-medium">Folder</th>
                <th className="py-1 font-medium">Address</th>
              </tr>
            </thead>
            <tbody>
              {apps.map((a) => (
                <tr key={a.name} className="border-t border-[var(--border)]">
                  <td className="py-2 font-medium text-[var(--foreground)]">{a.name}</td>
                  <td className="py-2 text-[var(--muted-foreground)]">
                    {a.runtime}
                    {a.version ? ` ${a.version}` : ""}
                    {a.service ? ` · ${a.service}` : ""}
                  </td>
                  <td className="py-2 text-[var(--muted-foreground)] font-mono text-xs">{a.path || "."}</td>
                  <td className="py-2">
                    {isUp ? (
                      <a href={a.url} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-blue-400 hover:underline">
                        {a.url.replace(/^https?:\/\//, "")} <ExternalLink size={12} />
                      </a>
                    ) : (
                      <span className="text-[var(--muted-foreground)]">{a.url.replace(/^https?:\/\//, "")}</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Section>
      <Section title="Containers">
        <ContainersHealth project={project} onChanged={onChanged} />
      </Section>
    </div>
  );
}

function HttpsSection({ project }: { project: ProjectView }) {
  const { setHttps, pending } = useSetHttps();
  const isUp = project.status === "running" || project.status === "partial";
  return (
    <Section
      title="HTTPS"
      actions={<HttpsSwitch project={project} pending={pending.has(project.id)} onChange={(on) => setHttps(project, on)} />}
    >
      <div className="space-y-2">
        <p className="text-sm text-[var(--muted-foreground)]">
          {!project.configured
            ? "Set the project up to turn HTTPS on."
            : project.tls
              ? isUp
                ? "Served over HTTPS with a certificate from SLD's certificate authority. Plain HTTP keeps working."
                : "HTTPS is on and applies when the project starts."
              : isUp
                ? "Served over plain HTTP. Turning HTTPS on applies it right away (containers may be recreated)."
                : "Served over plain HTTP."}
        </p>
        {project.tls && <CaTrustNotice compact />}
      </div>
    </Section>
  );
}

function Section({ title, children, actions }: { title: string; children: React.ReactNode; actions?: React.ReactNode }) {
  return (
    <section className="rounded-lg border border-[var(--border)] bg-[var(--card)] p-4">
      <div className="mb-3 flex items-center justify-between gap-2">
        <h2 className="text-sm font-semibold text-[var(--foreground)]">{title}</h2>
        {actions}
      </div>
      {children}
    </section>
  );
}

// ---------------------------------------------------------------- config

function useEditorTheme() {
  const { isDark } = useTheme();
  return isDark ? "vs-dark" : "light";
}

function ConfigEditor({
  project,
  config,
  onSaved,
  onRestart,
  onSetup,
}: {
  project: ProjectView;
  config?: string;
  onSaved: () => void;
  onRestart?: () => void;
  onSetup: () => void;
}) {
  const theme = useEditorTheme();
  const { success } = useToast();
  const [text, setText] = useState(config ?? "");
  const [saving, setSaving] = useState(false);
  const [problem, setProblem] = useState("");
  const [savedOnce, setSavedOnce] = useState(false);
  const dirty = text !== (config ?? "");

  // Take the server's copy when it changes and there are no local edits.
  const [base, setBase] = useState(config);
  if (config !== base) {
    setBase(config);
    if (!dirty) setText(config ?? "");
  }

  const save = async () => {
    setSaving(true);
    setProblem("");
    try {
      await v2.saveConfig(project.id, text);
      setSavedOnce(true);
      success("Config saved", onRestart ? "Restart the project to apply it." : undefined);
      onSaved();
    } catch (e) {
      setProblem((e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  if (config === undefined && !dirty) {
    return (
      <Section title=".sld/config.yaml">
        <p className="text-sm text-[var(--muted-foreground)] mb-3">
          This project has no SLD config yet. Set it up to detect its stack and write one, then edit it here.
        </p>
        {project.status !== "undetected" ? (
          <Button size="sm" onClick={onSetup}>
            <Settings2 size={14} /> Set up
          </Button>
        ) : (
          <Button size="sm" variant="secondary" onClick={() => setText("version: 2\napps:\n  web:\n    runtime: static\n")}>
            <FilePlus size={14} /> Write one by hand
          </Button>
        )}
      </Section>
    );
  }

  return (
    <Section
      title=".sld/config.yaml"
      actions={
        <div className="flex items-center gap-1.5">
          {dirty && <span className="text-xs text-amber-400">Unsaved changes</span>}
          <Button size="sm" variant="ghost" disabled={!dirty || saving} onClick={() => { setText(config ?? ""); setProblem(""); }}>
            Discard
          </Button>
          <Button size="sm" onClick={save} disabled={!dirty} loading={saving}>
            <Save size={14} /> Save
          </Button>
        </div>
      }
    >
      {problem && (
        <pre className="mb-3 whitespace-pre-wrap rounded-md border border-red-500/30 bg-red-500/10 p-3 text-xs text-red-300">{problem}</pre>
      )}
      {savedOnce && !dirty && onRestart && (
        <div className="mb-3 flex items-center justify-between rounded-md border border-blue-500/30 bg-blue-500/10 px-3 py-2 text-xs text-blue-300">
          Saved. The running containers still use the previous config.
          <Button size="sm" variant="secondary" onClick={onRestart}>
            <RotateCw size={14} /> Restart now
          </Button>
        </div>
      )}
      <div className="h-[480px] overflow-hidden rounded-md border border-[var(--border)]">
        <Editor
          height="100%"
          language="yaml"
          theme={theme}
          beforeMount={registerSldAutocomplete}
          value={text}
          onChange={(v) => setText(v ?? "")}
          options={{
            minimap: { enabled: false },
            fontSize: 13,
            scrollBeyondLastLine: false,
            tabSize: 2,
            quickSuggestions: { other: "on", comments: false, strings: "on" },
            tabCompletion: "on",
          }}
        />
      </div>
      <p className="mt-2 text-xs text-[var(--muted-foreground)]">
        Checked before saving: typos in keys, unknown runtimes and invalid ports are refused with the line they are on.
      </p>
    </Section>
  );
}

// ---------------------------------------------------------------- files helpers

function formatSize(n: number) {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

function confirmDiscard() {
  // A native confirm is acceptable here: it only guards against losing typed edits.
  return window.confirm("Discard your unsaved changes?");
}

// ---------------------------------------------------------------- env

const SECRET_KEY = /(SECRET|PASSWORD|PASS|TOKEN|KEY|PRIVATE|CREDENTIAL)/i;

interface Row extends EnvVar {
  rid: number;
}

let nextRid = 1;
const toRows = (vars: EnvVar[]): Row[] => vars.map((v) => ({ ...v, rid: nextRid++ }));

function EnvEditor({ projectId, onRestart }: { projectId: string; onRestart?: () => void }) {
  const { success, error: toastError } = useToast();
  const queryClient = useQueryClient();
  const envQuery = useQuery({ queryKey: ["v2", "env", projectId], queryFn: () => v2.env(projectId) });
  const diffQuery = useQuery({ queryKey: ["v2", "env-diff", projectId], queryFn: () => v2.envDiff(projectId) });
  const { data: plugins = [] } = usePlugins();
  const files = useMemo(() => envQuery.data?.files ?? [], [envQuery.data]);
  const known = envQuery.data?.known ?? [];

  const [name, setName] = useState<string>("");
  const [rows, setRows] = useState<Row[]>([]);
  const [revealed, setRevealed] = useState<Set<number>>(new Set());
  const [saving, setSaving] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [showBackups, setShowBackups] = useState(false);
  const [filter, setFilter] = useState("");

  const current = files.find((f) => f.name === name);
  const original = useMemo(() => current?.variables ?? [], [current]);
  const originalJson = useMemo(() => JSON.stringify(original), [original]);
  const dirty = JSON.stringify(rows.map(({ key, value }) => ({ key, value }))) !== originalJson;
  const lastLoadedRef = useRef<{ name: string; json: string }>({ name: "", json: "" });

  // Pick the first file once loaded, and reload rows only when switching files
  // or when the server copy changes while there are no unsaved local edits.
  useEffect(() => {
    if (!name && files.length > 0) setName(files[0].name);
  }, [files, name]);
  useEffect(() => {
    const fileChanged = lastLoadedRef.current.name !== name;
    const serverChanged = lastLoadedRef.current.json !== originalJson;
    if (!fileChanged && (!serverChanged || dirty)) return;
    lastLoadedRef.current = { name, json: originalJson };
    setRows(toRows(original));
    setRevealed(new Set());
  }, [name, original, originalJson, dirty]);

  const missing = known.filter((k) => !files.some((f) => f.name === k));
  const example = files.find((f) => f.name === ".env.example");

  const save = async () => {
    const keys = rows.map((r) => r.key.trim());
    const dup = keys.find((k, i) => k && keys.indexOf(k) !== i);
    if (dup) {
      toastError("Duplicate variable", dup);
      return;
    }
    setSaving(true);
    try {
      await v2.saveEnv(
        projectId,
        name,
        rows.filter((r) => r.key.trim()).map((r) => ({ key: r.key.trim(), value: r.value })),
      );
      success(`${name} saved`, onRestart ? "Restart the project so the app picks it up." : undefined);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-diff", projectId] }),
      ]);
    } catch (e) {
      toastError("Could not save", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const syncDiff = async (direction: "from_example" | "to_example") => {
    if (dirty && !confirmDiscard()) return;
    setSyncing(true);
    try {
      const res = await v2.envSync(projectId, direction);
      success(
        `Synced ${res.added} key${res.added === 1 ? "" : "s"} into ${res.target}`,
        direction === "to_example" ? "Secret values were left blank in .env.example." : undefined,
      );
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-diff", projectId] }),
      ]);
    } catch (e) {
      toastError("Sync failed", (e as Error).message);
    } finally {
      setSyncing(false);
    }
  };

  const injectPlugin = async (pluginId: string) => {
    if (!pluginId) return;
    if (dirty && !confirmDiscard()) return;
    const target = name || ".env";
    setSyncing(true);
    try {
      const res = await v2.envInjectPlugin(projectId, pluginId, target);
      success(
        `Injected ${pluginId} into ${res.target}`,
        `Updated ${res.keys.length} variable${res.keys.length === 1 ? "" : "s"} (${res.keys.slice(0, 3).join(", ")}${res.keys.length > 3 ? "…" : ""}).`,
      );
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] }),
        queryClient.invalidateQueries({ queryKey: ["v2", "env-diff", projectId] }),
      ]);
      if (!files.some((f) => f.name === target)) setName(target);
    } catch (e) {
      toastError("Could not inject plugin config", (e as Error).message);
    } finally {
      setSyncing(false);
    }
  };

  const createFile = async (file: string) => {
    try {
      const seed = file === ".env" && example ? example.variables : [];
      await v2.saveEnv(projectId, file, seed);
      await queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] });
      setName(file);
    } catch (e) {
      toastError("Could not create the file", (e as Error).message);
    }
  };

  if (envQuery.isLoading) return <p className="text-sm text-[var(--muted-foreground)]">Reading env files…</p>;
  if (envQuery.error) return <p className="text-sm text-red-400">{(envQuery.error as Error).message}</p>;

  const q = filter.trim().toLowerCase();
  const shown = rows.filter((r) => !q || r.key.toLowerCase().includes(q));

  return (
    <Section
      title="Environment files"
      actions={
        <div className="flex flex-wrap items-center gap-1.5">
          {plugins.length > 0 && (
            <select
              value=""
              disabled={syncing}
              onChange={(e) => e.target.value && injectPlugin(e.target.value)}
              className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 text-xs text-[var(--foreground)]"
              aria-label="Inject plugin env"
              title="Insert a shared plugin's .env variables into the active env file (takes an automatic backup)"
            >
              <option value="">Inject plugin .env…</option>
              {plugins.map((pl) => (
                <option key={pl.id} value={pl.id}>
                  {pl.status === "running" ? "● " : "○ "}
                  {pl.name}
                  {pl.status === "running" ? " (running)" : ""}
                </option>
              ))}
            </select>
          )}
          {missing.length > 0 && (
            <select
              value=""
              onChange={(e) => e.target.value && createFile(e.target.value)}
              className="h-8 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 text-xs text-[var(--foreground)]"
              aria-label="Create env file"
            >
              <option value="">New file…</option>
              {missing.map((m) => (
                <option key={m} value={m}>
                  {m}
                  {m === ".env" && example ? " (from .env.example)" : ""}
                </option>
              ))}
            </select>
          )}
          {current && (
            <Button size="sm" variant="ghost" onClick={() => setShowBackups((s) => !s)}>
              <History size={14} /> Backups
            </Button>
          )}
        </div>
      }
    >
      {diffQuery.data &&
        diffQuery.data.has_env &&
        diffQuery.data.has_example &&
        (diffQuery.data.missing_in_env.length > 0 || diffQuery.data.extra_in_env.length > 0) && (
          <div className="mb-3 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-medium text-amber-300">
                .env vs .env.example drift detected
              </span>
              <div className="flex flex-wrap items-center gap-1.5">
                {diffQuery.data.missing_in_env.length > 0 && (
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={syncing}
                    onClick={() => syncDiff("from_example")}
                  >
                    Sync {diffQuery.data.missing_in_env.length} missing to .env
                  </Button>
                )}
                {diffQuery.data.extra_in_env.length > 0 && (
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={syncing}
                    onClick={() => syncDiff("to_example")}
                    title="Adds missing keys to .env.example; secret-looking values are blanked"
                  >
                    Add {diffQuery.data.extra_in_env.length} key{diffQuery.data.extra_in_env.length === 1 ? "" : "s"} to .env.example
                  </Button>
                )}
              </div>
            </div>
            {diffQuery.data.missing_in_env.length > 0 && (
              <p className="text-[var(--muted-foreground)]">
                Missing from <code className="font-mono">.env</code>:{" "}
                <span className="font-mono text-[var(--foreground)]">
                  {diffQuery.data.missing_in_env.map((x) => x.key).join(", ")}
                </span>
              </p>
            )}
            {diffQuery.data.extra_in_env.length > 0 && (
              <p className="text-[var(--muted-foreground)]">
                Not in <code className="font-mono">.env.example</code>:{" "}
                <span className="font-mono text-[var(--foreground)]">
                  {diffQuery.data.extra_in_env.join(", ")}
                </span>
              </p>
            )}
          </div>
        )}
      {files.length === 0 ? (
        <p className="text-sm text-[var(--muted-foreground)]">No .env files in this project. Create one with “New file…”.</p>
      ) : (
        <>
          <div className="mb-3 flex flex-wrap items-center gap-2">
            {files.map((f) => (
              <button
                key={f.name}
                onClick={() => {
                  if (dirty && f.name !== name && !confirmDiscard()) return;
                  setName(f.name);
                  setShowBackups(false);
                }}
                className={cn(
                  "h-7 rounded-full border px-3 font-mono text-xs",
                  f.name === name
                    ? "border-transparent bg-[var(--primary)] text-[var(--primary-foreground)]"
                    : "border-[var(--border)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]",
                )}
              >
                {f.name}
              </button>
            ))}
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="Filter variables"
              className="ml-auto h-8 w-48 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 text-xs text-[var(--foreground)]"
            />
          </div>

          {showBackups && current && (
            <EnvBackups
              projectId={projectId}
              name={current.name}
              onRestored={() => {
                setShowBackups(false);
                queryClient.invalidateQueries({ queryKey: ["v2", "env", projectId] });
              }}
            />
          )}

          <div className="space-y-1.5">
            {shown.map((r) => {
              const secret = SECRET_KEY.test(r.key);
              const visible = !secret || revealed.has(r.rid);
              return (
                <div key={r.rid} className="flex items-center gap-1.5">
                  <input
                    value={r.key}
                    onChange={(e) => setRows((rs) => rs.map((x) => (x.rid === r.rid ? { ...x, key: e.target.value } : x)))}
                    placeholder="NAME"
                    spellCheck={false}
                    className="h-8 w-64 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 font-mono text-xs text-[var(--foreground)]"
                  />
                  <input
                    value={r.value}
                    type={visible ? "text" : "password"}
                    onChange={(e) => setRows((rs) => rs.map((x) => (x.rid === r.rid ? { ...x, value: e.target.value } : x)))}
                    placeholder="value"
                    spellCheck={false}
                    autoComplete="off"
                    className="h-8 min-w-0 flex-1 rounded-md border border-[var(--border)] bg-[var(--background)] px-2 font-mono text-xs text-[var(--foreground)]"
                  />
                  {secret && (
                    <button
                      title={visible ? "Hide" : "Show"}
                      className="p-1.5 rounded text-[var(--muted-foreground)] hover:bg-[var(--card-hover)]"
                      onClick={() =>
                        setRevealed((s) => {
                          const n = new Set(s);
                          if (n.has(r.rid)) n.delete(r.rid);
                          else n.add(r.rid);
                          return n;
                        })
                      }
                    >
                      {visible ? <EyeOff size={14} /> : <Eye size={14} />}
                    </button>
                  )}
                  <button
                    title="Remove"
                    className="p-1.5 rounded text-[var(--muted-foreground)] hover:bg-[var(--card-hover)] hover:text-red-400"
                    onClick={() => setRows((rs) => rs.filter((x) => x.rid !== r.rid))}
                  >
                    <Trash2 size={14} />
                  </button>
                </div>
              );
            })}
          </div>

          <div className="mt-3 flex items-center justify-between gap-2">
            <Button size="sm" variant="ghost" onClick={() => setRows((rs) => [...rs, { key: "", value: "", rid: nextRid++ }])}>
              <Plus size={14} /> Add variable
            </Button>
            <div className="flex items-center gap-1.5">
              {dirty && <span className="text-xs text-amber-400">Unsaved changes</span>}
              <Button size="sm" variant="ghost" disabled={!dirty} onClick={() => setRows(toRows(original))}>
                Discard
              </Button>
              <Button size="sm" onClick={save} disabled={!dirty} loading={saving}>
                <Save size={14} /> Save
              </Button>
            </div>
          </div>
          <p className="mt-2 text-xs text-[var(--muted-foreground)]">
            Comments and the order of the file are kept. A backup of the previous version is stored in SLD (not in your
            project) on every save.
          </p>
        </>
      )}
    </Section>
  );
}

function EnvBackups({ projectId, name, onRestored }: { projectId: string; name: string; onRestored: () => void }) {
  const { success, error: toastError } = useToast();
  const backups = useQuery({ queryKey: ["v2", "env-backups", projectId, name], queryFn: () => v2.envBackups(projectId, name) });
  return (
    <div className="mb-3 rounded-md border border-[var(--border)] p-3">
      {backups.isLoading && <p className="text-xs text-[var(--muted-foreground)]">Loading backups…</p>}
      {backups.data?.length === 0 && <p className="text-xs text-[var(--muted-foreground)]">No backups of {name} yet.</p>}
      <ul className="divide-y divide-[var(--border)]">
        {backups.data?.map((b) => (
          <li key={b.id} className="flex items-center justify-between py-1.5 text-xs">
            <span className="text-[var(--foreground)]">{new Date(b.created_at).toLocaleString()}</span>
            <span className="flex items-center gap-2 text-[var(--muted-foreground)]">
              {formatSize(b.size)}
              <Button
                size="sm"
                variant="secondary"
                onClick={async () => {
                  try {
                    await v2.restoreEnv(projectId, b.id);
                    success(`${name} restored`);
                    onRestored();
                  } catch (e) {
                    toastError("Could not restore", (e as Error).message);
                  }
                }}
              >
                Restore
              </Button>
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}
