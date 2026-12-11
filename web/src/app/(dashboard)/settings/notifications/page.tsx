"use client";

import { useState, useEffect } from "react";
import Link from "next/link";
import { toast } from "sonner";
import { useAppStore } from "@/lib/store";
import { apiFetch } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { IconBell, IconBrandSlack, IconLoader, IconMail } from "@tabler/icons-react";

interface NotificationSetting {
  id: string;
  label: string;
  description: string;
  enabled: boolean;
}

const USAGE_ALERTS: NotificationSetting[] = [
  { id: "click_milestones", label: "Link Click Milestones", description: "Get notified when links hit 100, 1K, 10K clicks", enabled: true },
  { id: "traffic_spikes", label: "Traffic Spike Alerts", description: "Alert when traffic is unusually high", enabled: true },
  { id: "quota_warning", label: "Monthly Quota Warning", description: "Warning at 80% of monthly quota", enabled: true },
  { id: "link_expiry", label: "Link Expiry Warnings", description: "Reminder 24h before a link expires", enabled: true },
];

const SECURITY_ALERTS: NotificationSetting[] = [
  { id: "new_device_login", label: "New Device Login", description: "Alert when logging in from a new device", enabled: true },
  { id: "new_country_login", label: "New Country Login", description: "Alert when logging in from a new country", enabled: true },
  { id: "password_changed", label: "Password Changed", description: "Notification when your password is changed", enabled: true },
  { id: "2fa_disabled", label: "2FA Disabled", description: "Alert when 2FA is turned off", enabled: true },
];

const TEAM_ALERTS: NotificationSetting[] = [
  { id: "member_joined", label: "New Member Joined", description: "When someone joins your workspace", enabled: true },
  { id: "member_removed", label: "Member Removed", description: "When someone is removed from your workspace", enabled: true },
];

const INAPP_NOTIFICATIONS: NotificationSetting[] = [
  { id: "realtime_clicks", label: "Realtime Click Alerts", description: "See clicks as they happen in the dashboard", enabled: true },
  { id: "security_alerts", label: "Security Alerts", description: "Login attempts and suspicious activity", enabled: true },
  { id: "system_updates", label: "System Updates", description: "New features and maintenance notifications", enabled: false },
];

// Usage, Security and Team alerts (and Link Clicked below) are saved, but no
// backend sender reads them yet, so their switches are disabled and say so.
// Re-enable a group once its sender honours the `extra` key.
const NOT_SENT_YET = "These alerts aren't sent yet.";

