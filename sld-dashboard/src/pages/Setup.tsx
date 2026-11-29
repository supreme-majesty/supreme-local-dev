import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, Download, LogOut, Router, Settings2, ShieldCheck, Sparkles, XCircle, AlertTriangle } from "lucide-react";
import { v2 } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { JobConsole } from "@/components/projects/JobConsole";
import { AutomationSettings } from "@/components/projects/AutomationSettings";

function Row({ ok, warn, label, children }: { ok: boolean; warn?: boolean; label: string; children: ReactNode }) {
  const Icon = ok ? CheckCircle2 : warn ? AlertTriangle : XCircle;
  const color = ok ? "text-green-400" : warn ? "text-amber-400" : "text-red-400";
  return (
    <div className="flex items-start gap-3 py-3 border-b border-[var(--border)] last:border-0">
      <Icon size={18} className={`${color} mt-0.5 flex-shrink-0`} />
      <div className="min-w-0">
        <div className="text-sm font-medium text-[var(--foreground)]">{label}</div>
        <div className="text-sm text-[var(--muted-foreground)]">{children}</div>
      </div>
    </div>
  );
}

const code = "px-1 py-0.5 rounded bg-[var(--secondary)] text-[var(--foreground)] text-xs";

export default function Setup() {
  const queryClient = useQueryClient();
  const [jobId, setJobId] = useState<string | null>(null);
  const [jobTitle, setJobTitle] = useState("Starting router");
  const [editingPorts, setEditingPorts] = useState(false);
  const [httpPortInput, setHttpPortInput] = useState("");
  const [httpsPortInput, setHttpsPortInput] = useState("");
  const [restartRunning, setRestartRunning] = useState(true);
  const [portError, setPortError] = useState<string | null>(null);
  const [savingPorts, setSavingPorts] = useState(false);
  const { data: sys, error, isLoading } = useQuery({ queryKey: ["v2", "system"], queryFn: v2.system, refetchInterval: 10000 });

  const initRouter = async () => {
    setJobTitle("Starting router");
    const job = await v2.initRouter();
    setJobId(job.id);
  };

  const openPortEditor = () => {
    if (!sys) return;
    setHttpPortInput(String(sys.http_port));
    setHttpsPortInput(String(sys.https_port));
    setRestartRunning(true);
    setPortError(null);
    setEditingPorts(true);
  };

  const applyPorts = async (httpPort: number, httpsPort: number, restart: boolean) => {
    if (!Number.isInteger(httpPort) || httpPort < 1 || httpPort > 65535 || !Number.isInteger(httpsPort) || httpsPort < 1 || httpsPort > 65535) {
      setPortError("Ports must be whole numbers between 1 and 65535.");
      return;
    }
    if (httpPort === httpsPort) {
      setPortError("HTTP and HTTPS ports must be different.");
      return;
    }
    setPortError(null);
    setSavingPorts(true);
    try {
      setJobTitle(`Switching router to ${httpPort} / ${httpsPort}`);
      const job = await v2.setRouterPorts(httpPort, httpsPort, restart);
      setJobId(job.id);
      setEditingPorts(false);
    } catch (e) {
      setPortError((e as Error).message);
    } finally {
      setSavingPorts(false);
    }
  };

  if (isLoading) return <p className="text-sm text-[var(--muted-foreground)]">Loading…</p>;
  if (error || !sys) return <p className="text-sm text-red-400">Could not load system status: {(error as Error)?.message}</p>;

  const routerOk = sys.router === "running";
  const hasNonDefaultPorts = sys.http_port !== 80 || sys.https_port !== 443;
  const portSuffix = sys.http_port === 80 ? "" : `:${sys.http_port}`;
  const workspaces = sys.workspaces ?? [];

  return (
    <div className="space-y-6 max-w-3xl">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-2xl font-semibold text-[var(--foreground)]">Setup</h1>
          <p className="text-sm text-[var(--muted-foreground)]">
            Check that SLD can reach Docker, serve your domains and see your projects.
          </p>
        </div>
        <Button variant="ghost" onClick={() => v2.logout().finally(() => window.location.reload())}>
          <LogOut size={16} /> Sign out
        </Button>
      </div>

      <div className="rounded-lg border border-[var(--border)] bg-[var(--card)] px-4">
        <Row ok={sys.docker} label="Docker">
          {sys.docker ? "Connected to the Docker engine." : (
            <>SLD cannot reach Docker. Start the SLD container with <code className={code}>-v /var/run/docker.sock:/var/run/docker.sock</code>.</>
          )}
        </Row>
        <Row ok={routerOk} label="Router">
          {routerOk ? (
            <div className="space-y-2.5">
              <div>
                Serving <code className={code}>*.{sys.tld}{portSuffix}</code> on {sys.bind_host}:{sys.http_port} (HTTP) and{" "}
                {sys.https_port} (HTTPS).
                {hasNonDefaultPorts && " URLs include a port number until SLD uses 80 / 443."}
              </div>
              {!editingPorts ? (
                <div className="flex flex-wrap items-center gap-2">
                  {hasNonDefaultPorts && (
                    <Button
                      size="sm"
                      disabled={savingPorts}
                      onClick={() => applyPorts(80, 443, true)}
                    >
                      <Sparkles size={14} /> Use clean URLs (80 / 443)
                    </Button>
                  )}
                  <Button size="sm" variant="secondary" onClick={openPortEditor}>
                    <Settings2 size={14} /> Change ports
                  </Button>
                </div>
              ) : (
                <form
                  className="rounded-md border border-[var(--border)] bg-[var(--background)] p-3 space-y-3"
                  onSubmit={(e) => {
                    e.preventDefault();
                    applyPorts(Number(httpPortInput), Number(httpsPortInput), restartRunning);
                  }}
                >
                  <div className="grid grid-cols-2 gap-3 max-w-xs">
                    <label className="block text-xs">
                      <span className="text-[var(--foreground)] font-medium">HTTP port</span>
                      <input
                        type="number"
                        min={1}
                        max={65535}
                        value={httpPortInput}
                        onChange={(e) => setHttpPortInput(e.target.value)}
                        className="mt-1 w-full rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-sm text-[var(--foreground)]"
                      />
                    </label>
                    <label className="block text-xs">
                      <span className="text-[var(--foreground)] font-medium">HTTPS port</span>
                      <input
                        type="number"
                        min={1}
                        max={65535}
                        value={httpsPortInput}
                        onChange={(e) => setHttpsPortInput(e.target.value)}
                        className="mt-1 w-full rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-sm text-[var(--foreground)]"
                      />
                    </label>
                  </div>
                  <label className="flex items-center gap-2 text-xs text-[var(--foreground)]">
                    <input
                      type="checkbox"
                      checked={restartRunning}
                      onChange={(e) => setRestartRunning(e.target.checked)}
                    />
                    Restart running projects so <code className={code}>APP_URL</code> updates immediately
                  </label>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button type="submit" size="sm" disabled={savingPorts}>
                      {savingPorts ? "Applying…" : "Apply ports"}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      onClick={() => {
                        setHttpPortInput("80");
                        setHttpsPortInput("443");
                      }}
                    >
                      80 / 443 defaults
                    </Button>
                    <Button type="button" size="sm" variant="ghost" onClick={() => { setEditingPorts(false); setPortError(null); }}>
                      Cancel
                    </Button>
                  </div>
                </form>
              )}
              {portError && <p className="text-xs text-red-400">{portError}</p>}
            </div>
          ) : (
            <span className="flex flex-col gap-2">
              <span>The router is {sys.router}. It routes every project domain; start it before starting projects.</span>
              <span>
                <Button size="sm" onClick={initRouter}>
                  <Router size={14} /> Start router
                </Button>
              </span>
            </span>
          )}
        </Row>
        <Row ok={workspaces.length > 0} label="Workspace">
          {workspaces.length > 0 ? (
            <>
              Projects are discovered in {workspaces.map((w) => <code key={w} className={`${code} mr-1`}>{w}</code>)}
              {sys.mounts?.filter((m) => workspaces.some((w) => w === m.destination)).map((m) => (
                <span key={m.destination}> (your folder {m.source})</span>
              ))}
            </>
          ) : (
            <>No workspace folder is mounted. Add <code className={code}>-v &lt;your projects folder&gt;:/workspace</code> when starting SLD.</>
          )}
        </Row>
        <Row ok={Boolean(sys.ca_available)} warn={!sys.ca_available} label="HTTPS certificates">
          {sys.ca_available ? (
            <span className="flex flex-col gap-2">
              <span>
                Trust SLD&apos;s certificate authority once so browsers accept <code className={code}>https://</code> project
                URLs. Plain <code className={code}>http://</code> works without it.
              </span>
              <span>
                <a href={v2.caCertUrl} download="sld-ca.crt">
                  <Button size="sm" variant="secondary">
                    <Download size={14} /> Download CA certificate
                  </Button>
                </a>
              </span>
              <span className="text-xs">
                Windows: open the file → Install Certificate → Local Machine → “Trusted Root Certification Authorities”.
                macOS: open it in Keychain Access and set it to “Always Trust”. Firefox: Settings → Certificates → Import.
              </span>
            </span>
          ) : (
            "The certificate authority is created when the router is first started."
          )}
        </Row>
      </div>

      <AutomationSettings />

      {jobId && (
        <JobConsole
          jobId={jobId}
          title={jobTitle}
          onClose={() => setJobId(null)}
          onFinished={() => {
            queryClient.invalidateQueries({ queryKey: ["v2", "system"] });
            queryClient.invalidateQueries({ queryKey: ["v2", "projects"] });
            queryClient.invalidateQueries({ queryKey: ["sites"] });
          }}
        />
      )}

      <div className="flex items-center gap-2 text-xs text-[var(--muted-foreground)]">
        <ShieldCheck size={14} /> SLD {sys.version} · data in <code className={code}>{sys.data_dir}</code> ·{" "}
        {sys.in_container ? "running in Docker" : "running on the host"}
      </div>
    </div>
  );
}
