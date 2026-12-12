import { useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import {
  Background,
  Controls,
  Handle,
  MarkerType,
  MiniMap,
  Position,
  ReactFlow,
  type Edge,
  type Node,
  type NodeProps,
  type NodeTypes,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  Bug,
  Cog,
  Database,
  ExternalLink,
  Flame,
  Globe,
  HardDrive,
  Layers,
  Mail,
  Network,
  Puzzle,
  RefreshCw,
  Search,
  Server,
  Terminal,
  Zap,
} from "lucide-react";
import { v2, type TopologyNode } from "@/api/v2";
import { Button } from "@/components/ui/Button";
import { cn } from "@/lib/utils";

/** xyflow requires node data as a `type` assignable to Record<string, unknown> (interfaces lack an index signature). */
type ServiceNodeData = { [K in keyof TopologyNode]: TopologyNode[K] } & Record<string, unknown>;
type ServiceNodeType = Node<ServiceNodeData, "service">;

function asServiceData(data: Record<string, unknown> | ServiceNodeData): ServiceNodeData {
  return data as ServiceNodeData;
}

function nodeColors(kind: TopologyNode["kind"], status: string) {
  const running = status === "running";
  const ring = running ? "border-emerald-500/40" : status === "partial" ? "border-amber-500/40" : "border-[var(--border)]";
  switch (kind) {
    case "edge":
      return { ring, header: "bg-indigo-500/15 text-indigo-300", Icon: Globe };
    case "app":
      return { ring, header: "bg-blue-500/15 text-blue-300", Icon: Server };
    case "worker":
      return { ring, header: "bg-violet-500/15 text-violet-300", Icon: Cog };
    case "database":
      return { ring, header: "bg-cyan-500/15 text-cyan-300", Icon: Database };
    case "cache":
      return { ring, header: "bg-red-500/15 text-red-300", Icon: Layers };
    case "mail":
      return { ring, header: "bg-amber-500/15 text-amber-300", Icon: Mail };
    case "storage":
      return { ring, header: "bg-purple-500/15 text-purple-300", Icon: HardDrive };
    default:
      return { ring, header: "bg-emerald-500/15 text-emerald-300", Icon: Puzzle };
  }
}

function ServiceNode({ data, selected }: NodeProps<ServiceNodeType>) {
  const { ring, header, Icon } = nodeColors(data.kind, data.status);
  return (
    <div
      className={cn(
        "min-w-[210px] max-w-[250px] rounded-xl border bg-[var(--card)] shadow-lg overflow-hidden transition-all",
        ring,
        selected && "ring-2 ring-blue-500",
      )}
    >
      <Handle type="target" position={Position.Left} className="!w-2.5 !h-2.5 !bg-blue-400 !border-0" />
      <div className={cn("px-3 py-1.5 flex items-center justify-between gap-2 text-xs font-semibold", header)}>
        <span className="inline-flex items-center gap-1.5 truncate">
          <Icon size={13} className="shrink-0" />
          <span className="truncate">{data.label}</span>
        </span>
        <span
          className={cn(
            "h-2 w-2 rounded-full shrink-0",
            data.status === "running"
              ? "bg-emerald-400 shadow-[0_0_6px_rgba(52,211,153,0.8)]"
              : data.status === "partial"
                ? "bg-amber-400"
                : "bg-slate-500",
          )}
          title={data.status}
        />
      </div>
      <div className="px-3 py-2 space-y-1 text-[11px]">
        {data.subtitle && (
          <p className="text-[var(--muted-foreground)] font-mono truncate" title={data.subtitle}>
            {data.subtitle}
          </p>
        )}
        <div className="flex flex-wrap items-center gap-1">
          {data.mem_mb ? (
            <span className="rounded bg-[var(--background)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--muted-foreground)]">
              {data.cpu_percent?.toFixed(1)}% · {Math.round(data.mem_mb)} MB
            </span>
          ) : null}
          {data.debug_mode && data.debug_mode !== "off" && (
            <span className="inline-flex items-center gap-0.5 rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] text-amber-300">
              {data.debug_mode === "profile" ? <Flame size={10} /> : <Bug size={10} />}
              {data.debug_mode}
            </span>
          )}
          {data.chaos && (
            <span className="inline-flex items-center gap-0.5 rounded bg-red-500/15 px-1.5 py-0.5 text-[10px] text-red-300">
              <Zap size={10} /> chaos
            </span>
          )}
        </div>
      </div>
      <Handle type="source" position={Position.Right} className="!w-2.5 !h-2.5 !bg-cyan-400 !border-0" />
    </div>
  );
}

const nodeTypes = { service: ServiceNode } satisfies NodeTypes;

const edgeStroke: Record<string, string> = {
  http: "#60a5fa",
  db: "#22d3ee",
  cache: "#f87171",
  mail: "#fbbf24",
  storage: "#c084fc",
  service: "#a78bfa",
  otel: "#34d399",
};

export default function Topology() {
  const [search, setSearch] = useState("");
  const [runningOnly, setRunningOnly] = useState(false);
  const [selected, setSelected] = useState<ServiceNodeData | null>(null);

  const { data, isLoading, isError, error, isFetching, refetch } = useQuery({
    queryKey: ["v2", "topology"],
    queryFn: v2.topology,
    refetchInterval: 10000,
  });

  const { rfNodes, rfEdges } = useMemo(() => {
    const rawNodes = data?.nodes ?? [];
    const rawEdges = data?.edges ?? [];
    const q = search.trim().toLowerCase();

    const filteredNodes = rawNodes.filter((n) => {
      if (runningOnly && n.status !== "running" && n.kind !== "edge") return false;
      if (q && !`${n.label} ${n.subtitle ?? ""} ${n.project_name ?? ""} ${n.domain ?? ""}`.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
    const visibleIds = new Set(filteredNodes.map((n) => n.id));

    // Arrange nodes cleanly into 3 columns by layer (0: edge, 1: apps/workers, 2: data/infra).
    const byLayer: Record<number, TopologyNode[]> = { 0: [], 1: [], 2: [] };
    for (const n of filteredNodes) {
      (byLayer[n.layer] ?? byLayer[1]).push(n);
    }

    const colX = [40, 380, 760];
    const rowGap = 128;
    const nodes: ServiceNodeType[] = [];
    for (const layer of [0, 1, 2]) {
      const list = byLayer[layer];
      list.forEach((n, i) => {
        nodes.push({
          id: n.id,
          type: "service",
          position: { x: colX[layer], y: 40 + i * rowGap },
          data: { ...n } as ServiceNodeData,
        });
      });
    }

    const edges: Edge[] = rawEdges
      .filter((e) => visibleIds.has(e.source) && visibleIds.has(e.target))
      .map((e) => ({
        id: e.id,
        source: e.source,
        target: e.target,
        label: e.label,
        animated: Boolean(e.animated),
        style: { stroke: edgeStroke[e.kind] || "#94a3b8", strokeWidth: e.kind === "otel" ? 2.5 : 1.75 },
        labelStyle: { fill: "#cbd5e1", fontSize: 10, fontFamily: "ui-monospace, monospace" },
        labelBgStyle: { fill: "#0f172a", fillOpacity: 0.85 },
        markerEnd: { type: MarkerType.ArrowClosed, color: edgeStroke[e.kind] || "#94a3b8" },
      }));

    return { rfNodes: nodes, rfEdges: edges };
  }, [data, search, runningOnly]);

  const summary = data?.summary;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold text-[var(--foreground)] flex items-center gap-2">
            <Network size={22} className="text-cyan-400" /> Service Dependency Topology
          </h1>
          <p className="text-sm text-[var(--muted-foreground)]">
            Live architecture map across Traefik ingress, apps, workers, databases, caches, cross-project HTTP calls, and OTel traces.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Filter services…"
              className="h-8 w-44 rounded-lg border border-[var(--border)] bg-[var(--background)] pl-8 pr-2.5 text-xs text-[var(--foreground)] focus:outline-none focus:ring-2 focus:ring-[var(--ring)]"
            />
          </div>
          <label className="inline-flex items-center gap-1.5 text-xs text-[var(--muted-foreground)] cursor-pointer select-none px-2">
            <input
              type="checkbox"
              checked={runningOnly}
              onChange={(e) => setRunningOnly(e.target.checked)}
              className="rounded border-[var(--border)]"
            />
            Running only
          </label>
          <Button size="sm" variant="outline" loading={isFetching} onClick={() => refetch()}>
            <RefreshCw size={13} /> Refresh
          </Button>
        </div>
      </div>

      {isError && (
        <div className="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300 flex items-center justify-between gap-2">
          <span>Failed to load topology: {(error as Error)?.message || "unknown error"}</span>
          <button type="button" onClick={() => refetch()} className="underline">Retry</button>
        </div>
      )}

      {summary && (
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <span className="rounded-full border border-[var(--border)] bg-[var(--card)] px-3 py-1">
            Nodes: <strong>{summary.total_nodes}</strong> ({summary.running_nodes} running)
          </span>
          <span className="rounded-full border border-[var(--border)] bg-[var(--card)] px-3 py-1">
            Dependencies: <strong>{summary.total_edges}</strong>
          </span>
          <span className="rounded-full border border-[var(--border)] bg-[var(--card)] px-3 py-1">
            Projects: <strong>{summary.projects}</strong>
          </span>
          <span className="rounded-full border border-[var(--border)] bg-[var(--card)] px-3 py-1">
            Shared Infra: <strong>{summary.shared_services}</strong>
          </span>
          {summary.otel_edges > 0 && (
            <span className="rounded-full border border-emerald-500/30 bg-emerald-500/10 text-emerald-300 px-3 py-1">
              Live OTel Edges: <strong>{summary.otel_edges}</strong>
            </span>
          )}
        </div>
      )}

      <div className="grid grid-cols-1 lg:grid-cols-4 gap-4">
        <div className="lg:col-span-3 h-[640px] rounded-xl border border-[var(--border)] bg-[#090d16] overflow-hidden">
          {isLoading ? (
            <div className="flex h-full items-center justify-center text-sm text-[var(--muted-foreground)]">
              Discovering live service topology…
            </div>
          ) : (
            <ReactFlow
              nodes={rfNodes}
              edges={rfEdges}
              nodeTypes={nodeTypes}
              fitView
              fitViewOptions={{ padding: 0.2 }}
              onNodeClick={(_, node) => setSelected(asServiceData(node.data))}
              proOptions={{ hideAttribution: true }}
            >
              <Background color="#1e293b" gap={20} />
              <Controls />
              <MiniMap
                nodeColor={(n) => (asServiceData(n.data).status === "running" ? "#34d399" : "#475569")}
                maskColor="rgba(9, 13, 22, 0.7)"
                style={{ background: "#0f172a" }}
              />
            </ReactFlow>
          )}
        </div>

        <aside className="rounded-xl border border-[var(--border)] bg-[var(--card)] p-4 space-y-4">
          <h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
            Node Inspector
          </h2>
          {!selected ? (
            <p className="text-xs text-[var(--muted-foreground)]">
              Click any service node on the map to inspect its status, container, runtime, and jump straight to logs or X-Ray.
            </p>
          ) : (
            <div className="space-y-3 text-xs">
              <div>
                <div className="text-sm font-semibold text-[var(--foreground)]">{selected.label}</div>
                {selected.subtitle && (
                  <div className="font-mono text-[11px] text-[var(--muted-foreground)] break-all mt-0.5">
                    {selected.subtitle}
                  </div>
                )}
              </div>
              <dl className="space-y-1.5 border-t border-[var(--border)] pt-2">
                <div className="flex justify-between">
                  <dt className="text-[var(--muted-foreground)]">Role</dt>
                  <dd className="font-mono capitalize text-[var(--foreground)]">{selected.kind}</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-[var(--muted-foreground)]">Status</dt>
                  <dd className={selected.status === "running" ? "text-emerald-400 font-medium" : "text-[var(--muted-foreground)]"}>
                    {selected.status}
                  </dd>
                </div>
                {selected.container && (
                  <div className="flex justify-between gap-2">
                    <dt className="text-[var(--muted-foreground)]">Container</dt>
                    <dd className="font-mono truncate text-[var(--foreground)]">{selected.container}</dd>
                  </div>
                )}
                {selected.runtime && (
                  <div className="flex justify-between">
                    <dt className="text-[var(--muted-foreground)]">Runtime</dt>
                    <dd className="font-mono text-[var(--foreground)]">{selected.runtime}</dd>
                  </div>
                )}
              </dl>

              <div className="flex flex-col gap-1.5 pt-2 border-t border-[var(--border)]">
                {selected.url && selected.status === "running" && (
                  <a
                    href={selected.url}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center justify-center gap-1.5 rounded-lg border border-blue-500/40 bg-blue-500/15 px-3 py-1.5 text-xs font-medium text-blue-200 hover:bg-blue-500/25"
                  >
                    <ExternalLink size={12} /> Open {selected.domain}
                  </a>
                )}
                {selected.project_id && (
                  <>
                    <Link
                      to={`/projects/${encodeURIComponent(selected.project_id)}`}
                      className="inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-1.5 text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                    >
                      <Server size={12} /> Project Overview
                    </Link>
                    <Link
                      to={`/projects/${encodeURIComponent(selected.project_id)}?tab=logs`}
                      className="inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-1.5 text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                    >
                      <Terminal size={12} /> View Logs
                    </Link>
                  </>
                )}
                <Link
                  to="/xray"
                  className="inline-flex items-center justify-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--background)] px-3 py-1.5 text-xs font-medium text-[var(--foreground)] hover:bg-[var(--card-hover)]"
                >
                  <Zap size={12} /> Open X-Ray &amp; Traces
                </Link>
              </div>
            </div>
          )}

          <div className="border-t border-[var(--border)] pt-3 space-y-1.5 text-[11px] text-[var(--muted-foreground)]">
            <div className="font-semibold text-[var(--foreground)]">Edge Legend</div>
            <div className="grid grid-cols-2 gap-1.5 font-mono text-[10px]">
              <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-full bg-blue-400" /> HTTP/HTTPS</span>
              <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-full bg-cyan-400" /> SQL DB</span>
              <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-full bg-red-400" /> Redis</span>
              <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-full bg-amber-400" /> Mailpit</span>
              <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-full bg-purple-400" /> MinIO/S3</span>
              <span className="flex items-center gap-1.5"><span className="h-2 w-2 rounded-full bg-emerald-400" /> OTel Trace</span>
            </div>
          </div>
        </aside>
      </div>
    </div>
  );
}

