"use client"

import React, { useState } from "react"
import { useForm } from "react-hook-form"
import { zodResolver } from "@hookform/resolvers/zod"
import { z } from "zod"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { toast } from "sonner"
import { IconAlertCircle, IconCheck, IconChevronDown, IconChevronUp, IconCircleCheck, IconCopy, IconExternalLink, IconGlobe, IconLoader2, IconPlus, IconRefresh, IconSettings, IconShield, IconTrash } from "@tabler/icons-react";
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Badge } from "@/components/ui/badge"
import { Switch } from "@/components/ui/switch"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import {
  Accordion,
  AccordionContent,
  AccordionItem,
  AccordionTrigger,
} from "@/components/ui/accordion"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Skeleton } from "@/components/ui/skeleton"
import { EmptyState } from "@/components/shared/empty-state"
import { useAppStore } from "@/lib/store"
import { cn } from "@/lib/utils"
import { api, apiFetch, ApiError } from "@/lib/api"
import { useFeature } from "@/lib/hooks/use-plan-features"
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock"
import { useDateFormat } from "@/lib/hooks/use-date-format";
import { SITE_HOST } from "@/lib/seo";

// Per-domain redirect URLs (expired link / 404) can't be saved yet: the
// `/api/domains` route in internal/app/domains.go only accepts GET and POST and answers PATCH
// with 405, so the panel could only ever fail. The gear that opens it stays
// hidden until that route accepts PATCH.
// Flip this to true then; the save path below already handles the response.
const REDIRECT_URL_EDITING = false

// Pull a human-readable message out of an ApiError (server sends {error: "..."}).
function serverMessage(error: unknown, fallback: string): string {
  if (error instanceof ApiError) {
    const body = error.body as { error?: string; message?: string } | null
    if (body?.error) return body.error
    if (body?.message) return body.message
    if (error.status === 403) return "Custom domains are available on paid plans only."
  }
  return fallback
}

// Public IP of the TRIMS redirect server that custom domains point at (A record).
// Override at build time with NEXT_PUBLIC_TRIMS_SERVER_IP if the server moves.
const TRIMS_SERVER_IP = process.env.NEXT_PUBLIC_TRIMS_SERVER_IP || "35.154.241.169";

// Stable CNAME target subdomains point at. Override at build time if it moves.
const TRIMS_CNAME_TARGET = process.env.NEXT_PUBLIC_TRIMS_CNAME_TARGET || "cname.trims.app";

const addDomainSchema = z.object({
  domain: z
    .string()
    .min(1, "Domain is required")
    .regex(
      /^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$/,
      "Please enter a valid domain"
    ),
})

type AddDomainFormData = z.infer<typeof addDomainSchema>

interface Domain {
  id: string
  domain: string
  verified: boolean
  sslStatus?: "active" | "pending" | "failed" | "disabled" | "inactive" | "provisioning"
  isDefault?: boolean
  createdAt?: string
  verificationToken?: string
  cnameTarget?: string
  txtRecord?: string
  txtValue?: string
  expired_url?: string
  not_found_url?: string
  placeholder?: boolean
  archived?: boolean
  linkCount?: number
}

 type DomainDNSConfig = {
  domain: string
  cnameTarget: string
  txtRecord: string
  txtValue: string
 }

