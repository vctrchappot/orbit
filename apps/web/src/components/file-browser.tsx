"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  ChevronRight,
  Download,
  File as FileIcon,
  Folder,
  RefreshCw,
  ShieldCheck,
  Upload,
} from "lucide-react";
import {
  ApiError,
  formatBytes,
  formatRelativeTime,
  type Device,
  type FileContentResponse,
  type FileEntry,
  type FileListResponse,
} from "@compute-hub/api-client";
import { Button, Input, Label, Section, Select, buttonVariants } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { CodeBlock } from "@/components/code-block";
import { Modal } from "@/components/modal";

/** The folders a device shares, with a text preview and transfers. */
export function FileBrowser({ device }: { device: Device }) {
  const { user, toast } = useApp();
  const isAdmin = user?.role === "admin";
  const canOperate = isAdmin || user?.role === "operator";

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

  const deviceId = device.id;
  const online = device.status === "online";
  const roots = useMemo(() => device.capabilities.file_roots ?? [], [device.capabilities.file_roots]);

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
  }, [roots, rootId]);

  const loadDir = useCallback(
    async (targetRoot: string, targetPath: string) => {
      if (!online || !canOperate || !targetRoot) {
        setListing(null);
        return;
      }
      setLoading(true);
      setListError("");
      try {
        const res = await api.listDeviceFiles(deviceId, targetRoot, targetPath);
        setListing(res);
      } catch (err) {
        setListError(err instanceof ApiError ? err.message : "Failed to list directory");
        setListing(null);
      } finally {
        setLoading(false);
      }
    },
    [deviceId, online, canOperate]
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
    if (!rootId) return;
    // Too large to preview, but it can still be downloaded as a stream.
    if (entry.size > 5 * 1024 * 1024 && device.capabilities.file_stream) {
      setPreviewError("");
      setPreview({ root_id: rootId, rel_path: entry.rel_path, name: entry.name, size: entry.size, sha256: "", is_text: false, text: "", truncated_preview: false });
      return;
    }
    setPreviewLoading(true);
    setPreviewError("");
    try {
      const res = await api.readDeviceFile(device.id, rootId, entry.rel_path);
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
    if (!rootId || !uploadFile) return;
    const streaming = Boolean(device.capabilities.file_stream);
    if (!streaming && uploadFile.size > 5 * 1024 * 1024) {
      toast("File exceeds the 5 MiB upload limit", "error");
      return;
    }
    setUploading(true);
    try {
      const target = relPath ? `${relPath}/${uploadFile.name}` : uploadFile.name;
      if (streaming) {
        await api.uploadDeviceFileStream(device.id, rootId, target, uploadFile, uploadOverwrite, setProgress);
      } else {
      const buf = await uploadFile.arrayBuffer();
      const bytes = new Uint8Array(buf);
      let bin = "";
      for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
      const dataBase64 = btoa(bin);
      const targetRel = relPath ? `${relPath}/${uploadFile.name}` : uploadFile.name;
      await api.uploadDeviceFile(device.id, {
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
    <>
      {!canOperate ? (
        <p className="text-sm text-muted-foreground">Browsing files needs the operator role.</p>
      ) : !online ? (
        <p className="text-sm text-muted-foreground">Files can be browsed while the device is online.</p>
      ) : roots.length === 0 ? (
        <Section title="No folders are shared yet" description="A device shares nothing until you choose folders on it. Run this once there:">
          <div className="space-y-3 pt-4">
            <CodeBlock
              value={'compute-hub-agent configure --file-roots "~/Documents,~/Projects"'}
              title={device.os === "windows" ? "PowerShell on the device" : "Terminal on the device"}
            />
            <p className="text-sm text-muted-foreground">
              Add <code className="font-mono text-foreground">--allow-file-write=true</code> to allow uploads as well, then restart the agent.
            </p>
          </div>
        </Section>
      ) : (
        <div className="grid gap-x-10 gap-y-8 lg:grid-cols-5">
          <div className="min-w-0 lg:col-span-3">
            <div className="flex flex-wrap items-center justify-between gap-3 pb-3">
              {roots.length > 1 ? (
                <Select
                  aria-label="Shared folder"
                  value={rootId}
                  onChange={(e) => {
                    setRootId(e.target.value);
                    setRelPath("");
                    setPreview(null);
                  }}
                  className="w-56"
                >
                  {roots.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.label}
                      {r.read_only ? " (read-only)" : ""}
                    </option>
                  ))}
                </Select>
              ) : (
                <h2 className="text-base font-semibold text-foreground">{roots[0].label}</h2>
              )}
              <div className="flex gap-2">
                <Button variant="secondary" disabled={!rootId || loading} onClick={() => loadDir(rootId, relPath)}>
                  <RefreshCw className="h-3.5 w-3.5" /> Refresh
                </Button>
                {rootId && device.capabilities.file_write_enabled && isAdmin && (
                  <Button variant="secondary" onClick={() => setUploadOpen(true)}>
                    <Upload className="h-3.5 w-3.5" /> Upload
                  </Button>
                )}
              </div>
            </div>
            <div className={`flex flex-wrap items-center gap-1 pb-2 text-sm ${crumbs.length ? "" : "hidden"}`}>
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
              <div className="rounded-lg bg-danger/10 px-3 py-2.5 text-sm text-danger">
                {listError}
              </div>
            )}

            {loading ? (
              <p className="border-t border-border py-4 text-sm text-muted-foreground">Loading…</p>
            ) : !listing || listing.entries.length === 0 ? (
              <p className="border-t border-border py-4 text-sm text-muted-foreground">This folder is empty.</p>
            ) : (
              <div className="divide-y divide-border border-y border-border text-sm">
                {listing.entries.map((entry) => (
                  <button
                    key={entry.rel_path}
                    onClick={() => openEntry(entry)}
                    className={`flex w-full items-center justify-between gap-3 px-1 py-2.5 text-left transition-colors hover:bg-card ${
                      preview?.rel_path === entry.rel_path ? "bg-card" : ""
                    }`}
                  >
                    <div className="flex min-w-0 items-center gap-2.5">
                      {entry.is_dir ? (
                        <Folder className="h-4 w-4 shrink-0 text-accent" />
                      ) : (
                        <FileIcon className="h-4 w-4 shrink-0 text-muted-foreground" />
                      )}
                      <span className="truncate font-medium text-foreground">{entry.name}</span>
                    </div>
                    <div className="flex shrink-0 items-center gap-3 tabular-nums text-xs text-muted-foreground">
                      <span>{entry.is_dir ? "Folder" : formatBytes(entry.size)}</span>
                      <span className="hidden sm:inline">{formatRelativeTime(entry.mod_time)}</span>
                    </div>
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="flex min-w-0 flex-col lg:col-span-2">
            <div className="flex min-h-8 items-center justify-between gap-2">
              <h2 className="text-base font-semibold text-foreground">Preview</h2>
              {preview && (
                <a
                  href={
                    device.capabilities.file_stream
                      ? api.deviceFileStreamUrl(device.id, preview.root_id, preview.rel_path)
                      : api.deviceFileDownloadUrl(device.id, preview.root_id, preview.rel_path)
                  }
                  className={buttonVariants({ variant: "secondary" })}
                >
                  <Download className="h-3.5 w-3.5" />
                  Download
                </a>
              )}
            </div>

            {previewLoading ? (
              <p className="mt-3 border-t border-border py-4 text-sm text-muted-foreground">Reading the file…</p>
            ) : previewError ? (
              <p className="mt-3 rounded-lg border border-danger/25 bg-danger/10 p-3 text-xs text-danger">
                {previewError}
              </p>
            ) : !preview ? (
              <p className="mt-3 border-t border-border py-4 text-sm text-muted-foreground">
                Choose a file to read or download it.
              </p>
            ) : (
              <div className="mt-3 flex flex-1 flex-col gap-3">
                <div className="space-y-1 rounded-lg border border-border bg-muted/40 p-2.5 text-xs">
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
                    <pre className="max-h-96 flex-1 overflow-auto rounded-lg border border-border bg-background p-3 font-mono text-xs leading-relaxed text-foreground whitespace-pre-wrap break-words">
                      {preview.text || "(empty file)"}
                    </pre>
                    {preview.truncated_preview && (
                      <p className="text-xs text-muted-foreground">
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
          </div>
        </div>
      )}

      <Modal
        open={uploadOpen}
        onClose={() => setUploadOpen(false)}
        title="Upload a file"
        description={`Uploads into ${roots.find((r) => r.id === rootId)?.label ?? "root"}${relPath ? "/" + relPath : ""} (${device.capabilities.file_stream ? "any size" : "max 5 MiB"}, SHA-256 verified).`}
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
              <p className="text-xs text-muted-foreground tabular-nums">{Math.round(progress * 100)}%</p>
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
    </>
  );
}
