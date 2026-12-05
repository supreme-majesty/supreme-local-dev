import { useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  HardDrive,
  Folder,
  File,
  FileJson,
  Image as ImageIcon,
  Plus,
  Trash2,
  Upload,
  Download,
  RefreshCw,
  Copy,
  Check,
  ChevronRight,
  Search,
  Loader2,
  Play,
} from "lucide-react";
import { v2, type S3Object } from "@/api/v2";
import { api } from "@/api/daemon";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB"];
  let i = 0;
  let val = bytes;
  while (val >= 1024 && i < units.length - 1) {
    val /= 1024;
    i++;
  }
  return `${val >= 100 || i === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[i]}`;
}

export default function StorageBrowser() {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const fileInputRef = useRef<HTMLInputElement>(null);

  const [selectedInstance, setSelectedInstance] = useState("");
  const [selectedBucket, setSelectedBucket] = useState("");
  const [prefix, setPrefix] = useState("");
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [newBucket, setNewBucket] = useState("");
  const [creatingBucket, setCreatingBucket] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [startingMinio, setStartingMinio] = useState(false);
  const [copiedEnv, setCopiedEnv] = useState(false);

  const instancesQuery = useQuery({
    queryKey: ["v2", "storage", "instances"],
    queryFn: v2.storageInstances,
    refetchInterval: 15000,
  });

  const instances = instancesQuery.data?.instances ?? [];
  const activeInst =
    instances.find((i) => i.id === selectedInstance) ||
    instances.find((i) => i.state === "running") ||
    instances[0];
  const runningInst = activeInst?.state === "running" ? activeInst : undefined;

  const bucketsQuery = useQuery({
    queryKey: ["v2", "storage", "buckets", runningInst?.id],
    queryFn: () => v2.storageBuckets(runningInst?.id),
    enabled: Boolean(runningInst),
  });

  const buckets = bucketsQuery.data?.buckets ?? [];
  const activeBucket = buckets.some((b) => b.name === selectedBucket) ? selectedBucket : buckets[0]?.name || "";

  const objectsQuery = useQuery({
    queryKey: ["v2", "storage", "objects", runningInst?.id, activeBucket, prefix],
    queryFn: () => v2.storageObjects(activeBucket, prefix, runningInst?.id),
    enabled: Boolean(runningInst && activeBucket),
  });

  const previewQuery = useQuery({
    queryKey: ["v2", "storage", "object", runningInst?.id, activeBucket, selectedKey],
    queryFn: () => v2.storageObjectPreview(activeBucket, selectedKey!, runningInst?.id),
    enabled: Boolean(runningInst && activeBucket && selectedKey),
  });

  const filteredFolders = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = objectsQuery.data?.folders ?? [];
    return q ? list.filter((f) => f.toLowerCase().includes(q)) : list;
  }, [objectsQuery.data?.folders, search]);

  const filteredObjects = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = objectsQuery.data?.objects ?? [];
    return q ? list.filter((o) => o.key.toLowerCase().includes(q)) : list;
  }, [objectsQuery.data?.objects, search]);

  const handleStartMinio = async () => {
    setStartingMinio(true);
    try {
      await api.togglePlugin("minio", true);
      success("MinIO plugin started", "Refreshing storage instances…");
      setTimeout(() => queryClient.invalidateQueries({ queryKey: ["v2", "storage"] }), 2000);
    } catch (e) {
      toastError("Could not start MinIO", (e as Error).message);
    } finally {
      setStartingMinio(false);
    }
  };

  const handleCreateBucket = async (e: React.FormEvent) => {
    e.preventDefault();
    const name = newBucket.trim().toLowerCase();
    if (!name || !runningInst) return;
    setCreatingBucket(true);
    try {
      await v2.storageCreateBucket({ instance: runningInst.id, name });
      setNewBucket("");
      setSelectedBucket(name);
      setPrefix("");
      setSelectedKey(null);
      queryClient.invalidateQueries({ queryKey: ["v2", "storage", "buckets"] });
      success("Bucket created", name);
    } catch (err) {
      toastError("Could not create bucket", (err as Error).message);
    } finally {
      setCreatingBucket(false);
    }
  };

  const handleDeleteBucket = async (bucketName: string, e: React.MouseEvent) => {
    e.stopPropagation();
    if (!runningInst) return;
    try {
      await v2.storageDeleteBucket(bucketName, runningInst.id);
      if (selectedBucket === bucketName) {
        setSelectedBucket("");
        setPrefix("");
        setSelectedKey(null);
      }
      queryClient.invalidateQueries({ queryKey: ["v2", "storage", "buckets"] });
      success("Bucket deleted", bucketName);
    } catch (err) {
      toastError("Could not delete bucket", (err as Error).message);
    }
  };

  const handleUploadFiles = async (files: FileList | null) => {
    if (!files || files.length === 0 || !runningInst || !activeBucket) return;
    setUploading(true);
    try {
      let count = 0;
      for (const file of Array.from(files)) {
        await v2.storageUploadObject(activeBucket, file, { instance: runningInst.id, prefix });
        count++;
      }
      queryClient.invalidateQueries({ queryKey: ["v2", "storage", "objects"] });
      success("Uploaded to " + activeBucket, `${count} file${count === 1 ? "" : "s"} uploaded`);
    } catch (err) {
      toastError("Upload failed", (err as Error).message);
    } finally {
      setUploading(false);
      if (fileInputRef.current) fileInputRef.current.value = "";
    }
  };

  const handleDeleteObject = async (obj: S3Object, e?: React.MouseEvent) => {
    e?.stopPropagation();
    if (!runningInst || !activeBucket) return;
    try {
      await v2.storageDeleteObject(activeBucket, obj.key, runningInst.id);
      if (selectedKey === obj.key) setSelectedKey(null);
      queryClient.invalidateQueries({ queryKey: ["v2", "storage", "objects"] });
      success("Object deleted", obj.key);
    } catch (err) {
      toastError("Delete failed", (err as Error).message);
    }
  };

  const copyEnvSnippet = () => {
    const endpoint = runningInst?.endpoint || "http://sld-plugin-minio:9000";
    const secretVal = runningInst?.default_secret ? "sld-secret" : "<your-minio-secret>";
    const snippet = [
      "FILESYSTEM_DISK=s3",
      `AWS_ACCESS_KEY_ID=${runningInst?.access_key || "sld"}`,
      `AWS_SECRET_ACCESS_KEY=${secretVal}`,
      "AWS_DEFAULT_REGION=us-east-1",
      `AWS_BUCKET=${activeBucket || "local"}`,
      `AWS_ENDPOINT=${endpoint}`,
      "AWS_USE_PATH_STYLE_ENDPOINT=true",
    ].join("\n");
    navigator.clipboard.writeText(snippet);
    setCopiedEnv(true);
    setTimeout(() => setCopiedEnv(false), 1800);
  };

  const breadcrumbs = prefix.split("/").filter(Boolean);

  return (
    <div className="flex flex-col h-[calc(100vh-var(--topbar-height)-2rem)] space-y-4">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3 bg-[var(--card)] p-4 rounded-xl border border-[var(--border)]">
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-lg bg-amber-500/10 flex items-center justify-center text-amber-400">
            <HardDrive size={22} />
          </div>
          <div>
            <h1 className="text-xl font-bold">S3 / MinIO Storage Browser</h1>
            <p className="text-sm text-[var(--muted-foreground)]">
              Browse local buckets, upload test files, and inspect stored objects
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {instances.length > 0 && (
            <select
              value={activeInst?.id || ""}
              onChange={(e) => {
                setSelectedInstance(e.target.value);
                setSelectedBucket("");
                setPrefix("");
                setSelectedKey(null);
              }}
              className="h-9 px-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono text-[var(--foreground)]"
            >
              {instances.map((i) => (
                <option key={i.id} value={i.id}>
                  {i.label} ({i.state})
                </option>
              ))}
            </select>
          )}

          {runningInst && (
            <button
              type="button"
              onClick={copyEnvSnippet}
              className="flex items-center gap-1.5 h-9 px-3 rounded-lg border border-[var(--border)] bg-[var(--background)] text-xs font-medium hover:bg-[var(--muted)]"
            >
              {copiedEnv ? <Check size={13} className="text-emerald-400" /> : <Copy size={13} />}
              {copiedEnv ? "Copied .env" : "Copy S3 .env"}
            </button>
          )}

          <button
            type="button"
            onClick={() => queryClient.invalidateQueries({ queryKey: ["v2", "storage"] })}
            className="p-2 rounded-lg border border-[var(--border)] bg-[var(--background)] text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
            title="Refresh"
          >
            <RefreshCw size={15} />
          </button>
        </div>
      </div>

      {!runningInst ? (
        <div className="flex-1 flex flex-col items-center justify-center bg-[var(--card)] rounded-xl border border-[var(--border)] p-8 text-center space-y-4">
          <HardDrive size={44} className="text-amber-400/70" />
          <div className="space-y-1 max-w-md">
            <h2 className="text-base font-semibold">MinIO is not running</h2>
            <p className="text-sm text-[var(--muted-foreground)]">
              Start SLD&apos;s built-in MinIO plugin to get an instant local S3-compatible object store with a default{" "}
              <code className="font-mono">local</code> bucket.
            </p>
          </div>
          <button
            type="button"
            onClick={handleStartMinio}
            disabled={startingMinio}
            className="flex items-center gap-2 px-4 py-2 rounded-lg bg-[var(--primary)] text-primary-foreground text-sm font-medium disabled:opacity-50"
          >
            {startingMinio ? <Loader2 size={15} className="animate-spin" /> : <Play size={15} />}
            Start MinIO Plugin
          </button>
        </div>
      ) : (
        <div className="flex-1 flex gap-4 min-h-0 overflow-hidden">
          {/* Buckets Sidebar */}
          <div className="w-60 shrink-0 bg-[var(--card)] rounded-xl border border-[var(--border)] flex flex-col overflow-hidden">
            <div className="px-3.5 py-3 border-b border-[var(--border)] text-xs font-semibold uppercase tracking-wider text-[var(--muted-foreground)]">
              Buckets ({buckets.length})
            </div>

            <form onSubmit={handleCreateBucket} className="p-2.5 border-b border-[var(--border)] flex gap-1.5">
              <input
                type="text"
                value={newBucket}
                onChange={(e) => setNewBucket(e.target.value)}
                placeholder="new-bucket"
                className="flex-1 min-w-0 h-8 px-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs font-mono"
              />
              <button
                type="submit"
                disabled={creatingBucket || !newBucket.trim()}
                className="px-2 h-8 rounded-md bg-[var(--primary)] text-primary-foreground disabled:opacity-50"
                title="Create bucket"
              >
                {creatingBucket ? <Loader2 size={13} className="animate-spin" /> : <Plus size={13} />}
              </button>
            </form>

            <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/40">
              {buckets.map((b) => (
                <div
                  key={b.name}
                  onClick={() => {
                    setSelectedBucket(b.name);
                    setPrefix("");
                    setSelectedKey(null);
                  }}
                  className={cn(
                    "group flex items-center justify-between px-3.5 py-2.5 cursor-pointer text-xs font-mono hover:bg-[var(--muted)]/50",
                    activeBucket === b.name && "bg-[var(--primary)]/10 text-[var(--primary)] font-semibold",
                  )}
                >
                  <span className="truncate">{b.name}</span>
                  <button
                    type="button"
                    onClick={(e) => handleDeleteBucket(b.name, e)}
                    className="opacity-0 group-hover:opacity-100 p-1 text-[var(--muted-foreground)] hover:text-red-400"
                    title="Delete empty bucket"
                  >
                    <Trash2 size={12} />
                  </button>
                </div>
              ))}
            </div>
          </div>

          {/* Objects Browser */}
          <div
            className="flex-1 bg-[var(--card)] rounded-xl border border-[var(--border)] flex flex-col overflow-hidden min-w-0"
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault();
              handleUploadFiles(e.dataTransfer.files);
            }}
          >
            {/* Toolbar & Breadcrumbs */}
            <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 border-b border-[var(--border)] bg-[var(--background)]/40">
              <div className="flex items-center gap-1 text-xs font-mono overflow-x-auto">
                <button
                  type="button"
                  onClick={() => {
                    setPrefix("");
                    setSelectedKey(null);
                  }}
                  className="text-[var(--primary)] hover:underline font-semibold"
                >
                  {activeBucket || "—"}
                </button>
                {breadcrumbs.map((seg, idx) => {
                  const target = breadcrumbs.slice(0, idx + 1).join("/") + "/";
                  return (
                    <span key={target} className="inline-flex items-center gap-1">
                      <ChevronRight size={12} className="text-[var(--muted-foreground)]" />
                      <button
                        type="button"
                        onClick={() => {
                          setPrefix(target);
                          setSelectedKey(null);
                        }}
                        className="hover:underline text-[var(--foreground)]"
                      >
                        {seg}
                      </button>
                    </span>
                  );
                })}
              </div>

              <div className="flex items-center gap-2">
                <div className="relative">
                  <Search size={13} className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)]" />
                  <input
                    type="text"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="Filter keys…"
                    className="h-8 pl-8 pr-2.5 rounded-md bg-[var(--background)] border border-[var(--border)] text-xs w-44"
                  />
                </div>
                <input
                  ref={fileInputRef}
                  type="file"
                  multiple
                  className="hidden"
                  onChange={(e) => handleUploadFiles(e.target.files)}
                />
                <button
                  type="button"
                  onClick={() => fileInputRef.current?.click()}
                  disabled={uploading || !activeBucket}
                  className="flex items-center gap-1.5 h-8 px-3 rounded-md bg-[var(--primary)] text-primary-foreground text-xs font-medium disabled:opacity-50"
                >
                  {uploading ? <Loader2 size={13} className="animate-spin" /> : <Upload size={13} />}
                  Upload
                </button>
              </div>
            </div>

            <div className="flex-1 overflow-y-auto divide-y divide-[var(--border)]/50">
              {objectsQuery.isLoading ? (
                <div className="p-6 text-xs text-[var(--muted-foreground)]">Loading objects…</div>
              ) : filteredFolders.length === 0 && filteredObjects.length === 0 ? (
                <div className="h-full flex flex-col items-center justify-center p-8 text-center text-xs text-[var(--muted-foreground)] space-y-2">
                  <Upload size={28} className="opacity-40" />
                  <p>This folder is empty. Click Upload or drag &amp; drop files here.</p>
                </div>
              ) : (
                <>
                  {filteredFolders.map((folder) => {
                    const name = folder.slice(prefix.length).replace(/\/$/, "");
                    return (
                      <div
                        key={folder}
                        onClick={() => {
                          setPrefix(folder);
                          setSelectedKey(null);
                        }}
                        className="flex items-center gap-3 px-4 py-2.5 cursor-pointer hover:bg-[var(--muted)]/50 text-xs font-mono"
                      >
                        <Folder size={15} className="text-amber-400 shrink-0" />
                        <span className="truncate flex-1 font-medium">{name}/</span>
                      </div>
                    );
                  })}

                  {filteredObjects.map((obj) => {
                    const shortName = obj.key.slice(prefix.length);
                    const isImg = /\.(png|jpe?g|gif|webp|avif)$/i.test(obj.key);
                    const isJson = /\.json$/i.test(obj.key);
                    return (
                      <div
                        key={obj.key}
                        onClick={() => setSelectedKey(obj.key)}
                        className={cn(
                          "group flex items-center gap-3 px-4 py-2.5 cursor-pointer hover:bg-[var(--muted)]/50 text-xs",
                          selectedKey === obj.key && "bg-[var(--primary)]/10",
                        )}
                      >
                        {isImg ? (
                          <ImageIcon size={15} className="text-emerald-400 shrink-0" />
                        ) : isJson ? (
                          <FileJson size={15} className="text-blue-400 shrink-0" />
                        ) : (
                          <File size={15} className="text-[var(--muted-foreground)] shrink-0" />
                        )}
                        <span className="font-mono truncate flex-1">{shortName}</span>
                        <span className="font-mono text-[11px] text-[var(--muted-foreground)] shrink-0">
                          {formatBytes(obj.size)}
                        </span>
                        <div className="flex items-center gap-1 opacity-0 group-hover:opacity-100 transition-opacity">
                          <a
                            href={v2.storageObjectUrl(activeBucket, obj.key, { instance: runningInst.id, download: true })}
                            onClick={(e) => e.stopPropagation()}
                            className="p-1 rounded text-[var(--muted-foreground)] hover:text-[var(--foreground)]"
                            title="Download"
                          >
                            <Download size={13} />
                          </a>
                          <button
                            type="button"
                            onClick={(e) => handleDeleteObject(obj, e)}
                            className="p-1 rounded text-[var(--muted-foreground)] hover:text-red-400"
                            title="Delete object"
                          >
                            <Trash2 size={13} />
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </>
              )}
            </div>
          </div>

          {/* Right Preview Pane */}
          {selectedKey && (
            <div className="w-96 shrink-0 bg-[var(--card)] rounded-xl border border-[var(--border)] flex flex-col overflow-hidden">
              <div className="flex items-center justify-between gap-2 px-4 py-3 border-b border-[var(--border)]">
                <span className="text-xs font-mono font-semibold truncate" title={selectedKey}>
                  {selectedKey}
                </span>
                <a
                  href={v2.storageObjectUrl(activeBucket, selectedKey, { instance: runningInst.id, download: true })}
                  className="flex items-center gap-1 px-2 py-1 rounded bg-[var(--muted)] text-xs hover:bg-[var(--primary)]/15 hover:text-[var(--primary)]"
                >
                  <Download size={12} /> Download
                </a>
              </div>

              {previewQuery.isLoading ? (
                <div className="p-4 text-xs text-[var(--muted-foreground)]">Loading preview…</div>
              ) : previewQuery.data ? (
                <div className="flex-1 overflow-y-auto p-4 space-y-3">
                  <div className="grid grid-cols-2 gap-2 text-[11px] font-mono bg-[var(--background)]/60 p-2.5 rounded-lg border border-[var(--border)]">
                    <div className="text-[var(--muted-foreground)]">Type</div>
                    <div className="truncate text-right">{previewQuery.data.content_type}</div>
                    <div className="text-[var(--muted-foreground)]">Size</div>
                    <div className="text-right">{formatBytes(previewQuery.data.size)}</div>
                    {previewQuery.data.etag && (
                      <>
                        <div className="text-[var(--muted-foreground)]">ETag</div>
                        <div className="truncate text-right">{previewQuery.data.etag}</div>
                      </>
                    )}
                  </div>

                  {previewQuery.data.preview_kind === "image" ? (
                    <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2 flex items-center justify-center">
                      <img
                        src={v2.storageObjectUrl(activeBucket, selectedKey, { instance: runningInst.id, raw: true })}
                        alt={selectedKey}
                        className="max-h-72 object-contain rounded"
                      />
                    </div>
                  ) : previewQuery.data.preview_kind === "text" ? (
                    <pre className="p-3 rounded-lg bg-[var(--background)] border border-[var(--border)] text-xs font-mono whitespace-pre-wrap break-words max-h-96 overflow-y-auto">
                      {previewQuery.data.text || "(empty file)"}
                    </pre>
                  ) : (
                    <div className="p-4 rounded-lg border border-[var(--border)] bg-[var(--background)]/40 text-xs text-[var(--muted-foreground)] text-center">
                      Binary file — use Download to inspect locally.
                    </div>
                  )}
                </div>
              ) : (
                <div className="p-4 text-xs text-red-400">Could not load object preview.</div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