export default function DomainsSettingsPage() {
  const fmt = useDateFormat();
  const queryClient = useQueryClient()
  const { activeWorkspace } = useAppStore()
  const workspaceId = activeWorkspace?.id
  const canCustomDomain = useFeature("custom_domain")
  const openUpgrade = useUpgrade()
  const [showAddModal, setShowAddModal] = useState(false)
  const [showDNSModal, setShowDNSModal] = useState(false)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [selectedDomain, setSelectedDomain] = useState<Domain | null>(null)
  const [dnsConfig, setDnsConfig] = useState<DomainDNSConfig | null>(null)
  const [newDomainName, setNewDomainName] = useState("")
  const [copiedRecord, setCopiedRecord] = useState<string | null>(null)
  // Delete-domain flow state: how to handle attached links, where to move them,
  // and the type-to-confirm guard for permanent deletion.
  const [deleteMode, setDeleteMode] = useState<"reassign" | "delete">("reassign")
  const [reassignTarget, setReassignTarget] = useState<string>("platform")
  const [deleteConfirmText, setDeleteConfirmText] = useState("")

  // Free users see the upgrade modal instead of the add-domain dialog.
  const handleAddClick = () => {
    if (!canCustomDomain) {
      openUpgrade({ feature: "custom_domain", requiredPlan: "pro" })
      return
    }
    setShowAddModal(true)
  }

  const { data: domains, isLoading, isError, error: domainsError, refetch, isFetching } = useQuery({
    queryKey: ["domains", workspaceId],
    queryFn: () => api.domains.list(workspaceId ?? ""),
    enabled: !!workspaceId,
  })

  const {
    register,
    handleSubmit,
    reset,
    formState: { errors },
  } = useForm<AddDomainFormData>({
    resolver: zodResolver(addDomainSchema),
  })

  const addDomainMutation = useMutation({
    mutationFn: (data: AddDomainFormData) =>
      api.domains.create({ domain: data.domain, workspaceId: workspaceId ?? "" }),
    onSuccess: (data) => {
      setNewDomainName(data.domain)
      setDnsConfig({
        domain: data.domain,
        cnameTarget: data.cnameTarget || TRIMS_CNAME_TARGET,
        txtRecord: data.txtRecord || data.domain,
        txtValue: data.txtValue || (data.verificationToken ? `trims-verify=${data.verificationToken}` : ""),
      })
      setShowAddModal(false)
      setShowDNSModal(true)
      setSelectedDomain(data)
      reset()
      queryClient.invalidateQueries({ queryKey: ["domains", workspaceId] })
      toast.success("Domain added successfully")
    },
    onError: (error) => {
      // Plan-gated: server responds 403 upgrade_required. Open the global
      // upgrade modal (we have to call openUpgrade explicitly: it isn't
      // triggered automatically anywhere on the error path).
      if (error instanceof ApiError && (error.body as { code?: string } | null)?.code === "upgrade_required") {
        const body = (error.body ?? {}) as { feature?: string; requiredPlan?: string; error?: string }
        openUpgrade({ feature: body.feature || "custom_domain", requiredPlan: body.requiredPlan || "pro", message: body.error })
        return
      }
      toast.error(serverMessage(error, "Failed to add domain"))
    },
  })

  const verifyDomainMutation = useMutation({
    mutationFn: (domainId: string) => api.domains.verify(domainId),
    onSuccess: (res) => {
      // The backend returns HTTP 200 with { verified: false } when the TXT
      // record isn't found yet, so only celebrate on an actual pass.
      if (res?.verified) {
        toast.success("Domain verified successfully")
        queryClient.invalidateQueries({ queryKey: ["domains", workspaceId] })
      } else if (res?.txt_required) {
        toast.error("This domain was used by another account before, so the CNAME or A record alone can't prove it's yours. Add the TXT record from the setup dialog, then verify again.")
      } else {
        toast.error("Not verified yet. We couldn't confirm the domain points to us. Add the record shown, keep it DNS-only (not proxied), wait a minute for DNS to propagate, then try again.")
      }
    },
    onError: (error) => {
      // Verify runs the same plan gate on the backend. Surface the upgrade
      // prompt for free/basic plans instead of the generic DNS toast.
      if (error instanceof ApiError && (error.body as { code?: string } | null)?.code === "upgrade_required") {
        const body = (error.body ?? {}) as { feature?: string; requiredPlan?: string; error?: string }
        openUpgrade({ feature: body.feature || "custom_domain", requiredPlan: body.requiredPlan || "pro", message: body.error })
        return
      }
      // A DNS miss comes back as 200 { verified: false } (handled above), so an
      // error here means the request itself failed: show the server's reason.
      toast.error(serverMessage(error, "Couldn't check DNS for this domain. Try again."))
    },
  })

  // Only the row being checked spins; other rows keep a usable verify button.
  const isVerifying = (domainId: string) =>
    verifyDomainMutation.isPending && verifyDomainMutation.variables === domainId

  const setDefaultMutation = useMutation({
    mutationFn: (domainId: string) => api.domains.setDefault(domainId),
    onSuccess: () => {
      toast.success("Default domain updated")
      queryClient.invalidateQueries({ queryKey: ["domains", workspaceId] })
    },
    onError: (error) => {
      toast.error(serverMessage(error, "Failed to update default domain"))
    },
  })

  const deleteDomainMutation = useMutation({
    mutationFn: ({ id, opts }: { id: string; opts?: { onLinks?: "reassign" | "delete"; target?: string } }) =>
      api.domains.delete(id, opts),
    onSuccess: (res) => {
      const n = res?.links_affected ?? 0
      if (n > 0 && res?.action === "delete") {
        toast.success(`Domain removed and ${n} link${n === 1 ? "" : "s"} deleted`)
      } else if (n > 0 && res?.action === "reassign") {
        toast.success(`Domain removed and ${n} link${n === 1 ? "" : "s"} moved`)
      } else {
        toast.success("Domain removed successfully")
      }
      setShowDeleteDialog(false)
      setSelectedDomain(null)
      queryClient.invalidateQueries({ queryKey: ["domains", workspaceId] })
      // Links now point at a different domain (or are gone): refresh them too.
      queryClient.invalidateQueries({ queryKey: ["links"] })
    },
    onError: (error: unknown) => {
      toast.error(serverMessage(error, "Failed to remove domain"))
    },
  })

  const [editingDomainId, setEditingDomainId] = useState<string | null>(null)
  const [domainExpiredUrl, setDomainExpiredUrl] = useState("")
  const [domainNotFoundUrl, setDomainNotFoundUrl] = useState("")

  // apiFetch throws on any non-2xx, so the success toast only fires when the
  // server really stored the URLs. On error the panel stays open with the typed
  // values so nothing is lost.
  const saveDomainSettingsMutation = useMutation({
    mutationFn: ({ id, expiredUrl, notFoundUrl }: { id: string; expiredUrl: string; notFoundUrl: string }) =>
      apiFetch(`/api/domains?workspace=${encodeURIComponent(workspaceId ?? "")}`, {
        method: "PATCH",
        body: JSON.stringify({ id, expiredUrl, notFoundUrl }),
      }),
    onSuccess: () => {
      toast.success("Domain settings saved")
      setEditingDomainId(null)
      queryClient.invalidateQueries({ queryKey: ["domains", workspaceId] })
    },
    onError: (error) => {
      // The /api/domains route only accepts GET and POST today, so PATCH gets
      // a 405 until the backend routes it to domainsHandler.
      if (error instanceof ApiError && error.status === 405) {
        toast.error("Redirect URLs can't be saved yet. The server doesn't accept this change.")
        return
      }
      toast.error(serverMessage(error, "Failed to save domain settings"))
    },
  })

  const copyToClipboard = (text: string, recordType: string) => {
    navigator.clipboard.writeText(text)
    setCopiedRecord(recordType)
    setTimeout(() => setCopiedRecord(null), 2000)
  }

  // Delegates to the shared, timezone-aware formatter. It already renders a
  // missing value as an em dash, so the null guard moved there too.
  const formatDate = fmt.date;

  const getCNAMEHostLabel = (domain?: string) => {
    if (!domain) return ""
    const parts = domain.split(".").filter(Boolean)
    // An apex domain (ratioai.in, brand.com) uses the root record "@". Only a
    // real sub-host uses a label: "link" for link.brand.com, "go.link" for
    // go.link.brand.com.
    if (parts.length <= 2) return "@"
    return parts.slice(0, parts.length - 2).join(".")
  }

  const getSSLBadge = (status?: Domain["sslStatus"]) => {
    if (!status) return null;
    switch (status) {
      case "active":
        return (
          <Badge variant="default" className="bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)] hover:bg-[rgba(var(--brand-rgb),0.2)]">
            <IconShield className="mr-1 h-3 w-3" />
            SSL Active
          </Badge>
        )
      case "pending":
      case "provisioning":
        return (
          <Badge variant="secondary">
            <IconLoader2 className="mr-1 h-3 w-3 animate-spin" />
            SSL Pending
          </Badge>
        )
      case "failed":
      case "disabled":
      case "inactive":
        return (
          <Badge variant="destructive">
            <IconAlertCircle className="mr-1 h-3 w-3" />
            SSL Error
          </Badge>
        )
      default:
        return null
    }
  }

  // The query is disabled (isLoading false) until the workspace hydrates, so
  // treat a missing workspace as loading or the empty state flashes first.
  if (!workspaceId || isLoading) {
    return (
      <div className="space-y-6">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-64 w-full" />
      </div>
    )
  }

  return (
    <div className="grid gap-8">
      {/* Header */}
      <div className="flex items-end justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-2xl font-bold tracking-tight">Domains</h2>
          <p className="text-sm text-muted-foreground mt-1">
            Add your own domains to create branded short links.
          </p>
        </div>
        <Button onClick={handleAddClick} className="h-9 px-3 shrink-0" aria-label={canCustomDomain ? "Add domain" : "Add domain (Pro plan required)"}>
          <IconPlus className="h-4 w-4 sm:mr-2" />
          <span className="hidden sm:inline">Add Domain</span>
          {/* Default Button variant is brand-filled, so the badge needs the
              on-brand tone to be legible. */}
          {!canCustomDomain && <ProBadge tone="onBrand" className="ml-2" />}
        </Button>
      </div>

      {/* Domains Table */}
      <Card className="rounded-xl">
        <CardContent className="p-6">
          <div className="space-y-6">
            <div>
              <h2 className="text-base font-semibold">Your Domains</h2>
              <p className="text-sm text-muted-foreground">
                Manage custom domains for your short links.
              </p>
            </div>
            {/* A failed load must not look like "no domains", or users add
                the same domain again. */}
            {isError ? (
              <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 p-4 text-sm">
                <p className="min-w-0">
                  Couldn&apos;t load domains.
                  {domainsError instanceof ApiError && <span className="text-muted-foreground"> {domainsError.message}</span>}
                </p>
                <Button size="sm" variant="outline" onClick={() => refetch()} disabled={isFetching}>
                  {isFetching && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
                  Retry
                </Button>
              </div>
            ) : domains && domains.length > 0 ? (
              <div className="overflow-x-auto -mx-6 px-6">
                <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Domain</TableHead>
                    <TableHead>Status</TableHead>
                    <TableHead>SSL</TableHead>
                    <TableHead>Created</TableHead>
                    <TableHead>Default</TableHead>
                    <TableHead className="w-[100px]"></TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {domains.map((domain) => (
                    <React.Fragment key={domain.id}>
                    <TableRow>
                      <TableCell>
                        <div className="flex items-center gap-2">
                          <IconGlobe className="h-4 w-4 text-muted-foreground" />
                          <span className="font-medium">{domain.domain}</span>
                          <a
                            href={`https://${domain.domain}`}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="text-muted-foreground hover:text-foreground"
                            aria-label={`Open ${domain.domain} in a new tab`}
                          >
                            <IconExternalLink className="h-3 w-3" />
                          </a>
                        </div>
                      </TableCell>
                      <TableCell>
                        {domain.verified ? (
                          <Badge variant="default" className="bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)] border-[rgba(var(--brand-rgb),0.2)]">
                            <IconCircleCheck className="mr-1 h-3 w-3" />
                            Verified
                          </Badge>
                        ) : (
                          <Badge variant="secondary" className="bg-amber-500/10 text-amber-600 border-amber-200">
                            <IconAlertCircle className="mr-1 h-3 w-3" />
                            Pending
                          </Badge>
                        )}
                      </TableCell>
                      <TableCell>{getSSLBadge(domain.sslStatus)}</TableCell>
                      <TableCell className="text-muted-foreground">
                        {formatDate(domain.createdAt)}
                      </TableCell>
                      <TableCell>
                        <Switch
                          checked={domain.isDefault}
                          disabled={domain.isDefault || !domain.verified}
                          onCheckedChange={() => setDefaultMutation.mutate(domain.id)}
                          aria-label={`Make ${domain.domain} the default domain`}
                        />
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1">
                          {!domain.verified && (
                            <Button
                              variant="ghost"
                              size="icon"
                              onClick={() => verifyDomainMutation.mutate(domain.id)}
                              disabled={isVerifying(domain.id)}
                              aria-label={`Check DNS for ${domain.domain}`}
                            >
                              {isVerifying(domain.id) ? (
                                <IconLoader2 className="h-4 w-4 animate-spin" />
                              ) : (
                                <IconRefresh className="h-4 w-4" />
                              )}
                            </Button>
                          )}
                          {REDIRECT_URL_EDITING && (
                          <Button
                            variant="ghost"
                            size="icon"
                            onClick={() => {
                              if (editingDomainId === domain.id) {
                                setEditingDomainId(null)
                              } else {
                                setEditingDomainId(domain.id)
                                setDomainExpiredUrl(domain.expired_url ?? "")
                                setDomainNotFoundUrl(domain.not_found_url ?? "")
                              }
                            }}
                            aria-label={`Redirect settings for ${domain.domain}`}
                            aria-expanded={editingDomainId === domain.id}
                          >
                            {editingDomainId === domain.id
                              ? <IconChevronUp className="h-4 w-4" />
                              : <IconSettings className="h-4 w-4" />}
                          </Button>
                          )}
                          <Button
                            variant="ghost"
                            size="icon"
                            className="text-destructive hover:text-destructive hover:bg-red-50"
                            onClick={() => {
                              setSelectedDomain(domain)
                              setDeleteMode("reassign")
                              setReassignTarget("platform")
                              setDeleteConfirmText("")
                              setShowDeleteDialog(true)
                              // Pull a fresh link_count so the modal never shows
                              // a stale "N active links" after links were deleted.
                              queryClient.invalidateQueries({ queryKey: ["domains", workspaceId] })
                            }}
                            aria-label={`Remove ${domain.domain}`}
                          >
                            <IconTrash className="h-4 w-4" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                    {editingDomainId === domain.id && (
                      <TableRow key={`${domain.id}-settings`}>
                        <TableCell colSpan={6} className="bg-muted/40 px-6 py-4">
                          <div className="grid gap-4 sm:grid-cols-2">
                            <div className="space-y-1">
                              <Label htmlFor={`domain-expired-url-${domain.id}`} className="text-xs">Expired Link URL</Label>
                              <Input
                                id={`domain-expired-url-${domain.id}`}
                                value={domainExpiredUrl}
                                onChange={(e) => setDomainExpiredUrl(e.target.value)}
                                placeholder="https://example.com/expired"
                                className="h-8 text-sm"
                              />
                              <p className="text-xs text-muted-foreground">Redirect destination when a link on this domain expires.</p>
                            </div>
                            <div className="space-y-1">
                              <Label htmlFor={`domain-not-found-url-${domain.id}`} className="text-xs">404 (Not Found) URL</Label>
                              <Input
                                id={`domain-not-found-url-${domain.id}`}
                                value={domainNotFoundUrl}
                                onChange={(e) => setDomainNotFoundUrl(e.target.value)}
                                placeholder="https://example.com/not-found"
                                className="h-8 text-sm"
                              />
                              <p className="text-xs text-muted-foreground">Redirect when an unknown short code is visited on this domain.</p>
                            </div>
                          </div>
                          <div className="mt-3 flex justify-end">
                            <Button
                              size="sm"
                              onClick={() => saveDomainSettingsMutation.mutate({
                                id: domain.id,
                                expiredUrl: domainExpiredUrl,
                                notFoundUrl: domainNotFoundUrl,
                              })}
                              disabled={saveDomainSettingsMutation.isPending}
                            >
                              {saveDomainSettingsMutation.isPending && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
                              Save
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    )}
                    </React.Fragment>
                  ))}
                </TableBody>
              </Table>
              </div>
            ) : (
              <EmptyState
                icon={IconGlobe}
                title="No custom domains"
                description="Add a custom domain to create branded short links."
                action={{
                  label: "Add Domain",
                  onClick: handleAddClick,
                }}
              />
            )}
          </div>
        </CardContent>
      </Card>

      {/* DNS Configuration Help */}
      <Card className="rounded-xl">
        <CardContent className="p-6">
          <div className="space-y-6">
            <div>
              <h2 className="text-base font-semibold">DNS Configuration Help</h2>
              <p className="text-sm text-muted-foreground">
                Learn how to configure DNS for your custom domains.
              </p>
            </div>
            <Accordion type="single" collapsible className="w-full">
              <AccordionItem value="point">
                <AccordionTrigger>How do I point my domain to TRIMS?</AccordionTrigger>
                <AccordionContent className="text-muted-foreground">
                  <ol className="list-decimal list-inside space-y-2">
                    <li>Log in to your domain registrar or DNS provider.</li>
                    <li>Open DNS management for your domain.</li>
                    {/* Must match the Configure DNS dialog below: one CNAME for a
                        subdomain or one A record for a root domain, and a TXT
                        record only when proxied or when verify asks for it. */}
                    <li>
                      Add the record shown after you add the domain: a <strong>CNAME record</strong> pointing to{" "}
                      <code className="px-1 py-0.5 bg-muted rounded">{TRIMS_CNAME_TARGET}</code> for a subdomain
                      (e.g. <code className="px-1 py-0.5 bg-muted rounded">link</code>), or an <strong>A record</strong> on{" "}
                      <code className="px-1 py-0.5 bg-muted rounded">@</code> pointing to{" "}
                      <code className="px-1 py-0.5 bg-muted rounded">{TRIMS_SERVER_IP}</code> for a root domain.
                    </li>
                    <li>
                      Only if you proxy the record through Cloudflare, or are asked for a TXT record: also add
                      the <strong>TXT verification record</strong> shown when you add the domain
                      (e.g. <code className="px-1 py-0.5 bg-muted rounded">_trims-verify.link</code> = <code className="px-1 py-0.5 bg-muted rounded">trims-verify=…</code>).
                    </li>
                    <li>Save and wait for DNS propagation (usually 5–30 minutes), then click verify.</li>
                  </ol>
                  <p className="mt-2">
                    On Cloudflare, set the record to <strong>DNS only</strong> (grey cloud) so certificate
                    issuance can complete.
                  </p>
                </AccordionContent>
              </AccordionItem>
              <AccordionItem value="apex">
                <AccordionTrigger>Can I use an apex/root domain?</AccordionTrigger>
                <AccordionContent className="text-muted-foreground">
                  <p className="mb-2">Yes. For a root domain (e.g. <code className="px-1 py-0.5 bg-muted rounded">brand.com</code> without a sub-host):</p>
                  <ul className="list-disc list-inside space-y-2">
                    <li>Add an A record on <code className="px-1 py-0.5 bg-muted rounded">@</code> pointing to <code className="px-1 py-0.5 bg-muted rounded">{TRIMS_SERVER_IP}</code>.</li>
                    <li>Providers that support ALIAS/ANAME can use those too. They resolve like an A record for the apex.</li>
                    <li>If the root domain already hosts your website, use a subdomain instead. Pointing the root at TRIMS would replace your site.</li>
                  </ul>
                </AccordionContent>
              </AccordionItem>
              <AccordionItem value="ssl">
                <AccordionTrigger>How does SSL work?</AccordionTrigger>
                <AccordionContent className="text-muted-foreground">
                  <p>
                    We automatically provision and renew free SSL certificates for every verified domain via
                    Let&apos;s Encrypt. Once your DNS record is live and the domain verifies, HTTPS is
                    issued automatically within a couple of minutes, no action needed.
                  </p>
                </AccordionContent>
              </AccordionItem>
            </Accordion>
          </div>
        </CardContent>
      </Card>

      {/* Add Domain Modal */}
      <Dialog open={showAddModal} onOpenChange={setShowAddModal}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Add Custom Domain</DialogTitle>
            <DialogDescription>
              Enter the domain you want to use for your short links.
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSubmit((data) => addDomainMutation.mutate(data))}>
            <div className="space-y-4 py-4">
              <div className="space-y-2">
                <Label htmlFor="domain">Domain</Label>
                <Input
                  id="domain"
                  placeholder="link.yourdomain.com"
                  {...register("domain")}
                />
                {errors.domain && (
                  <p className="text-sm text-destructive">{errors.domain.message}</p>
                )}
                <div className="rounded-md border border-[var(--border-subtle)] bg-muted/50 p-2.5 text-xs text-muted-foreground space-y-1">
                  <p>
                    Use a subdomain like <code className="px-1 py-0.5 bg-muted rounded">go.yourdomain.com</code> or{" "}
                    <code className="px-1 py-0.5 bg-muted rounded">link.yourdomain.com</code>.
                  </p>
                  <p>
                    If your root domain already hosts a website (e.g. on Cloudflare Pages, Vercel, or Netlify),
                    don&apos;t use the bare root: pointing it at TRIMS would replace your site. A subdomain keeps
                    your site intact.
                  </p>
                </div>
              </div>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setShowAddModal(false)}>
                Cancel
              </Button>
              <Button type="submit" disabled={addDomainMutation.isPending}>
                {addDomainMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
                Add Domain
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* DNS Instructions Modal */}
      <Dialog open={showDNSModal} onOpenChange={setShowDNSModal}>
        {/* Cap height so the dialog never runs off-screen; the body scrolls
            inside while the header/footer stay pinned. On desktop this keeps it
            a compact contained box; on mobile it's just a scrollable sheet. */}
        <DialogContent className="sm:max-w-lg max-h-[85vh] flex flex-col overflow-hidden">
          <DialogHeader>
            <DialogTitle>Configure DNS</DialogTitle>
            <DialogDescription>
              Add these DNS records to verify your domain.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-4 flex-1 min-h-0 overflow-y-auto">
            {(() => {
              const aName = getCNAMEHostLabel(dnsConfig?.domain || newDomainName)
              const txtValue = dnsConfig?.txtValue || selectedDomain?.txtValue || "trims-verify=..."
              // The verify TXT lives at _trims-verify.<domain>. In the DNS zone
              // that is the name "_trims-verify" for an apex, or
              // "_trims-verify.<sub>" for a sub-host (_trims-verify.go for
              // go.ratioai.in).
              const txtName = aName === "@" ? "_trims-verify" : `_trims-verify.${aName}`
              // A single field row: label + monospace value + its own copy button.
              const field = (label: string, value: string, copyKey: string) => (
                <div className="flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <span className="text-[12px] uppercase tracking-wide text-muted-foreground">{label}</span>
                    <p className="font-mono text-sm truncate">{value}</p>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    className="shrink-0"
                    onClick={() => copyToClipboard(value, copyKey)}
                    aria-label={`Copy ${label}`}
                  >
                    {copiedRecord === copyKey ? <IconCheck className="h-4 w-4" /> : <IconCopy className="h-4 w-4" />}
                  </Button>
                </div>
              )
              const isApex = aName === "@"
              return (
                <div className="p-4 bg-muted rounded-lg space-y-4">
                  <div className="space-y-2">
                    {isApex ? (
                      <>
                        <Label className="text-xs text-muted-foreground">A Record (points your domain at TRIMS)</Label>
                        <p className="font-mono text-sm">Type: <strong>A</strong></p>
                        {field("Name", "@", "rec-name")}
                        {field("Value", TRIMS_SERVER_IP, "rec-value")}
                        <p className="text-[12px] text-muted-foreground">
                          A root domain can&apos;t use a CNAME, so use an A record. <strong>@</strong> means the root of your domain (some providers want the bare domain or a blank name).
                        </p>
                      </>
                    ) : (
                      <>
                        <Label className="text-xs text-muted-foreground">CNAME Record (points your domain at TRIMS)</Label>
                        <p className="font-mono text-sm">Type: <strong>CNAME</strong></p>
                        {field("Name", aName, "rec-name")}
                        {field("Value", TRIMS_CNAME_TARGET, "rec-value")}
                      </>
                    )}
                    <p className="text-[12px] text-muted-foreground">
                      Leave it <strong>DNS only</strong> (not proxied). We verify and issue HTTPS automatically once it points here: usually within a minute or two.
                    </p>
                  </div>

                  {/* TXT is only needed when the domain is proxied through the
                      customer's own Cloudflare (so it resolves to Cloudflare, not
                      us, and resolution-based verification can't see it). */}
                  <details className="border-t border-[var(--border-subtle)] pt-3">
                    <summary className="cursor-pointer text-xs text-muted-foreground">
                      Proxying through Cloudflare, or asked for a TXT record? Add this TXT record.
                    </summary>
                    <div className="mt-2 space-y-2">
                      <p className="font-mono text-sm">Type: <strong>TXT</strong></p>
                      {field("Name", txtName, "txt-name")}
                      {field("Value", txtValue, "txt-value")}
                    </div>
                  </details>
                </div>
              )
            })()}

            {/* Setup steps */}
            <div className="rounded-lg border border-[var(--border-subtle)] p-4 space-y-2 text-sm">
              <p className="font-medium">How to set it up</p>
              <ol className="list-decimal list-inside space-y-1.5 text-muted-foreground">
                <li>Add the <strong>one record</strong> shown above at your DNS provider.</li>
                <li>
                  Leave it <strong>DNS only</strong> (not proxied). On <strong>Cloudflare</strong>,
                  click the orange cloud so it turns <strong>grey</strong>. On other registrars
                  (GoDaddy, Namecheap, etc.) a normal record is already &quot;DNS only&quot;.
                </li>
                <li>
                  Click <strong>Verify</strong>. We confirm it points to us and then issue and
                  renew a free HTTPS certificate automatically, no SSL settings to configure.
                </li>
              </ol>
            </div>

            <div className="flex items-start gap-2 p-3 bg-amber-500/10 text-amber-600 dark:text-[var(--warning)] rounded-lg text-sm">
              <IconAlertCircle className="h-4 w-4 mt-0.5 flex-shrink-0" />
              <p>
                DNS changes can take up to 48 hours to propagate, but usually complete within 5-30 minutes.
              </p>
            </div>
          </div>
          <DialogFooter>
            <Button onClick={() => setShowDNSModal(false)}>
              Done
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete Domain Dialog */}
      <AlertDialog open={showDeleteDialog} onOpenChange={setShowDeleteDialog}>
        <AlertDialogContent>
          {(() => {
            // Read the count from the freshest domains data (refetched when the
            // dialog opened), not the snapshot taken at click time, otherwise a
            // link deleted since opening would still show as "active".
            const liveDomain = (domains ?? []).find((d) => d.id === selectedDomain?.id) ?? selectedDomain
            const linkCount = liveDomain?.linkCount ?? 0
            const hasLinks = linkCount > 0
            const reassignTargets = (domains ?? []).filter(
              (d) => d.verified && d.id !== selectedDomain?.id,
            )
            const confirmMatches =
              deleteConfirmText.trim().toLowerCase() === (selectedDomain?.domain ?? "").toLowerCase()
            // Permanent link deletion requires typing the domain name.
            const confirmDisabled =
              deleteDomainMutation.isPending ||
              (hasLinks && deleteMode === "delete" && !confirmMatches)

            const handleConfirm = () => {
              if (!selectedDomain) return
              if (!hasLinks) {
                deleteDomainMutation.mutate({ id: selectedDomain.id })
                return
              }
              if (deleteMode === "reassign") {
                deleteDomainMutation.mutate({
                  id: selectedDomain.id,
                  opts: {
                    onLinks: "reassign",
                    target: reassignTarget === "platform" ? undefined : reassignTarget,
                  },
                })
              } else {
                deleteDomainMutation.mutate({
                  id: selectedDomain.id,
                  opts: { onLinks: "delete" },
                })
              }
            }

            return (
              <>
                <AlertDialogHeader>
                  <AlertDialogTitle>Remove {selectedDomain?.domain}</AlertDialogTitle>
                  <AlertDialogDescription asChild>
                    <div>
                      {hasLinks ? (
                        <span className="block">
                          This domain has{" "}
                          <span className="font-semibold text-[var(--text-100)]">
                            {linkCount} active link{linkCount === 1 ? "" : "s"}
                          </span>
                          . Once the domain is removed, those links stop resolving on{" "}
                          <span className="font-mono">{selectedDomain?.domain}</span>. Choose what to do
                          with them.
                        </span>
                      ) : (
                        <span className="block">
                          Are you sure you want to remove this domain? This can&apos;t be undone.
                        </span>
                      )}
                    </div>
                  </AlertDialogDescription>
                </AlertDialogHeader>

                {hasLinks && (
                  <div className="space-y-3 py-1">
                    {/* Option 1: reassign (default, least destructive) */}
                    <button
                      type="button"
                      onClick={() => setDeleteMode("reassign")}
                      className={cn(
                        "w-full text-left rounded-lg border p-3 transition-colors",
                        deleteMode === "reassign"
                          ? "border-[var(--brand)] bg-[var(--brand-subtle)]"
                          : "border-[var(--border-default)] hover:bg-[var(--bg-overlay)]",
                      )}
                    >
                      <div className="flex items-center gap-2">
                        <span
                          className={cn(
                            "h-4 w-4 rounded-full border-2 flex items-center justify-center",
                            deleteMode === "reassign" ? "border-[var(--brand)]" : "border-[var(--border-default)]",
                          )}
                        >
                          {deleteMode === "reassign" && <span className="h-2 w-2 rounded-full bg-[var(--brand)]" />}
                        </span>
                        <span className="text-sm font-medium">Move links to another domain</span>
                        <Badge variant="secondary" className="ml-auto text-[11px]">Recommended</Badge>
                      </div>
                      <p className="mt-1 pl-6 text-xs text-muted-foreground">
                        The short code is kept, so links keep working on the new domain.
                      </p>
                      {deleteMode === "reassign" && (
                        <div className="mt-2 pl-6" onClick={(e) => e.stopPropagation()}>
                          <Select value={reassignTarget} onValueChange={setReassignTarget}>
                            <SelectTrigger className="h-9 text-sm">
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              <SelectItem value="platform">{SITE_HOST} (default)</SelectItem>
                              {reassignTargets.map((d) => (
                                <SelectItem key={d.id} value={d.id}>{d.domain}</SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </div>
                      )}
                    </button>

                    {/* Option 2: permanent delete (type-to-confirm) */}
                    <button
                      type="button"
                      onClick={() => setDeleteMode("delete")}
                      className={cn(
                        "w-full text-left rounded-lg border p-3 transition-colors",
                        deleteMode === "delete"
                          ? "border-destructive bg-destructive/5"
                          : "border-[var(--border-default)] hover:bg-[var(--bg-overlay)]",
                      )}
                    >
                      <div className="flex items-center gap-2">
                        <span
                          className={cn(
                            "h-4 w-4 rounded-full border-2 flex items-center justify-center",
                            deleteMode === "delete" ? "border-destructive" : "border-[var(--border-default)]",
                          )}
                        >
                          {deleteMode === "delete" && <span className="h-2 w-2 rounded-full bg-destructive" />}
                        </span>
                        <span className="text-sm font-medium text-destructive">
                          Delete {linkCount} link{linkCount === 1 ? "" : "s"} permanently
                        </span>
                      </div>
                      <p className="mt-1 pl-6 text-xs text-muted-foreground">
                        Every link on this domain will be deleted. This can&apos;t be undone.
                      </p>
                      {deleteMode === "delete" && (
                        <div className="mt-2 pl-6 space-y-1.5" onClick={(e) => e.stopPropagation()}>
                          <Label htmlFor="delete-domain-confirm" className="text-xs text-muted-foreground">
                            Type <span className="font-mono font-semibold text-[var(--text-100)]">{selectedDomain?.domain}</span> to confirm
                          </Label>
                          <Input
                            id="delete-domain-confirm"
                            value={deleteConfirmText}
                            onChange={(e) => setDeleteConfirmText(e.target.value)}
                            placeholder={selectedDomain?.domain}
                            className="h-9 text-sm"
                            autoComplete="off"
                          />
                        </div>
                      )}
                    </button>
                  </div>
                )}

                <AlertDialogFooter>
                  <AlertDialogCancel>Cancel</AlertDialogCancel>
                  <AlertDialogAction
                    className={cn(
                      (!hasLinks || deleteMode === "delete")
                        ? "bg-destructive text-destructive-foreground hover:bg-destructive/90"
                        : "",
                    )}
                    disabled={confirmDisabled}
                    onClick={(e) => { e.preventDefault(); handleConfirm() }}
                  >
                    {deleteDomainMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
                    {!hasLinks
                      ? "Remove Domain"
                      : deleteMode === "reassign"
                        ? "Move links & remove domain"
                        : "Delete links & remove domain"}
                  </AlertDialogAction>
                </AlertDialogFooter>
              </>
            )
          })()}
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
