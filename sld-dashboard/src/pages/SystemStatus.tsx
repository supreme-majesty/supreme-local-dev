import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Card, CardHeader, CardTitle, CardContent } from "@/components/ui/Card";
import { Button } from "@/components/ui/Button";
import { Badge } from "@/components/ui/Badge";
import { Activity, Play, Square, RotateCw, Server, HardDrive, ShieldCheck, Trash2, Loader2, Network } from "lucide-react";
import { api } from "@/api/daemon";
import type { ServiceStatus, HealthCheck } from "@/api/daemon";
import { v2, type DiskCategory } from "@/api/v2";
import { TrendsCard } from "@/components/dashboard/TrendsCard";
import { useToast } from "@/hooks/useToast";

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  let val = bytes;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val >= 100 || i === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[i]}`;
}

export default function SystemStatus() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const [services, setServices] = useState<ServiceStatus[]>([]);
  const [health, setHealth] = useState<HealthCheck[]>([]);
  const [loading, setLoading] = useState(false);

  const [pruneDangling, setPruneDangling] = useState(true);
  const [pruneBuildCache, setPruneBuildCache] = useState(true);
  const [pruneStopped, setPruneStopped] = useState(false);
  const [confirmingPrune, setConfirmingPrune] = useState(false);
  const [pruning, setPruning] = useState(false);

  const diskQuery = useQuery({
    queryKey: ["v2", "system", "disk"],
    queryFn: v2.diskUsage,
    staleTime: 30000,
  });

  const portsQuery = useQuery({
    queryKey: ["v2", "system", "ports"],
    queryFn: v2.systemPorts,
    refetchInterval: 15000,
  });

  const handlePrune = async () => {
    if (!pruneDangling && !pruneBuildCache && !pruneStopped) return;
    if (pruneStopped && !confirmingPrune) {
      setConfirmingPrune(true);
      return;
    }
    setConfirmingPrune(false);
    setPruning(true);
    try {
      const res = await v2.pruneDisk({
        dangling_images: pruneDangling,
        build_cache: pruneBuildCache,
        stopped_containers: pruneStopped,
      });
      const r = res.result;
      const parts: string[] = [];
      if (r.images_deleted > 0) parts.push(`${r.images_deleted} dangling image${r.images_deleted === 1 ? "" : "s"}`);
      if (r.build_cache_deleted > 0) parts.push(`${r.build_cache_deleted} cache entr${r.build_cache_deleted === 1 ? "y" : "ies"}`);
      if (r.containers_deleted > 0) parts.push(`${r.containers_deleted} stopped SLD container${r.containers_deleted === 1 ? "" : "s"}`);
      const detail =
        r.total_reclaimed_bytes > 0
          ? `Reclaimed ${formatBytes(r.total_reclaimed_bytes)}${parts.length ? ` (${parts.join(", ")})` : ""}`
          : "Docker is already clean — nothing to reclaim";
      success("Docker cleanup complete", detail);
      if (res.disk && res.disk.supported) {
        queryClient.setQueryData(["v2", "system", "disk"], res.disk);
      } else {
        queryClient.invalidateQueries({ queryKey: ["v2", "system", "disk"] });
      }
      await fetchData();
    } catch (e) {
      toastError("Cleanup failed", (e as Error).message);
    } finally {
      setPruning(false);
    }
  };

  const fetchData = async () => {
    try {
      const [services, health] = await Promise.all([
        api.getServiceStatus(),
        api.runDoctor(),
      ]);
      setServices(services);
      setHealth(health);
    } catch (error) {
      console.error("Failed to fetch system status", error);
    }
  };

  useEffect(() => {
    fetchData();
    const interval = setInterval(fetchData, 5000);
    return () => clearInterval(interval);
  }, []);

  const handleAction = async (
    service: string,
    action: "start" | "stop" | "restart"
  ) => {
    setLoading(true);
    try {
      await api.controlService(service, action);
      await fetchData();
    } catch (error) {
      console.error(`Failed to ${action} ${service}`, error);
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="space-y-6 animate-in fade-in duration-500">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-3xl font-bold tracking-tight text-[var(--foreground)] mb-2">
            System Status
          </h1>
          <p className="text-[var(--muted-foreground)]">
            Monitor and control core system services.
          </p>
        </div>
        <Button onClick={() => { fetchData(); diskQuery.refetch(); portsQuery.refetch(); }} variant="outline" size="sm">
          <RotateCw className="w-4 h-4 mr-2" />
          Refresh
        </Button>
      </div>

      {/* 30-Minute Resource & HTTP Latency Trends */}
      <TrendsCard />

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
        {/* Core Services */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center text-[var(--foreground)]">
              <Server className="w-5 h-5 mr-2 text-indigo-400" />
              Core Services
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-4">
            {services.map((svc) => (
              <div
                key={svc.name}
                className="flex items-center justify-between p-3 bg-[var(--card-hover)] rounded-lg border border-[var(--border)]"
              >
                <div className="flex items-center gap-3">
                  <div
                    className={`w-2.5 h-2.5 rounded-full ${
                      svc.running
                        ? "bg-emerald-500 shadow-[0_0_8px_rgba(16,185,129,0.5)]"
                        : "bg-red-500"
                    }`}
                  />
                  <div>
                    <div className="font-medium text-[var(--foreground)] flex items-center gap-2">
                      {svc.name}
                      {svc.version && (
                        <Badge
                          variant="secondary"
                          className="bg-[var(--muted)] text-xs py-0 h-5"
                        >
                          {svc.version}
                        </Badge>
                      )}
                    </div>
                    <div className="text-xs text-[var(--muted-foreground)] capitalize">
                      {svc.running ? "Running" : "Stopped"}
                    </div>
                  </div>
                </div>
                <div className="flex items-center gap-1">
                  {!svc.running ? (
                    <Button
                      size="icon"
                      variant="ghost"
                      className="h-8 w-8 hover:bg-emerald-500/10 hover:text-emerald-400"
                      title="Start"
                      disabled={loading}
                      onClick={() => handleAction(svc.name, "start")}
                    >
                      <Play className="w-4 h-4" />
                    </Button>
                  ) : (
                    <Button
                      size="icon"
                      variant="ghost"
                      className="h-8 w-8 hover:bg-red-500/10 hover:text-red-400"
                      title="Stop"
                      disabled={loading}
                      onClick={() => handleAction(svc.name, "stop")}
                    >
                      <Square className="w-4 h-4" />
                    </Button>
                  )}
                  <Button
                    size="icon"
                    variant="ghost"
                    className="h-8 w-8 hover:bg-indigo-500/10 hover:text-indigo-400"
                    title="Restart"
                    disabled={loading}
                    onClick={() => handleAction(svc.name, "restart")}
                  >
                    <RotateCw className="w-4 h-4" />
                  </Button>
                </div>
              </div>
            ))}
            {services.length === 0 && (
              <div className="text-center py-6 text-[var(--muted-foreground)]">
                Loading services...
              </div>
            )}
          </CardContent>
        </Card>

        {/* System Health */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center text-[var(--foreground)]">
              <Activity className="w-5 h-5 mr-2 text-emerald-400" />
              System Health
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-4">
            {health.length === 0 ? (
              <div className="text-center py-6 text-[var(--muted-foreground)]">
                No health checks implemented yet.
              </div>
            ) : (
              health.map((check, i) => (
                <div
                  key={i}
                  className="flex items-center justify-between p-3 bg-[var(--card-hover)] rounded-lg border border-[var(--border)]"
                >
                  <span className="text-[var(--muted-foreground)] font-medium">
                    {check.name}
                  </span>
                  <Badge
                    variant={
                      check.status === "pass" ? "default" : "destructive"
                    }
                  >
                    {check.message}
                  </Badge>
                </div>
              ))
            )}
          </CardContent>
        </Card>
      </div>

      {/* Docker Disk & Safe Cleanup */}
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="flex items-center text-[var(--foreground)]">
              <HardDrive className="w-5 h-5 mr-2 text-blue-400" />
              Docker Disk Usage &amp; Safe Cleanup
            </CardTitle>
            {diskQuery.data?.supported && (
              <div className="flex items-center gap-3 text-xs text-[var(--muted-foreground)]">
                <span>
                  Total: <strong className="text-[var(--foreground)] font-mono">{formatBytes(diskQuery.data.total_bytes ?? 0)}</strong>
                </span>
                <span>
                  Reclaimable: <strong className="text-amber-400 font-mono">{formatBytes(diskQuery.data.reclaimable_bytes ?? 0)}</strong>
                </span>
              </div>
            )}
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          {diskQuery.isLoading ? (
            <div className="flex items-center gap-2 py-4 text-sm text-[var(--muted-foreground)]">
              <Loader2 className="w-4 h-4 animate-spin" /> Inspecting Docker storage…
            </div>
          ) : diskQuery.error ? (
            <p className="text-sm text-red-400">
              Could not inspect Docker disk usage: {(diskQuery.error as Error).message}
            </p>
          ) : !diskQuery.data?.supported ? (
            <p className="text-sm text-[var(--muted-foreground)]">
              Docker disk inspection is not available in this environment.
            </p>
          ) : (
            <>
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
                {(
                  [
                    { label: "Images", cat: diskQuery.data.images, note: "dangling reclaimable" },
                    { label: "Build Cache", cat: diskQuery.data.build_cache, note: "unused cache" },
                    { label: "Containers", cat: diskQuery.data.containers, note: "stopped writable layers" },
                    { label: "Volumes", cat: diskQuery.data.volumes, protected: true, note: "protected (DB data)" },
                  ] as { label: string; cat?: DiskCategory; protected?: boolean; note: string }[]
                ).map((item) => (
                  <div
                    key={item.label}
                    className="p-3.5 rounded-lg bg-[var(--card-hover)] border border-[var(--border)] space-y-1.5"
                  >
                    <div className="flex items-center justify-between gap-1">
                      <span className="text-sm font-medium text-[var(--foreground)]">{item.label}</span>
                      <span className="text-xs font-mono text-[var(--muted-foreground)]">
                        {item.cat?.active_count ?? 0}/{item.cat?.total_count ?? 0} active
                      </span>
                    </div>
                    <div className="text-lg font-bold font-mono text-[var(--foreground)]">
                      {formatBytes(item.cat?.total_bytes ?? 0)}
                    </div>
                    {item.protected ? (
                      <div className="inline-flex items-center gap-1 text-[11px] text-emerald-400">
                        <ShieldCheck className="w-3.5 h-3.5" /> Protected — never auto-pruned
                      </div>
                    ) : (
                      <div className="text-[11px] text-[var(--muted-foreground)]">
                        <span className={item.cat?.reclaimable_bytes ? "text-amber-400 font-mono" : "font-mono"}>
                          {formatBytes(item.cat?.reclaimable_bytes ?? 0)}
                        </span>{" "}
                        {item.note}
                      </div>
                    )}
                  </div>
                ))}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-4 pt-3 border-t border-[var(--border)]">
                <div className="flex flex-wrap items-center gap-4 text-xs text-[var(--foreground)]">
                  <label className="flex items-center gap-2 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={pruneDangling}
                      onChange={(e) => setPruneDangling(e.target.checked)}
                    />
                    Dangling images
                  </label>
                  <label className="flex items-center gap-2 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={pruneBuildCache}
                      onChange={(e) => setPruneBuildCache(e.target.checked)}
                    />
                    Build cache
                  </label>
                  <label
                    className="flex items-center gap-2 cursor-pointer"
                    title="Removes stopped SLD-managed containers only (non-SLD containers and all named database volumes stay untouched)"
                  >
                    <input
                      type="checkbox"
                      checked={pruneStopped}
                      onChange={(e) => {
                        setPruneStopped(e.target.checked);
                        setConfirmingPrune(false);
                      }}
                    />
                    Stopped SLD containers
                  </label>
                </div>

                <div className="flex items-center gap-2">
                  {confirmingPrune && (
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={pruning}
                      onClick={() => setConfirmingPrune(false)}
                    >
                      Cancel
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant={confirmingPrune ? "primary" : "secondary"}
                    disabled={pruning || (!pruneDangling && !pruneBuildCache && !pruneStopped)}
                    onClick={handlePrune}
                  >
                    {pruning ? (
                      <Loader2 className="w-4 h-4 mr-1.5 animate-spin" />
                    ) : (
                      <Trash2 className="w-4 h-4 mr-1.5" />
                    )}
                    {pruning
                      ? "Cleaning…"
                      : confirmingPrune
                        ? "Confirm Cleanup"
                        : "Clean Up Selected"}
                  </Button>
                </div>
              </div>
            </>
          )}
        </CardContent>
      </Card>

      {/* Published Port Map Radar */}
      <Card>
        <CardHeader>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="flex items-center text-[var(--foreground)]">
              <Network className="w-5 h-5 mr-2 text-cyan-400" />
              Published Port Map
            </CardTitle>
            {portsQuery.data?.supported && (
              <span className="text-xs text-[var(--muted-foreground)] font-mono">
                {portsQuery.data.ports.length} active binding{portsQuery.data.ports.length === 1 ? "" : "s"}
              </span>
            )}
          </div>
        </CardHeader>
        <CardContent>
          {portsQuery.isLoading ? (
            <div className="flex items-center gap-2 py-4 text-sm text-[var(--muted-foreground)]">
              <Loader2 className="w-4 h-4 animate-spin" /> Scanning published ports…
            </div>
          ) : !portsQuery.data?.supported ? (
            <p className="text-sm text-[var(--muted-foreground)]">Port inspection is not available in this environment.</p>
          ) : portsQuery.data.ports.length === 0 ? (
            <p className="text-sm text-[var(--muted-foreground)]">No running containers are publishing host ports.</p>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-xs">
                <thead className="text-left text-[var(--muted-foreground)] border-b border-[var(--border)]">
                  <tr>
                    <th className="py-2 pr-3 font-medium">Host Port</th>
                    <th className="py-2 pr-3 font-medium">Bind</th>
                    <th className="py-2 pr-3 font-medium">Target</th>
                    <th className="py-2 pr-3 font-medium">Container</th>
                    <th className="py-2 font-medium">Source</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border)]">
                  {portsQuery.data.ports.map((p, idx) => (
                    <tr key={`${p.container}-${p.host_ip}-${p.host_port}-${p.protocol}-${idx}`}>
                      <td className="py-2 pr-3 font-mono font-semibold text-[var(--foreground)]">
                        :{p.host_port}/{p.protocol}
                        {p.conflict && (
                          <span
                            className="ml-1.5 inline-flex px-1.5 py-0.2 rounded text-[10px] font-sans bg-red-500/15 text-red-400 border border-red-500/30"
                            title="Multiple running containers are binding this host port"
                          >
                            conflict
                          </span>
                        )}
                      </td>
                      <td className="py-2 pr-3 font-mono text-[var(--muted-foreground)]">{p.host_ip}</td>
                      <td className="py-2 pr-3 font-mono text-[var(--muted-foreground)]">→ :{p.container_port}</td>
                      <td className="py-2 pr-3 font-mono text-[var(--foreground)]">
                        {p.container}
                        {p.project && (
                          <span className="ml-1.5 text-[var(--muted-foreground)] font-sans">({p.project})</span>
                        )}
                      </td>
                      <td className="py-2">
                        <span
                          className={`inline-flex px-2 py-0.5 rounded-full text-[10px] border ${
                            p.sld_managed
                              ? "border-blue-500/30 bg-blue-500/10 text-blue-300"
                              : "border-slate-500/30 bg-slate-500/10 text-slate-300"
                          }`}
                        >
                          {p.sld_managed ? (p.service || "SLD") : "External"}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
