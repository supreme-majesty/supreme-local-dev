/* eslint-disable @typescript-eslint/no-explicit-any */
import { useState, useEffect, useMemo, useCallback, useRef, lazy, Suspense } from "react";
import {
  Database as DatabaseIcon,
  Table as TableIcon,
  Server,
  RefreshCw,
  Plus,
  Trash2,
  Camera,
  RotateCcw,
  ArrowRight,
  ArrowLeft,
  ArrowUp,
  ArrowDown,
  ChevronLeft,
  ChevronRight,
  Code2,
  Settings,
  Columns,
  Search,
  Zap,
  Eye,
  History as HistoryIcon,
  Download as DownloadIcon,
  FileDown,
  FileUp,
  Clock,
  Copy,
  X,
  Boxes,
} from "lucide-react";

import { formatBytes, formatDate } from "@/lib/utils";
import { Button } from "@/components/ui/Button";
import { Checkbox } from "@/components/ui/Checkbox";
import {
  Card,
  CardHeader,
  CardTitle,
  CardContent,
  CardDescription,
} from "@/components/ui/Card";
import { Label } from "@/components/ui/Label";
import { convertToCSV, convertToSQL } from "@/lib/utils";
import { SqlDriverContext, quoteIdent, quoteIdents, quoteLiteral } from "@/lib/sql";
import { useAppStore } from "@/stores/useAppStore";
import { Input } from "@/components/ui/Input";
import { Badge } from "@/components/ui/Badge";
import { DatabaseTree } from "@/components/database/DatabaseTree";
import { DataForm } from "@/components/database/DataForm";
import { DatabaseStructure } from "@/components/database/DatabaseStructure";
import { CloneDatabaseModal } from "@/components/database/CloneDatabaseModal";
import { CreateDatabaseModal } from "@/components/database/CreateDatabaseModal";
import { Modal } from "@/components/ui/Modal";

const SQLConsole = lazy(() =>
  import("@/components/database/SQLConsole").then((m) => ({ default: m.SQLConsole })),
);
const AlterTableDesigner = lazy(() =>
  import("@/components/database/AlterTableDesigner").then((m) => ({ default: m.AlterTableDesigner })),
);
const TableCreator = lazy(() =>
  import("@/components/database/TableCreator").then((m) => ({ default: m.TableCreator })),
);
const SmartImporter = lazy(() =>
  import("@/components/database/SmartImporter").then((m) => ({ default: m.SmartImporter })),
);
const SQLImporter = lazy(() =>
  import("@/components/database/SQLImporter").then((m) => ({ default: m.SQLImporter })),
);
const SchemaCanvas = lazy(() =>
  import("@/components/database/SchemaCanvas").then((m) => ({ default: m.SchemaCanvas })),
);
const DatabaseOperations = lazy(() =>
  import("@/components/database/DatabaseOperations").then((m) => ({ default: m.DatabaseOperations })),
);

const LazyFallback = (
  <div className="p-8 text-center text-sm text-[var(--muted-foreground)]">Loading…</div>
);
import {
  useTableData,
  useTableColumns,
  useSnapshots,
  useDatabases,
  useDatabaseCatalog,
  useCreateSnapshotMutation,
  useRestoreSnapshotMutation,
  useDeleteSnapshotMutation,
  useExecuteQueryMutation,
  useDeleteDatabaseMutation,
  useRenameDatabaseMutation,
  useDatabaseStatus,
  useSetDatabaseDriverMutation,
  useDatabaseSources,
  useSetDatabaseTargetMutation,
} from "@/hooks/use-database";
import { api, type TableData, type QueryResult } from "@/api/daemon";

