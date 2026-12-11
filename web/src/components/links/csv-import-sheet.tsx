"use client";

import { useState, useRef } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import {
  Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle,
} from "@/components/ui/sheet";
import { IconAlertCircle, IconAlertTriangle, IconCheck, IconLoader2, IconUpload } from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { useAppStore } from "@/lib/store";

interface CSVRow {
  [key: string]: string;
}

interface ColumnMapping {
  destination: string;
  alias?: string;
  title?: string;
  tags?: string;
}

interface ImportResult {
  created?: number;
  failed?: number;
  imported?: number;
  skipped?: number;
  errors: Array<{ row: number; reason: string }>;
}

interface CSVImportSheetProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** Same limit the server enforces (csv_import.go csvImportMaxRows). */
const MAX_ROWS = 5000;

/**
 * One CSV line into fields, honouring quotes ("a, b" stays one field and ""
 * is a literal quote). Only used for the on-screen preview; the server parses
 * the file itself.
 */
function parseCSVLine(line: string): string[] {
  const out: string[] = [];
  let cur = "";
  let quoted = false;
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (quoted) {
      if (ch === '"' && line[i + 1] === '"') { cur += '"'; i++; }
      else if (ch === '"') quoted = false;
      else cur += ch;
    } else if (ch === '"') {
      quoted = true;
    } else if (ch === ",") {
      out.push(cur.trim());
      cur = "";
    } else {
      cur += ch;
    }
  }
  out.push(cur.trim());
  return out;
}

const isCSVFile = (f: File) => /\.csv$/i.test(f.name) || f.type === "text/csv";

