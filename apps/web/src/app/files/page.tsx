"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  ChevronRight,
  Download,
  File as FileIcon,
  FileText,
  Folder,
  FolderOpen,
  RefreshCw,
  ShieldCheck,
  Upload,
} from "lucide-react";
import {
  ApiError,
  formatBytes,
  formatRelativeTime,
  type FileContentResponse,
  type FileEntry,
  type FileListResponse,
} from "@compute-hub/api-client";
import {
  Button,
  Card,
  EmptyState,
  Input,
  Label,
  SectionHeader,
  StatusBadge,
} from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";

export default function FilesPage() {
  const { devices, user, toast } = useApp();
  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";

  const [selectedDeviceId, setSelectedDeviceId] = useState("");
  const [rootId, setRootId] = useState("");
  const [relPath, setRelPath] = useState("");
  const [listing, setListing] = useState<FileListResponse | null>(null);
  const [listError, setListError] = useState("");
  const [loading, setLoading] = useState(false);

  const [preview, setPreview] = useState<FileContentResponse | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");

  const [uploadOpen, setUploadOpen] = useState(false);
  const [uploadFile, setUploadFile] = useState<File | null>(null);
  const [uploadOverwrite, setUploadOverwrite] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [progress, setProgress] = useState(0);

  const onlineWithRoots = useMemo(
    () =>
      devices.filter(
        (d) => !d.is_demo && d.status === "online" && (d.capabilities.file_roots?.length ?? 0) > 0
      ),
    [devices]
  );

  useEffect(() => {
    if (selectedDeviceId) return;
    if (typeof window !== "undefined") {
      const fromUrl = new URLSearchParams(window.location.search).get("device");
      if (fromUrl && devices.some((d) => d.id === fromUrl)) {
        setSelectedDeviceId(fromUrl);
        return;
      }
    }
    if (onlineWithRoots[0]) {
      setSelectedDeviceId(onlineWithRoots[0].id);
    } else if (devices[0]) {
      setSelectedDeviceId(devices[0].id);
    }
  }, [devices, onlineWithRoots, selectedDeviceId]);

  const selectedDevice = devices.find((d) => d.id === selectedDeviceId) ?? null;
  const roots = selectedDevice?.capabilities.file_roots ?? [];

  useEffect(() => {
    if (roots.length > 0 && !roots.some((r) => r.id === rootId)) {
      setRootId(roots[0].id);
      setRelPath("");
      setPreview(null);
    } else if (roots.length === 0) {
      setRootId("");
      setRelPath("");
      setListing(null);
      setPreview(null);
    }
  }, [selectedDeviceId, roots, rootId]);

  const loadDir = useCallback(
    async (targetRoot: string, targetPath: string) => {
      if (!selectedDevice || selectedDevice.is_demo || selectedDevice.status !== "online" || !targetRoot) {
        setListing(null);
        return;
      }
      setLoading(true);
      setListError("");
      try {
        const res = await api.listDeviceFiles(selectedDevice.id, targetRoot, targetPath);
        setListing(res);
      } catch (err) {
        setListError(err instanceof ApiError ? err.message : "Failed to list directory");
        setListing(null);
      } finally {
        setLoading(false);
      }
    },
    [selectedDevice]
  );

  useEffect(() => {
    if (rootId) {
      loadDir(rootId, relPath);
    }
  }, [rootId, relPath, loadDir]);

  const openEntry = async (entry: FileEntry) => {
    if (entry.is_dir) {
      setRelPath(entry.rel_path);
      setPreview(null);
      return;
    }
    if (!selectedDevice || !rootId) return;
    // Too large to preview, but it can still be downloaded as a stream.
    if (entry.size > 5 * 1024 * 1024 && selectedDevice.capabilities.file_stream) {
      setPreviewError("");
      setPreview({ root_id: rootId, rel_path: entry.rel_path, name: entry.name, size: entry.size, sha256: "", is_text: false, text: "", truncated_preview: false });
      return;
    }
    setPreviewLoading(true);
    setPreviewError("");
    try {
      const res = await api.readDeviceFile(selectedDevice.id, rootId, entry.rel_path);
      setPreview(res);
    } catch (err) {
      setPreview(null);
      setPreviewError(err instanceof ApiError ? err.message : "Failed to read file");
    } finally {
      setPreviewLoading(false);
    }
  };

  const handleUpload = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedDevice || !rootId || !uploadFile) return;
    const streaming = Boolean(selectedDevice.capabilities.file_stream);
    if (!streaming && uploadFile.size > 5 * 1024 * 1024) {
      toast("File exceeds the 5 MiB upload limit", "error");
      return;
    }
    setUploading(true);
    try {
      const target = relPath ? `${relPath}/${uploadFile.name}` : uploadFile.name;
      if (streaming) {
        await api.uploadDeviceFileStream(selectedDevice.id, rootId, target, uploadFile, uploadOverwrite, setProgress);
      } else {
      const buf = await uploadFile.arrayBuffer();
      const bytes = new Uint8Array(buf);
      let bin = "";
      for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
      const dataBase64 = btoa(bin);
      const targetRel = relPath ? `${relPath}/${uploadFile.name}` : uploadFile.name;
      await api.uploadDeviceFile(selectedDevice.id, {
        root_id: rootId,
        rel_path: targetRel,
        data_base64: dataBase64,
        overwrite: uploadOverwrite,
      });
      }
      toast(`Uploaded ${uploadFile.name}`, "success");
      setUploadOpen(false);
      setUploadFile(null);
      setUploadOverwrite(false);
      await loadDir(rootId, relPath);
    } catch (err) {
      toast(err instanceof Error ? err.message : "Upload failed", "error");
    } finally {
      setUploading(false);
      setProgress(0);
    }
  };

  const crumbs = relPath ? relPath.split("/").filter(Boolean) : [];

  return (
    <div className="space-y-6">
      <SectionHeader
        title="Files"
        description="Root-allowlisted file browsing, text preview, and SHA-256 verified transfers over your agent connection."
        actions={
          selectedDevice && rootId && selectedDevice.capabilities.file_write_enabled && isAdmin ? (
            <Button size="sm" onClick={() => setUploadOpen(true)}>
              <Upload className="h-3.5 w-3.5" />
              Upload File
            </Button>
          ) : null
        }
      />

      <Card className="p-4">
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 sm:items-end">
          <div className="space-y-1.5">
            <Label htmlFor="files-dev">Device</Label>
            <select
              id="files-dev"
              value={selectedDeviceId}
              onChange={(e) => {
                setSelectedDeviceId(e.target.value);
                setRelPath("");
                setPreview(null);
              }}
              className="flex h-9 w-full rounded-lg border border-border bg-background px-3 text-sm text-foreground"
            >
              {devices.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.name} {d.is_demo ? "(DEMO)" : `(${d.status})`}
                </option>
              ))}
            </select>
          </div>

          <div className="space-y-1.5">
            <Label htmlFor="files-root">Allowlisted Root</Label>
            <select
              id="files-root"
              value={rootId}
              disabled={roots.length === 0}
              onChange={(e) => {
                setRootId(e.target.value);
                setRelPath("");
                setPreview(null);
              }}
              className="flex h-9 w-full rounded-lg border border-border bg-background px-3 text-sm text-foreground disabled:opacity-50"
            >
              {roots.length === 0 ? (
                <option value="">No roots configured</option>
              ) : (
                roots.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.label} ({r.read_only ? "Read-only" : "Read/Write"})
                  </option>
                ))
              )}
            </select>
          </div>

          <div className="flex items-center justify-between gap-2 sm:justify-end">
            {selectedDevice && <StatusBadge status={selectedDevice.status} />}
            <Button
              variant="outline"
              size="sm"
              disabled={!rootId || loading}
              onClick={() => loadDir(rootId, relPath)}
            >
              <RefreshCw className="h-3.5 w-3.5" /> Refresh
            </Button>
          </div>
        </div>
      </Card>

      {!canOperate ? (
        <EmptyState
          icon={<FolderOpen className="h-5 w-5" />}
          title="Operator role required"
          description="File browsing requires the operator or admin role."
        />
      ) : !selectedDevice || selectedDevice.is_demo ? (
        <EmptyState
          icon={<FolderOpen className="h-5 w-5" />}
          title="Select an enrolled device"
          description="Demo devices do not expose files. Enroll a real device with --file-roots to browse allowlisted folders."
        />
      ) : selectedDevice.status !== "online" ? (
        <EmptyState
          icon={<FolderOpen className="h-5 w-5" />}
          title={`${selectedDevice.name} is ${selectedDevice.status}`}
          description="File browsing requires a live agent connection."
        />
      ) : roots.length === 0 ? (
        <Card className="p-6">
          <div className="space-y-2 text-xs">
            <h2 className="text-sm font-semibold text-foreground">
              File browsing is disabled on {selectedDevice.name}
            </h2>
            <p className="text-muted-foreground">
              For least privilege, agents expose zero directories by default and never weaken macOS
              TCC or FileVault permissions. Opt in specific folders locally on the device:
            </p>
            <pre className="overflow-x-auto rounded-lg border border-border bg-muted p-3 font-mono text-[11px] text-foreground">
              compute-hub-agent configure --file-roots &quot;~/Documents,~/Projects&quot;
            </pre>
            <p className="text-muted-foreground">
              Add <code>--allow-file-write=true</code> if you also want admin uploads (max 5 MiB,
              SHA-256 verified), then restart the agent.
            </p>
          </div>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-5">
          <Card className="overflow-hidden lg:col-span-3">
            <div className="flex flex-wrap items-center gap-1 border-b border-border bg-muted/40 px-4 py-2.5 text-xs">
              <button
                onClick={() => {
                  setRelPath("");
                  setPreview(null);
                }}
                className="font-medium text-foreground hover:underline"
              >
                {roots.find((r) => r.id === rootId)?.label ?? "Root"}
              </button>
              {crumbs.map((seg, i) => {
                const target = crumbs.slice(0, i + 1).join("/");
                return (
                  <React.Fragment key={target}>
                    <ChevronRight className="h-3.5 w-3.5 text-muted-foreground" />
                    <button
                      onClick={() => {
                        setRelPath(target);
                        setPreview(null);
                      }}
                      className="text-muted-foreground hover:text-foreground hover:underline"
                    >
                      {seg}
                    </button>
                  </React.Fragment>
                );
              })}
            </div>

            {listError && (
              <div className="border-b border-danger/25 bg-danger/10 px-4 py-2.5 text-xs text-danger">
                {listError}
              </div>
            )}

            {loading ? (
              <p className="py-10 text-center text-xs text-muted-foreground">Loading directory…</p>
            ) : !listing || listing.entries.length === 0 ? (
              <p className="py-10 text-center text-xs text-muted-foreground">Directory is empty.</p>
            ) : (
              <div className="divide-y divide-border text-xs">
                {listing.entries.map((entry) => (
                  <button
                    key={entry.rel_path}
                    onClick={() => openEntry(entry)}
                    className={`flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors hover:bg-muted/50 ${
                      preview?.rel_path === entry.rel_path ? "bg-muted/70" : ""
                    }`}
                  >
                    <div className="flex min-w-0 items-center gap-2.5">
                      {entry.is_dir ? (
                        <Folder className="h-4 w-4 shrink-0 text-amber-500" />
                      ) : (
                        <FileIcon className="h-4 w-4 shrink-0 text-muted-foreground" />
                      )}
                      <span className="truncate font-medium text-foreground">{entry.name}</span>
                    </div>
                    <div className="flex shrink-0 items-center gap-3 tabular-nums text-[11px] text-muted-foreground">
                      <span>{entry.is_dir ? "Folder" : formatBytes(entry.size)}</span>
                      <span className="hidden sm:inline">{formatRelativeTime(entry.mod_time)}</span>
                    </div>
                  </button>
                ))}
              </div>
            )}
          </Card>

          <Card className="flex flex-col p-4 lg:col-span-2">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <FileText className="h-4 w-4 text-muted-foreground" />
                <h2 className="text-sm font-semibold text-foreground">File Preview</h2>
              </div>
              {preview && (
                <a
                  href={
                    selectedDevice.capabilities.file_stream
                      ? api.deviceFileStreamUrl(selectedDevice.id, preview.root_id, preview.rel_path)
                      : api.deviceFileDownloadUrl(selectedDevice.id, preview.root_id, preview.rel_path)
                  }
                  className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-card px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted"
                >
                  <Download className="h-3.5 w-3.5" />
                  Download
                </a>
              )}
            </div>

            {previewLoading ? (
              <p className="py-10 text-center text-xs text-muted-foreground">Reading file…</p>
            ) : previewError ? (
              <p className="mt-3 rounded-lg border border-danger/25 bg-danger/10 p-3 text-xs text-danger">
                {previewError}
              </p>
            ) : !preview ? (
              <p className="py-10 text-center text-xs text-muted-foreground">
                Select a file on the left to inspect its text content or download it with SHA-256 verification.
              </p>
            ) : (
              <div className="mt-3 flex flex-1 flex-col gap-3">
                <div className="space-y-1 rounded-lg border border-border bg-muted/40 p-2.5 text-[11px]">
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate font-medium text-foreground">{preview.name}</span>
                    <span className="tabular-nums text-muted-foreground">{formatBytes(preview.size)}</span>
                  </div>
                  <div className="flex items-center gap-1.5 text-muted-foreground">
                    <ShieldCheck className="h-3.5 w-3.5 shrink-0 text-success" />
                    <span className="truncate font-mono">{preview.sha256 ? `SHA-256: ${preview.sha256.slice(0, 20)}…` : "Too large to preview"}</span>
                  </div>
                </div>

                {preview.is_text ? (
                  <>
                    <pre className="max-h-96 flex-1 overflow-auto rounded-lg border border-border bg-background p-3 font-mono text-[11px] leading-relaxed text-foreground whitespace-pre-wrap break-words">
                      {preview.text || "(empty file)"}
                    </pre>
                    {preview.truncated_preview && (
                      <p className="text-[11px] text-muted-foreground">
                        Preview truncated at 256 KiB. Download to inspect the full file.
                      </p>
                    )}
                  </>
                ) : (
                  <div className="rounded-lg border border-dashed border-border p-6 text-center text-xs text-muted-foreground">
                    Binary file ({formatBytes(preview.size)}). Use Download above to save it locally.
                  </div>
                )}
              </div>
            )}
          </Card>
        </div>
      )}

      <Modal
        open={uploadOpen}
        onClose={() => setUploadOpen(false)}
        title="Upload File"
        description={`Uploads into ${roots.find((r) => r.id === rootId)?.label ?? "root"}${relPath ? "/" + relPath : ""} (${selectedDevice?.capabilities.file_stream ? "any size" : "max 5 MiB"}, SHA-256 verified).`}
      >
        <form onSubmit={handleUpload} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="upload-file">Choose File</Label>
            <Input
              id="upload-file"
              type="file"
              required
              onChange={(e) => setUploadFile(e.target.files?.[0] ?? null)}
            />
          </div>
          <label className="flex items-center gap-2 text-xs text-muted-foreground">
            <input
              type="checkbox"
              checked={uploadOverwrite}
              onChange={(e) => setUploadOverwrite(e.target.checked)}
              className="rounded border-border"
            />
            Overwrite if a file with the same name already exists
          </label>
          {uploading && progress > 0 && (
            <div className="space-y-1">
              <progress className="h-1.5 w-full" max={1} value={progress} aria-label="Upload progress" />
              <p className="text-[11px] text-muted-foreground tabular-nums">{Math.round(progress * 100)}%</p>
            </div>
          )}
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setUploadOpen(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={!uploadFile || uploading} loading={uploading}>
              <Upload className="h-3.5 w-3.5" /> Upload
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