export default function NotificationSettingsPage() {
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  // The switches only render once the saved preferences have loaded. Showing the
  // hardcoded defaults first made them look like the user's real settings, and a
  // toggle made before the response arrived was overwritten by it.
  const [loadState, setLoadState] = useState<"loading" | "ready" | "error">("loading");
  const [loadError, setLoadError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);

  // Event preferences, saved on the server
  const [eventPrefs, setEventPrefs] = useState({
    linkCreated: true,
    linkClicked: false,
    leadCreated: true,
    saleCreated: true,
    domainVerified: true,
    weeklySummary: true,
    memberInvited: true,
  });

  const [usageSettings, setUsageSettings] = useState(USAGE_ALERTS);
  const [securitySettings, setSecuritySettings] = useState(SECURITY_ALERTS);
  const [teamSettings, setTeamSettings] = useState(TEAM_ALERTS);
  const [inAppSettings, setInAppSettings] = useState(INAPP_NOTIFICATIONS);

  // Load persisted prefs: the 7 typed event columns + the free-form `extra`
  // map that stores the Usage/Security/Team/In-App toggle groups.
  useEffect(() => {
    if (!workspaceId) return;
    let cancelled = false;
    setLoadState("loading");
    setLoadError(null);
    apiFetch<Record<string, unknown> & { extra?: Record<string, boolean> }>(
      `/api/notification-preferences?workspaceId=${workspaceId}`
    )
      .then((data) => {
        if (cancelled) return;
        setEventPrefs((prev) => {
          const next = { ...prev };
          (Object.keys(prev) as (keyof typeof prev)[]).forEach((k) => {
            if (typeof data[k] === "boolean") next[k] = data[k] as boolean;
          });
          return next;
        });
        const extra = data.extra ?? {};
        const apply = (list: NotificationSetting[]) =>
          list.map((s) => (s.id in extra ? { ...s, enabled: !!extra[s.id] } : s));
        setUsageSettings(apply);
        setSecuritySettings(apply);
        setTeamSettings(apply);
        setInAppSettings(apply);
        setLoadState("ready");
      })
      .catch((e) => {
        if (cancelled) return;
        setLoadError(e instanceof Error ? e.message : null);
        setLoadState("error");
      });
    return () => { cancelled = true; };
  }, [workspaceId, reloadKey]);

  const toggleEventPref = async (key: string) => {
    const newVal = !eventPrefs[key as keyof typeof eventPrefs];
    setEventPrefs(prev => ({ ...prev, [key]: newVal }));
    try {
      await apiFetch('/api/notification-preferences', {
        method: 'PATCH',
        body: JSON.stringify({ workspaceId, [key]: newVal }),
      });
    } catch (e) {
      setEventPrefs(prev => ({ ...prev, [key]: !newVal }));
      toast.error(e instanceof Error ? e.message : 'Failed to update preference');
    }
  };

  const toggleSetting = (
    settings: NotificationSetting[],
    setSettings: React.Dispatch<React.SetStateAction<NotificationSetting[]>>,
    id: string
  ) => {
    const current = settings.find((s) => s.id === id);
    if (!current) return;
    const newVal = !current.enabled;
    setSettings((prev) => prev.map((s) => (s.id === id ? { ...s, enabled: newVal } : s)));
    if (!workspaceId) return;
    // Persist to the free-form `extra` blob so the choice survives a reload.
    apiFetch("/api/notification-preferences", {
      method: "PATCH",
      body: JSON.stringify({ workspaceId, extra: { [id]: newVal } }),
    }).catch((e) => {
      setSettings((prev) => prev.map((s) => (s.id === id ? { ...s, enabled: !newVal } : s)));
      toast.error(e instanceof Error ? e.message : "Failed to update preference");
    });
  };

  // Each switch saves on change (with rollback above), so there is no Save
  // button: it suggested nothing was stored until it was pressed, and it
  // re-sent every value at once.

  const EVENT_PREFS_CONFIG = [
    { key: 'linkCreated', label: 'Link Created', desc: 'When a new link is created in this workspace' },
    // No code sends a link-clicked notification yet, so this one is disabled.
    { key: 'linkClicked', label: 'Link Clicked', desc: 'Not sent yet.', notSent: true },
    { key: 'leadCreated', label: 'Lead Created', desc: 'When a new lead is tracked' },
    { key: 'saleCreated', label: 'Sale Created', desc: 'When a new sale is recorded' },
    { key: 'domainVerified', label: 'Domain Verified', desc: 'When a custom domain is verified' },
    { key: 'memberInvited', label: 'Member Invited', desc: 'When a new member is invited to the workspace' },
    { key: 'weeklySummary', label: 'Weekly Summary', desc: 'Weekly performance digest email' },
  ];

  // No workspace yet counts as loading too, so nothing flashes before it hydrates.
  if (loadState === "loading") {
    return (
      <div className="space-y-6">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-64 w-full" />
      </div>
    );
  }

  if (loadState === "error") {
    return (
      <div className="space-y-6">
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Notifications</h2>
        <Card>
          <CardContent role="alert" className="flex flex-col items-center gap-3 py-10 text-center">
            <div className="space-y-1">
              <p className="text-sm font-medium">Couldn&apos;t load your notification preferences.</p>
              {loadError && <p className="text-xs text-muted-foreground">{loadError}</p>}
            </div>
            <Button variant="outline" size="sm" onClick={() => setReloadKey((k) => k + 1)}>
              Retry
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <header>
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Notifications</h2>
        <p className="text-sm text-[var(--text-300)] md:mt-1">Changes save as you switch them.</p>
      </header>

      {/* Event preferences, saved on the server */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Event Notifications</CardTitle>
          <CardDescription>
            Choose which workspace events trigger notifications
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {EVENT_PREFS_CONFIG.map(ep => (
            <div key={ep.key} className="flex items-center justify-between">
              <div className="space-y-0.5">
                <Label htmlFor={`ev-${ep.key}`} className="text-sm font-medium cursor-pointer">{ep.label}</Label>
                <p className="text-xs text-muted-foreground">{ep.desc}</p>
              </div>
              <Switch
                id={`ev-${ep.key}`}
                checked={eventPrefs[ep.key as keyof typeof eventPrefs]}
                onCheckedChange={() => toggleEventPref(ep.key)}
                disabled={ep.notSent}
              />
            </div>
          ))}
        </CardContent>
      </Card>

      {/* Usage Alerts */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Usage Alerts</CardTitle>
          <CardDescription>{NOT_SENT_YET}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {usageSettings.map((setting) => (
            <div key={setting.id} className="flex items-center justify-between">
              <div className="space-y-0.5">
                <Label htmlFor={setting.id} className="text-sm font-medium cursor-pointer">
                  {setting.label}
                </Label>
                <p className="text-xs text-muted-foreground">{setting.description}</p>
              </div>
              <Switch
                id={setting.id}
                checked={setting.enabled}
                onCheckedChange={() => toggleSetting(usageSettings, setUsageSettings, setting.id)}
                disabled
              />
            </div>
          ))}
        </CardContent>
      </Card>

      {/* Security Alerts */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Security Alerts</CardTitle>
          <CardDescription>{NOT_SENT_YET}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {securitySettings.map((setting) => (
            <div key={setting.id} className="flex items-center justify-between">
              <div className="space-y-0.5">
                <Label htmlFor={setting.id} className="text-sm font-medium cursor-pointer">
                  {setting.label}
                </Label>
                <p className="text-xs text-muted-foreground">{setting.description}</p>
              </div>
              <Switch
                id={setting.id}
                checked={setting.enabled}
                onCheckedChange={() => toggleSetting(securitySettings, setSecuritySettings, setting.id)}
                disabled
              />
            </div>
          ))}
        </CardContent>
      </Card>

      {/* Team Alerts */}
      <Card>
        <CardHeader>
          <CardTitle className="text-base">Team Alerts</CardTitle>
          <CardDescription>{NOT_SENT_YET}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {teamSettings.map((setting) => (
            <div key={setting.id} className="flex items-center justify-between">
              <div className="space-y-0.5">
                <Label htmlFor={setting.id} className="text-sm font-medium cursor-pointer">
                  {setting.label}
                </Label>
                <p className="text-xs text-muted-foreground">{setting.description}</p>
              </div>
              <Switch
                id={setting.id}
                checked={setting.enabled}
                onCheckedChange={() => toggleSetting(teamSettings, setTeamSettings, setting.id)}
                disabled
              />
            </div>
          ))}
        </CardContent>
      </Card>

      {/* Slack. The working route today is the Workflows "Send Slack Message" action (an
          incoming-webhook URL), so point there; the Integrations page is not live yet. */}
      <Card>
        <CardHeader>
          <div className="flex items-center gap-2">
            <IconBrandSlack className="h-5 w-5 text-muted-foreground" aria-hidden="true" />
            <CardTitle className="text-base">Slack notifications</CardTitle>
          </div>
          <CardDescription>
            One-click Slack isn&apos;t available yet. To post events to a Slack channel now, create a workflow
            with the Send Slack Message action.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Button asChild variant="outline" size="sm">
            <Link href="/workflows">Open Workflows</Link>
          </Button>
        </CardContent>
      </Card>
    </div>
  );
}