export default function Database() {
  const [selectedDB, setSelectedDB] = useState<string | null>(null);
  const [selectedTable, setSelectedTable] = useState<string | null>(null);
  const [activeTab, setActiveTab] = useState("browse");
  const [dbDriver, setDbDriver] = useState<"mysql" | "postgres">(() => {
    const saved = localStorage.getItem("db_driver");
    return (saved === "postgres" ? "postgres" : "mysql") as
      | "mysql"
      | "postgres";
  });
  const [page, setPage] = useState(1);
  const [editingRow, setEditingRow] = useState<Record<string, unknown> | null>(
    null,
  );
  const [alteringTable, setAlteringTable] = useState<string | null>(null);
  const [insertFormKey, setInsertFormKey] = useState(0);
  const [searchCriteria, setSearchCriteria] = useState<
    Record<string, { value: string; operator: string }>
  >({});
  const [searchResults, setSearchResults] = useState<TableData | QueryResult | null>(null);
  const [isSearching, setIsSearching] = useState(false);
  const [triggers, setTriggers] = useState<Record<string, unknown>[]>([]);
  const [loadingTriggers, setLoadingTriggers] = useState(false);
  const [triggersError, setTriggersError] = useState<string | null>(null);
  const triggersReqRef = useRef(0);
  const [showCreateTriggerModal, setShowCreateTriggerModal] = useState(false);
  const [newTriggerName, setNewTriggerName] = useState("");
  const [newTriggerTiming, setNewTriggerTiming] = useState<"BEFORE" | "AFTER">("BEFORE");
  const [newTriggerEvent, setNewTriggerEvent] = useState<"INSERT" | "UPDATE" | "DELETE">("INSERT");
  const [newTriggerBody, setNewTriggerBody] = useState("");
  const [creatingTrigger, setCreatingTrigger] = useState(false);
  const [selectedRows, setSelectedRows] = useState<Set<string>>(new Set());
  const [navHistory, setNavHistory] = useState<string[]>([]);

  // Table controls state - load from localStorage
  const [perPage, setPerPage] = useState(() => {
    const saved = localStorage.getItem("db_perPage");
    return saved ? parseInt(saved, 10) : 25;
  });
  const [showAll, setShowAll] = useState(false);
  const [filterText, setFilterText] = useState("");
  const [sortCol, setSortCol] = useState("");
  const [sortOrder, setSortOrder] = useState<"ASC" | "DESC">("ASC");
  const [profiling, setProfiling] = useState(false);
  const [showExplainModal, setShowExplainModal] = useState(false);
  const [showPhpModal, setShowPhpModal] = useState(false);
  const [explainData, setExplainData] = useState<QueryResult | null>(null);
  const [showStoppedServers, setShowStoppedServers] = useState(false);
  const [serverFilter, setServerFilter] = useState<"all" | "active">("all");
  const [importMode, setImportMode] = useState<"sql" | "data">("sql");
  const autoFallbackAttemptedRef = useRef(false);

  // New Database Modal
  const [isCreateModalOpen, setIsCreateModalOpen] = useState(false);

  // Clone Modal
  const [isCloneModalOpen, setIsCloneModalOpen] = useState(false);
  const [dbToClone, setDbToClone] = useState<string | null>(null);

  // Result modal state
  const [resultModal, setResultModal] = useState<{
    isOpen: boolean;
    title: string;
    content: string;
  }>({ isOpen: false, title: "", content: "" });

  // Inline cell editing state
  const [editingCell, setEditingCell] = useState<{
    rowIndex: number;
    colName: string;
    value: string;
    originalRow: Record<string, unknown>;
  } | null>(null);
  const [fkOptions, setFkOptions] = useState<
    { value: string; label: string }[] | null
  >(null);

  // Persist perPage to localStorage
  useEffect(() => {
    localStorage.setItem("db_perPage", String(perPage));
  }, [perPage]);


  // Sync activeTab with selection context
  useEffect(() => {
    const serverTabs = new Set(["databases", "sql"]);
    const dbTabs = new Set([
      "structure",
      "sql",
      "snapshots",
      "export",
      "import",
      "architect",
      "operations",
      "create-table",
    ]);
    const tableTabs = new Set([
      "browse",
      "structure",
      "sql",
      "search",
      "insert",
      "export",
      "import",
      "operations",
      "triggers",
      "edit",
    ]);
    if (!selectedDB) {
      if (!serverTabs.has(activeTab)) {
        setActiveTab("databases");
      }
    } else if (!selectedTable) {
      if (!dbTabs.has(activeTab)) {
        setActiveTab("structure");
      }
    } else if (!tableTabs.has(activeTab)) {
      setActiveTab("browse");
    }
  }, [selectedDB, selectedTable, activeTab]);

  // Queries - use table control options
  const {
    data: tableData,
    isLoading: loadingData,
    refetch: refetchTableData,
  } = useTableData(selectedDB, selectedTable, page, {
    perPage: showAll ? 10000 : perPage,
    sortCol,
    sortOrder,
    profile: profiling,
  });

  const {
    data: databases,
    isLoading: loadingDatabases,
    isError: isDatabasesError,
    error: databasesError,
    refetch: refetchDatabases,
  } = useDatabases();
  const {
    data: catalogDatabases = [],
    isLoading: loadingCatalog,
    refetch: refetchCatalog,
  } = useDatabaseCatalog();
  const { data: dbStatus, refetch: refetchStatus } = useDatabaseStatus();
  const setDriverMutation = useSetDatabaseDriverMutation();
  const {
    data: rawSources,
    refetch: refetchSources,
    isFetching: fetchingSources,
  } = useDatabaseSources();
  const sources = useMemo(() => rawSources || [], [rawSources]);
  const activeSource = useMemo(
    () =>
      (dbStatus?.active_target
        ? sources.find((s) => s.id === dbStatus.active_target)
        : undefined) ||
      sources.find((s) => s.is_active) ||
      sources[0],
    [sources, dbStatus?.active_target],
  );
  const activeSourceId = dbStatus?.active_target || activeSource?.id || "default";
  // SQL dialect of the server that runs this page's statements. Selecting a
  // database in the tree switches the backend's active target, and the
  // sources list's is_active flag can lag behind that, so look the source up
  // by the active target's id, then fall back to the backend's own driver.
  const activeDriver: "mysql" | "postgres" =
    (sources.find((s) => s.id === activeSourceId)?.driver ??
      catalogDatabases.find((c) => c.source_id === activeSourceId)?.driver ??
      dbStatus?.driver ??
      dbDriver) === "postgres"
      ? "postgres"
      : "mysql";
  const addToast = useAppStore((s) => s.addToast);
  const qi = useCallback(
    (name: string | null | undefined) => quoteIdent(activeDriver, name ?? ""),
    [activeDriver],
  );
  const runningSources = useMemo(
    () => sources.filter((s) => s.type === "default" || s.status === "running"),
    [sources],
  );
  const stoppedDockerCount = sources.length - runningSources.length;
  const visibleSources = showStoppedServers ? sources : runningSources;
  const setTargetMutation = useSetDatabaseTargetMutation();
  const displayedDatabases = useMemo(() => {
    if (serverFilter === "all" && catalogDatabases.length > 0) {
      return catalogDatabases;
    }
    return (databases || []).map((db) => ({
      name: db.name,
      tables: db.tables,
      source_id: activeSourceId,
      source_name: activeSource?.name || dbStatus?.host || "Default Server",
      source_type: (activeSource?.type || "default") as "default" | "docker",
      driver: (activeSource?.driver || dbDriver) as "mysql" | "postgres",
      host: dbStatus?.host || activeSource?.host || "",
      port: dbStatus?.port || activeSource?.port || "",
      status: "running",
      is_active: true,
    }));
  }, [
    serverFilter,
    catalogDatabases,
    databases,
    activeSourceId,
    activeSource,
    dbStatus?.host,
    dbStatus?.port,
    dbDriver,
  ]);
  const isShowingAllServers =
    serverFilter === "all" && catalogDatabases.length > 0;
  const isLoadingDatabaseCards = isShowingAllServers
    ? loadingCatalog
    : loadingDatabases || setTargetMutation.isPending;
  const { data: tableSchema } = useTableColumns(selectedDB, selectedTable);
  const { data: snapshots } = useSnapshots();

  const { mutate: mutateTarget, mutateAsync: mutateTargetAsync } = setTargetMutation;

  const ensureSourceActive = useCallback(
    async (sourceId?: string): Promise<boolean> => {
      if (!sourceId || sourceId === activeSourceId) {
        return true;
      }
      const matchedSource = sources.find((s) => s.id === sourceId);
      if (matchedSource) {
        try {
          await mutateTargetAsync({
            id: matchedSource.id,
            driver: matchedSource.driver,
            host: matchedSource.host,
            port: matchedSource.port,
            user: matchedSource.user,
            password: matchedSource.password,
          });
          return true;
        } catch {
          return false;
        }
      }
      const matchedCatalog = catalogDatabases.find((c) => c.source_id === sourceId);
      if (matchedCatalog) {
        try {
          await mutateTargetAsync({
            id: matchedCatalog.source_id,
            driver: matchedCatalog.driver,
            host: matchedCatalog.host,
            port: matchedCatalog.port,
          });
          return true;
        } catch {
          return false;
        }
      }
      return true;
    },
    [activeSourceId, sources, catalogDatabases, mutateTargetAsync],
  );

  const handleSelectTarget = useCallback(
    (source: (typeof sources)[number]) => {
      mutateTarget(
        {
          id: source.id,
          driver: source.driver,
          host: source.host,
          port: source.port,
          user: source.user,
          password: source.password,
        },
        {
          onSuccess: () => {
            setSelectedDB(null);
            setSelectedTable(null);
          },
        },
      );
    },
    [mutateTarget],
  );

  // If the default DB is unreachable on initial open, auto-connect to the first running Docker DB
  useEffect(() => {
    if (
      autoFallbackAttemptedRef.current ||
      setTargetMutation.isPending ||
      !dbStatus ||
      dbStatus.connected ||
      (dbStatus.active_target && dbStatus.active_target !== "default")
    ) {
      return;
    }
    const runningDocker = sources.filter(
      (s) => s.type === "docker" && s.status === "running",
    );
    const firstRunningDocker =
      runningDocker.find(
        (s) => !/(^|[_-])test([_-]|\d|$)/i.test(`${s.container_name || ""} ${s.database || ""}`),
      ) || runningDocker[0];
    if (firstRunningDocker) {
      autoFallbackAttemptedRef.current = true;
      handleSelectTarget(firstRunningDocker);
    }
  }, [dbStatus, sources, setTargetMutation.isPending, handleSelectTarget]);

  useEffect(() => {
    const driver = dbStatus?.driver;
    if (driver === "mysql" || driver === "postgres") {
      setDbDriver(driver);
      localStorage.setItem("db_driver", driver);
    }
  }, [dbStatus?.driver]);

  // Helpers
  const pkCol = tableSchema?.find((c) => c.key === "PRI")?.name;

  const escapeValue = (val: unknown) => {
    if (val === null) return "NULL";
    if (typeof val === "number") return val;
    return `'${String(val).replace(/'/g, "''")}'`;
  };

  // Helper to safely get value from row (handles case mismatch)
  const getValue = (row: Record<string, unknown>, colName: string) => {
    if (!colName) return undefined;
    if (row[colName] !== undefined) return row[colName];
    // Try lowercase key match
    const lowerCol = colName.toLowerCase();
    const key = Object.keys(row).find((k) => k.toLowerCase() === lowerCol);
    if (key && row[key] !== undefined) return row[key];
    return undefined;
  };

  // Mutations
  const createSnapshotMutation = useCreateSnapshotMutation();
  const restoreSnapshotMutation = useRestoreSnapshotMutation();
  const deleteSnapshotMutation = useDeleteSnapshotMutation();
  const executeQueryMutation = useExecuteQueryMutation();
  const deleteDatabaseMutation = useDeleteDatabaseMutation();
  const renameDatabaseMutation = useRenameDatabaseMutation();

  const handleTruncateTable = () => {
    if (!selectedDB || !selectedTable) return;
    if (
      !confirm(
        `Are you sure you want to TRUNCATE table "${selectedTable}"? This will delete ALL data!`,
      )
    )
      return;

    executeQueryMutation.mutate({
      database: selectedDB,
      query: `TRUNCATE TABLE ${quoteIdent(activeDriver, selectedTable)}`,
    });
  };

  const handleDropTable = () => {
    if (!selectedDB || !selectedTable) return;
    if (
      !confirm(
        `Are you sure you want to DROP table "${selectedTable}"? This action is IRREVERSIBLE!`,
      )
    )
      return;

    executeQueryMutation.mutate(
      {
        database: selectedDB,
        query: `DROP TABLE ${quoteIdent(activeDriver, selectedTable)}`,
      },
      {
        onSuccess: () => {
          setSelectedTable(null);
        },
      },
    );
  };

  const handleBulkDropTables = (tables: string[]) => {
    if (!selectedDB || tables.length === 0) return;
    if (
      !confirm(
        `Are you sure you want to DROP ${tables.length} tables? This is IRREVERSIBLE!`,
      )
    )
      return;

    const query = `DROP TABLE ${quoteIdents(activeDriver, tables)}`;

    executeQueryMutation.mutate({ database: selectedDB, query });
  };

  const handleBulkEmptyTables = async (tables: string[]) => {
    if (!selectedDB || tables.length === 0) return;
    if (
      !confirm(
        `Are you sure you want to TRUNCATE ${tables.length} tables? This will delete ALL data in them!`,
      )
    )
      return;

    for (const t of tables) {
      try {
        await executeQueryMutation.mutateAsync({
          database: selectedDB,
          query: `TRUNCATE TABLE ${quoteIdent(activeDriver, t)}`,
        });
      } catch (e) {
        console.error(`Failed to truncate ${t}`, e);
      }
    }
  };


  const handleNavigateToRecord = (table: string, match: Record<string, unknown>) => {
    setSelectedTable(table);
    setPage(1);

    // Try to find a primary key or unique ID to filter by
    const criteria: Record<string, { value: string; operator: string }> = {};
    const pk = Object.keys(match).find(
      (k) =>
        k.toLowerCase() === "id" ||
        k.toLowerCase().endsWith("_id") ||
        k.toLowerCase() === "uuid",
    );

    if (pk) {
      criteria[pk] = { value: String(match[pk]), operator: "=" };
    } else {
      // Fallback: search by first 2 columns that exist in the match
      Object.entries(match)
        .slice(0, 2)
        .forEach(([k, v]) => {
          criteria[k] = { value: String(v), operator: "=" };
        });
    }

    setSearchCriteria(criteria);
    // Switch to search tab to show the filtered result
    setActiveTab("search");

    // Small delay to ensure state updates before search triggered if needed
    // (Actually the Search tab in this app usually requires clicking 'Search' button,
    // but setting criteria and switching tab is the best we can do without refactoring handleSearch)
  };

  const handleBulkTableAction = async (tables: string[], action: string) => {
    if (!selectedDB || tables.length === 0) return;

    const pg = activeDriver === "postgres";
    const q = (name: string) => quoteIdent(activeDriver, name);
    const tableList = quoteIdents(activeDriver, tables);
    let query = "";

    // These are MySQL statements with no PostgreSQL counterpart here.
    const mysqlOnly = ["check", "checksum", "repair", "engine", "move", "show_create", "export"];
    if (pg && mysqlOnly.includes(action)) {
      addToast({
        type: "info",
        title: "Not available on PostgreSQL",
        description:
          action === "show_create" || action === "export"
            ? "Export tables with Snapshots (pg_dump) instead."
            : `${action.toUpperCase()} is a MySQL operation.`,
      });
      return;
    }

    switch (action) {
      case "analyze":
        query = pg ? `ANALYZE ${tableList}` : `ANALYZE TABLE ${tableList}`;
        break;
      case "check":
        query = `CHECK TABLE ${tableList}`;
        break;
      case "checksum":
        query = `CHECKSUM TABLE ${tableList}`;
        break;
      case "optimize":
        query = pg ? `VACUUM (ANALYZE) ${tableList}` : `OPTIMIZE TABLE ${tableList}`;
        break;
      case "repair":
        query = `REPAIR TABLE ${tableList}`;
        break;
      case "show_create": {
        // Show CREATE statements for all tables in a modal
        const results: string[] = [];
        for (const t of tables) {
          try {
            const result = await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: `SHOW CREATE TABLE ${q(t)}`,
            });
            const createStmt = (result.rows?.[0] as any)?.["Create Table"] || "N/A";
            results.push(`-- Table: ${t}\n${createStmt};\n`);
          } catch {
            results.push(
              `-- Table: ${t}\n-- Error: Failed to get CREATE statement\n`,
            );
          }
        }
        setResultModal({
          isOpen: true,
          title: `CREATE TABLE Statements (${tables.length} tables)`,
          content: results.join("\n"),
        });
        return;
      }
      case "export": {
        // Export selected tables as SQL
        const results: string[] = [];
        for (const t of tables) {
          try {
            const createResult = await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: `SHOW CREATE TABLE ${q(t)}`,
            });
            results.push(`-- Table: ${t}`);
            results.push(`DROP TABLE IF EXISTS ${quoteIdent(activeDriver, t)};`);
            results.push((createResult.rows?.[0] as any)?.["Create Table"] + ";");
            results.push("");
          } catch {
            results.push(`-- Error exporting ${t}`);
          }
        }
        setResultModal({
          isOpen: true,
          title: `Export (${tables.length} tables)`,
          content: results.join("\n"),
        });
        return;
      }
      case "add_prefix": {
        const prefix = prompt("Enter prefix to add to table names:");
        if (!prefix) return;
        for (const t of tables) {
          try {
            await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: pg
                ? `ALTER TABLE ${q(t)} RENAME TO ${q(prefix + t)}`
                : `RENAME TABLE ${q(t)} TO ${q(prefix + t)}`,
            });
          } catch (e) {
            console.error(`Failed to rename ${t}`, e);
          }
        }
        return;
      }
      case "replace_prefix": {
        const oldPrefix = prompt("Enter current prefix to replace:");
        if (!oldPrefix) return;
        const newPrefix = prompt("Enter new prefix:");
        if (newPrefix === null) return;
        for (const t of tables) {
          if (t.startsWith(oldPrefix)) {
            const newName = newPrefix + t.slice(oldPrefix.length);
            try {
              await executeQueryMutation.mutateAsync({
                database: selectedDB,
                query: pg
                  ? `ALTER TABLE ${q(t)} RENAME TO ${q(newName)}`
                  : `RENAME TABLE ${q(t)} TO ${q(newName)}`,
              });
            } catch (e) {
              console.error(`Failed to rename ${t}`, e);
            }
          }
        }
        return;
      }
      case "copy_with_prefix": {
        const prefix = prompt("Enter prefix for copied tables:");
        if (!prefix) return;
        for (const t of tables) {
          try {
            await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: pg
                ? `CREATE TABLE ${q(prefix + t)} (LIKE ${q(t)} INCLUDING ALL)`
                : `CREATE TABLE ${q(prefix + t)} LIKE ${q(t)}`,
            });
            await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: `INSERT INTO ${q(prefix + t)} SELECT * FROM ${q(t)}`,
            });
          } catch (e) {
            console.error(`Failed to copy ${t}`, e);
          }
        }
        return;
      }
      case "move": {
        const targetDB = prompt("Enter target database name to move table(s) to:");
        if (!targetDB) return;
        for (const t of tables) {
          try {
            await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: `RENAME TABLE ${q(selectedDB)}.${q(t)} TO ${q(targetDB)}.${q(t)}`,
            });
          } catch (e) {
            console.error(`Failed to move ${t}`, e);
            alert(`Failed to move ${t}: ${e instanceof Error ? e.message : String(e)}`);
          }
        }
        return;
      }
      case "engine": {
        const engine = prompt("Enter new storage engine (e.g., InnoDB, MyISAM, Memory):", "InnoDB");
        if (!engine) return;
        for (const t of tables) {
          try {
            await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: `ALTER TABLE ${q(t)} ENGINE = ${engine}`,
            });
          } catch (e) {
            console.error(`Failed to change engine for ${t}`, e);
            alert(`Failed to change engine for ${t}: ${e instanceof Error ? e.message : String(e)}`);
          }
        }
        return;
      }
      case "copy": {
        // Copy table structure only
        for (const t of tables) {
          const newName = prompt(`Enter new name for copy of "${t}":`);
          if (!newName) continue;
          try {
            await executeQueryMutation.mutateAsync({
              database: selectedDB,
              query: pg
                ? `CREATE TABLE ${q(newName)} (LIKE ${q(t)} INCLUDING ALL)`
                : `CREATE TABLE ${q(newName)} LIKE ${q(t)}`,
            });
          } catch (e) {
            console.error(`Failed to copy ${t}`, e);
          }
        }
        return;
      }
      default:
        alert(`Action "${action}" is not yet implemented.`);
        return;
    }

    try {
      const result = await executeQueryMutation.mutateAsync({
        database: selectedDB,
        query,
      });
      // Format result for modal
      const rows = result.rows || [];
      const content =
        rows.length > 0
          ? rows
              .map((r: any) =>
                Object.entries(r)
                  .map(([k, v]) => `${k}: ${v}`)
                  .join("\n"),
              )
              .join("\n\n")
          : `Rows affected: ${result.rowCount || 0}`;
      setResultModal({
        isOpen: true,
        title: `${action.toUpperCase()} Result`,
        content,
      });
    } catch (e) {
      console.error(`Failed to ${action}`, e);
    }
  };
  const handleDeleteDatabase = async (db: string, sourceId?: string) => {
    if (
      !confirm(
        `Are you sure you want to DELETE database "${db}"? This action is IRREVERSIBLE!`,
      )
    )
      return;

    if (!(await ensureSourceActive(sourceId))) return;

    deleteDatabaseMutation.mutate(db, {
      onSuccess: () => {
        if (selectedDB === db) {
          setSelectedDB(null);
          setSelectedTable(null);
        }
      },
    });
  };

  const handleRenameDatabase = async (oldName: string, sourceId?: string) => {
    const newName = prompt("Enter new database name:", oldName);
    if (!newName || newName === oldName) return;

    if (!(await ensureSourceActive(sourceId))) return;

    renameDatabaseMutation.mutate(
      { oldName, newName },
      {
        onSuccess: () => {
          if (selectedDB === oldName) {
            setSelectedDB(newName);
          }
        },
      },
    );
  };


  const handleSaveRow = (
    data: Record<string, unknown>,
    mode: "save" | "save_and_add" = "save",
  ) => {
    if (!selectedDB || !selectedTable) return;

    let query = "";
    if (activeTab === "edit" && editingRow && pkCol) {
      // UPDATE
      const updates = Object.entries(data)
        .filter(([k, v]) => v !== editingRow[k]) // Only changed fields
        .map(([k, v]) => `${qi(k)} = ${escapeValue(v)}`)
        .join(", ");

      if (!updates) {
        setActiveTab("browse");
        return;
      }

      query = `UPDATE ${qi(selectedTable)} SET ${updates} WHERE ${qi(pkCol)} = ${escapeValue(
        editingRow[pkCol],
      )}${activeDriver === "postgres" ? "" : " LIMIT 1"}`;
    } else {
      // INSERT
      const cols = Object.keys(data)
        .map((k) => `${qi(k)}`)
        .join(", ");
      const vals = Object.values(data)
        .map((v) => escapeValue(v))
        .join(", ");
      query = `INSERT INTO ${qi(selectedTable)} (${cols}) VALUES (${vals})`;
    }

    executeQueryMutation.mutate(
      { database: selectedDB, query },
      {
        onSuccess: () => {
          if (mode === "save_and_add") {
            setInsertFormKey((k) => k + 1);
          } else {
            setActiveTab("browse");
            setEditingRow(null);
          }
        },
      },
    );
  };

  const handleSearch = () => {
    if (!selectedDB || !selectedTable || !tableSchema) return;

    const clauses: string[] = [];
    Object.entries(searchCriteria).forEach(([col, criteria]) => {
      if (
        criteria.value === "" &&
        !["IS NULL", "IS NOT NULL"].includes(criteria.operator)
      )
        return;

      let clause = `${qi(col)} `;
      const val = escapeValue(criteria.value);

      switch (criteria.operator) {
        case "=":
        case "!=":
        case ">":
        case "<":
        case ">=":
        case "<=":
          clause += `${criteria.operator} ${val}`;
          break;
        case "LIKE":
          clause += `LIKE ${val}`;
          break;
        case "LIKE %...%":
          clause += `LIKE '%${String(criteria.value).replace(/'/g, "''")}%'`;
          break;
        case "IS NULL":
          clause += `IS NULL`;
          break;
        case "IS NOT NULL":
          clause += `IS NOT NULL`;
          break;
      }
      clauses.push(clause);
    });

    if (clauses.length === 0) {
      setSearchResults(null);
      setActiveTab("browse");
      return;
    }

    const query = `SELECT * FROM ${qi(selectedTable)} WHERE ${clauses.join(
      " AND ",
    )} LIMIT 1000`;

    setIsSearching(true);
    executeQueryMutation.mutate(
      { database: selectedDB, query },
      {
        onSuccess: (data) => {
          // Enrich query results with schema info for Browse tab
          const enriched = {
            ...data,
            columns: tableSchema.map((col) => ({
              name: col.name,
              type: col.type,
              foreign_key: col.foreign_key,
            })),
            total: data.rowCount,
            total_pages: 1, // Simple result set for now
          };
          setSearchResults(enriched as any);
          setActiveTab("browse");
          setIsSearching(false);
        },
        onError: () => {
          setIsSearching(false);
        },
      },
    );
  };

  const clearSearch = () => {
    setSearchCriteria({});
    setSearchResults(null);
  };


  // Reset page when table changes
  useEffect(() => {
    setPage(1);
    setSelectedRows(new Set());
  }, [selectedDB, selectedTable]);

  // Clear selection on filter/page change
  useEffect(() => {
    setSelectedRows(new Set());
  }, [page, filterText, sortCol, sortOrder, showAll, searchResults]);

  const handleSelectDb = async (db: string, sourceId?: string) => {
    if (!(await ensureSourceActive(sourceId))) return;
    setSelectedDB(db);
    setSelectedTable(null);
    setActiveTab("structure");
  };

  const handleSelectTable = async (
    db: string,
    table: string,
    sourceId?: string,
  ) => {
    if (!(await ensureSourceActive(sourceId))) return;
    setSelectedDB(db);
    setSelectedTable(table);
    setActiveTab("browse");
  };

  const handleOpenCreateTable = async (db: string, sourceId?: string) => {
    if (!(await ensureSourceActive(sourceId))) return;
    setSelectedDB(db);
    setSelectedTable(null);
    setActiveTab("create-table");
  };

  const handleCreateTable = (query: string) => {
    if (!selectedDB) return;

    executeQueryMutation.mutate(
      { database: selectedDB, query },
      {
        onSuccess: () => {
          // Refresh tables (invalidate queries)
          // Since we rely on react-query invalidation in hook (likely),
          // we just need to switch view.
          // Ideally we select the new table, but let's just go to structure view of DB for now.
          setActiveTab("structure");
        },
      },
    );
  };

  const handleCloneDatabase = async (db: string, sourceId?: string) => {
    if (!(await ensureSourceActive(sourceId))) return;
    setDbToClone(db);
    setIsCloneModalOpen(true);
  };

  // Load triggers for the current database/table (read-only query; never use
  // executeQueryMutation here since mutations trigger toasts, invalidate dbKeys,
  // and change reference identity on every status transition).
  const loadTriggers = useCallback(async () => {
    if (!selectedDB) return;

    const reqId = ++triggersReqRef.current;
    setLoadingTriggers(true);
    setTriggersError(null);
    try {
      // If table is selected, filter by table, otherwise show all for DB.
      // PostgreSQL has no SHOW TRIGGERS; read information_schema with the
      // same column names so the list renders the same way.
      const query =
        activeDriver === "postgres"
          ? `SELECT trigger_name AS "Trigger", event_manipulation AS "Event", event_object_table AS "Table", action_timing AS "Timing", action_statement AS "Statement" FROM information_schema.triggers WHERE trigger_schema = 'public'${
              selectedTable ? ` AND event_object_table = ${quoteLiteral(selectedTable)}` : ""
            }`
          : selectedTable
            ? `SHOW TRIGGERS FROM ${qi(selectedDB)} WHERE \`Table\` = ${quoteLiteral(selectedTable)}`
            : `SHOW TRIGGERS FROM ${qi(selectedDB)}`;

      const result = await api.executeQuery(selectedDB, query);
      if (reqId !== triggersReqRef.current) return;

      if (result.error) {
        setTriggersError(result.error);
        setTriggers([]);
      } else {
        setTriggers((result.rows as Record<string, unknown>[]) || []);
      }
    } catch (err) {
      if (reqId !== triggersReqRef.current) return;
      console.error("Failed to load triggers:", err);
      setTriggersError(err instanceof Error ? err.message : "Failed to load triggers");
      setTriggers([]);
    } finally {
      if (reqId === triggersReqRef.current) {
        setLoadingTriggers(false);
      }
    }
  }, [selectedDB, selectedTable, activeDriver, qi]);

  // Drop a trigger
  const handleDropTrigger = async (triggerName: string) => {
    if (!selectedDB) return;
    if (
      !confirm(
        `Are you sure you want to DROP trigger "${triggerName}"? This action is IRREVERSIBLE!`,
      )
    )
      return;

    executeQueryMutation.mutate(
      {
        database: selectedDB,
        // PostgreSQL triggers belong to a table: DROP TRIGGER name ON table.
        query:
          activeDriver === "postgres"
            ? `DROP TRIGGER ${qi(triggerName)} ON ${qi(
                String(triggers.find((t) => t.Trigger === triggerName)?.Table ?? selectedTable ?? ""),
              )}`
            : `DROP TRIGGER ${qi(triggerName)}`,
      },
      {
        onSuccess: () => {
          // Reload triggers list
          loadTriggers();
        },
      },
    );
  };

  const buildCreateTriggerSQL = useCallback(() => {
    const cleanName = newTriggerName.trim().replace(/[^A-Za-z0-9_]/g, "_");
    const tbl = selectedTable || "table_name";
    const body = newTriggerBody.trim();
    if (activeDriver === "postgres") {
      if (/^EXECUTE\s+(FUNCTION|PROCEDURE)\s+/i.test(body)) {
        return `CREATE TRIGGER ${qi(cleanName || "my_trigger")}\n${newTriggerTiming} ${newTriggerEvent} ON ${qi(tbl)}\nFOR EACH ROW\n${body.replace(/;+$/, "")};`;
      }
      const fnName = `${cleanName || "my_trigger"}_fn`;
      const plBody = body || "RETURN NEW;";
      return `CREATE OR REPLACE FUNCTION ${qi(fnName)}() RETURNS trigger AS $$\nBEGIN\n  ${plBody}\nEND;\n$$ LANGUAGE plpgsql;\n\nCREATE TRIGGER ${qi(cleanName || "my_trigger")}\n${newTriggerTiming} ${newTriggerEvent} ON ${qi(tbl)}\nFOR EACH ROW\nEXECUTE FUNCTION ${qi(fnName)}();`;
    }
    const mysqlBody = body || "SET NEW.updated_at = NOW();";
    return `CREATE TRIGGER ${qi(cleanName || "my_trigger")}\n${newTriggerTiming} ${newTriggerEvent} ON ${qi(tbl)}\nFOR EACH ROW\nBEGIN\n  ${mysqlBody}\nEND`;
  }, [activeDriver, newTriggerName, newTriggerTiming, newTriggerEvent, newTriggerBody, selectedTable, qi]);

  const handleCreateTrigger = async () => {
    if (!selectedDB || !selectedTable) return;
    const cleanName = newTriggerName.trim();
    if (!cleanName) {
      addToast({ type: "error", title: "Trigger name is required" });
      return;
    }
    setCreatingTrigger(true);
    try {
      const sql = buildCreateTriggerSQL();
      const res = await api.executeQuery(selectedDB, sql);
      if (res.error) {
        addToast({ type: "error", title: "Could not create trigger", description: res.error });
        return;
      }
      addToast({ type: "success", title: `Trigger "${cleanName}" created` });
      setShowCreateTriggerModal(false);
      setNewTriggerName("");
      setNewTriggerBody("");
      await loadTriggers();
    } catch (err) {
      addToast({
        type: "error",
        title: "Could not create trigger",
        description: err instanceof Error ? err.message : "Failed to execute CREATE TRIGGER",
      });
    } finally {
      setCreatingTrigger(false);
    }
  };

  // Auto-load triggers when triggers tab is active
  useEffect(() => {
    if (activeTab === "triggers" && selectedDB) {
      loadTriggers();
    }
  }, [activeTab, selectedDB, selectedTable, loadTriggers]);

  const currentSnapshotList =
    snapshots?.filter((s) => s.database === selectedDB) || [];

  // Filter rows client-side based on filterText
  const filteredRows = useMemo(() => {
    const rows = ((searchResults || tableData) as any)?.rows || [];
    if (!filterText.trim()) return rows;

    const searchLower = filterText.toLowerCase();
    return rows.filter((row: Record<string, unknown>) =>
      Object.values(row).some(
        (val) =>
          val !== null && String(val).toLowerCase().includes(searchLower),
      ),
    );
  }, [searchResults, tableData, filterText]);

  // Build current query for display
  const currentQuery = useMemo(() => {
    if (!selectedDB || !selectedTable) return "";
    let q = `SELECT * FROM ${qi(selectedTable)}`;
    if (sortCol) q += ` ORDER BY ${qi(sortCol)} ${sortOrder}`;
    q += ` LIMIT ${showAll ? "ALL" : perPage}`;
    return q;
  }, [selectedDB, selectedTable, sortCol, sortOrder, perPage, showAll, qi]);

  // Handle Explain SQL (read-only query; avoid mutation toast/cache invalidation)
  const handleExplainSQL = async () => {
    if (!selectedDB || !selectedTable) return;
    const query = `EXPLAIN SELECT * FROM ${qi(selectedTable)}${
      sortCol ? ` ORDER BY ${qi(sortCol)} ${sortOrder}` : ""
    }`;
    try {
      const result = await api.executeQuery(selectedDB, query);
      if (result.error) {
        addToast({ type: "error", title: "Explain failed", description: result.error });
        return;
      }
      setExplainData(result);
      setShowExplainModal(true);
    } catch (err) {
      addToast({
        type: "error",
        title: "Explain failed",
        description: err instanceof Error ? err.message : "Could not run EXPLAIN",
      });
    }
  };

  // Generate PHP code
  const generatePhpCode = () => {
    if (!selectedDB || !selectedTable) return "";
    const query = `SELECT * FROM ${qi(selectedTable)}${
      sortCol ? ` ORDER BY ${qi(sortCol)} ${sortOrder}` : ""
    } LIMIT ${showAll ? 10000 : perPage}`;
    return `<?php
// Database connection
$mysqli = new mysqli("localhost", "root", "", "${selectedDB}");
if ($mysqli->connect_error) {
    die("Connection failed: " . $mysqli->connect_error);
}

// Execute query
$result = $mysqli->query("${query}");

// Fetch results
while ($row = $result->fetch_assoc()) {
    print_r($row);
}

$mysqli->close();
?>`;
  };

  const copyToClipboard = (text: string) => {
    navigator.clipboard.writeText(text);
  };

  // Toggle column sort - click same column toggles direction, new column sorts ASC
  const handleColumnSort = (colName: string) => {
    if (sortCol === colName) {
      setSortOrder(sortOrder === "ASC" ? "DESC" : "ASC");
    } else {
      setSortCol(colName);
      setSortOrder("ASC");
    }
    setPage(1);
  };

  // Inline editing functions
  const startInlineEdit = async (
    rowIndex: number,
    colName: string,
    value: unknown,
    row: Record<string, unknown>,
  ) => {
    setEditingCell({
      rowIndex,
      colName,
      value: value === null ? "" : String(value),
      originalRow: row,
    });
    setFkOptions(null);

    // Fetch FK options if applicable
    const cols = searchResults ? searchResults.columns : tableData?.columns;
    const colInfo = cols?.find(
      (c: string | { name: string }) => (typeof c === "string" ? c : c.name) === colName,
    );

    if (
      colInfo &&
      typeof colInfo !== "string" &&
      colInfo.foreign_key &&
      selectedDB
    ) {
      try {
        const opts = await api.getForeignValues(
          selectedDB,
          colInfo.foreign_key.table,
          colInfo.foreign_key.column,
        );
        setFkOptions(opts);
      } catch (err) {
        console.error("Failed to fetch FK options", err);
      }
    }
  };

  const cancelInlineEdit = () => {
    setEditingCell(null);
    setFkOptions(null);
  };

  const saveInlineEdit = async () => {
    if (!editingCell || !selectedDB || !selectedTable || !pkCol) return;

    const pkValue = getValue(editingCell.originalRow, pkCol);
    if (pkValue === undefined || pkValue === null) return;
    const esc = (raw: string) =>
      activeDriver === "postgres"
        ? `'${raw.replace(/'/g, "''")}'`
        : `'${raw.replace(/\\/g, "\\\\").replace(/'/g, "''")}'`;

    const newValue = editingCell.value === "" ? "NULL" : esc(editingCell.value);
    const pkLiteral = esc(String(pkValue));
    const query = `UPDATE ${qi(selectedTable)} SET ${qi(editingCell.colName)} = ${newValue} WHERE ${qi(pkCol)} = ${pkLiteral}`;

    try {
      await executeQueryMutation.mutateAsync({
        database: selectedDB,
        query,
      });
      setEditingCell(null);
      refetchTableData();
    } catch (err) {
      console.error("Failed to save:", err);
    }
  };

  const handleInlineKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Enter") {
      e.preventDefault();
      saveInlineEdit();
    } else if (e.key === "Escape") {
      cancelInlineEdit();
    }
  };

  // Bulk Selection Logic
  const allSelected = useMemo(() => {
    if (!pkCol || filteredRows.length === 0) return false;
    return filteredRows.every((row: Record<string, unknown>) => {
      const val = getValue(row, pkCol);
      return val !== undefined && selectedRows.has(String(val));
    });
  }, [filteredRows, selectedRows, pkCol]);

  const handleSelectAll = (checked: boolean) => {
    if (!pkCol) return;
    const newSelected = new Set(selectedRows);
    filteredRows.forEach((row: Record<string, unknown>) => {
      const val = getValue(row, pkCol);
      if (val !== undefined) {
        const strVal = String(val);
        if (checked) newSelected.add(strVal);
        else newSelected.delete(strVal);
      }
    });
    setSelectedRows(newSelected);
  };

  const handleSelectRow = (pk: string, checked: boolean) => {
    const newSelected = new Set(selectedRows);
    if (checked) newSelected.add(pk);
    else newSelected.delete(pk);
    setSelectedRows(newSelected);
  };

  const handleBulkDelete = () => {
    if (!selectedDB || !selectedTable || selectedRows.size === 0 || !pkCol)
      return;
    if (!confirm(`Are you sure you want to delete ${selectedRows.size} rows?`))
      return;

    const ids = Array.from(selectedRows)
      .map((id) => `'${id.replace(/'/g, "''")}'`)
      .join(", ");
    const query = `DELETE FROM ${qi(selectedTable)} WHERE ${qi(pkCol)} IN (${ids})`;

    executeQueryMutation.mutate(
      { database: selectedDB, query },
      {
        onSuccess: () => {
          setSelectedRows(new Set());
          refetchTableData();
        },
      },
    );
  };

  return (
    <SqlDriverContext.Provider value={activeDriver}>
    <div className="flex h-[calc(100vh-6rem)] -m-6 bg-[var(--background)] animate-fade-in relative">
      {/* Sidebar - Database Tree */}
      <div className="w-64 border-r border-[var(--border)] bg-[var(--card)] flex flex-col shrink-0">
        <DatabaseTree
          selectedDb={selectedDB}
          selectedTable={selectedTable}
          activeSourceId={activeSourceId}
          serverLabel={
            activeSource?.name ||
            (dbStatus?.host
              ? `${dbStatus.host}:${dbStatus.port || (activeDriver === "postgres" ? "5432" : "3306")}`
              : "Localhost")
          }
          connected={dbStatus?.connected}
          onSelectDb={handleSelectDb}
          onSelectTable={handleSelectTable}
          onCreateTable={handleOpenCreateTable}
          onCloneDatabase={handleCloneDatabase}
          onRenameDatabase={handleRenameDatabase}
          onCreateDatabase={() => setIsCreateModalOpen(true)}
          onDeleteDatabase={handleDeleteDatabase}
        />
      </div>

      {/* Main Content */}
      <div className="flex-1 flex flex-col min-w-0 bg-[var(--background)]">
        {/* Top Navigation Bar */}
        <div className="h-14 border-b border-[var(--border)] bg-[var(--card)] flex items-center gap-3 px-4 justify-between shrink-0 overflow-hidden">
          <div className="flex items-center gap-2 text-sm min-w-0 flex-1 overflow-hidden">
            <div
              className="flex items-center gap-1.5 text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer min-w-0"
              title={
                activeSource?.name ||
                (dbStatus?.host
                  ? `${dbStatus.host}:${dbStatus.port || (dbDriver === "postgres" ? "5432" : "3306")}`
                  : "127.0.0.1")
              }
              onClick={() => {
                setSelectedDB(null);
                setSelectedTable(null);
              }}
            >
              <Server size={16} className="shrink-0" />
              <span className="truncate whitespace-nowrap">
                {activeSource?.name ||
                  (dbStatus?.host
                    ? `${dbStatus.host}:${dbStatus.port || (activeDriver === "postgres" ? "5432" : "3306")}`
                    : "127.0.0.1")}
              </span>
            </div>
            {selectedDB && (
              <>
                <ArrowRight
                  size={14}
                  className="text-[var(--muted-foreground)] shrink-0"
                />
                <div
                  className="flex items-center gap-1 font-medium text-[var(--primary)] cursor-pointer min-w-0"
                  title={selectedDB}
                  onClick={() => setSelectedTable(null)}
                >
                  <DatabaseIcon size={16} className="shrink-0" />
                  <span className="truncate whitespace-nowrap">{selectedDB}</span>
                </div>
              </>
            )}
            {selectedTable && (
              <>
                <ArrowRight
                  size={14}
                  className="text-[var(--muted-foreground)] shrink-0"
                />
                <div
                  className="flex items-center gap-1 font-medium text-[var(--foreground)] min-w-0"
                  title={selectedTable}
                >
                  <TableIcon size={16} className="shrink-0" />
                  <span className="truncate whitespace-nowrap">{selectedTable}</span>
                </div>
              </>
            )}
          </div>

          <div className="flex gap-2 items-center shrink-0">
            {dbStatus && (
              <span
                className={`inline-flex items-center gap-1.5 text-[11px] font-medium px-2 py-0.5 rounded-full border ${
                  dbStatus.connected
                    ? "bg-emerald-500/10 text-emerald-400 border-emerald-500/30"
                    : "bg-red-500/10 text-red-400 border-red-500/30"
                }`}
                title={dbStatus.error || `${dbStatus.host}:${dbStatus.port}`}
              >
                <span
                  className={`h-1.5 w-1.5 rounded-full ${
                    dbStatus.connected ? "bg-emerald-500" : "bg-red-500"
                  }`}
                />
                {dbStatus.connected ? "Connected" : "Disconnected"}
              </span>
            )}

            {/* Target Selector (Default / Docker DB Containers) */}
            {sources.length > 0 && (
              <div className="flex items-center gap-1.5 bg-[var(--card)] border border-[var(--border)] rounded-md px-2.5 py-1 text-xs shadow-xs">
                <Boxes size={14} className="text-[var(--primary)] shrink-0" />
                <span className="text-[var(--muted-foreground)] font-medium text-[10px] uppercase tracking-wider">Target:</span>
                <select
                  value={activeSource?.id || "default"}
                  disabled={setTargetMutation.isPending}
                  onChange={(e) => {
                    const targetId = e.target.value;
                    const selectedSource = sources.find((s) => s.id === targetId);
                    if (selectedSource) {
                      handleSelectTarget(selectedSource);
                    }
                  }}
                  className="bg-transparent text-[var(--foreground)] text-xs font-medium focus:outline-none cursor-pointer disabled:opacity-50 max-w-[190px] truncate"
                >
                  {sources.map((src) => {
                    const isStopped = src.type === "docker" && src.status !== "running";
                    return (
                      <option
                        key={src.id}
                        value={src.id}
                        disabled={isStopped}
                        className="bg-[var(--card)] text-[var(--foreground)]"
                      >
                        {src.type === "docker" ? (isStopped ? "⏸ " : "🐳 ") : "⚙️ "}
                        {src.name} ({src.driver.toUpperCase()}
                        {src.port ? ` :${src.port}` : ""}
                        {isStopped ? " · stopped" : ""})
                      </option>
                    );
                  })}
                </select>
                <button
                  type="button"
                  onClick={() => refetchSources()}
                  className="text-[var(--muted-foreground)] hover:text-[var(--foreground)] ml-1"
                  title="Refresh Docker database sources"
                >
                  <RefreshCw size={12} className={fetchingSources ? "animate-spin" : ""} />
                </button>
              </div>
            )}

            {/* Driver Selector */}
            <select
              value={dbDriver}
              disabled={setDriverMutation.isPending || setTargetMutation.isPending}
              onChange={(e) => {
                const prev = dbDriver;
                const val = e.target.value as "mysql" | "postgres";
                setDbDriver(val);
                localStorage.setItem("db_driver", val);
                setSelectedDB(null);
                setSelectedTable(null);
                setDriverMutation.mutate(val, {
                  onError: () => {
                    setDbDriver(prev);
                    localStorage.setItem("db_driver", prev);
                  },
                });
              }}
              className="bg-[var(--card)] border border-[var(--border)] text-[var(--foreground)] text-xs rounded-md px-2 py-1 focus:outline-none focus:ring-1 focus:ring-[var(--primary)] disabled:opacity-50"
            >
              <option value="mysql">MySQL</option>
              <option value="postgres">PostgreSQL</option>
            </select>
          </div>
        </div>

        {/* Tab Bar */}
        <div className="px-4 pt-4 border-b border-[var(--border)] bg-[var(--card)]/50 backdrop-blur-sm shrink-0">
          <div className="flex items-center gap-1 overflow-x-auto no-scrollbar">
            {selectedTable ? (
              // Table Context Tabs
              <>
                <Button
                  variant={activeTab === "browse" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("browse")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)] data-[variant=primary]:rounded-b-none"
                >
                  <TableIcon size={14} /> Browse
                </Button>
                <Button
                  variant={activeTab === "structure" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("structure")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Columns size={14} /> Structure
                </Button>
                <Button
                  variant={activeTab === "sql" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("sql")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Code2 size={14} /> SQL
                </Button>
                <Button
                  variant={activeTab === "search" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("search")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Search size={14} /> Search
                </Button>
                <Button
                  variant={activeTab === "insert" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("insert")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Plus size={14} /> Insert
                </Button>
                <Button
                  variant={activeTab === "export" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("export")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <FileUp size={14} /> Export
                </Button>
                <Button
                  variant={activeTab === "import" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("import")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <FileDown size={14} /> Import
                </Button>
                <Button
                  variant={activeTab === "operations" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("operations")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Settings size={14} /> Operations
                </Button>
                <Button
                  variant={activeTab === "triggers" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("triggers")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Zap size={14} /> Triggers
                </Button>
              </>
            ) : selectedDB ? (
              // Database Context Tabs
              <>
                <Button
                  variant={activeTab === "structure" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("structure")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <TableIcon size={14} /> Tables
                </Button>
                <Button
                  variant={activeTab === "sql" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("sql")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Code2 size={14} /> SQL
                </Button>
                <Button
                  variant={activeTab === "export" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("export")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <FileUp size={14} /> Export
                </Button>
                <Button
                  variant={activeTab === "import" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("import")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <FileDown size={14} /> Import
                </Button>
                <Button
                  variant={activeTab === "operations" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("operations")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Settings size={14} /> Operations
                </Button>
              </>
            ) : (
              // Server Context Tabs
              <>
                <Button
                  variant={activeTab === "databases" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("databases")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <DatabaseIcon size={14} /> Databases
                </Button>
                <Button
                  variant={activeTab === "sql" ? "primary" : "ghost"}
                  size="sm"
                  onClick={() => setActiveTab("sql")}
                  className="gap-2 rounded-b-none border-b-2 border-transparent data-[variant=primary]:border-[var(--primary)]"
                >
                  <Code2 size={14} /> SQL
                </Button>
              </>
            )}
          </div>
        </div>

        {/* Workspace Content */}
        <div className="flex-1 overflow-auto p-4 bg-[var(--background)]">
          {/* Context: Table, Tab: Browse */}
          {activeTab === "browse" && selectedTable && (
            <div className="space-y-4">
              {/* Action Links Bar */}
              <div className="flex items-center gap-4 text-sm text-[var(--muted-foreground)] border-b border-[var(--border)] pb-3">
                <button
                  className="hover:text-[var(--primary)] hover:underline"
                  onClick={() => refetchTableData()}
                >
                  Refresh
                </button>
                <button
                  className="hover:text-[var(--primary)] hover:underline"
                  onClick={handleExplainSQL}
                >
                  Explain SQL
                </button>
                <button
                  className="hover:text-[var(--primary)] hover:underline"
                  onClick={() => setShowPhpModal(true)}
                >
                  Create PHP code
                </button>
                {searchResults && (
                  <button
                    className="ml-auto text-[var(--primary)] hover:underline flex items-center gap-1"
                    onClick={() => {
                      if (navHistory.length > 0) {
                        const prev = navHistory[navHistory.length - 1];
                        setSelectedTable(prev);
                        setNavHistory((p) => p.slice(0, -1));
                      }
                      setSearchResults(null);
                    }}
                  >
                    {navHistory.length > 0 ? (
                      <>
                        <ArrowLeft size={14} /> Back to previous table
                      </>
                    ) : (
                      <>
                        <X size={14} /> Clear Search Results
                      </>
                    )}
                  </button>
                )}
              </div>

              {/* Controls Bar */}
              <div className="flex flex-wrap items-center gap-4 py-2 px-3 bg-[var(--muted)]/30 rounded-md border border-[var(--border)]">
                {/* Profiling */}
                <label className="flex items-center gap-2 text-sm cursor-pointer">
                  <Checkbox
                    checked={profiling}
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) => setProfiling(e.target.checked)}
                  />
                  <span>Profiling</span>
                  {profiling && tableData?.query_time !== undefined && (
                    <span className="text-[var(--primary)] font-medium">
                      ({tableData.query_time.toFixed(4)}s)
                    </span>
                  )}
                </label>

                {selectedRows.size > 0 && pkCol && (
                  <>
                    <div className="h-4 w-px bg-[var(--border)]" />
                    <div className="flex items-center gap-2 text-sm">
                      <span className="font-medium text-[var(--primary)]">
                        {selectedRows.size} selected
                      </span>
                      <select
                        className="bg-[var(--background)] border border-[var(--border)] rounded px-2 py-1 text-sm text-[var(--foreground)]"
                        value=""
                        onChange={(e) => {
                          const val = e.target.value;
                          if (!val) return;

                          if (val === "delete") {
                            handleBulkDelete();
                          } else if (val === "export") {
                            // Export selected rows as SQL INSERT statements
                            const selectedData = filteredRows.filter(
                              (row: Record<string, unknown>) => {
                                const pk = getValue(row, pkCol);
                                return (
                                  pk !== undefined &&
                                  selectedRows.has(String(pk))
                                );
                              },
                            );
                            const cols =
                              (searchResults || tableData)?.columns || [];
                            const colNames = cols.map((c: string | { name: string }) =>
                              typeof c === "string" ? c : c.name,
                            );

                            const inserts = selectedData.map((row: Record<string, unknown>) => {
                              const values = colNames.map((col: string) => {
                                const val = getValue(row, col);
                                if (val === null) return "NULL";
                                if (typeof val === "number") return val;
                                return `'${String(val).replace(/'/g, "''")}'`;
                              });
                              return `INSERT INTO ${qi(selectedTable!)} (${quoteIdents(
                                activeDriver,
                                colNames,
                              )}) VALUES (${values.join(", ")});`;
                            });

                            setResultModal({
                              isOpen: true,
                              title: `Export ${selectedData.length} rows`,
                              content: inserts.join("\n"),
                            });
                            setSelectedRows(new Set());
                          } else if (val === "copy") {
                            // Copy selected rows to clipboard as TSV
                            const selectedData = filteredRows.filter(
                              (row: Record<string, unknown>) => {
                                const pk = getValue(row, pkCol);
                                return (
                                  pk !== undefined &&
                                  selectedRows.has(String(pk))
                                );
                              },
                            );
                            const cols =
                              (searchResults || tableData)?.columns || [];
                            const colNames = cols.map((c: string | { name: string }) =>
                              typeof c === "string" ? c : c.name,
                            );

                            const header = colNames.join("\t");
                            const rows = selectedData.map((row: Record<string, unknown>) =>
                              colNames
                                .map((col: string) =>
                                  String(getValue(row, col) ?? ""),
                                )
                                .join("\t"),
                            );
                            const tsv = [header, ...rows].join("\n");

                            navigator.clipboard.writeText(tsv);
                            alert(
                              `Copied ${selectedData.length} rows to clipboard!`,
                            );
                            setSelectedRows(new Set());
                          }
                          e.target.value = "";
                        }}
                      >
                        <option value="">With selected:</option>
                        <option value="edit">Edit</option>
                        <option value="copy">Copy</option>
                        <option value="delete">Delete</option>
                        <option value="export">Export</option>
                      </select>
                    </div>
                  </>
                )}

                <div className="h-4 w-px bg-[var(--border)]" />

                {/* Show All */}
                <label className="flex items-center gap-2 text-sm cursor-pointer">
                  <Checkbox
                    checked={showAll}
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) => {
                      setShowAll(e.target.checked);
                      setPage(1);
                    }}
                  />
                  <span>Show all</span>
                </label>

                <div className="h-4 w-px bg-[var(--border)]" />

                {/* Number of rows */}
                <div className="flex items-center gap-2 text-sm">
                  <span>Number of rows:</span>
                  <select
                    value={perPage}
                    onChange={(e) => {
                      setPerPage(Number(e.target.value));
                      setPage(1);
                    }}
                    disabled={showAll}
                    className="bg-[var(--background)] border border-[var(--border)] rounded px-2 py-1 text-sm disabled:opacity-50"
                  >
                    <option value={25}>25</option>
                    <option value={50}>50</option>
                    <option value={100}>100</option>
                    <option value={250}>250</option>
                    <option value={500}>500</option>
                  </select>
                </div>

                <div className="h-4 w-px bg-[var(--border)]" />

                {/* Filter rows */}
                <div className="flex items-center gap-2 text-sm">
                  <span>Filter rows:</span>
                  <input
                    type="text"
                    value={filterText}
                    onChange={(e) => setFilterText(e.target.value)}
                    placeholder="Search this table"
                    className="bg-[var(--background)] border border-[var(--border)] rounded px-2 py-1 text-sm w-40"
                  />
                  {filterText && (
                    <button
                      onClick={() => setFilterText("")}
                      className="text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                    >
                      <X size={14} />
                    </button>
                  )}
                </div>

                <div className="h-4 w-px bg-[var(--border)]" />

                {/* Sort by key */}
                <div className="flex items-center gap-2 text-sm">
                  <span>Sort by key:</span>
                  <select
                    value={sortCol}
                    onChange={(e) => {
                      setSortCol(e.target.value);
                      setPage(1);
                    }}
                    className="bg-[var(--background)] border border-[var(--border)] rounded px-2 py-1 text-sm"
                  >
                    <option value="">None</option>
                    {tableSchema?.map((col) => (
                      <option key={col.name} value={col.name}>
                        {col.name}
                      </option>
                    ))}
                  </select>
                  {sortCol && (
                    <button
                      onClick={() =>
                        setSortOrder(sortOrder === "ASC" ? "DESC" : "ASC")
                      }
                      className="px-2 py-1 text-xs bg-[var(--background)] border border-[var(--border)] rounded hover:bg-[var(--muted)]"
                    >
                      {sortOrder}
                    </button>
                  )}
                </div>

                <div className="h-4 w-px bg-[var(--border)]" />

                {/* Export View */}
                <div className="flex items-center gap-2 text-sm ml-auto">
                  <span>Export:</span>
                  <select
                    className="bg-[var(--background)] border border-[var(--border)] rounded px-2 py-1 text-sm"
                    value=""
                    onChange={(e) => {
                      const format = e.target.value;
                      if (!format) return;
                      
                      const cols = (searchResults || tableData)?.columns || [];
                      const colNames = cols.map((c: string | { name: string }) => typeof c === "string" ? c : (c as { name: string }).name);
                      
                      if (format === "csv") {
                        const csv = convertToCSV(colNames, filteredRows);
                        const blob = new Blob([csv], { type: "text/csv" });
                        const url = URL.createObjectURL(blob);
                        const a = document.createElement("a");
                        a.href = url;
                        a.download = `${selectedTable}_export.csv`;
                        a.click();
                      } else if (format === "json") {
                        const json = JSON.stringify(filteredRows, null, 2);
                        const blob = new Blob([json], { type: "application/json" });
                        const url = URL.createObjectURL(blob);
                        const a = document.createElement("a");
                        a.href = url;
                        a.download = `${selectedTable}_export.json`;
                        a.click();
                      } else if (format === "sql") {
                        const sql = convertToSQL(selectedTable!, colNames, filteredRows as any[], activeDriver);
                        setResultModal({
                          isOpen: true,
                          title: `SQL Export: ${selectedTable}`,
                          content: sql
                        });
                      }
                      e.target.value = "";
                    }}
                  >
                    <option value="">Select format</option>
                    <option value="csv">CSV</option>
                    <option value="json">JSON</option>
                    <option value="sql">SQL Inserts</option>
                  </select>
                </div>
              </div>

              {/* Query Info */}
              {profiling && tableData?.query_time !== undefined && (
                <div className="text-sm text-[var(--muted-foreground)] bg-[#ffffcc] text-black px-3 py-2 rounded border border-yellow-400">
                  <Clock size={14} className="inline mr-2" />
                  Showing rows 0 - {filteredRows.length - 1} (
                  {tableData?.total || 0} total, Query took{" "}
                  {tableData.query_time.toFixed(4)} seconds.)
                </div>
              )}

              {loadingData || isSearching ? (
                <div className="flex justify-center py-10">
                  <RefreshCw className="animate-spin text-[var(--muted-foreground)]" />
                </div>
              ) : !(searchResults || tableData) ? (
                <div className="text-center py-12 text-[var(--muted-foreground)]">
                  Select a table to browse
                </div>
              ) : (
                <div className="border border-[var(--border)] rounded-md overflow-hidden bg-[var(--card)]">
                  <div className="overflow-x-auto">
                    <table className="w-full text-sm text-left">
                      <thead className="text-xs text-[var(--muted-foreground)] bg-[var(--muted)]/50 border-b border-[var(--border)]">
                        <tr>
                          {pkCol && (
                            <th className="w-8 px-4 py-3 text-center">
                              <Checkbox
                                checked={allSelected}
                                onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                                  handleSelectAll(e.target.checked)
                                }
                              />
                            </th>
                          )}
                          {(searchResults || tableData)?.columns?.map(
                            (col: string | { name: string; type?: string }) => {
                              const colName =
                                typeof col === "string" ? col : col.name;
                              const colType =
                                typeof col === "string" ? "" : col.type;
                              const isSorted = sortCol === colName;
                              return (
                                <th
                                  key={colName}
                                  className="px-4 py-3 font-medium whitespace-nowrap cursor-pointer hover:bg-[var(--muted)]/50 select-none"
                                  onClick={() => handleColumnSort(colName)}
                                >
                                  <div className="flex items-center gap-1">
                                    {colName}
                                    <span className="text-[10px] text-[var(--muted-foreground)] normal-case">
                                      {colType}
                                    </span>
                                    {isSorted &&
                                      (sortOrder === "ASC" ? (
                                        <ArrowUp
                                          size={12}
                                          className="text-[var(--primary)]"
                                        />
                                      ) : (
                                        <ArrowDown
                                          size={12}
                                          className="text-[var(--primary)]"
                                        />
                                      ))}
                                  </div>
                                </th>
                              );
                            },
                          )}
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--border)]">
                        {(filteredRows as any[]).map((row: Record<string, any>, i: number) => (
                          <tr
                            key={i}
                            className="hover:bg-[var(--muted)]/30 group"
                          >
                            {pkCol && (
                              <td className="px-4 py-2 w-8 text-center">
                                <Checkbox
                                  checked={(() => {
                                    const val = getValue(row, pkCol);
                                    return (
                                      val !== undefined &&
                                      selectedRows.has(String(val))
                                    );
                                  })()}
                                  onChange={(e: React.ChangeEvent<HTMLInputElement>) => {
                                    const val = getValue(row, pkCol);
                                    if (val !== undefined)
                                      handleSelectRow(
                                        String(val),
                                        e.target.checked,
                                      );
                                  }}
                                />
                              </td>
                            )}
                            {(searchResults || tableData)?.columns?.map(
                              (col: string | { name: string }) => {
                                const colName =
                                  typeof col === "string" ? col : col.name;
                                const val = getValue(row, colName);
                                const isEditing =
                                  editingCell?.rowIndex === i &&
                                  editingCell?.colName === colName;

                                const schemaCol = tableSchema?.find(
                                  (c) => c.name === colName,
                                );
                                const isFK = !!schemaCol?.foreign_key;

                                return (
                                  <td
                                    key={colName}
                                    className={`px-4 py-2 whitespace-nowrap max-w-[300px] ${
                                      isEditing
                                        ? ""
                                        : `truncate cursor-pointer hover:bg-[var(--muted)]/30 ${
                                            isFK
                                              ? "text-[var(--primary)] hover:underline"
                                              : ""
                                          }`
                                    }`}
                                    onDoubleClick={() => {
                                      if (!isEditing && pkCol) {
                                        startInlineEdit(i, colName, val, row);
                                      }
                                    }}
                                    onClick={async () => {
                                      if (!isEditing && isFK && val !== null && val !== undefined && schemaCol) {
                                        const fkTable = schemaCol.foreign_key!.table;
                                        const fkColumn = schemaCol.foreign_key!.column;
                                        const fkValue = String(val);

                                        // Record history before jumping
                                        setNavHistory((prev) => [
                                          ...prev,
                                          selectedTable!,
                                        ]);

                                        setSelectedTable(fkTable);
                                        setPage(1);
                                        setSortCol("");
                                        setFilterText("");

                                        const query = `SELECT * FROM ${qi(fkTable)} WHERE ${qi(fkColumn)} = ${escapeValue(fkValue)}`;
                                        setIsSearching(true);
                                        try {
                                          const data = await api.executeQuery(selectedDB!, query);
                                          if (data.error) {
                                            addToast({ type: "error", title: "Foreign-key jump failed", description: data.error });
                                          } else {
                                            setSearchResults(data);
                                            setActiveTab("browse");
                                          }
                                        } catch (err) {
                                          addToast({
                                            type: "error",
                                            title: "Foreign-key jump failed",
                                            description: err instanceof Error ? err.message : "Query failed",
                                          });
                                        } finally {
                                          setIsSearching(false);
                                        }
                                      }
                                    }}
                                    title={
                                      isFK && val !== null && val !== undefined && schemaCol?.foreign_key
                                        ? `Click to jump to ${schemaCol.foreign_key.table}.${schemaCol.foreign_key.column} = ${val}${pkCol ? " • Double-click to edit" : ""}`
                                        : pkCol
                                          ? "Double-click to edit"
                                          : "No primary key - cannot edit"
                                    }
                                  >
                                    {isEditing ? (
                                      <div className="flex items-center gap-1 w-full min-w-[200px]">
                                        {(() => {
                                          const type =
                                            typeof col === "string"
                                              ? ""
                                              : (col as any).type?.toLowerCase() || "";
                                          const isDate =
                                            type.includes("datetime") ||
                                            type.includes("timestamp");

                                          // FK Dropdown
                                          if (isFK && fkOptions) {
                                            return (
                                              <select
                                                value={editingCell.value}
                                                onChange={(e: React.ChangeEvent<HTMLSelectElement>) =>
                                                  setEditingCell({
                                                    ...editingCell,
                                                    value: e.target.value,
                                                  })
                                                }
                                                onKeyDown={handleInlineKeyDown}
                                                onBlur={saveInlineEdit}
                                                autoFocus
                                                className="w-full bg-[var(--background)] border border-[var(--primary)] rounded px-2 py-1 text-sm focus:outline-none focus:ring-1 focus:ring-[var(--primary)]"
                                              >
                                                <option value="">
                                                  Select...
                                                </option>
                                                {fkOptions.map((opt) => (
                                                  <option
                                                    key={opt.value}
                                                    value={opt.value}
                                                  >
                                                    {opt.label}
                                                  </option>
                                                ))}
                                              </select>
                                            );
                                          }

                                          // Format for datetime-local: YYYY-MM-DDThh:mm:ss
                                          const displayValue =
                                            isDate && editingCell.value
                                              ? editingCell.value.replace(
                                                  " ",
                                                  "T",
                                                )
                                              : editingCell.value;

                                          return (
                                            <>
                                              <input
                                                type={
                                                  isDate
                                                    ? "datetime-local"
                                                    : "text"
                                                }
                                                value={displayValue}
                                                onChange={(e) => {
                                                  let newVal = e.target.value;
                                                  if (isDate) {
                                                    // Convert back to MySQL format: YYYY-MM-DD hh:mm:ss
                                                    newVal = newVal.replace(
                                                      "T",
                                                      " ",
                                                    );
                                                  }
                                                  setEditingCell({
                                                    ...editingCell,
                                                    value: newVal,
                                                  });
                                                }}
                                                onKeyDown={(e) => {
                                                  handleInlineKeyDown(e);
                                                }}
                                                // Remove onBlur for dates because clicking the picker/Now button triggers blur
                                                onBlur={
                                                  isDate
                                                    ? undefined
                                                    : saveInlineEdit
                                                }
                                                autoFocus
                                                step="1"
                                                className="w-full bg-[var(--background)] border border-[var(--primary)] rounded px-2 py-1 text-sm focus:outline-none focus:ring-1 focus:ring-[var(--primary)]"
                                              />
                                              {isDate && (
                                                <>
                                                  <button
                                                    onClick={(e) => {
                                                      e.stopPropagation(); // Prevent row click
                                                      const now = new Date();
                                                      // Construct local YYYY-MM-DD hh:mm:ss
                                                      const localIso = new Date(
                                                        now.getTime() -
                                                          now.getTimezoneOffset() *
                                                            60000,
                                                      )
                                                        .toISOString()
                                                        .slice(0, 19)
                                                        .replace("T", " ");

                                                      setEditingCell({
                                                        ...editingCell,
                                                        value: localIso,
                                                      });
                                                    }}
                                                    className="p-1 text-[var(--muted-foreground)] hover:text-[var(--primary)] bg-[var(--muted)] rounded border border-[var(--border)]"
                                                    title="Set to NOW"
                                                  >
                                                    <Clock size={14} />
                                                  </button>
                                                  <button
                                                    onClick={saveInlineEdit}
                                                    className="p-1 hover:text-green-500 bg-[var(--muted)] rounded border border-[var(--border)]"
                                                    title="Save"
                                                  >
                                                    <ArrowRight size={14} />
                                                  </button>
                                                </>
                                              )}
                                            </>
                                          );
                                        })()}
                                      </div>
                                    ) : (
                                      <div className="flex items-center justify-between group/cell relative min-h-[20px]">
                                        <span
                                          className={
                                            val === null
                                              ? "text-[var(--muted-foreground)] italic"
                                              : ""
                                          }
                                        >
                                          {val === null ? (
                                            "NULL"
                                          ) : val === undefined ? (
                                            <span className="text-red-400 text-[10px]">
                                              (missing)
                                            </span>
                                          ) : (() => {
                                            const type = schemaCol?.type?.toLowerCase() || "";
                                            const isBlob = type.includes("blob") || type.includes("binary") || type.includes("varbinary");
                                            
                                            if (isBlob && val) {
                                              const strVal = String(val);
                                              const isImage = strVal.startsWith("data:image/") || (strVal.length > 20 && /^[A-Za-z0-9+/=]+$/.test(strVal.substring(0, 100)));
                                              
                                              return (
                                                <div className="flex items-center gap-2">
                                                  <div className="flex items-center gap-1.5 px-2 py-0.5 rounded bg-[var(--muted)] text-[10px] text-[var(--muted-foreground)] border border-[var(--border)]">
                                                    <DatabaseIcon size={10} />
                                                    BLOB
                                                  </div>
                                                  {isImage ? (
                                                    <button 
                                                      className="p-1 hover:bg-[var(--primary)]/10 rounded text-[var(--primary)] transition-colors"
                                                      onClick={(e) => {
                                                        e.stopPropagation();
                                                        setResultModal({
                                                          isOpen: true,
                                                          title: `Preview: ${colName}`,
                                                          content: strVal.startsWith("data:image/") ? strVal : `data:image/png;base64,${strVal}`
                                                        });
                                                      }}
                                                      title="Preview Image"
                                                    >
                                                      <Eye size={14} />
                                                    </button>
                                                  ) : (
                                                    <span className="text-[10px] opacity-50 truncate max-w-[100px]">
                                                      {strVal.length} bytes
                                                    </span>
                                                  )}
                                                </div>
                                              );
                                            }
                                            
                                            return String(val);
                                          })()}
                                        </span>
                                        {/* External link icon removed, as value is now directly clickable */}
                                      </div>
                                    )}
                                  </td>
                                );
                              },
                            )}
                          </tr>
                        ))}
                        {filteredRows.length === 0 && (
                          <tr>
                            <td
                              colSpan={
                                 ((searchResults || tableData)?.columns || [])
                                  .length + 1
                              }
                              className="px-4 py-8 text-center text-[var(--muted-foreground)] italic"
                            >
                              {filterText
                                ? "No matching rows"
                                : "No data found"}
                            </td>
                          </tr>
                        )}

                        {/* Pagination / Status */}
                        <tr>
                          <td
                            colSpan={
                              ((searchResults || tableData)?.columns || [])
                                .length + (pkCol ? 2 : 1)
                            }
                            className="px-4 py-2 text-xs text-[var(--muted-foreground)] border-t border-[var(--border)]"
                          >
                            <div className="flex justify-between items-center">
                              <span>
                                Showing {filteredRows.length} of{" "}
                                {tableData?.total || 0} rows
                                {filterText && (
                                  <span className="ml-1 text-blue-400">
                                    (filtered by "{filterText}")
                                  </span>
                                )}
                                {searchResults && (
                                  <span className="ml-2 text-blue-400 font-medium whitespace-nowrap">
                                    (Filtered results)
                                    <button
                                      onClick={clearSearch}
                                      className="ml-2 hover:underline"
                                    >
                                      Clear
                                    </button>
                                  </span>
                                )}
                              </span>
                              <div className="flex items-center gap-2">
                                {!showAll &&
                                  !searchResults &&
                                  (tableData?.total_pages ?? 1) > 1 && (
                                    <>
                                      <Button
                                        variant="secondary"
                                        size="sm"
                                        disabled={page <= 1}
                                        onClick={() => setPage(1)}
                                        className="px-2"
                                      >
                                        First
                                      </Button>
                                      <Button
                                        variant="secondary"
                                        size="sm"
                                        disabled={page <= 1}
                                        onClick={() => setPage((p) => p - 1)}
                                        className="px-2"
                                      >
                                        <ChevronLeft size={14} />
                                      </Button>
                                      <span className="flex items-center gap-1 text-xs">
                                        Page
                                        <input
                                          type="number"
                                          value={page}
                                          onChange={(e) => {
                                            const val = parseInt(
                                              e.target.value,
                                              10,
                                            );
                                            if (
                                              val >= 1 &&
                                              val <=
                                                (tableData?.total_pages || 1)
                                            ) {
                                              setPage(val);
                                            }
                                          }}
                                          className="w-12 text-center bg-[var(--background)] border border-[var(--border)] rounded px-1 py-0.5"
                                          min={1}
                                          max={tableData?.total_pages || 1}
                                        />
                                        of {tableData?.total_pages || 1}
                                      </span>
                                      <Button
                                        variant="secondary"
                                        size="sm"
                                        disabled={
                                          page >= (tableData?.total_pages || 1)
                                        }
                                        onClick={() => setPage((p) => p + 1)}
                                        className="px-2"
                                      >
                                        <ChevronRight size={14} />
                                      </Button>
                                      <Button
                                        variant="secondary"
                                        size="sm"
                                        disabled={
                                          page >= (tableData?.total_pages || 1)
                                        }
                                        onClick={() =>
                                          setPage(tableData?.total_pages || 1)
                                        }
                                        className="px-2"
                                      >
                                        Last
                                      </Button>
                                    </>
                                  )}
                              </div>
                            </div>
                          </td>
                        </tr>
                      </tbody>
                    </table>
                  </div>
                </div>
              )}
            </div>
          )}

          {/* Context: Table, Tab: Insert */}
          {activeTab === "insert" && selectedTable && tableSchema && (
            <div className="max-w-6xl mx-auto mt-8">
              <Card>
                <CardHeader>
                  <CardTitle className="text-lg flex items-center gap-2">
                    <Plus size={18} /> Insert Row
                  </CardTitle>
                  <CardDescription>
                    Insert data into table <strong>{selectedTable}</strong>.
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <DataForm
                    key={`insert-${insertFormKey}`}
                    columns={tableSchema}
                    onSubmit={handleSaveRow}
                    isLoading={executeQueryMutation.isPending}
                  />
                </CardContent>
              </Card>
            </div>
          )}

          {/* Context: Table, Tab: Structure */}
          {activeTab === "structure" && selectedTable && tableSchema && (
            <div className="border border-[var(--border)] rounded-md overflow-hidden bg-[var(--card)]">
              <table className="w-full text-sm text-left">
                <thead className="text-xs text-[var(--muted-foreground)] bg-[var(--muted)]/50 border-b border-[var(--border)]">
                  <tr>
                    <th className="px-4 py-3 font-medium">Name</th>
                    <th className="px-4 py-3 font-medium">Type</th>
                    <th className="px-4 py-3 font-medium">Null</th>
                    <th className="px-4 py-3 font-medium">Default</th>
                    <th className="px-4 py-3 font-medium">Key</th>
                    <th className="px-4 py-3 font-medium">Actions</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border)]">
                  {(tableSchema || []).map((col) => (
                    <tr key={col.name} className="hover:bg-[var(--muted)]/30">
                      <td className="px-4 py-2 font-medium">{col.name}</td>
                      <td className="px-4 py-2 font-mono text-xs">
                        {col.type}
                      </td>
                      <td className="px-4 py-2">
                        {col.nullable ? "Yes" : "No"}
                      </td>
                      <td className="px-4 py-2 text-[var(--muted-foreground)]">
                        {col.default || "NULL"}
                      </td>
                      <td className="px-4 py-2">
                        <Badge variant="secondary" className="text-[10px]">
                          {col.key}
                        </Badge>
                      </td>
                      <td className="px-4 py-2">
                        <div className="flex gap-2">
                          <button className="text-[var(--muted-foreground)] hover:text-[var(--primary)] text-xs underline">
                            Change
                          </button>
                          <button className="text-[var(--muted-foreground)] hover:text-red-400 text-xs underline">
                            Drop
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {/* Context: All, Tab: SQL */}
          {activeTab === "sql" && (
            <div className="flex-1 overflow-hidden">
              <Suspense fallback={LazyFallback}>
                <SQLConsole
                  key={`${activeSourceId}::${selectedDB || ""}`}
                  sourceId={activeSourceId}
                  database={selectedDB || ""}
                />
              </Suspense>
            </div>
          )}

          {/* Context: DB, Tab: Snapshots */}
          {activeTab === "snapshots" && selectedDB && (
            <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
              <Card
                className="col-span-full w-full border-dashed border-2 flex items-center justify-center p-6 cursor-pointer hover:border-[var(--primary)] transition-colors"
                onClick={() =>
                  createSnapshotMutation.mutate({ database: selectedDB })
                }
              >
                <div className="text-center">
                  <div className="mx-auto w-12 h-12 bg-[var(--muted)] rounded-full flex items-center justify-center mb-3">
                    <Camera className="text-[var(--muted-foreground)]" />
                  </div>
                  <p className="font-medium">Create Snapshot</p>
                </div>
              </Card>
              {(currentSnapshotList || []).map((snap) => (
                <Card key={snap.id}>
                  <CardHeader className="pb-2">
                    <CardTitle className="text-base truncate">
                      {snap.filename}
                    </CardTitle>
                    <CardDescription>
                      {formatBytes(snap.size)} • {formatDate(snap.created_at)}
                    </CardDescription>
                  </CardHeader>
                  <CardContent className="flex gap-2">
                    <Button
                      variant="ghost"
                      size="sm"
                      className="w-full"
                      onClick={() =>
                        window.open(
                          `${
                            import.meta.env.VITE_API_URL || ""
                          }/api/db/snapshots/download?id=${encodeURIComponent(snap.filename)}`,
                          "_blank",
                        )
                      }
                    >
                      <FileDown size={14} className="mr-2" /> Download{" "}
                      {snap.table || snap.database}
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      className="w-full"
                      onClick={() =>
                        restoreSnapshotMutation.mutate(snap.filename)
                      }
                    >
                      <RotateCcw size={14} className="mr-2" /> Restore
                    </Button>
                    <Button
                      variant="danger"
                      size="sm"
                      className="w-full"
                      onClick={() =>
                        deleteSnapshotMutation.mutate(snap.filename)
                      }
                    >
                      <Trash2 size={14} className="mr-2" /> Delete
                    </Button>
                  </CardContent>
                </Card>
              ))}
            </div>
          )}

          {/* Context: DB, Tab: Tables (Structure view for DB) */}
          {activeTab === "structure" && selectedDB && !selectedTable && (
            <DatabaseStructure
              database={selectedDB}
              onSelectTable={(table) => {
                setSelectedTable(table);
                // Default to browse or structure? usually structure if clicking from list
                setActiveTab("browse");
              }}
              onDropTable={(table) => {
                if (
                  confirm(
                    `Are you sure you want to DROP table '${table}'? This cannot be undone.`,
                  )
                ) {
                  executeQueryMutation.mutate({
                    database: selectedDB,
                    query: `DROP TABLE ${quoteIdent(activeDriver, table)}`,
                  });
                }
              }}
              onEmptyTable={(table) => {
                if (
                  confirm(
                    `Are you sure you want to TRUNCATE table '${table}'? This will delete all rows.`,
                  )
                ) {
                  executeQueryMutation.mutate({
                    database: selectedDB,
                    query: `TRUNCATE TABLE ${quoteIdent(activeDriver, table)}`,
                  });
                }
              }}
              onBulkDrop={handleBulkDropTables}
              onBulkEmpty={handleBulkEmptyTables}
              onBulkAction={handleBulkTableAction}
              onAlterTable={(table) => setAlteringTable(table)}
            />
          )}

          {/* Alter Table Modal (Global) */}
          {alteringTable && selectedDB && (
            <div className="fixed inset-0 z-[100] flex items-center justify-center p-4 bg-black/50 backdrop-blur-sm">
              <div className="w-full max-w-6xl max-h-[90vh] overflow-y-auto rounded-lg shadow-2xl">
                <Suspense fallback={LazyFallback}>
                  <AlterTableDesigner
                    database={selectedDB}
                    table={alteringTable}
                    onCancel={() => setAlteringTable(null)}
                    onSave={(sql) => {
                      executeQueryMutation.mutate(
                        { database: selectedDB, query: sql },
                        {
                          onSuccess: () => {
                            setAlteringTable(null);
                          },
                        }
                      );
                    }}
                    isLoading={executeQueryMutation.isPending}
                  />
                </Suspense>
              </div>
            </div>
          )}

          {/* Context: Edit */}
          {activeTab === "edit" && selectedTable && tableSchema && (
            <div className="max-w-4xl mx-auto">
              <Card>
                <CardHeader>
                  <CardTitle>Edit Row</CardTitle>
                  <CardDescription>
                    Editing row in table <strong>{selectedTable}</strong>
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <DataForm
                    key={editingRow ? `edit-${getValue(editingRow, pkCol || "")}` : 'edit-none'}
                    columns={tableSchema}
                    initialData={editingRow || undefined}
                    onSubmit={handleSaveRow}
                    isLoading={executeQueryMutation.isPending}
                  />
                </CardContent>
              </Card>
            </div>
          )}

          {/* Context: Import */}
          {activeTab === "import" && selectedDB && (
            <div className="w-full mt-4 px-4 pb-12 space-y-6">
              <div className="flex items-center justify-center">
                <div className="inline-flex rounded-lg border border-[var(--border)] bg-[var(--card)] p-1 gap-1">
                  <Button
                    size="sm"
                    variant={importMode === "sql" ? "primary" : "ghost"}
                    onClick={() => setImportMode("sql")}
                  >
                    SQL Dump (.sql / .sql.gz)
                  </Button>
                  <Button
                    size="sm"
                    variant={importMode === "data" ? "primary" : "ghost"}
                    onClick={() => setImportMode("data")}
                  >
                    CSV / JSON Table Import
                  </Button>
                </div>
              </div>

              <Suspense fallback={LazyFallback}>
                {importMode === "sql" ? (
                  <SQLImporter
                    database={selectedDB}
                    serverLabel={activeSource?.name || dbStatus?.host}
                    onSuccessViewTables={() => {
                      setSelectedTable(null);
                      setActiveTab("structure");
                    }}
                  />
                ) : (
                  <SmartImporter database={selectedDB} />
                )}
              </Suspense>
            </div>
          )}

          {/* Context: DB, Tab: Architect */}
          {activeTab === "architect" && selectedDB && (
            <div className="h-full min-h-[700px]">
              <Suspense fallback={LazyFallback}>
                <SchemaCanvas
                  database={selectedDB}
                  onCreateTable={() => setActiveTab("create-table")}
                />
              </Suspense>
            </div>
          )}

          {/* Operations Context: Database */}
          {activeTab === "operations" && selectedDB && !selectedTable && (
            <Suspense fallback={LazyFallback}>
              <DatabaseOperations
                database={selectedDB}
                onSelectDb={handleSelectDb}
                onSelectTable={setSelectedTable}
                onNavigateToRecord={handleNavigateToRecord}
                onCreateTable={() => setActiveTab("create-table")}
                onOpenSnapshots={() => setActiveTab("snapshots")}
                onOpenSchemaMap={() => setActiveTab("architect")}
              />
            </Suspense>
          )}

          {/* Operations Context: Table */}
          {activeTab === "operations" && selectedDB && selectedTable && (
            <div className="space-y-6 w-full mt-6 px-6 pb-12">
              <Card>
                <CardHeader>
                  <CardTitle className="text-lg flex items-center gap-2">
                    <Settings size={18} /> Table Options
                  </CardTitle>
                </CardHeader>
                <CardContent className="space-y-4">
                  <div className="space-y-2">
                    <Label>Rename table to:</Label>
                    <div className="flex gap-2">
                      <Input
                        defaultValue={selectedTable}
                        id="rename-table-input"
                      />
                      <Button
                        onClick={() => {
                          const newName = (
                            document.getElementById(
                              "rename-table-input",
                            ) as HTMLInputElement
                          ).value;
                          if (newName && newName !== selectedTable) {
                            executeQueryMutation.mutate(
                              {
                                database: selectedDB!,
                                query:
                                  activeDriver === "postgres"
                                    ? `ALTER TABLE ${qi(selectedTable!)} RENAME TO ${qi(newName)}`
                                    : `RENAME TABLE ${qi(selectedTable!)} TO ${qi(newName)}`,
                              },
                              {
                                onSuccess: () => {
                                  setSelectedTable(newName);
                                },
                              },
                            );
                          }
                        }}
                      >
                        Go
                      </Button>
                    </div>
                  </div>

                  <div className="space-y-2 pt-4 border-t border-[var(--border)]">
                    <Label>Copy table to (database.table):</Label>
                    <div className="flex gap-2">
                      <Input
                        key={selectedTable}
                        placeholder={`${selectedTable}_copy`}
                        id="copy-table-input"
                      />
                      <Button
                        variant="secondary"
                        onClick={() => {
                          const newName = (
                            document.getElementById(
                              "copy-table-input",
                            ) as HTMLInputElement
                          ).value.trim();
                          if (newName) {
                            const targetExpr = newName.includes(".")
                              ? newName
                                  .split(".")
                                  .map((part) => qi(part.trim()))
                                  .join(".")
                              : qi(newName);
                            executeQueryMutation.mutate(
                              {
                                database: selectedDB!,
                                query:
                                  activeDriver === "postgres"
                                    ? `CREATE TABLE ${targetExpr} (LIKE ${qi(selectedTable!)} INCLUDING ALL); INSERT INTO ${targetExpr} SELECT * FROM ${qi(selectedTable!)};`
                                    : `CREATE TABLE ${targetExpr} LIKE ${qi(selectedTable!)}; INSERT INTO ${targetExpr} SELECT * FROM ${qi(selectedTable!)};`,
                              },
                              {
                                onSuccess: () => alert("Table copied!"),
                              },
                            );
                          }
                        }}
                      >
                        Copy
                      </Button>
                    </div>
                  </div>
                </CardContent>
              </Card>

              <Card className="border-red-500/25 bg-red-500/[0.04]">
                <CardHeader className="pb-3">
                  <CardTitle className="text-base font-semibold text-red-500 dark:text-red-400 flex items-center gap-2">
                    <Trash2 size={17} /> Table Maintenance
                  </CardTitle>
                  <p className="text-xs text-[var(--muted-foreground)]">
                    Destructive actions for <span className="font-mono text-[var(--foreground)]/80">{selectedTable}</span>
                  </p>
                </CardHeader>
                <CardContent className="space-y-2.5">
                  <div className="flex flex-wrap justify-between items-center gap-3 p-3.5 rounded-lg border border-red-500/20 bg-[var(--card)] hover:border-red-500/35 transition-colors">
                    <div className="min-w-0 space-y-0.5">
                      <div className="text-sm font-medium text-[var(--foreground)]">
                        Empty the table <span className="font-mono text-xs text-red-400">(TRUNCATE)</span>
                      </div>
                      <p className="text-xs text-[var(--muted-foreground)]">
                        Delete all rows while keeping the table structure intact.
                      </p>
                    </div>
                    <Button
                      variant="danger"
                      size="sm"
                      className="min-w-[92px] justify-center shrink-0"
                      onClick={handleTruncateTable}
                    >
                      Truncate
                    </Button>
                  </div>
                  <div className="flex flex-wrap justify-between items-center gap-3 p-3.5 rounded-lg border border-red-500/20 bg-[var(--card)] hover:border-red-500/35 transition-colors">
                    <div className="min-w-0 space-y-0.5">
                      <div className="text-sm font-medium text-[var(--foreground)]">
                        Delete the table <span className="font-mono text-xs text-red-400">(DROP)</span>
                      </div>
                      <p className="text-xs text-[var(--muted-foreground)]">
                        Permanently remove this table and all its data. This cannot be undone.
                      </p>
                    </div>
                    <Button
                      variant="danger"
                      size="sm"
                      className="min-w-[92px] justify-center shrink-0"
                      onClick={handleDropTable}
                    >
                      Drop
                    </Button>
                  </div>
                </CardContent>
              </Card>
            </div>
          )}

          {/* SQL Console - Server Level */}
          {activeTab === "create-table" && selectedDB && (
            <div className="p-6">
              <Suspense fallback={LazyFallback}>
                <TableCreator
                  database={selectedDB}
                  onCancel={() => setActiveTab("structure")}
                  onSave={handleCreateTable}
                  isLoading={executeQueryMutation.isPending}
                />
              </Suspense>
            </div>
          )}


          {/* Context: Databases Management */}
          {activeTab === "databases" && (
            <div className="w-full mt-6 px-6 pb-12 space-y-8">
              {/* Discovered Database Servers quick switcher */}
              {sources.length > 1 && (
                <div>
                  <div className="flex items-center justify-between mb-3">
                    <h3 className="text-sm font-semibold text-[var(--muted-foreground)] uppercase tracking-wider flex items-center gap-2">
                      <Boxes size={15} className="text-[var(--primary)]" />
                      Database Servers ({runningSources.length} active
                      {stoppedDockerCount > 0 ? `, ${stoppedDockerCount} stopped` : ""})
                    </h3>
                    <div className="flex items-center gap-2">
                      {stoppedDockerCount > 0 && (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => setShowStoppedServers((v) => !v)}
                        >
                          {showStoppedServers
                            ? "Hide stopped"
                            : `Show stopped (${stoppedDockerCount})`}
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => refetchSources()}
                        disabled={fetchingSources}
                      >
                        <RefreshCw size={13} className={`mr-1.5 ${fetchingSources ? "animate-spin" : ""}`} />
                        Scan Docker
                      </Button>
                    </div>
                  </div>
                  <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-3">
                    {visibleSources.map((src) => {
                      const isStopped = src.type === "docker" && src.status !== "running";
                      return (
                        <button
                          key={src.id}
                          type="button"
                          disabled={isStopped || setTargetMutation.isPending}
                          onClick={() => handleSelectTarget(src)}
                          className={`text-left p-3 rounded-lg border transition-all ${
                            src.is_active
                              ? "border-[var(--primary)] bg-[var(--primary)]/10"
                              : "border-[var(--border)] bg-[var(--card)] hover:border-[var(--primary)]/60"
                          } ${isStopped ? "opacity-50 cursor-not-allowed" : "cursor-pointer"}`}
                        >
                          <div className="flex items-center justify-between gap-2 mb-1">
                            <span className="font-medium text-sm truncate" title={src.name}>
                              {src.name}
                            </span>
                            <span
                              className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded shrink-0 ${
                                src.is_active
                                  ? "bg-[var(--primary)] text-white"
                                  : isStopped
                                    ? "bg-red-500/15 text-red-400"
                                    : "bg-emerald-500/15 text-emerald-400"
                              }`}
                            >
                              {src.is_active ? "Active" : isStopped ? "Stopped" : "Running"}
                            </span>
                          </div>
                          <div className="text-xs text-[var(--muted-foreground)] font-mono truncate">
                            {src.driver.toUpperCase()} · {src.host}:{src.port}
                          </div>
                          {src.database && (
                            <div className="text-[11px] text-[var(--muted-foreground)] mt-1 truncate">
                              DB: {src.database}
                            </div>
                          )}
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              <div>
                <div className="flex flex-wrap justify-between items-center gap-3 mb-6">
                  <div>
                    <h2 className="text-xl font-semibold">
                      {isShowingAllServers
                        ? `All Databases (${displayedDatabases.length})`
                        : `Databases${activeSource ? ` — ${activeSource.name}` : ""}`}
                    </h2>
                    {isShowingAllServers ? (
                      <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
                        Aggregated across {runningSources.length} active database server
                        {runningSources.length === 1 ? "" : "s"}
                      </p>
                    ) : (
                      dbStatus?.host && (
                        <p className="text-xs text-[var(--muted-foreground)] font-mono mt-0.5">
                          {dbStatus.user || "root"}@{dbStatus.host}:{dbStatus.port} ({dbStatus.driver})
                        </p>
                      )
                    )}
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {catalogDatabases.length > 0 && sources.length > 1 && (
                      <div className="inline-flex rounded-md border border-[var(--border)] bg-[var(--card)] p-0.5 text-xs">
                        <button
                          type="button"
                          onClick={() => setServerFilter("all")}
                          className={`px-2.5 py-1 rounded transition-colors ${
                            serverFilter === "all"
                              ? "bg-[var(--primary)] text-white font-medium"
                              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                          }`}
                        >
                          All Servers ({catalogDatabases.length})
                        </button>
                        <button
                          type="button"
                          onClick={() => setServerFilter("active")}
                          className={`px-2.5 py-1 rounded transition-colors ${
                            serverFilter === "active"
                              ? "bg-[var(--primary)] text-white font-medium"
                              : "text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                          }`}
                        >
                          Active Only
                        </button>
                      </div>
                    )}
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => {
                        refetchStatus();
                        refetchDatabases();
                        refetchCatalog();
                      }}
                    >
                      <RefreshCw size={14} className="mr-1.5" /> Refresh
                    </Button>
                    <Button
                      onClick={() => setIsCreateModalOpen(true)}
                      disabled={dbStatus?.connected === false}
                    >
                      <Plus size={16} className="mr-2" /> Create Database
                    </Button>
                  </div>
                </div>

                {isLoadingDatabaseCards && (
                  <div className="flex items-center justify-center py-12 text-sm text-[var(--muted-foreground)] gap-2">
                    <RefreshCw size={16} className="animate-spin" />
                    <span>Loading databases...</span>
                  </div>
                )}

                {!isLoadingDatabaseCards &&
                  !isShowingAllServers &&
                  (isDatabasesError || dbStatus?.connected === false) && (
                    <Card className="border-red-500/30 bg-red-500/5">
                      <CardContent className="p-6 flex flex-col sm:flex-row sm:items-center justify-between gap-4">
                        <div>
                          <h3 className="text-sm font-semibold text-red-400 mb-1">
                            Unable to connect to {activeSource?.name || "database server"}
                          </h3>
                          <p className="text-xs text-[var(--muted-foreground)] font-mono break-all">
                            {databasesError instanceof Error
                              ? databasesError.message
                              : dbStatus?.error || "Database server unreachable"}
                          </p>
                        </div>
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => {
                            refetchStatus();
                            refetchDatabases();
                            refetchCatalog();
                          }}
                        >
                          <RefreshCw size={14} className="mr-1.5" /> Retry
                        </Button>
                      </CardContent>
                    </Card>
                  )}

                {!isLoadingDatabaseCards &&
                  (isShowingAllServers || (!isDatabasesError && dbStatus?.connected !== false)) &&
                  displayedDatabases.length === 0 && (
                    <Card>
                      <CardContent className="py-12 text-center">
                        <DatabaseIcon
                          size={32}
                          className="mx-auto mb-3 text-[var(--muted-foreground)] opacity-60"
                        />
                        <p className="text-sm font-medium mb-1">
                          No user databases found
                        </p>
                        <p className="text-xs text-[var(--muted-foreground)] mb-4">
                          System catalogs are hidden automatically. Create a new database or switch to another Docker server above.
                        </p>
                        <Button size="sm" onClick={() => setIsCreateModalOpen(true)}>
                          <Plus size={14} className="mr-1.5" /> Create Database
                        </Button>
                      </CardContent>
                    </Card>
                  )}

                {!isLoadingDatabaseCards &&
                  (isShowingAllServers || !isDatabasesError) &&
                  displayedDatabases.length > 0 && (
                    <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
                      {displayedDatabases.map((db) => (
                        <Card
                          key={`${db.source_id}::${db.name}`}
                          className="hover:border-[var(--primary)] transition-colors"
                        >
                          <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2 gap-2">
                            <CardTitle className="text-base font-medium truncate" title={db.name}>
                              {db.name}
                            </CardTitle>
                            <DatabaseIcon
                              size={16}
                              className={
                                db.driver === "postgres"
                                  ? "text-indigo-400 shrink-0"
                                  : "text-blue-400 shrink-0"
                              }
                            />
                          </CardHeader>
                          <CardContent>
                            <div className="flex items-center justify-between gap-2 text-xs text-[var(--muted-foreground)] mb-4">
                              <span>{db.tables ?? 0} tables</span>
                              <span
                                className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded bg-[var(--muted)]/60 font-mono text-[10px] truncate max-w-[65%]"
                                title={`${db.source_name} (${db.driver.toUpperCase()})`}
                              >
                                {db.source_name}
                              </span>
                            </div>
                            <div className="flex gap-2">
                              <Button
                                variant="secondary"
                                size="sm"
                                className="w-full"
                                disabled={setTargetMutation.isPending}
                                onClick={() => handleSelectDb(db.name, db.source_id)}
                              >
                                Manage
                              </Button>
                              <Button
                                variant="danger"
                                size="sm"
                                disabled={setTargetMutation.isPending}
                                onClick={() => handleDeleteDatabase(db.name, db.source_id)}
                              >
                                <Trash2 size={14} />
                              </Button>
                            </div>
                          </CardContent>
                        </Card>
                      ))}
                    </div>
                  )}
              </div>
            </div>
          )}

          {/* Placeholders */}
          {/* Context: Table, Tab: Search */}
          {activeTab === "search" && selectedTable && tableSchema && (
            <div className="max-w-6xl mx-auto mt-8">
              <Card>
                <CardHeader>
                  <CardTitle className="text-lg flex items-center gap-2">
                    <Search size={18} /> Search Table
                  </CardTitle>
                  <CardDescription>
                    Filter results from <strong>{selectedTable}</strong> using
                    column criteria.
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <div className="border border-[var(--border)] rounded-md overflow-hidden mb-6">
                    <table className="w-full text-sm text-left">
                      <thead className="bg-[var(--muted)]/50 border-b border-[var(--border)] text-xs uppercase text-[var(--muted-foreground)]">
                        <tr>
                          <th className="px-4 py-3 font-medium w-1/4">
                            Column
                          </th>
                          <th className="px-4 py-3 font-medium w-1/6">Type</th>
                          <th className="px-4 py-3 font-medium w-1/4">
                            Operator
                          </th>
                          <th className="px-4 py-3 font-medium">Value</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--border)] bg-[var(--card)]">
                        {tableSchema.map((col) => (
                          <tr
                            key={col.name}
                            className="hover:bg-[var(--muted)]/20"
                          >
                            <td className="px-4 py-3">
                              <div className="font-medium">{col.name}</div>
                            </td>
                            <td className="px-4 py-3 text-xs font-mono text-[var(--muted-foreground)]">
                              {col.type}
                            </td>
                            <td className="px-4 py-3">
                              <select
                                className="w-full h-8 px-2 bg-[var(--card)] border border-[var(--border)] rounded text-sm focus:outline-none focus:ring-1 focus:ring-[var(--primary)] text-[var(--foreground)]"
                                value={
                                  searchCriteria[col.name]?.operator || "="
                                }
                                onChange={(e) =>
                                  setSearchCriteria((prev) => ({
                                    ...prev,
                                    [col.name]: {
                                      ...prev[col.name],
                                      operator: e.target.value,
                                    },
                                  }))
                                }
                              >
                                <option
                                  value="="
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  =
                                </option>
                                <option
                                  value="!="
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  !=
                                </option>
                                <option
                                  value="LIKE"
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  LIKE
                                </option>
                                <option
                                  value="LIKE %...%"
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  LIKE %...%
                                </option>
                                <option
                                  value=">"
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  &gt;
                                </option>
                                <option
                                  value="<"
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  &lt;
                                </option>
                                <option
                                  value=">="
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  &gt;=
                                </option>
                                <option
                                  value="<="
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  &lt;=
                                </option>
                                <option
                                  value="IS NULL"
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  IS NULL
                                </option>
                                <option
                                  value="IS NOT NULL"
                                  className="bg-[var(--card)] text-[var(--foreground)]"
                                >
                                  IS NOT NULL
                                </option>
                              </select>
                            </td>
                            <td className="px-4 py-3">
                              <Input
                                type={
                                  col.type.toLowerCase().includes("int")
                                    ? "number"
                                    : "text"
                                }
                                placeholder="Search value..."
                                className="h-8 text-sm"
                                disabled={searchCriteria[
                                  col.name
                                ]?.operator?.includes("NULL")}
                                value={searchCriteria[col.name]?.value || ""}
                                onChange={(e) =>
                                  setSearchCriteria((prev) => ({
                                    ...prev,
                                    [col.name]: {
                                      ...prev[col.name],
                                      value: e.target.value,
                                      operator: prev[col.name]?.operator || "=",
                                    },
                                  }))
                                }
                              />
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>

                  <div className="flex justify-end gap-3">
                    <Button
                      variant="ghost"
                      onClick={() => {
                        clearSearch();
                        setActiveTab("browse");
                      }}
                    >
                      Reset
                    </Button>
                    <Button
                      onClick={handleSearch}
                      loading={isSearching}
                      className="gap-2"
                    >
                      <Search size={16} /> Search
                    </Button>
                  </div>
                </CardContent>
              </Card>
            </div>
          )}

          {/* Context: Export */}
          {activeTab === "export" && selectedDB && (
            <div className="w-full mt-8">
              <div className="grid grid-cols-1 md:grid-cols-2 gap-6 mb-8">
                <Card
                  className="hover:border-[var(--primary)] transition-colors cursor-pointer"
                  onClick={() =>
                    createSnapshotMutation.mutate({ database: selectedDB })
                  }
                >
                  <CardHeader>
                    <div className="w-10 h-10 rounded-full bg-[var(--primary)]/10 flex items-center justify-center text-[var(--primary)] mb-2">
                      <DatabaseIcon size={20} />
                    </div>
                    <CardTitle className="text-lg">Database Snapshot</CardTitle>
                    <CardDescription>
                      Export the entire <strong>{selectedDB}</strong> database
                      structure and data.
                    </CardDescription>
                  </CardHeader>
                  <CardContent>
                    <Button
                      variant="secondary"
                      className="w-full"
                      loading={
                        createSnapshotMutation.isPending && !selectedTable
                      }
                    >
                      Create Full Backup
                    </Button>
                  </CardContent>
                </Card>

                {selectedTable && (
                  <Card
                    className="hover:border-[var(--primary)] transition-colors cursor-pointer"
                    onClick={() =>
                      createSnapshotMutation.mutate({
                        database: selectedDB,
                        table: selectedTable,
                      })
                    }
                  >
                    <CardHeader>
                      <div className="w-10 h-10 rounded-full bg-[var(--secondary)]/10 flex items-center justify-center text-[var(--secondary)] mb-2">
                        <TableIcon size={20} />
                      </div>
                      <CardTitle className="text-lg">Table Export</CardTitle>
                      <CardDescription>
                        Export only the <strong>{selectedTable}</strong> table
                        from {selectedDB}.
                      </CardDescription>
                    </CardHeader>
                    <CardContent>
                      <Button
                        variant="secondary"
                        className="w-full"
                        loading={
                          createSnapshotMutation.isPending && !!selectedTable
                        }
                      >
                        Export Table
                      </Button>
                    </CardContent>
                  </Card>
                )}
              </div>

              <Card>
                <CardHeader>
                  <CardTitle className="flex items-center gap-2">
                    <HistoryIcon size={18} /> Recent Exports
                  </CardTitle>
                  <CardDescription>
                    Manage and download your database snapshots.
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <div className="border border-[var(--border)] rounded-md overflow-hidden">
                    <table className="w-full text-sm text-left">
                      <thead className="bg-[var(--muted)]/50 border-b border-[var(--border)] text-xs uppercase text-[var(--muted-foreground)]">
                        <tr>
                          <th className="px-4 py-3 font-medium">Filename</th>
                          <th className="px-4 py-3 font-medium">Size</th>
                          <th className="px-4 py-3 font-medium">Created</th>
                          <th className="px-4 py-3 font-medium text-right">
                            Actions
                          </th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-[var(--border)] bg-[var(--card)]">
                        {!snapshots ||
                        snapshots.filter((s) => s.database === selectedDB)
                          .length === 0 ? (
                          <tr>
                            <td
                              colSpan={4}
                              className="px-4 py-8 text-center text-[var(--muted-foreground)] italic"
                            >
                              No snapshots found for this database.
                            </td>
                          </tr>
                        ) : (
                          snapshots
                            .filter((s) => s.database === selectedDB)
                            .map((s) => (
                              <tr
                                key={s.id}
                                className="hover:bg-[var(--muted)]/10 transition-colors"
                              >
                                <td className="px-4 py-3 font-mono text-xs">
                                  {s.filename}
                                </td>
                                <td className="px-4 py-3 text-xs text-[var(--muted-foreground)]">
                                  {(s.size / 1024).toFixed(1)} KB
                                </td>
                                <td className="px-4 py-3 text-xs text-[var(--muted-foreground)]">
                                  {new Date(s.created_at).toLocaleString()}
                                </td>
                                <td className="px-4 py-3 text-right">
                                  <div className="flex justify-end gap-1">
                                    <Button
                                      variant="ghost"
                                      size="sm"
                                      className="h-8 w-8 p-0"
                                      title={`Download ${
                                        s.table
                                          ? `${s.database}.${s.table}`
                                          : s.database
                                      }`}
                                      onClick={() =>
                                        window.open(
                                          `/api/db/snapshots/download?id=${s.id}`,
                                        )
                                      }
                                    >
                                      <DownloadIcon size={14} />
                                    </Button>
                                    <Button
                                      variant="ghost"
                                      size="sm"
                                      className="h-8 w-8 p-0 text-[var(--secondary)]"
                                      title="Restore"
                                      onClick={() => {
                                        if (
                                          confirm(
                                            "Restore this snapshot? Current database data will be overwritten!",
                                          )
                                        ) {
                                          restoreSnapshotMutation.mutate(s.id);
                                        }
                                      }}
                                    >
                                      <RotateCcw size={14} />
                                    </Button>
                                    <Button
                                      variant="ghost"
                                      size="sm"
                                      className="h-8 w-8 p-0 text-red-500"
                                      title="Delete"
                                      onClick={() => {
                                        if (confirm("Delete this snapshot?")) {
                                          deleteSnapshotMutation.mutate(s.id);
                                        }
                                      }}
                                    >
                                      <Trash2 size={14} />
                                    </Button>
                                  </div>
                                </td>
                              </tr>
                            ))
                        )}
                      </tbody>
                    </table>
                  </div>
                </CardContent>
              </Card>
            </div>
          )}

          {/* Context: Other Tabs Placeholders */}
          {activeTab === "triggers" && selectedTable && (
            <div className="space-y-4">
              <Card>
                <CardHeader className="flex flex-row items-center justify-between">
                  <div>
                    <CardTitle className="text-lg flex items-center gap-2">
                      <Zap size={18} /> Triggers
                    </CardTitle>
                    <CardDescription>
                      Triggers for table <strong>{selectedTable}</strong>
                    </CardDescription>
                  </div>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="primary"
                      size="sm"
                      onClick={() => {
                        setNewTriggerName(`${selectedTable}_before_insert`);
                        setNewTriggerTiming("BEFORE");
                        setNewTriggerEvent("INSERT");
                        setNewTriggerBody(
                          activeDriver === "postgres"
                            ? "RETURN NEW;"
                            : "SET NEW.updated_at = NOW();",
                        );
                        setShowCreateTriggerModal(true);
                      }}
                    >
                      <Plus size={14} />
                      New Trigger
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={loadTriggers}
                      disabled={loadingTriggers}
                    >
                      <RefreshCw
                        size={14}
                        className={loadingTriggers ? "animate-spin" : ""}
                      />
                      Refresh
                    </Button>
                  </div>
                </CardHeader>
                <CardContent>
                  {loadingTriggers ? (
                    <div className="flex justify-center py-10">
                      <RefreshCw className="animate-spin text-[var(--muted-foreground)]" />
                    </div>
                  ) : triggersError ? (
                    <div className="rounded-lg border border-red-500/30 bg-red-500/10 px-4 py-3 text-sm text-red-500 dark:text-red-400">
                      {triggersError}
                    </div>
                  ) : triggers.length === 0 ? (
                    <div className="text-center py-12 text-[var(--muted-foreground)]">
                      No triggers found for this table
                    </div>
                  ) : (
                    <div className="border border-[var(--border)] rounded-md overflow-hidden">
                      <table className="w-full text-sm text-left">
                        <thead className="text-xs text-[var(--muted-foreground)] uppercase bg-[var(--muted)]/50 border-b border-[var(--border)]">
                          <tr>
                            <th className="px-4 py-3 font-medium">Name</th>
                            <th className="px-4 py-3 font-medium">Event</th>
                            <th className="px-4 py-3 font-medium">Timing</th>
                            <th className="px-4 py-3 font-medium">Table</th>
                            <th className="px-4 py-3 font-medium">Statement</th>
                            <th className="px-4 py-3 font-medium w-24">
                              Actions
                            </th>
                          </tr>
                        </thead>
                        <tbody className="divide-y divide-[var(--border)]">
                          {triggers.map((trigger: Record<string, unknown>, idx: number) => (
                            <tr
                              key={idx}
                              className="hover:bg-[var(--muted)]/30"
                            >
                              <td className="px-4 py-3 font-medium">
                                {String(trigger.Trigger)}
                              </td>
                              <td className="px-4 py-3">
                                <Badge variant="secondary">
                                  {String(trigger.Event)}
                                </Badge>
                              </td>
                              <td className="px-4 py-3">
                                <Badge
                                  variant={
                                    trigger.Timing === "BEFORE"
                                      ? "secondary"
                                      : "outline"
                                  }
                                >
                                  {String(trigger.Timing)}
                                </Badge>
                              </td>
                              <td className="px-4 py-3">{String(trigger.Table)}</td>
                              <td className="px-4 py-3 max-w-[300px] truncate font-mono text-xs">
                                {String(trigger.Statement)}
                              </td>
                              <td className="px-4 py-3">
                                <div className="flex items-center gap-1.5">
                                  <Button
                                    variant="ghost"
                                    size="sm"
                                    title="View full statement"
                                    onClick={() =>
                                      setResultModal({
                                        isOpen: true,
                                        title: `Trigger: ${String(trigger.Trigger)}`,
                                        content: String(trigger.Statement || ""),
                                      })
                                    }
                                  >
                                    <Eye size={14} />
                                  </Button>
                                  <Button
                                    variant="danger"
                                    size="sm"
                                    onClick={() =>
                                      handleDropTrigger(String(trigger.Trigger))
                                    }
                                    disabled={executeQueryMutation.isPending}
                                  >
                                    <Trash2 size={14} />
                                    Drop
                                  </Button>
                                </div>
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
          )}
        </div>
      </div>

      {/* Create Trigger Modal */}
      <Modal
        isOpen={showCreateTriggerModal}
        onClose={() => !creatingTrigger && setShowCreateTriggerModal(false)}
        title={`Create Trigger on ${selectedTable || ""}`}
        size="lg"
      >
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <div className="sm:col-span-3 space-y-1">
              <Label>Trigger Name</Label>
              <Input
                value={newTriggerName}
                onChange={(e) => setNewTriggerName(e.target.value)}
                placeholder={`${selectedTable || "table"}_before_insert`}
              />
            </div>
            <div className="space-y-1">
              <Label>Timing</Label>
              <select
                value={newTriggerTiming}
                onChange={(e) => setNewTriggerTiming(e.target.value as "BEFORE" | "AFTER")}
                className="w-full rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 py-2 text-sm text-[var(--foreground)]"
              >
                <option value="BEFORE">BEFORE</option>
                <option value="AFTER">AFTER</option>
              </select>
            </div>
            <div className="space-y-1">
              <Label>Event</Label>
              <select
                value={newTriggerEvent}
                onChange={(e) => setNewTriggerEvent(e.target.value as "INSERT" | "UPDATE" | "DELETE")}
                className="w-full rounded-md border border-[var(--border)] bg-[var(--card)] px-2.5 py-2 text-sm text-[var(--foreground)]"
              >
                <option value="INSERT">INSERT</option>
                <option value="UPDATE">UPDATE</option>
                <option value="DELETE">DELETE</option>
              </select>
            </div>
            <div className="space-y-1">
              <Label>Engine</Label>
              <div className="rounded-md border border-[var(--border)] bg-[var(--muted)]/40 px-2.5 py-2 text-sm text-[var(--muted-foreground)] font-mono">
                {activeDriver === "postgres" ? "PostgreSQL" : "MySQL / MariaDB"}
              </div>
            </div>
          </div>

          <div className="space-y-1">
            <Label>
              {activeDriver === "postgres"
                ? "PL/pgSQL Body (or EXECUTE FUNCTION existing_fn())"
                : "SQL Body (inside BEGIN … END)"}
            </Label>
            <textarea
              rows={4}
              value={newTriggerBody}
              onChange={(e) => setNewTriggerBody(e.target.value)}
              placeholder={
                activeDriver === "postgres"
                  ? "NEW.updated_at := NOW();\nRETURN NEW;"
                  : "SET NEW.updated_at = NOW();"
              }
              className="w-full rounded-md border border-[var(--border)] bg-[var(--card)] p-2.5 font-mono text-xs text-[var(--foreground)] focus:border-[var(--primary)]/60 focus:outline-none"
            />
          </div>

          <div className="space-y-1">
            <Label>Generated SQL Preview</Label>
            <pre className="max-h-40 overflow-auto rounded-md border border-[var(--border)] bg-[var(--muted)]/30 p-2.5 font-mono text-xs text-[var(--foreground)] whitespace-pre-wrap">
              {buildCreateTriggerSQL()}
            </pre>
          </div>

          <div className="flex justify-end gap-2">
            <Button
              variant="ghost"
              disabled={creatingTrigger}
              onClick={() => setShowCreateTriggerModal(false)}
            >
              Cancel
            </Button>
            <Button
              variant="primary"
              loading={creatingTrigger}
              onClick={() => void handleCreateTrigger()}
            >
              <Zap size={14} />
              Create Trigger
            </Button>
          </div>
        </div>
      </Modal>

      {/* Explain SQL Modal */}
      {showExplainModal && (
        <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
          <div className="bg-[var(--card)] rounded-lg shadow-xl max-w-2xl w-full m-4 max-h-[80vh] overflow-hidden">
            <div className="flex items-center justify-between p-4 border-b border-[var(--border)]">
              <h3 className="font-semibold">Explain SQL</h3>
              <button
                onClick={() => setShowExplainModal(false)}
                className="text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              >
                <X size={18} />
              </button>
            </div>
            <div className="p-4 overflow-auto max-h-[60vh]">
              <div className="mb-3 p-2 bg-[var(--muted)]/50 rounded font-mono text-sm">
                {currentQuery}
              </div>
              {explainData?.rows && explainData.rows.length > 0 ? (
                <table className="w-full text-sm">
                  <thead>
                    <tr className="border-b border-[var(--border)]">
                      {(explainData as any).columns?.map((col: string) => (
                        <th key={col} className="px-2 py-1 text-left text-xs">
                          {col}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {(explainData.rows as any[]).map((row: any, i: number) => (
                      <tr key={i} className="border-b border-[var(--border)]">
                        {(explainData as any).columns?.map((col: string) => (
                          <td key={col} className="px-2 py-1 text-xs">
                            {String(row[col] ?? "-")}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              ) : (
                <p className="text-[var(--muted-foreground)]">
                  No EXPLAIN data available
                </p>
              )}
            </div>
          </div>
        </div>
      )}

      {/* Create PHP Code Modal */}
      {showPhpModal && (
        <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
          <div className="bg-[var(--card)] rounded-lg shadow-xl max-w-2xl w-full m-4 max-h-[80vh] overflow-hidden">
            <div className="flex items-center justify-between p-4 border-b border-[var(--border)]">
              <h3 className="font-semibold">PHP Code</h3>
              <button
                onClick={() => setShowPhpModal(false)}
                className="text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
              >
                <X size={18} />
              </button>
            </div>
            <div className="p-4 overflow-auto max-h-[60vh]">
              <div className="flex justify-end mb-2">
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => copyToClipboard(generatePhpCode())}
                  className="gap-1"
                >
                  <Copy size={14} /> Copy
                </Button>
              </div>
              <pre className="bg-[var(--muted)]/50 p-4 rounded text-sm font-mono overflow-x-auto whitespace-pre-wrap">
                {generatePhpCode()}
              </pre>
            </div>
          </div>
        </div>
      )}

      {/* Result Modal for bulk actions */}
      <Modal
        isOpen={resultModal.isOpen}
        onClose={() =>
          setResultModal({ isOpen: false, title: "", content: "" })
        }
        title={resultModal.title}
        footer={
          <div className="flex gap-2">
            {!resultModal.content.startsWith("data:image/") ? (
              <>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => {
                    navigator.clipboard.writeText(resultModal.content);
                    alert("Copied to clipboard!");
                  }}
                  className="gap-1"
                >
                  <Copy size={14} /> Copy to Clipboard
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => {
                    const element = document.createElement("a");
                    const file = new Blob([resultModal.content], {
                      type: "text/plain",
                    });
                    element.href = URL.createObjectURL(file);
                    element.download = `${resultModal.title.replace(/\s+/g, "_")}.sql`;
                    document.body.appendChild(element);
                    element.click();
                    document.body.removeChild(element);
                  }}
                  className="gap-1"
                >
                  <DownloadIcon size={14} /> Download as SQL
                </Button>
              </>
            ) : (
              <Button
                variant="secondary"
                size="sm"
                onClick={() => {
                  const link = document.createElement("a");
                  link.href = resultModal.content;
                  link.download = `preview_${Date.now()}.png`;
                  link.click();
                }}
                className="gap-1"
              >
                <DownloadIcon size={14} /> Download Image
              </Button>
            )}
          </div>
        }
      >
        <div className="max-h-[70vh] overflow-auto">
          {resultModal.content.startsWith("data:image/") ? (
            <div className="flex flex-col items-center p-4 bg-[var(--muted)]/20 rounded-lg">
              <img 
                src={resultModal.content} 
                alt="Preview" 
                className="max-w-full h-auto rounded shadow-lg border border-[var(--border)]" 
              />
            </div>
          ) : (
            <pre className="bg-[var(--muted)]/50 p-4 rounded text-sm font-mono overflow-x-auto whitespace-pre-wrap">
              {resultModal.content}
            </pre>
          )}
        </div>
      </Modal>
      {/* Clone Database Modal */}
      {dbToClone && (
        <CloneDatabaseModal
          isOpen={isCloneModalOpen}
          onClose={() => setIsCloneModalOpen(false)}
          sourceDatabase={dbToClone}
        />
      )}

      <CreateDatabaseModal
        isOpen={isCreateModalOpen}
        onClose={() => setIsCreateModalOpen(false)}
      />
    </div>
    </SqlDriverContext.Provider>
  );
}
