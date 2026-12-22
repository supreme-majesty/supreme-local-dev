/* eslint-disable @typescript-eslint/no-explicit-any */
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ReactFlow,
  Background,
  Controls,
  Handle,
  Position,
  useNodesState,
  useEdgesState,
  type NodeProps,
  type Edge,
  type Node,
  MarkerType,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  Database,
  Download,
  Edit2,
  FileCode2,
  Image as ImageIcon,
  Key,
  LayoutGrid,
  Link as LinkIcon,
  Loader2,
  Plus,
  Table as TableIcon,
} from "lucide-react";
import { api } from "@/api/daemon";
import { Button } from "@/components/ui/Button";
import { Input } from "@/components/ui/Input";
import { Label } from "@/components/ui/Label";
import { Modal } from "@/components/ui/Modal";
import { useExecuteQueryMutation, useTables } from "@/hooks/use-database";
import { useTheme } from "@/hooks/useTheme";
import { useToast } from "@/hooks/useToast";
import { quoteIdent, useSqlDriver } from "@/lib/sql";
import { AlterTableDesigner } from "./AlterTableDesigner";

type TableNodeData = {
  label: string;
  columns: any[];
  database: string;
  onEdit?: (table: string) => void;
};

type CustomNode = Node<TableNodeData, "table">;

type ReferentialAction = "NO ACTION" | "CASCADE" | "SET NULL" | "RESTRICT";

interface FKModalState {
  sourceTable: string;
  sourceColumn: string;
  targetTable: string;
  targetColumn: string;
  constraintName: string;
  onDelete: ReferentialAction;
  onUpdate: ReferentialAction;
}

// --- Custom Table Node ---
const TableNode = ({ data }: NodeProps<CustomNode>) => {
  return (
    <div className="bg-[var(--card)] border border-[var(--border)] rounded-lg shadow-xl min-w-[210px] overflow-hidden">
      <div className="bg-[var(--primary)]/10 px-3 py-2 border-b border-[var(--border)] flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <TableIcon size={14} className="text-[var(--primary)]" />
          <span className="font-bold text-sm text-[var(--foreground)]">{data.label}</span>
        </div>
        {data.onEdit && (
          <button
            onClick={() => data.onEdit!(data.label)}
            className="text-[var(--muted-foreground)] hover:text-[var(--primary)] p-1 rounded hover:bg-[var(--primary)]/20 transition-colors"
            title="Alter Table"
          >
            <Edit2 size={14} />
          </button>
        )}
      </div>
      <div className="p-0">
        {data.columns?.map((col: any) => (
          <div
            key={col.name}
            id={`${data.label}-${col.name}`}
            className="px-3 py-1.5 flex items-center justify-between group hover:bg-[var(--muted)]/30 relative border-b border-[var(--border)] last:border-0"
          >
            <Handle
              type="target"
              position={Position.Left}
              id={col.name}
              style={{ background: "var(--primary)", width: 7, height: 7, left: -4 }}
            />

            <div className="flex items-center gap-1.5 min-w-0">
              {col.key === "PRI" && <Key size={10} className="text-amber-400 shrink-0" />}
              {col.foreign_key && <LinkIcon size={10} className="text-sky-400 shrink-0" />}
              <span
                className={`text-xs truncate ${
                  col.key === "PRI"
                    ? "font-bold text-[var(--foreground)]"
                    : "text-[var(--muted-foreground)]"
                }`}
              >
                {col.name}
              </span>
            </div>

            <span className="text-[10px] opacity-50 font-mono uppercase ml-4 shrink-0">
              {String(col.type || "").split("(")[0]}
            </span>

            <Handle
              type="source"
              position={Position.Right}
              id={col.name}
              style={{ background: "var(--primary)", width: 7, height: 7, right: -4 }}
            />
          </div>
        ))}
      </div>
    </div>
  );
};

const nodeTypes = {
  table: TableNode,
};

interface SchemaCanvasProps {
  database: string;
  onCreateTable?: () => void;
}

function downloadBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function SchemaCanvas({ database, onCreateTable }: SchemaCanvasProps) {
  const { isDark } = useTheme();
  const { success, error: toastError } = useToast();
  const driver = useSqlDriver();
  const qi = useCallback((name: string) => quoteIdent(driver, name), [driver]);
  const { data: tables = [], isLoading: loadingTables, refetch } = useTables(database);
  const [nodes, setNodes, onNodesChange] = useNodesState<CustomNode>([]);
  const [edges, setEdges, onEdgesChange] = useEdgesState<Edge>([]);
  const [editingTable, setEditingTable] = useState<string | null>(null);
  const [fkModal, setFkModal] = useState<FKModalState | null>(null);
  const [exportingPng, setExportingPng] = useState(false);

  const executeQueryMutation = useExecuteQueryMutation();

  const handleEditTable = useCallback((table: string) => {
    setEditingTable(table);
  }, []);

  const handleSaveAlter = (sql: string) => {
    executeQueryMutation.mutate(
      { database, query: sql },
      {
        onSuccess: () => {
          setEditingTable(null);
          setFkModal(null);
          void refetch();
        },
      },
    );
  };

  useEffect(() => {
    if (tables.length === 0) {
      setNodes([]);
      setEdges([]);
      return;
    }

    let cancelled = false;
    const buildGraph = async () => {
      const newNodes: CustomNode[] = [];
      const newEdges: Edge[] = [];

      const spacingX = 320;
      const spacingY = 360;
      const cols = Math.max(1, Math.ceil(Math.sqrt(tables.length)));

      for (let i = 0; i < tables.length; i++) {
        const table = tables[i];
        try {
          const columns = await api.getTableSchema(database, table.name);
          if (cancelled) return;

          const x = (i % cols) * spacingX;
          const y = Math.floor(i / cols) * spacingY;

          newNodes.push({
            id: table.name,
            type: "table",
            position: { x, y },
            data: {
              label: table.name,
              columns,
              database,
              onEdit: handleEditTable,
            },
          });

          columns.forEach((col: any) => {
            if (col.foreign_key) {
              newEdges.push({
                id: `e-${table.name}-${col.name}-${col.foreign_key.table}-${col.foreign_key.column}`,
                source: table.name,
                sourceHandle: col.name,
                target: col.foreign_key.table,
                targetHandle: col.foreign_key.column,
                animated: true,
                label: `${col.name} → ${col.foreign_key.column}`,
                labelStyle: { fontSize: 10, fill: isDark ? "#94a3b8" : "#475569" },
                labelBgStyle: { fill: isDark ? "#0f172a" : "#ffffff", fillOpacity: 0.85 },
                style: { stroke: "var(--primary)", strokeWidth: 2 },
                markerEnd: {
                  type: MarkerType.ArrowClosed,
                  color: "var(--primary)",
                },
              });
            }
          });
        } catch (e) {
          console.error(`Failed to fetch schema for ${table.name}`, e);
        }
      }

      if (!cancelled) {
        setNodes(newNodes);
        setEdges(newEdges);
      }
    };

    void buildGraph();
    return () => {
      cancelled = true;
    };
  }, [tables, database, setNodes, setEdges, handleEditTable, isDark]);

  const tableColumnMap = useMemo(() => {
    const map: Record<string, any[]> = {};
    for (const n of nodes) {
      map[n.id] = n.data.columns || [];
    }
    return map;
  }, [nodes]);

  const tableNames = useMemo(() => nodes.map((n) => n.id), [nodes]);

  const openNewFKModal = (preset?: Partial<FKModalState>) => {
    const srcTable = preset?.sourceTable || tableNames[0] || "";
    const srcCols = tableColumnMap[srcTable] || [];
    const srcCol = preset?.sourceColumn || srcCols[0]?.name || "";
    const tgtTable = preset?.targetTable || tableNames.find((t) => t !== srcTable) || srcTable;
    const tgtCols = tableColumnMap[tgtTable] || [];
    const tgtCol =
      preset?.targetColumn ||
      tgtCols.find((c) => c.key === "PRI")?.name ||
      tgtCols[0]?.name ||
      "";
    const cname =
      preset?.constraintName ||
      `fk_${srcTable}_${srcCol}`.replace(/[^A-Za-z0-9_]/g, "_");
    setFkModal({
      sourceTable: srcTable,
      sourceColumn: srcCol,
      targetTable: tgtTable,
      targetColumn: tgtCol,
      constraintName: cname,
      onDelete: preset?.onDelete || "RESTRICT",
      onUpdate: preset?.onUpdate || "CASCADE",
    });
  };

  const fkSqlPreview = useMemo(() => {
    if (!fkModal || !fkModal.sourceTable || !fkModal.sourceColumn || !fkModal.targetTable || !fkModal.targetColumn) {
      return "";
    }
    const cleanName = (fkModal.constraintName.trim() || `fk_${fkModal.sourceTable}_${fkModal.sourceColumn}`).replace(
      /[^A-Za-z0-9_]/g,
      "_",
    );
    return `ALTER TABLE ${qi(fkModal.sourceTable)}\n  ADD CONSTRAINT ${qi(cleanName)}\n  FOREIGN KEY (${qi(fkModal.sourceColumn)})\n  REFERENCES ${qi(fkModal.targetTable)} (${qi(fkModal.targetColumn)})\n  ON DELETE ${fkModal.onDelete}\n  ON UPDATE ${fkModal.onUpdate};`;
  }, [fkModal, qi]);

  const autoLayout = () => {
    const spacingX = 320;
    const cols = Math.max(1, Math.ceil(Math.sqrt(nodes.length)));
    setNodes((prev) =>
      prev.map((n, i) => {
        const colIdx = i % cols;
        const rowIdx = Math.floor(i / cols);
        return {
          ...n,
          position: { x: colIdx * spacingX, y: rowIdx * 360 },
        };
      }),
    );
  };

  const handleExportSQL = () => {
    if (nodes.length === 0) return;
    const lines: string[] = [
      `-- ER Schema DDL for database: ${database}`,
      `-- Exported by Supreme Local Dev (${driver === "postgres" ? "PostgreSQL" : "MySQL/MariaDB"})`,
      `-- Generated at ${new Date().toISOString()}`,
      "",
    ];
    const fkStatements: string[] = [];

    for (const node of nodes) {
      const cols = node.data.columns || [];
      const pkCols: string[] = [];
      lines.push(`CREATE TABLE ${qi(node.id)} (`);
      const colDefs = cols.map((col: any) => {
        if (col.key === "PRI") pkCols.push(col.name);
        const nullable = col.nullable === false || col.null === "NO" ? " NOT NULL" : "";
        const defVal =
          col.default !== null && col.default !== undefined && col.default !== ""
            ? ` DEFAULT ${col.default}`
            : "";
        return `  ${qi(col.name)} ${col.type || "VARCHAR(255)"}${nullable}${defVal}`;
      });
      if (pkCols.length > 0) {
        colDefs.push(`  PRIMARY KEY (${pkCols.map((c) => qi(c)).join(", ")})`);
      }
      lines.push(colDefs.join(",\n"));
      lines.push(");");
      lines.push("");

      for (const col of cols) {
        if (col.foreign_key) {
          const fkName = `fk_${node.id}_${col.name}`.replace(/[^A-Za-z0-9_]/g, "_");
          fkStatements.push(
            `ALTER TABLE ${qi(node.id)} ADD CONSTRAINT ${qi(fkName)} FOREIGN KEY (${qi(col.name)}) REFERENCES ${qi(col.foreign_key.table)} (${qi(col.foreign_key.column)});`,
          );
        }
      }
    }

    if (fkStatements.length > 0) {
      lines.push("-- Foreign Key Constraints");
      lines.push(...fkStatements);
      lines.push("");
    }

    downloadBlob(new Blob([lines.join("\n")], { type: "text/sql;charset=utf-8" }), `${database}-schema.sql`);
    success("Schema exported", `${database}-schema.sql (${nodes.length} tables)`);
  };

  const handleExportPNG = () => {
    if (nodes.length === 0) return;
    setExportingPng(true);
    try {
      const cardW = 240;
      const headerH = 34;
      const rowH = 24;
      const pad = 48;

      const rects = nodes.map((n) => {
        const cols = n.data.columns || [];
        const h = headerH + Math.max(1, cols.length) * rowH + 8;
        return { node: n, x: n.position.x, y: n.position.y, w: cardW, h, cols };
      });

      const minX = Math.min(...rects.map((r) => r.x));
      const minY = Math.min(...rects.map((r) => r.y));
      const maxX = Math.max(...rects.map((r) => r.x + r.w));
      const maxY = Math.max(...rects.map((r) => r.y + r.h));

      const width = Math.max(640, Math.ceil(maxX - minX + pad * 2));
      const height = Math.max(420, Math.ceil(maxY - minY + pad * 2 + 28));
      const scale = 2;

      const canvas = document.createElement("canvas");
      canvas.width = width * scale;
      canvas.height = height * scale;
      const ctx = canvas.getContext("2d");
      if (!ctx) throw new Error("Canvas context unavailable");
      ctx.scale(scale, scale);

      // Theme palette
      const bg = isDark ? "#020617" : "#f8fafc";
      const gridColor = isDark ? "#1e293b" : "#e2e8f0";
      const cardBg = isDark ? "#0f172a" : "#ffffff";
      const headerBg = isDark ? "#172554" : "#eff6ff";
      const border = isDark ? "#334155" : "#cbd5e1";
      const fg = isDark ? "#f8fafc" : "#0f172a";
      const muted = isDark ? "#94a3b8" : "#64748b";
      const accent = isDark ? "#3b82f6" : "#2563eb";

      ctx.fillStyle = bg;
      ctx.fillRect(0, 0, width, height);

      // Subtle dot grid
      ctx.fillStyle = gridColor;
      for (let gx = 20; gx < width; gx += 24) {
        for (let gy = 20; gy < height; gy += 24) {
          ctx.fillRect(gx, gy, 1.5, 1.5);
        }
      }

      // Title watermark
      ctx.fillStyle = fg;
      ctx.font = "bold 14px Inter, system-ui, sans-serif";
      ctx.fillText(`ER Diagram — ${database} (${nodes.length} tables)`, pad, 26);

      const offsetX = pad - minX;
      const offsetY = pad + 24 - minY;
      const rectById = new Map(rects.map((r) => [r.node.id, r]));

      // Draw FK edges behind table cards
      ctx.strokeStyle = accent;
      ctx.lineWidth = 2;
      for (const edge of edges) {
        const src = rectById.get(edge.source);
        const tgt = rectById.get(edge.target);
        if (!src || !tgt) continue;
        const srcIdx = Math.max(0, src.cols.findIndex((c: any) => c.name === edge.sourceHandle));
        const tgtIdx = Math.max(0, tgt.cols.findIndex((c: any) => c.name === edge.targetHandle));

        const sx = src.x + offsetX + src.w;
        const sy = src.y + offsetY + headerH + srcIdx * rowH + rowH / 2;
        const tx = tgt.x + offsetX;
        const ty = tgt.y + offsetY + headerH + tgtIdx * rowH + rowH / 2;
        const cp = Math.max(40, Math.abs(tx - sx) * 0.45);

        ctx.beginPath();
        ctx.moveTo(sx, sy);
        ctx.bezierCurveTo(sx + cp, sy, tx - cp, ty, tx, ty);
        ctx.stroke();

        // Arrowhead
        ctx.fillStyle = accent;
        ctx.beginPath();
        ctx.moveTo(tx, ty);
        ctx.lineTo(tx - 8, ty - 4);
        ctx.lineTo(tx - 8, ty + 4);
        ctx.closePath();
        ctx.fill();
      }

      // Draw table cards
      for (const r of rects) {
        const x = r.x + offsetX;
        const y = r.y + offsetY;

        ctx.fillStyle = cardBg;
        ctx.strokeStyle = border;
        ctx.lineWidth = 1.25;
        ctx.beginPath();
        ctx.roundRect(x, y, r.w, r.h, 8);
        ctx.fill();
        ctx.stroke();

        // Header
        ctx.fillStyle = headerBg;
        ctx.beginPath();
        ctx.roundRect(x + 0.5, y + 0.5, r.w - 1, headerH, [7, 7, 0, 0]);
        ctx.fill();

        ctx.strokeStyle = border;
        ctx.beginPath();
        ctx.moveTo(x, y + headerH);
        ctx.lineTo(x + r.w, y + headerH);
        ctx.stroke();

        ctx.fillStyle = fg;
        ctx.font = "bold 12px Inter, system-ui, sans-serif";
        ctx.fillText(r.node.id.slice(0, 26), x + 12, y + 21);

        // Columns
        r.cols.forEach((col: any, idx: number) => {
          const ry = y + headerH + idx * rowH;
          if (idx > 0) {
            ctx.strokeStyle = gridColor;
            ctx.lineWidth = 0.75;
            ctx.beginPath();
            ctx.moveTo(x + 1, ry);
            ctx.lineTo(x + r.w - 1, ry);
            ctx.stroke();
          }
          const badge = col.key === "PRI" ? "PK " : col.foreign_key ? "FK " : "";
          ctx.fillStyle = col.key === "PRI" ? "#f59e0b" : col.foreign_key ? "#38bdf8" : muted;
          ctx.font = "bold 10px monospace";
          if (badge) {
            ctx.fillText(badge, x + 10, ry + 16);
          }
          ctx.fillStyle = col.key === "PRI" ? fg : muted;
          ctx.font = col.key === "PRI" ? "bold 11px Inter, system-ui, sans-serif" : "11px Inter, system-ui, sans-serif";
          ctx.fillText(String(col.name || "").slice(0, 20), x + (badge ? 32 : 12), ry + 16);

          const typeStr = String(col.type || "").split("(")[0].toUpperCase().slice(0, 10);
          ctx.fillStyle = muted;
          ctx.font = "10px monospace";
          const tw = ctx.measureText(typeStr).width;
          ctx.fillText(typeStr, x + r.w - tw - 10, ry + 16);
        });
      }

      canvas.toBlob((blob) => {
        if (!blob) {
          toastError("PNG export failed", "Could not render ER diagram image.");
          return;
        }
        downloadBlob(blob, `${database}-erd.png`);
        success("ER Diagram exported", `${database}-erd.png`);
      }, "image/png");
    } catch (e) {
      toastError("PNG export failed", (e as Error).message);
    } finally {
      setExportingPng(false);
    }
  };

  if (loadingTables) {
    return (
      <div className="flex flex-col items-center justify-center h-full text-[var(--muted-foreground)]">
        <Loader2 className="w-8 h-8 animate-spin mb-2" />
        <p>Architecting schema…</p>
      </div>
    );
  }

  return (
    <div className="w-full h-full bg-[var(--muted)]/5 min-h-[600px] border border-[var(--border)] rounded-lg overflow-hidden relative">
      {/* Top Toolbar */}
      <div className="absolute top-3 left-3 right-3 z-10 flex flex-wrap items-center justify-between gap-2 pointer-events-none">
        <div className="pointer-events-auto flex items-center gap-2 bg-[var(--card)]/90 backdrop-blur px-3 py-1.5 rounded-full border border-[var(--border)] shadow-sm">
          <Database size={14} className="text-[var(--primary)]" />
          <span className="text-xs font-medium text-[var(--foreground)]">{database}</span>
          <div className="w-px h-3 bg-[var(--border)] mx-0.5" />
          <span className="text-[10px] text-[var(--muted-foreground)] uppercase tracking-wider">
            {tables.length} Tables · {edges.length} FKs
          </span>
          {onCreateTable && (
            <>
              <div className="w-px h-3 bg-[var(--border)] mx-0.5" />
              <button
                type="button"
                onClick={onCreateTable}
                className="text-[11px] font-semibold text-emerald-400 hover:text-emerald-300 flex items-center gap-1"
              >
                <Plus size={11} /> New Table
              </button>
            </>
          )}
        </div>

        <div className="pointer-events-auto flex items-center gap-1.5 bg-[var(--card)]/90 backdrop-blur px-2 py-1 rounded-full border border-[var(--border)] shadow-sm text-[11px]">
          <button
            type="button"
            disabled={nodes.length === 0}
            onClick={() => openNewFKModal()}
            title="Create a Foreign Key constraint visually (or drag between column handles)"
            className="inline-flex items-center gap-1 rounded-full px-2.5 py-1 font-medium text-[var(--primary)] hover:bg-[var(--primary)]/10 disabled:opacity-40"
          >
            <LinkIcon size={12} /> Add FK
          </button>
          <button
            type="button"
            disabled={nodes.length === 0}
            onClick={autoLayout}
            title="Auto-arrange tables in a clean grid"
            className="inline-flex items-center gap-1 rounded-full px-2 py-1 text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] disabled:opacity-40"
          >
            <LayoutGrid size={12} /> Layout
          </button>
          <div className="w-px h-3.5 bg-[var(--border)]" />
          <button
            type="button"
            disabled={nodes.length === 0}
            onClick={handleExportSQL}
            title="Export full schema + foreign keys as .sql"
            className="inline-flex items-center gap-1 rounded-full px-2 py-1 text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] disabled:opacity-40"
          >
            <FileCode2 size={12} /> SQL
          </button>
          <button
            type="button"
            disabled={nodes.length === 0 || exportingPng}
            onClick={handleExportPNG}
            title="Export ER diagram as high-DPI PNG image"
            className="inline-flex items-center gap-1 rounded-full px-2 py-1 text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] disabled:opacity-40"
          >
            <ImageIcon size={12} /> PNG
          </button>
        </div>
      </div>

      <ReactFlow
        nodes={nodes}
        edges={edges}
        onNodesChange={onNodesChange}
        onEdgesChange={onEdgesChange}
        onConnect={(params) => {
          const { source, sourceHandle, target, targetHandle } = params;
          if (source && sourceHandle && target && targetHandle) {
            openNewFKModal({
              sourceTable: source,
              sourceColumn: sourceHandle,
              targetTable: target,
              targetColumn: targetHandle,
            });
          }
        }}
        nodeTypes={nodeTypes}
        fitView
        colorMode={isDark ? "dark" : "light"}
      >
        <Background gap={20} size={1} color="var(--border)" />
        <Controls />
      </ReactFlow>

      {/* Visual Foreign-Key Creator Modal */}
      <Modal
        isOpen={fkModal !== null}
        onClose={() => !executeQueryMutation.isPending && setFkModal(null)}
        title="Create Foreign Key Constraint"
        size="lg"
      >
        {fkModal && (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label>Child Table (Source)</Label>
                <select
                  value={fkModal.sourceTable}
                  onChange={(e) => {
                    const tbl = e.target.value;
                    const firstCol = tableColumnMap[tbl]?.[0]?.name || "";
                    setFkModal({
                      ...fkModal,
                      sourceTable: tbl,
                      sourceColumn: firstCol,
                      constraintName: `fk_${tbl}_${firstCol}`.replace(/[^A-Za-z0-9_]/g, "_"),
                    });
                  }}
                  className="w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-2 text-sm text-[var(--foreground)]"
                >
                  {tableNames.map((t) => (
                    <option key={t} value={t}>
                      {t}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1">
                <Label>Child Column</Label>
                <select
                  value={fkModal.sourceColumn}
                  onChange={(e) =>
                    setFkModal({
                      ...fkModal,
                      sourceColumn: e.target.value,
                      constraintName: `fk_${fkModal.sourceTable}_${e.target.value}`.replace(/[^A-Za-z0-9_]/g, "_"),
                    })
                  }
                  className="w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-2 text-sm text-[var(--foreground)]"
                >
                  {(tableColumnMap[fkModal.sourceTable] || []).map((c: any) => (
                    <option key={c.name} value={c.name}>
                      {c.name} ({c.type})
                    </option>
                  ))}
                </select>
              </div>

              <div className="space-y-1">
                <Label>Referenced Table (Parent)</Label>
                <select
                  value={fkModal.targetTable}
                  onChange={(e) => {
                    const tbl = e.target.value;
                    const cols = tableColumnMap[tbl] || [];
                    const pk = cols.find((c: any) => c.key === "PRI")?.name || cols[0]?.name || "";
                    setFkModal({ ...fkModal, targetTable: tbl, targetColumn: pk });
                  }}
                  className="w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-2 text-sm text-[var(--foreground)]"
                >
                  {tableNames.map((t) => (
                    <option key={t} value={t}>
                      {t}
                    </option>
                  ))}
                </select>
              </div>
              <div className="space-y-1">
                <Label>Referenced Column</Label>
                <select
                  value={fkModal.targetColumn}
                  onChange={(e) => setFkModal({ ...fkModal, targetColumn: e.target.value })}
                  className="w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-2 text-sm text-[var(--foreground)]"
                >
                  {(tableColumnMap[fkModal.targetTable] || []).map((c: any) => (
                    <option key={c.name} value={c.name}>
                      {c.name} ({c.type})
                    </option>
                  ))}
                </select>
              </div>

              <div className="sm:col-span-2 space-y-1">
                <Label>Constraint Name</Label>
                <Input
                  value={fkModal.constraintName}
                  onChange={(e) => setFkModal({ ...fkModal, constraintName: e.target.value })}
                />
              </div>

              <div className="space-y-1">
                <Label>ON DELETE</Label>
                <select
                  value={fkModal.onDelete}
                  onChange={(e) =>
                    setFkModal({ ...fkModal, onDelete: e.target.value as ReferentialAction })
                  }
                  className="w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-2 text-sm text-[var(--foreground)]"
                >
                  <option value="RESTRICT">RESTRICT</option>
                  <option value="CASCADE">CASCADE</option>
                  <option value="SET NULL">SET NULL</option>
                  <option value="NO ACTION">NO ACTION</option>
                </select>
              </div>
              <div className="space-y-1">
                <Label>ON UPDATE</Label>
                <select
                  value={fkModal.onUpdate}
                  onChange={(e) =>
                    setFkModal({ ...fkModal, onUpdate: e.target.value as ReferentialAction })
                  }
                  className="w-full rounded-md border border-[var(--border)] bg-[var(--background)] px-2.5 py-2 text-sm text-[var(--foreground)]"
                >
                  <option value="CASCADE">CASCADE</option>
                  <option value="RESTRICT">RESTRICT</option>
                  <option value="SET NULL">SET NULL</option>
                  <option value="NO ACTION">NO ACTION</option>
                </select>
              </div>
            </div>

            <div className="space-y-1">
              <Label>Generated SQL Preview</Label>
              <pre className="rounded-md border border-[var(--border)] bg-[var(--background)] p-2.5 font-mono text-xs text-[var(--foreground)] whitespace-pre-wrap">
                {fkSqlPreview}
              </pre>
            </div>

            <div className="flex justify-end gap-2">
              <Button
                variant="ghost"
                disabled={executeQueryMutation.isPending}
                onClick={() => setFkModal(null)}
              >
                Cancel
              </Button>
              <Button
                variant="primary"
                disabled={!fkSqlPreview}
                loading={executeQueryMutation.isPending}
                onClick={() => handleSaveAlter(fkSqlPreview)}
              >
                <Download size={13} className="hidden" />
                <LinkIcon size={13} />
                Create Foreign Key
              </Button>
            </div>
          </div>
        )}
      </Modal>

      {/* Alter Table Modal */}
      {editingTable && (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-black/50 backdrop-blur-sm">
          <div className="w-full max-w-6xl max-h-[90vh] overflow-y-auto rounded-lg shadow-2xl">
            <AlterTableDesigner
              database={database}
              table={editingTable}
              onCancel={() => setEditingTable(null)}
              onSave={handleSaveAlter}
            />
          </div>
        </div>
      )}
    </div>
  );
}
