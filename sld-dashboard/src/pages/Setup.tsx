import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckCircle2, Copy, Download, Globe, LogOut, Router, Settings2, ShieldCheck, Sparkles, XCircle, AlertTriangle } from "lucide-react";
import { v2, type DNSGuide } from "@/api/v2";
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

function detectClientOS(): string {
  if (typeof navigator === "undefined") return "windows";
  const ua = (navigator.userAgent || "").toLowerCase();
  if (ua.includes("mac")) return "macos";
  if (ua.includes("linux")) return "linux";
  return "windows";
}

function WildcardDnsGuides({ guides }: { guides: DNSGuide[] }) {
  const [selectedOS, setSelectedOS] = useState<string>(() => {
    const detected = detectClientOS();
    return guides.some((g) => g.os === detected) ? detected : guides[0]?.os || "windows";
  });
  const [copied, setCopied] = useState<string | null>(null);
  const [showRemove, setShowRemove] = useState(false);

  const active = guides.find((g) => g.os === selectedOS) ?? guides[0];
  if (!active) return null;

  const copyText = async (text: string, key: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(key);
      setTimeout(() => setCopied(null), 2000);
    } catch {
      /* ignore clipboard error */
    }
  };

  return (
    <div className="mt-2 rounded-md border border-[var(--border)] bg-[var(--background)] p-3 space-y-2.5">
      <div className="flex flex-wrap gap-1.5">
        {guides.map((g) => (
          <button
            key={g.os}
            type="button"
            onClick={() => { setSelectedOS(g.os); setShowRemove(false); }}
            className={
              g.os === active.os
                ? "px-2.5 py-1 rounded text-xs font-medium bg-indigo-500/15 text-indigo-400 border border-indigo-500/40"
                : "px-2.5 py-1 rounded text-xs text-[var(--muted-foreground)] border border-[var(--border)] hover:text-[var(--foreground)]"
            }
          >
            {g.label}
          </button>
        ))}
      </div>

      <div className="space-y-1.5">
        <div className="flex items-start justify-between gap-2 rounded border border-[var(--border)] bg-[var(--card)] px-2.5 py-2">
          <code className="text-xs font-mono text-[var(--foreground)] break-all">{active.setup_cmd}</code>
          <button
            type="button"
            onClick={() => copyText(active.setup_cmd, `setup:${active.os}`)}
            className="flex items-center gap-1 text-xs text-blue-400 hover:underline flex-shrink-0 pt-0.5"
          >
            {copied === `setup:${active.os}` ? <CheckCircle2 size={13} className="text-green-400" /> : <Copy size={13} />}
            {copied === `setup:${active.os}` ? "Copied" : "Copy"}
          </button>
        </div>
        {active.notes && <p className="text-xs text-[var(--muted-foreground)]">{active.notes}</p>}
      </div>

      <div>
        <button
          type="button"
          onClick={() => setShowRemove((v) => !v)}
          className="text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] underline"
        >
          {showRemove ? "Hide undo command" : "Show undo / remove command"}
        </button>
        {showRemove && (
          <div className="mt-1.5 flex items-start justify-between gap-2 rounded border border-[var(--border)] bg-[var(--card)] px-2.5 py-2">
            <code className="text-xs font-mono text-[var(--muted-foreground)] break-all">{active.remove_cmd}</code>
            <button
              type="button"
              onClick={() => copyText(active.remove_cmd, `remove:${active.os}`)}
              className="flex items-center gap-1 text-xs text-blue-400 hover:underline flex-shrink-0 pt-0.5"
            >
              {copied === `remove:${active.os}` ? <CheckCircle2 size={13} className="text-green-400" /> : <Copy size={13} />}
              {copied === `remove:${active.os}` ? "Copied" : "Copy"}
            </button>
          </div>
        )}
      </div>
    </div>
  );
}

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
  const [editingTld, setEditingTld] = useState(false);
  const [tldInput, setTldInput] = useState("");
  const [tldUpdateProjects, setTldUpdateProjects] = useState(true);
  const [tldRestartRunning, setTldRestartRunning] = useState(true);
  const [tldError, setTldError] = useState<string | null>(null);
  const [savingTld, setSavingTld] = useState(false);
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
    setEditingTld(false);
    setEditingPorts(true);
  };

  const openTldEditor = () => {
    if (!sys) return;
    setTldInput(sys.tld || "localhost");
    setTldUpdateProjects(true);
    setTldRestartRunning(true);
    setTldError(null);
    setEditingPorts(false);
    setEditingTld(true);
  };

  const applyTld = async (rawTld: string, updateProjects: boolean, restart: boolean) => {
    const clean = rawTld.trim().toLowerCase().replace(/^\.+|\.+$/g, "");
    if (!/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(clean)) {
      setTldError("Enter a valid TLD label (letters, digits, hyphens — e.g. test, localhost).");
      return;
    }
    setTldError(null);
    setSavingTld(true);
    try {
      setJobTitle(`Switching TLD to .${clean}`);
      const job = await v2.setTLD(clean, updateProjects, restart);
      setJobId(job.id);
      setEditingTld(false);
    } catch (e) {
      setTldError((e as Error).message);
    } finally {
      setSavingTld(false);
    }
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
        <Button
          variant="ghost"
          onClick={() => {
            try {
              sessionStorage.setItem("sld_manual_signout", "1");
            } catch {
              // Ignore storage errors
            }
            v2.logout().finally(() => window.location.reload());
          }}
        >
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
              {!editingPorts && !editingTld ? (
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
                  <Button size="sm" variant="secondary" onClick={openTldEditor}>
                    <Globe size={14} /> Change TLD (.{sys.tld})
                  </Button>
                </div>
              ) : editingTld ? (
                <form
                  className="rounded-md border border-[var(--border)] bg-[var(--background)] p-3 space-y-3"
                  onSubmit={(e) => {
                    e.preventDefault();
                    applyTld(tldInput, tldUpdateProjects, tldRestartRunning);
                  }}
                >
                  <div className="flex flex-wrap items-end gap-2">
                    <label className="block text-xs">
                      <span className="text-[var(--foreground)] font-medium">Top-level domain</span>
                      <div className="mt-1 flex items-center gap-1">
                        <span className="text-[var(--muted-foreground)] font-mono">.</span>
                        <input
                          type="text"
                          value={tldInput}
                          onChange={(e) => { setTldInput(e.target.value); setTldError(null); }}
                          placeholder="test"
                          className="w-32 rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 py-1.5 text-sm font-mono text-[var(--foreground)]"
                        />
                      </div>
                    </label>
                    <Button type="button" size="sm" variant="secondary" onClick={() => setTldInput("test")}>.test</Button>
                    <Button type="button" size="sm" variant="secondary" onClick={() => setTldInput("localhost")}>.localhost</Button>
                  </div>
                  <div className="space-y-1.5">
                    <label className="flex items-center gap-2 text-xs text-[var(--foreground)]">
                      <input
                        type="checkbox"
                        checked={tldUpdateProjects}
                        onChange={(e) => setTldUpdateProjects(e.target.checked)}
                      />
                      Rewrite existing project <code className={code}>.sld/config.yaml</code> domains
                    </label>
                    <label className="flex items-center gap-2 text-xs text-[var(--foreground)]">
                      <input
                        type="checkbox"
                        checked={tldRestartRunning}
                        onChange={(e) => setTldRestartRunning(e.target.checked)}
                      />
                      Restart running projects so <code className={code}>APP_URL</code> and routing labels update
                    </label>
                  </div>
                  {tldInput.trim().toLowerCase().replace(/^\.+/, "") === "dev" && (
                    <p className="text-xs text-amber-400">
                      <code className={code}>.dev</code> enforces HTTPS via browser HSTS — make sure SLD&apos;s CA certificate below is trusted.
                    </p>
                  )}
                  <div className="flex flex-wrap items-center gap-2">
                    <Button type="submit" size="sm" disabled={savingTld}>
                      {savingTld ? "Switching…" : "Apply TLD"}
                    </Button>
                    <Button type="button" size="sm" variant="ghost" onClick={() => { setEditingTld(false); setTldError(null); }}>
                      Cancel
                    </Button>
                  </div>
                  {tldError && <p className="text-xs text-red-400">{tldError}</p>}
                </form>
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
        {sys.tld !== "localhost" && (
          <Row
            ok={sys.dns === "running"}
            warn={sys.dns === "disabled"}
            label={`Wildcard DNS (*.${sys.tld})`}
          >
            {sys.dns === "disabled" ? (
              <span>
                Built-in wildcard DNS is disabled (<code className={code}>SLD_DNS_DISABLE=1</code>). Map{" "}
                <code className={code}>*.{sys.tld}</code> via your hosts file or local DNS resolver.
              </span>
            ) : (
              <div className="space-y-2">
                {sys.dns === "running" ? (
                  <div>
                    <code className={code}>sld-dns</code> is running on {sys.bind_host}:{sys.dns_port ?? 53} (UDP/TCP), answering{" "}
                    <code className={code}>*.{sys.tld} → 127.0.0.1</code>. Run this one-time split-DNS rule on your machine so every current and future{" "}
                    <code className={code}>.{sys.tld}</code> project resolves automatically:
                  </div>
                ) : (
                  <div className="flex flex-col gap-2">
                    {sys.dns === "unreachable" ? (
                      <span>
                        <code className={code}>sld-dns</code> is running but not answering UDP lookups on {sys.bind_host}:{sys.dns_port ?? 53}, so{" "}
                        <code className={code}>*.{sys.tld}</code> will not resolve (Docker can drop the port forward after sleep or a network change).
                        SLD restarts it automatically within a minute, or restart it now.
                        {sys.dns_error && <span className="block text-xs opacity-70 mt-1">{sys.dns_error}</span>}
                      </span>
                    ) : (
                      <span>
                        The wildcard DNS container (<code className={code}>sld-dns</code>) is {sys.dns || "not started"}. Start it so{" "}
                        <code className={code}>*.{sys.tld}</code> resolves automatically.
                      </span>
                    )}
                    <span>
                      <Button size="sm" onClick={initRouter}>
                        <Globe size={14} /> {sys.dns === "unreachable" ? "Restart wildcard DNS" : "Start wildcard DNS"}
                      </Button>
                    </span>
                  </div>
                )}
                {sys.dns_guides && sys.dns_guides.length > 0 && (
                  <WildcardDnsGuides guides={sys.dns_guides} />
                )}
              </div>
            )}
          </Row>
        )}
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
