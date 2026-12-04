import { useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Activity, Gauge } from "lucide-react";
import { Card, CardHeader, CardTitle, CardDescription, CardContent } from "@/components/ui/Card";
import { v2, type MetricsSample } from "@/api/v2";

function formatBytesShort(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 MB";
  const gb = bytes / (1024 ** 3);
  if (gb >= 1) return `${gb.toFixed(2)} GB`;
  return `${(bytes / (1024 ** 2)).toFixed(0)} MB`;
}

function formatTimeShort(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

interface AreaSeries {
  values: number[];
  max: number;
  stroke: string;
  fillId: string;
}

function buildPaths(values: number[], maxVal: number, width: number, height: number, padY = 8) {
  if (values.length === 0) return { line: "", area: "", points: [] as { x: number; y: number }[] };
  const safeMax = maxVal > 0 ? maxVal : 1;
  const usableH = height - padY * 2;
  const pts = values.map((v, i) => {
    const x = values.length === 1 ? width / 2 : (i / (values.length - 1)) * width;
    const clamped = Math.max(0, Math.min(v, safeMax));
    const y = height - padY - (clamped / safeMax) * usableH;
    return { x, y };
  });
  const line = pts.map((p, i) => `${i === 0 ? "M" : "L"}${p.x.toFixed(1)},${p.y.toFixed(1)}`).join(" ");
  const area = `${line} L${pts[pts.length - 1].x.toFixed(1)},${height} L${pts[0].x.toFixed(1)},${height} Z`;
  return { line, area, points: pts };
}

function DualTrendChart({
  samples,
  series,
  bars,
  hoverIdx,
  onHover,
}: {
  samples: MetricsSample[];
  series: AreaSeries[];
  bars?: { values: number[]; errors?: number[]; max: number };
  hoverIdx: number | null;
  onHover: (idx: number | null) => void;
}) {
  const W = 520;
  const H = 136;
  const uid = useId().replace(/:/g, "");

  const handleMove = (e: React.MouseEvent<SVGSVGElement>) => {
    if (samples.length === 0) return;
    const rect = e.currentTarget.getBoundingClientRect();
    const relX = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width));
    const idx = Math.round(relX * (samples.length - 1));
    onHover(idx);
  };

  return (
    <svg
      viewBox={`0 0 ${W} ${H}`}
      className="w-full h-36 overflow-visible select-none cursor-crosshair"
      onMouseMove={handleMove}
      onMouseLeave={() => onHover(null)}
    >
      <defs>
        <linearGradient id={`${uid}-grad-cpu`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="#6366f1" stopOpacity="0.32" />
          <stop offset="100%" stopColor="#6366f1" stopOpacity="0.02" />
        </linearGradient>
        <linearGradient id={`${uid}-grad-mem`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="#10b981" stopOpacity="0.28" />
          <stop offset="100%" stopColor="#10b981" stopOpacity="0.02" />
        </linearGradient>
        <linearGradient id={`${uid}-grad-p95`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="#f59e0b" stopOpacity="0.30" />
          <stop offset="100%" stopColor="#f59e0b" stopOpacity="0.02" />
        </linearGradient>
      </defs>

      {/* Subtle horizontal grid */}
      {[0.25, 0.5, 0.75].map((f) => (
        <line
          key={f}
          x1={0}
          x2={W}
          y1={H * f}
          y2={H * f}
          stroke="currentColor"
          strokeOpacity="0.08"
          strokeDasharray="3 3"
        />
      ))}

      {/* Optional request volume bars behind latency curve */}
      {bars && bars.values.length > 0 && (() => {
        const safeMax = bars.max > 0 ? bars.max : 1;
        const barW = Math.max(2, Math.min(10, W / Math.max(bars.values.length, 1) - 1));
        return bars.values.map((v, i) => {
          if (v <= 0) return null;
          const x = bars.values.length === 1 ? W / 2 : (i / (bars.values.length - 1)) * W;
          const h = Math.max(2, (v / safeMax) * (H - 16));
          const hasErr = (bars.errors?.[i] ?? 0) > 0;
          return (
            <rect
              key={i}
              x={x - barW / 2}
              y={H - h}
              width={barW}
              height={h}
              rx={1.5}
              fill={hasErr ? "#f87171" : "#3b82f6"}
              fillOpacity={0.28}
            />
          );
        });
      })()}

      {/* Area & line series */}
      {series.map((s) => {
        const { line, area, points } = buildPaths(s.values, s.max, W, H);
        if (points.length === 0) return null;
        return (
          <g key={s.fillId}>
            {points.length > 1 ? (
              <>
                <path d={area} fill={`url(#${uid}-${s.fillId})`} />
                <path d={line} fill="none" stroke={s.stroke} strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
              </>
            ) : (
              <circle cx={points[0].x} cy={points[0].y} r="4" fill={s.stroke} stroke="#0b0f19" strokeWidth="1.5" />
            )}
            {hoverIdx !== null && points[hoverIdx] && (
              <circle cx={points[hoverIdx].x} cy={points[hoverIdx].y} r="3.5" fill={s.stroke} stroke="#0b0f19" strokeWidth="1.5" />
            )}
          </g>
        );
      })}

      {/* Hover vertical crosshair */}
      {hoverIdx !== null && samples.length > 0 && (() => {
        const x = samples.length === 1 ? W / 2 : (hoverIdx / (samples.length - 1)) * W;
        return <line x1={x} x2={x} y1={0} y2={H} stroke="currentColor" strokeOpacity="0.25" strokeWidth="1" />;
      })()}
    </svg>
  );
}

export function TrendsCard() {
  const { data } = useQuery({
    queryKey: ["v2", "metrics", "history"],
    queryFn: v2.metricsHistory,
    refetchInterval: 15000,
  });

  const [resHover, setResHover] = useState<number | null>(null);
  const [httpHover, setHttpHover] = useState<number | null>(null);

  const samples = data?.samples ?? [];
  const summary = data?.summary;

  const cpuValues = samples.map((s) => s.cpu_percent);
  const memMBValues = samples.map((s) => s.mem_bytes / (1024 * 1024));
  const maxCPU = Math.max(10, ...cpuValues) * 1.15;
  const maxMemMB = Math.max(128, ...memMBValues) * 1.15;

  const p95Values = samples.map((s) => s.latency_p95_ms);
  const reqValues = samples.map((s) => s.http_requests);
  const errValues = samples.map((s) => s.http_errors);
  const maxP95 = Math.max(50, ...p95Values) * 1.15;
  const maxReqs = Math.max(1, ...reqValues);

  const activeRes = resHover !== null ? samples[resHover] : samples[samples.length - 1];
  const activeHttp = httpHover !== null ? samples[httpHover] : samples[samples.length - 1];

  return (
    <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
      {/* Resource Trends */}
      <Card>
        <CardHeader className="pb-2">
          <div className="flex items-start justify-between gap-2">
            <div>
              <CardTitle className="text-sm font-semibold flex items-center gap-2">
                <Activity size={15} className="text-indigo-400" />
                Container Resource Trends (30m)
              </CardTitle>
              <CardDescription className="text-xs">
                {activeRes
                  ? `${formatTimeShort(activeRes.time)} · CPU ${activeRes.cpu_percent.toFixed(1)}% · RAM ${formatBytesShort(activeRes.mem_bytes)} · ${activeRes.running_containers} running`
                  : "Sampling Docker container CPU and memory every 15s"}
              </CardDescription>
            </div>
            {summary && (
              <div className="flex items-center gap-2 text-[11px] font-mono shrink-0">
                <span className="px-2 py-0.5 rounded bg-indigo-500/10 text-indigo-400">
                  Avg {summary.avg_cpu_percent.toFixed(1)}%
                </span>
                <span className="px-2 py-0.5 rounded bg-emerald-500/10 text-emerald-400">
                  Peak {formatBytesShort(summary.peak_mem_bytes)}
                </span>
              </div>
            )}
          </div>
        </CardHeader>
        <CardContent>
          {samples.length === 0 ? (
            <div className="h-36 flex items-center justify-center text-xs text-[var(--muted-foreground)]">
              Collecting first resource sample…
            </div>
          ) : (
            <DualTrendChart
              samples={samples}
              hoverIdx={resHover}
              onHover={setResHover}
              series={[
                { values: memMBValues, max: maxMemMB, stroke: "#10b981", fillId: "grad-mem" },
                { values: cpuValues, max: maxCPU, stroke: "#6366f1", fillId: "grad-cpu" },
              ]}
            />
          )}
          <div className="flex items-center justify-between text-[11px] text-[var(--muted-foreground)] mt-2">
            <div className="flex items-center gap-3">
              <span className="inline-flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-full bg-indigo-500" /> CPU %
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-full bg-emerald-500" /> Memory
              </span>
            </div>
            <span>{samples.length} samples ({Math.round((samples.length * (data?.interval_seconds ?? 15)) / 60)}m window)</span>
          </div>
        </CardContent>
      </Card>

      {/* HTTP Traffic & P95 Latency Trends */}
      <Card>
        <CardHeader className="pb-2">
          <div className="flex items-start justify-between gap-2">
            <div>
              <CardTitle className="text-sm font-semibold flex items-center gap-2">
                <Gauge size={15} className="text-amber-400" />
                Router Traffic &amp; P95 Latency (30m)
              </CardTitle>
              <CardDescription className="text-xs">
                {activeHttp
                  ? `${formatTimeShort(activeHttp.time)} · ${activeHttp.http_requests} reqs (${activeHttp.http_errors} err) · P50 ${activeHttp.latency_p50_ms.toFixed(0)}ms · P95 ${activeHttp.latency_p95_ms.toFixed(0)}ms`
                  : "Live HTTP request volume and latency from sld-router"}
              </CardDescription>
            </div>
            {summary && (
              <div className="flex items-center gap-2 text-[11px] font-mono shrink-0">
                <span className="px-2 py-0.5 rounded bg-blue-500/10 text-blue-400">
                  {summary.total_requests} req
                </span>
                <span className="px-2 py-0.5 rounded bg-amber-500/10 text-amber-400">
                  P95 {summary.p95_ms.toFixed(0)}ms
                </span>
                {summary.total_errors > 0 && (
                  <span className="px-2 py-0.5 rounded bg-red-500/10 text-red-400">
                    {summary.error_rate.toFixed(1)}% err
                  </span>
                )}
              </div>
            )}
          </div>
        </CardHeader>
        <CardContent>
          {samples.length === 0 ? (
            <div className="h-36 flex items-center justify-center text-xs text-[var(--muted-foreground)]">
              Waiting for router metrics…
            </div>
          ) : (
            <DualTrendChart
              samples={samples}
              hoverIdx={httpHover}
              onHover={setHttpHover}
              bars={{ values: reqValues, errors: errValues, max: maxReqs }}
              series={[{ values: p95Values, max: maxP95, stroke: "#f59e0b", fillId: "grad-p95" }]}
            />
          )}
          <div className="flex items-center justify-between text-[11px] text-[var(--muted-foreground)] mt-2">
            <div className="flex items-center gap-3">
              <span className="inline-flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-full bg-amber-500" /> P95 Latency (ms)
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-sm bg-blue-500/60" /> Requests
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-sm bg-red-400/70" /> 4xx/5xx
              </span>
            </div>
            <span>15s buckets</span>
          </div>
        </CardContent>
      </Card>
    </div>
  );
}

