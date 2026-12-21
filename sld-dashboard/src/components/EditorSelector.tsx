import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, Code, Search, SlidersHorizontal, Star } from "lucide-react";
import { v2 } from "@/api/v2";
import { useEditors, useOpenInEditorMutation } from "@/hooks/use-daemon";
import { Button } from "@/components/ui/Button";
import { Modal } from "@/components/ui/Modal";
import { useToast } from "@/hooks/useToast";
import { cn } from "@/lib/utils";

const EMPTY_EDITORS: Array<{ id: string; name: string; enabled?: boolean; detected?: boolean }> = [];

/**
 * Modal for picking which editors/IDEs are installed on the developer's machine.
 * Persists to Settings (`enabled_editors`) and filters every editor picker in SLD.
 */
export function ManageEditorsModal({
  isOpen,
  onClose,
}: {
  isOpen: boolean;
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const { data: catalogData, isLoading } = useEditors(true, isOpen);
  const catalog = catalogData ?? EMPTY_EDITORS;
  const [selected, setSelected] = useState<string[]>([]);
  const [query, setQuery] = useState("");
  const [saving, setSaving] = useState(false);
  const initializedRef = useRef(false);

  useEffect(() => {
    if (!isOpen) {
      initializedRef.current = false;
      return;
    }
    if (!initializedRef.current && !isLoading && catalogData) {
      initializedRef.current = true;
      setQuery("");
      setSelected(catalogData.filter((e) => e.enabled).map((e) => e.id));
    }
  }, [isOpen, isLoading, catalogData]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return catalog;
    return catalog.filter(
      (e) => e.name.toLowerCase().includes(q) || e.id.toLowerCase().includes(q),
    );
  }, [catalog, query]);

  const selectedSet = useMemo(() => new Set(selected), [selected]);

  const toggle = (id: string) => {
    setSelected((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    );
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const ordered = catalog
        .filter((e) => selectedSet.has(e.id))
        .map((e) => e.id);
      const updated = await v2.updateSettings({ enabled_editors: ordered });
      queryClient.setQueryData(["v2", "settings"], updated);
      await queryClient.invalidateQueries({ queryKey: ["editors"] });
      success(
        "Installed editors updated",
        `${ordered.length} editor${ordered.length === 1 ? "" : "s"} enabled`,
      );
      onClose();
    } catch (e) {
      toastError("Could not save editors", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleReset = async () => {
    setSaving(true);
    try {
      const updated = await v2.updateSettings({ enabled_editors: [] });
      queryClient.setQueryData(["v2", "settings"], updated);
      await queryClient.invalidateQueries({ queryKey: ["editors"] });
      success("Editors reset", "Showing all available editors");
      onClose();
    } catch (e) {
      toastError("Could not reset editors", (e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal isOpen={isOpen} onClose={onClose} title="Manage Installed Editors">
      <div className="space-y-3">
        <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
          Select the editors and IDEs installed on this machine. Unchecked editors are hidden
          from Project Details, Projects, Settings, and the Command Palette.
        </p>

        <div className="relative">
          <Search
            size={14}
            className="absolute left-2.5 top-1/2 -translate-y-1/2 text-[var(--muted-foreground)] pointer-events-none"
          />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter editors (e.g. Antigravity, Cursor, PhpStorm, VS Code)..."
            className="w-full h-8 pl-8 pr-3 rounded-lg border border-[var(--border)] bg-[var(--input)] text-xs text-[var(--foreground)] placeholder:text-[var(--muted-foreground)] focus:outline-none focus:border-[var(--ring)]"
          />
        </div>

        <div className="flex items-center justify-between text-xs text-[var(--muted-foreground)]">
          <span>
            {selected.length} of {catalog.length} selected
          </span>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setSelected(catalog.map((e) => e.id))}
              className="hover:text-[var(--foreground)] transition-colors"
            >
              Select all
            </button>
            <span>·</span>
            <button
              type="button"
              onClick={() => setSelected([])}
              className="hover:text-[var(--foreground)] transition-colors"
            >
              Clear
            </button>
          </div>
        </div>

        <div className="max-h-72 overflow-y-auto pr-1 grid grid-cols-1 sm:grid-cols-2 gap-1.5">
          {isLoading ? (
            <div className="col-span-full py-6 text-center text-xs text-[var(--muted-foreground)]">
              Loading editor catalog...
            </div>
          ) : filtered.length === 0 ? (
            <div className="col-span-full py-6 text-center text-xs text-[var(--muted-foreground)]">
              No editors match "{query}".
            </div>
          ) : (
            filtered.map((ed) => {
              const checked = selectedSet.has(ed.id);
              return (
                <button
                  key={ed.id}
                  type="button"
                  onClick={() => toggle(ed.id)}
                  className={cn(
                    "flex items-center gap-2.5 px-2.5 py-2 rounded-lg border text-left transition-colors",
                    checked
                      ? "border-[var(--primary)] bg-[var(--primary)]/10 text-[var(--foreground)]"
                      : "border-[var(--border)] bg-[var(--card)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)]",
                  )}
                >
                  <span
                    className={cn(
                      "flex h-4 w-4 shrink-0 items-center justify-center rounded border transition-colors",
                      checked
                        ? "border-[var(--primary)] bg-[var(--primary)] text-white"
                        : "border-[var(--border)] bg-[var(--input)]",
                    )}
                  >
                    {checked && <Check size={11} strokeWidth={3} />}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-medium truncate text-[var(--foreground)]">
                      {ed.name}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <span className="text-[10px] font-mono text-[var(--muted-foreground)] truncate">
                        {ed.id}
                      </span>
                      {ed.detected && (
                        <span className="text-[10px] px-1 rounded bg-green-500/15 text-green-400">
                          detected
                        </span>
                      )}
                    </div>
                  </div>
                </button>
              );
            })
          )}
        </div>

        <div className="flex items-center justify-between pt-2 border-t border-[var(--border)]">
          <Button
            size="sm"
            variant="ghost"
            disabled={saving}
            onClick={handleReset}
            title="Clear custom selection and show auto-detected or all editors"
          >
            Reset to default
          </Button>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="secondary" disabled={saving} onClick={onClose}>
              Cancel
            </Button>
            <Button
              size="sm"
              disabled={saving || selected.length === 0}
              onClick={handleSave}
            >
              {saving ? "Saving..." : "Save editors"}
            </Button>
          </div>
        </div>
      </div>
    </Modal>
  );
}

/**
 * Split button + dropdown menu for opening a project in an IDE right from
 * Project Details, switching IDEs on the fly, setting a default IDE, or
 * configuring which IDEs are installed on this machine.
 */
export function OpenInEditorControl({
  projectPath,
  projectName,
}: {
  projectPath: string;
  projectName: string;
}) {
  const queryClient = useQueryClient();
  const { success, error: toastError } = useToast();
  const { data: editors = [] } = useEditors();
  const settings = useQuery({
    queryKey: ["v2", "settings"],
    queryFn: () => v2.settings(),
    staleTime: 60_000,
  });
  const openEditorMutation = useOpenInEditorMutation();

  const [menuOpen, setMenuOpen] = useState(false);
  const [manageOpen, setManageOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  const defaultEditor = useMemo(
    () => editors.find((e) => e.id === settings.data?.default_editor),
    [editors, settings.data?.default_editor],
  );

  useEffect(() => {
    if (!menuOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMenuOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [menuOpen]);

  const openWith = (editorId: string) => {
    setMenuOpen(false);
    openEditorMutation.mutate({ path: projectPath, editor: editorId });
  };

  const setAsDefault = async (editorId: string, editorName: string) => {
    const next = settings.data?.default_editor === editorId ? "" : editorId;
    try {
      const updated = await v2.updateSettings({ default_editor: next });
      queryClient.setQueryData(["v2", "settings"], updated);
      success(
        next ? "Default editor set" : "Default editor cleared",
        next ? editorName : "Will ask each time",
      );
    } catch (e) {
      toastError("Could not update default editor", (e as Error).message);
    }
  };

  return (
    <div ref={containerRef} className="relative inline-flex items-stretch">
      <button
        type="button"
        disabled={openEditorMutation.isPending}
        onClick={() => {
          if (defaultEditor) {
            openWith(defaultEditor.id);
          } else {
            setMenuOpen((v) => !v);
          }
        }}
        title={
          defaultEditor
            ? `Open ${projectName} in ${defaultEditor.name}`
            : `Choose an editor or IDE to open ${projectName}`
        }
        className="inline-flex items-center gap-1.5 h-8 pl-2.5 pr-2 rounded-l-lg text-xs font-medium text-[var(--foreground)] bg-[var(--card)] hover:bg-[var(--card-hover)] border border-[var(--border)] transition-colors disabled:opacity-50"
      >
        <Code size={14} className="text-[var(--primary)] shrink-0" />
        <span className="max-w-[130px] truncate">
          {defaultEditor ? defaultEditor.name : "Open in IDE"}
        </span>
      </button>
      <button
        type="button"
        aria-label="Choose editor or IDE"
        aria-expanded={menuOpen}
        onClick={() => setMenuOpen((v) => !v)}
        className="inline-flex items-center justify-center h-8 px-1.5 rounded-r-lg text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] bg-[var(--card)] hover:bg-[var(--card-hover)] border-y border-r border-[var(--border)] transition-colors"
      >
        <ChevronDown size={13} className={cn("transition-transform", menuOpen && "rotate-180")} />
      </button>

      {menuOpen && (
        <div className="absolute left-0 sm:left-auto sm:right-0 top-full mt-1.5 z-40 w-64 max-w-[calc(100vw-2rem)] rounded-xl border border-[var(--border)] bg-[var(--card)] shadow-xl overflow-hidden animate-fade-in">
          <div className="px-3 py-2 border-b border-[var(--border)] flex items-center justify-between">
            <span className="text-[11px] font-semibold uppercase tracking-wide text-[var(--muted-foreground)]">
              Open in Editor / IDE
            </span>
            <span className="text-[10px] text-[var(--muted-foreground)]">
              {editors.length} installed
            </span>
          </div>

          <div className="max-h-64 overflow-y-auto py-1">
            {editors.length === 0 ? (
              <div className="px-3 py-4 text-center text-xs text-[var(--muted-foreground)]">
                No editors enabled yet.
              </div>
            ) : (
              editors.map((ed) => {
                const isDefault = settings.data?.default_editor === ed.id;
                return (
                  <div
                    key={ed.id}
                    className="flex items-center gap-1 px-1.5 py-0.5 hover:bg-[var(--card-hover)] transition-colors"
                  >
                    <button
                      type="button"
                      onClick={() => openWith(ed.id)}
                      className="flex-1 flex items-center gap-2 px-2 py-1.5 rounded-md text-left text-xs text-[var(--foreground)] min-w-0"
                    >
                      <Code size={13} className="text-[var(--muted-foreground)] shrink-0" />
                      <span className="truncate font-medium">{ed.name}</span>
                      {isDefault && (
                        <span className="ml-auto text-[10px] px-1.5 py-0.5 rounded bg-[var(--primary)]/15 text-[var(--primary)] shrink-0">
                          default
                        </span>
                      )}
                    </button>
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        setAsDefault(ed.id, ed.name);
                      }}
                      title={isDefault ? "Clear as default editor" : `Set ${ed.name} as default editor`}
                      className={cn(
                        "p-1.5 rounded-md transition-colors shrink-0",
                        isDefault
                          ? "text-amber-400 hover:bg-amber-500/10"
                          : "text-[var(--muted-foreground)] hover:text-amber-400 hover:bg-[var(--muted)]",
                      )}
                    >
                      <Star size={12} fill={isDefault ? "currentColor" : "none"} />
                    </button>
                  </div>
                );
              })
            )}
          </div>

          <div className="border-t border-[var(--border)] p-1.5">
            <button
              type="button"
              onClick={() => {
                setMenuOpen(false);
                setManageOpen(true);
              }}
              className="w-full flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] hover:bg-[var(--card-hover)] transition-colors"
            >
              <SlidersHorizontal size={13} />
              <span>Manage installed editors…</span>
            </button>
          </div>
        </div>
      )}

      <ManageEditorsModal isOpen={manageOpen} onClose={() => setManageOpen(false)} />
    </div>
  );
}