export function CSVImportSheet({ open, onOpenChange }: CSVImportSheetProps) {
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [step, setStep] = useState<"upload" | "preview" | "import" | "result">("upload");
  const [file, setFile] = useState<File | null>(null);
  const [rows, setRows] = useState<CSVRow[]>([]);
  const [rowCount, setRowCount] = useState(0);
  const [headers, setHeaders] = useState<string[]>([]);
  const [dragging, setDragging] = useState(false);
  const [importError, setImportError] = useState<string | null>(null);
  const [columnMapping, setColumnMapping] = useState<ColumnMapping>({
    destination: "",
    alias: "",
    title: "",
    tags: "",
  });
  const [importResult, setImportResult] = useState<ImportResult | null>(null);

  const importMutation = useMutation({
    mutationFn: async (formData: FormData) => {
      const response = await fetch("/api/links/import", {
        method: "POST",
        body: formData,
      });
      if (!response.ok) {
        // The server explains what went wrong (missing URL column, too many
        // rows, hourly limit). Show that instead of a generic failure.
        const body = await response.json().catch(() => null);
        throw new Error(body?.error || "Import failed. Check the file and try again.");
      }
      return response.json() as Promise<ImportResult>;
    },
    onSuccess: (result) => {
      setImportResult(result);
      setStep("result");
      const created = result.created ?? result.imported ?? 0;
      queryClient.invalidateQueries({ queryKey: ["links"] });
      if (created > 0) toast.success(`Imported ${created} link${created === 1 ? "" : "s"}`);
      else toast.error("No links were imported");
    },
    onError: (err: unknown) => {
      const message = err instanceof Error ? err.message : "Import failed. Check the file and try again.";
      setImportError(message);
      toast.error(message);
      setStep("preview");
    },
  });

  const acceptFile = (selectedFile: File | undefined) => {
    if (!selectedFile) return;
    // Browsers report .csv as text/csv, application/vnd.ms-excel (Windows
    // with Excel) or nothing at all, so the extension decides, as on the server.
    if (!isCSVFile(selectedFile)) {
      toast.error("Please choose a .csv file");
      return;
    }
    setFile(selectedFile);
    setImportError(null);
    parseCSV(selectedFile);
  };

  const handleFileSelect = (e: React.ChangeEvent<HTMLInputElement>) => {
    acceptFile(e.target.files?.[0]);
    // Picking the same file again after a reset must fire onChange.
    e.target.value = "";
  };

  const parseCSV = (file: File) => {
    const reader = new FileReader();
    reader.onload = (e) => {
      const text = (e.target?.result as string).replace(/^\uFEFF/, "");
      const lines = text.split(/\r?\n/).filter(line => line.trim());
      if (lines.length < 2) {
        toast.error("This CSV has no rows to import");
        setFile(null);
        return;
      }

      const headers = parseCSVLine(lines[0]).map((h) => h.trim());
      const parsedRows: CSVRow[] = [];

      for (let i = 1; i < Math.min(lines.length, 6); i++) {
        const values = parseCSVLine(lines[i]);
        const row: CSVRow = {};
        headers.forEach((header, index) => {
          row[header] = values[index] || "";
        });
        parsedRows.push(row);
      }

      setHeaders(headers);
      setRows(parsedRows); // first 5 rows for the preview
      setRowCount(lines.length - 1);

      // Auto-detect Bitly format, otherwise match columns by name, never by
      // position.
      const bitlyMapping = detectBitlyFormat(headers);
      setColumnMapping(bitlyMapping ?? guessMapping(headers));

      setStep("preview");
    };
    reader.onerror = () => toast.error("Couldn't read this file");
    reader.readAsText(file);
  };

  const guessMapping = (headers: string[]): ColumnMapping => {
    const find = (re: RegExp) => headers.find((h) => re.test(h)) ?? "";
    return {
      destination: find(/^(url|link|long[_ ]?(url|link)|destination([_ ]url)?|original[_ ]?url|target)$/i)
        || find(/url|link|destination/i)
        || headers[0] || "",
      alias: find(/^(alias|slug|short[_ ]?(code|link|url)?|back[_ ]?half)$/i),
      title: find(/^(title|name)$/i),
      tags: find(/^tags?$/i),
    };
  };

  const detectBitlyFormat = (headers: string[]): ColumnMapping | null => {
    const normalizedHeaders = headers.map(h => h.toLowerCase().replace(/\s+/g, "_"));
    const mapping: ColumnMapping = { destination: "", alias: "", title: "", tags: "" };

    if (normalizedHeaders.includes("long_link")) {
      mapping.destination = headers[normalizedHeaders.indexOf("long_link")];
    }
    if (normalizedHeaders.includes("short_link")) {
      mapping.alias = headers[normalizedHeaders.indexOf("short_link")];
    }
    if (normalizedHeaders.includes("title")) {
      mapping.title = headers[normalizedHeaders.indexOf("title")];
    }

    if (mapping.destination) {
      return mapping;
    }
    return null;
  };

  const handleImport = () => {
    if (!file || importMutation.isPending) return;
    if (!workspaceId) {
      toast.error("Pick a workspace first");
      return;
    }

    const formData = new FormData();
    formData.append("file", file);
    // The import handler requires a workspace, so it is always sent.
    formData.append("workspace_id", workspaceId);
    // The server reads the destination column from `url`. Sending
    // `destination` made it ignore the user's choice and guess instead.
    formData.append("mapping", JSON.stringify({
      url: columnMapping.destination,
      alias: columnMapping.alias || "",
      title: columnMapping.title || "",
      tags: columnMapping.tags || "",
    }));

    setImportError(null);
    setStep("import");
    importMutation.mutate(formData);
  };

  const handleReset = () => {
    setFile(null);
    setRows([]);
    setRowCount(0);
    setHeaders([]);
    setColumnMapping({ destination: "", alias: "", title: "", tags: "" });
    setImportResult(null);
    setImportError(null);
    setStep("upload");
  };

  const handleClose = () => {
    // Closing mid-import keeps the per-row results.
    if (importMutation.isPending) return;
    handleReset();
    onOpenChange(false);
  };

  const created = importResult ? (importResult.created ?? importResult.imported ?? 0) : 0;
  const failed = importResult ? (importResult.failed ?? importResult.skipped ?? 0) : 0;
  const tooManyRows = rowCount > MAX_ROWS;

  const mappingFields: Array<{ key: keyof ColumnMapping; label: string; required?: boolean }> = [
    { key: "destination", label: "Destination URL", required: true },
    { key: "alias", label: "Custom alias (optional)" },
    { key: "title", label: "Title (optional)" },
    { key: "tags", label: "Tags (optional)" },
  ];

  return (
    <Sheet open={open} onOpenChange={(next) => { if (!next) handleClose(); }}>
      <SheetContent className="sm:max-w-2xl overflow-y-auto">
        <SheetHeader>
          <SheetTitle>Import links from CSV</SheetTitle>
          <SheetDescription>
            Import links from Bitly or other URL shorteners
          </SheetDescription>
        </SheetHeader>

        <div className="mt-6">
          {/* Step 1: Upload */}
          {step === "upload" && (
            <div className="space-y-4">
              {/* A real button, so the file picker can be opened from the keyboard. */}
              <button
                type="button"
                className={cn(
                  "w-full border-2 border-dashed rounded-lg p-8 text-center transition-colors hover:border-[var(--border-default)]",
                  "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2",
                  dragging && "border-[var(--brand)] bg-[var(--brand-subtle)]",
                )}
                onClick={() => fileInputRef.current?.click()}
                onDragOver={(e) => { e.preventDefault(); setDragging(true); }}
                onDragLeave={() => setDragging(false)}
                onDrop={(e) => {
                  // Without this the browser opened the dropped file and left the app.
                  e.preventDefault();
                  setDragging(false);
                  acceptFile(e.dataTransfer.files?.[0]);
                }}
              >
                <IconUpload className="h-12 w-12 mx-auto mb-4 text-muted-foreground" aria-hidden />
                <span className="block text-sm font-medium mb-1">Choose a CSV file or drop it here</span>
                <span className="block text-xs text-muted-foreground">Up to {MAX_ROWS.toLocaleString()} rows. One import per workspace per hour.</span>
              </button>
              <input
                ref={fileInputRef}
                type="file"
                accept=".csv,text/csv"
                onChange={handleFileSelect}
                className="hidden"
                tabIndex={-1}
                aria-hidden
              />
              <p className="text-xs text-muted-foreground text-center">
                Supported formats: Bitly export, standard CSV with destination URL column
              </p>
            </div>
          )}

          {/* Step 2: Preview */}
          {step === "preview" && (
            <div className="space-y-4">
              {importError && (
                <div role="alert" className="flex items-start gap-2 rounded-md border border-[rgba(var(--danger-rgb),0.3)] bg-[rgba(var(--danger-rgb),0.08)] p-3 text-[13px] text-[var(--danger)]">
                  <IconAlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden />
                  <span>{importError}</span>
                </div>
              )}

              <div>
                <h3 className="font-medium mb-2">Map CSV columns</h3>
                <div className="space-y-3">
                  {mappingFields.map(({ key, label, required }) => (
                    <div key={key} className="grid grid-cols-1 gap-1.5 sm:grid-cols-2 sm:items-center sm:gap-2">
                      <Label htmlFor={`csv-map-${key}`}>
                        {label}{required && <span aria-hidden> *</span>}
                      </Label>
                      <select
                        id={`csv-map-${key}`}
                        value={columnMapping[key] ?? ""}
                        required={required}
                        onChange={(e) => setColumnMapping({ ...columnMapping, [key]: e.target.value })}
                        className="min-w-0 px-3 py-2 rounded-md border border-input bg-background text-sm"
                      >
                        <option value="">{required ? "Select column..." : "None"}</option>
                        {headers.map(h => (
                          <option key={h} value={h}>{h}</option>
                        ))}
                      </select>
                    </div>
                  ))}
                </div>
              </div>

              <div>
                <h3 className="font-medium mb-2">Preview (first {Math.min(5, rows.length)} rows)</h3>
                {/* Scrolls sideways instead of clipping wide files. */}
                <div className="border rounded-md overflow-x-auto">
                  <table className="w-full text-sm">
                    <thead className="bg-secondary">
                      <tr>
                        {headers.map(h => (
                          <th key={h} scope="col" className="px-3 py-2 text-left font-medium whitespace-nowrap">{h}</th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {rows.map((row, i) => (
                        <tr key={i} className="border-t">
                          {headers.map(h => (
                            <td key={h} className="px-3 py-2 max-w-[220px] truncate whitespace-nowrap" title={row[h] || undefined}>{row[h] || "-"}</td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                <p className={cn("text-xs mt-2", tooManyRows ? "text-[var(--danger)]" : "text-muted-foreground")}>
                  {rowCount.toLocaleString()} row{rowCount === 1 ? "" : "s"} in this file
                  {tooManyRows && `. The limit is ${MAX_ROWS.toLocaleString()} per import; split the file and try again.`}
                </p>
              </div>

              <SheetFooter className="gap-2">
                <Button variant="outline" onClick={handleReset}>
                  Choose another file
                </Button>
                <Button
                  onClick={handleImport}
                  disabled={!columnMapping.destination || tooManyRows || importMutation.isPending}
                  className="bg-primary text-primary-foreground hover:bg-primary/90"
                >
                  Import {rowCount.toLocaleString()} row{rowCount === 1 ? "" : "s"}
                </Button>
              </SheetFooter>
            </div>
          )}

          {/* Step 3: Import. No fake percentage: the request reports nothing
              until it finishes, so this says what is happening instead. */}
          {step === "import" && (
            <div className="space-y-4 text-center py-8" role="status" aria-live="polite">
              <IconLoader2 className="h-12 w-12 mx-auto animate-spin text-primary" aria-hidden />
              <h3 className="font-medium">Importing {rowCount.toLocaleString()} row{rowCount === 1 ? "" : "s"}…</h3>
              <p className="text-sm text-muted-foreground">
                Keep this panel open. Large files can take a minute.
              </p>
            </div>
          )}

          {/* Step 4: Result */}
          {step === "result" && importResult && (
            <div className="space-y-4" role="status" aria-live="polite">
              <div className="flex items-center justify-center py-8">
                {created > 0
                  ? <IconCheck className="h-16 w-16 text-[var(--success)]" aria-hidden />
                  : <IconAlertTriangle className="h-16 w-16 text-[var(--warning)]" aria-hidden />}
              </div>
              <div className="text-center space-y-2">
                <h3 className="text-xl font-medium">{created > 0 ? "Import complete" : "Nothing was imported"}</h3>
                <p className="text-muted-foreground">
                  {created > 0
                    ? `${created.toLocaleString()} link${created === 1 ? "" : "s"} imported`
                    : "None of the rows could be imported. The reasons are listed below."}
                </p>
              </div>

              {failed > 0 && created > 0 && (
                <div className="rounded-lg bg-yellow-500/10 border border-yellow-500/20 p-4">
                  <div className="flex items-start gap-3">
                    <IconAlertCircle className="h-5 w-5 text-yellow-500 [.light_&]:text-amber-700 mt-0.5" aria-hidden />
                    <div>
                      <p className="font-medium text-yellow-500 [.light_&]:text-amber-700">
                        {failed} row{failed === 1 ? "" : "s"} not imported
                      </p>
                      <p className="text-sm text-muted-foreground mt-1">
                        These rows were not imported. The reason for each row is listed below.
                      </p>
                    </div>
                  </div>
                </div>
              )}

              {(importResult.errors?.length ?? 0) > 0 && (
                <div>
                  <h4 className="font-medium mb-2">Errors ({importResult.errors.length})</h4>
                  <div className="rounded-lg border max-h-40 overflow-y-auto">
                    <table className="w-full text-sm">
                      <thead className="bg-secondary">
                        <tr>
                          <th scope="col" className="px-3 py-2 text-left font-medium">Row</th>
                          <th scope="col" className="px-3 py-2 text-left font-medium">Reason</th>
                        </tr>
                      </thead>
                      <tbody>
                        {importResult.errors.map((error, i) => (
                          <tr key={i} className="border-t">
                            <td className="px-3 py-2">{error.row}</td>
                            <td className="px-3 py-2 text-destructive">{error.reason}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>
              )}

              <p className="text-xs text-muted-foreground">
                Each workspace can run one import per hour.
              </p>

              <SheetFooter className="gap-2">
                <Button variant="outline" onClick={handleReset}>
                  Import another file
                </Button>
                <Button
                  onClick={handleClose}
                  className="bg-primary text-primary-foreground hover:bg-primary/90"
                >
                  Done
                </Button>
              </SheetFooter>
            </div>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}
