"use client";

/**
 * Messages: write once, reach users.
 *
 * "All users" sends one message to every account: a website notification under
 * the bell, an email through Brevo, or both. "One user" sends to a single
 * account by its email address.
 *
 * The server does the guarding: superadmin plus a fresh 2FA code to send, the
 * recipients chosen from the accounts (never typed addresses), plain text only,
 * one email run at a time, a daily cap, an email cap that protects the sign-in
 * email quota, and an audit-log entry with the full text. This page shows those
 * limits before the operator hits them.
 */

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { IconBell, IconLoader2, IconMail, IconSend } from "@tabler/icons-react";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import {
  ConfirmDialog, EmptyState, ErrorState, LoadingBlock, Panel, Pill, Segmented, StatTile, Table, Td, Th, Tr, relativeTime,
} from "@/components/admin/ui";
import { ChannelOption, MESSAGE_MAX, SUBJECT_MAX, charCount } from "@/components/admin/message-user-dialog";
import { cn } from "@/lib/utils";

type Overview = Awaited<ReturnType<typeof api.admin.broadcasts>>;
type Broadcast = Overview["broadcasts"][number];
type Audience = "all" | "one";

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

function statusPill(b: Broadcast) {
  if (b.status === "sending") return <Pill tone="info">sending</Pill>;
  if (b.status === "stopped") return <Pill tone="warn">stopped</Pill>;
  return <Pill tone="good">done</Pill>;
}

export default function AdminMessagesPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";

  const [data, setData] = useState<Overview | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [audience, setAudience] = useState<Audience>("all");
  const [oneEmail, setOneEmail] = useState("");
  const [sendNotification, setSendNotification] = useState(true);
  const [sendEmail, setSendEmail] = useState(true);
  const [subject, setSubject] = useState("");
  const [message, setMessage] = useState("");
  const [sending, setSending] = useState(false);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [stopTarget, setStopTarget] = useState<Broadcast | null>(null);

  const load = useCallback(async () => {
    try {
      const d = await api.admin.broadcasts();
      setData(d);
      setLoadError(null);
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : "Couldn't load messages");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // While emails are going out, keep the progress moving on screen.
  const anySending = !!data?.broadcasts.some((b) => b.status === "sending");
  useEffect(() => {
    if (!anySending) return;
    const t = setInterval(() => void load(), 4000);
    return () => clearInterval(t);
  }, [anySending, load]);

  const subjectLen = charCount(subject);
  const messageLen = charCount(message);
  const noChannel = !sendEmail && !sendNotification;
  const toAll = audience === "all";

  // Reasons the Send button is off, shown under the form rather than discovered
  // as an error after clicking.
  const blockers: string[] = [];
  if (!isSuper) blockers.push("Only a superadmin can send messages.");
  if (data && sendEmail && !data.emailConfigured) blockers.push("Email isn't set up on the server, so untick Email.");
  if (data && toAll && data.limits.sentToday >= data.limits.perDay) {
    blockers.push(`You've sent ${data.limits.perDay} messages to all users in the last 24 hours. Try again later.`);
  }
  if (data && toAll && sendEmail && data.audience.emailable > data.limits.maxEmails) {
    blockers.push(
      `Email would go to ${data.audience.emailable} people, over the limit of ${data.limits.maxEmails}. Send a website notification only, or raise ADMIN_BROADCAST_MAX_EMAILS on the server.`
    );
  }
  if (toAll && sendEmail && anySending) blockers.push("The last message's emails are still going out.");

  const formReady =
    !noChannel &&
    subjectLen > 0 &&
    subjectLen <= SUBJECT_MAX &&
    messageLen > 0 &&
    messageLen <= MESSAGE_MAX &&
    (toAll || EMAIL_RE.test(oneEmail.trim()));
  const canSend = !sending && formReady && blockers.length === 0;

  const clearDraft = () => {
    setSubject("");
    setMessage("");
  };

  const sendToAll = async () => {
    setSending(true);
    try {
      const res = await api.admin.sendBroadcast({ subject, message, sendEmail, sendNotification });
      const parts: string[] = [];
      if (sendNotification) parts.push(`${res.notificationsCreated.toLocaleString()} notifications delivered`);
      if (sendEmail) {
        parts.push(
          res.emailRecipients > 0
            ? `${res.emailRecipients.toLocaleString()} emails going out now`
            : "no verified email addresses"
        );
      }
      toast.success(`Sent to all users: ${parts.join(", ")}`);
      clearDraft();
      await load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "The message was not sent");
    } finally {
      setSending(false);
    }
  };

  const sendToOne = async () => {
    setSending(true);
    try {
      const wanted = oneEmail.trim().toLowerCase();
      // The server takes an account id, never an address, so look the account up.
      const found = await api.admin.users(wanted);
      const match = found.users.find((u) => u.email.toLowerCase() === wanted);
      if (!match) {
        toast.error("No TRIMS account uses that email address.");
        return;
      }
      const res = await api.admin.messageUser({
        userId: match.id,
        subject,
        message,
        sendEmail,
        sendNotification,
      });
      if (res.warning) toast.warning(res.warning);
      else toast.success(`Sent to ${res.to}`);
      clearDraft();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "The message was not sent");
    } finally {
      setSending(false);
    }
  };

  const stop = async (b: Broadcast) => {
    try {
      await api.admin.stopBroadcast(b.id);
      toast.success("Stopped. No more emails will go out for this message.");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Couldn't stop it");
    } finally {
      void load();
    }
  };

  if (loading) return <LoadingBlock label="Loading messages" />;

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold text-[#EDEDED]">Messages</h1>
        <p className="mt-1 text-[13px] text-[#8F8F8F]">
          Write to every user, or to one person, as a website notification, an email, or both.
        </p>
      </div>

      {loadError && !data ? (
        <Panel>
          <ErrorState title="Couldn't load messages" message={loadError} onRetry={() => void load()} />
        </Panel>
      ) : (
        data && (
          <div className="grid gap-3 sm:grid-cols-3">
            <StatTile label="Users" value={data.audience.users.toLocaleString()} hint="Get website notifications" />
            <StatTile
              label="Verified emails"
              value={data.audience.emailable.toLocaleString()}
              hint={`Get emails · limit ${data.limits.maxEmails.toLocaleString()} per message`}
            />
            <StatTile
              label="Sent to all, 24 h"
              value={`${data.limits.sentToday} / ${data.limits.perDay}`}
              tone={data.limits.sentToday >= data.limits.perDay ? "warn" : "default"}
            />
          </div>
        )
      )}

      <Panel
        title="Write a message"
        description="Plain text. Line breaks are kept, and any HTML is shown as text. Sending asks for your 2FA code."
      >
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            if (!canSend) return;
            if (toAll) setConfirmOpen(true);
            else void sendToOne();
          }}
        >
          <div className="flex flex-wrap items-center gap-3">
            <Segmented<Audience>
              value={audience}
              onChange={setAudience}
              options={[
                { value: "all", label: "All users", count: data?.audience.users },
                { value: "one", label: "One user" },
              ]}
            />
            {!toAll && (
              <Input
                value={oneEmail}
                onChange={(e) => setOneEmail(e.target.value)}
                placeholder="their@email.com"
                type="email"
                autoComplete="off"
                aria-label="The user's email address"
                className="h-9 w-full max-w-xs"
              />
            )}
          </div>

          <fieldset className="space-y-2">
            <legend className="mb-2 text-[12px] font-medium text-[#A1A1A1]">Send as</legend>
            <div className="grid gap-2 sm:grid-cols-2">
              <ChannelOption
                on={sendNotification}
                onToggle={() => setSendNotification((v) => !v)}
                icon={IconBell}
                title="Website notification"
                detail={
                  toAll && data
                    ? `${data.audience.users.toLocaleString()} users, under the bell`
                    : "Under the bell in TRIMS"
                }
              />
              <ChannelOption
                on={sendEmail}
                onToggle={() => setSendEmail((v) => !v)}
                icon={IconMail}
                title="Email"
                detail={
                  toAll && data
                    ? `${data.audience.emailable.toLocaleString()} verified addresses, through Brevo`
                    : "Their account's address, through Brevo"
                }
              />
            </div>
            {noChannel && <p className="text-[12px] text-amber-400">Pick at least one.</p>}
          </fieldset>

          <div className="space-y-1.5">
            <div className="flex items-baseline justify-between gap-2">
              <label htmlFor="broadcast-subject" className="text-[12px] font-medium text-[#A1A1A1]">
                Subject
              </label>
              <span className={cn("tabnum text-[11px]", subjectLen > SUBJECT_MAX ? "text-red-400" : "text-[#6B6B6B]")}>
                {subjectLen}/{SUBJECT_MAX}
              </span>
            </div>
            <Input
              id="broadcast-subject"
              value={subject}
              onChange={(e) => setSubject(e.target.value)}
              placeholder="e.g. New: QR codes with your logo"
              autoComplete="off"
            />
            <p className="text-[11px] text-[#6B6B6B]">Also the notification title.</p>
          </div>

          <div className="space-y-1.5">
            <div className="flex items-baseline justify-between gap-2">
              <label htmlFor="broadcast-message" className="text-[12px] font-medium text-[#A1A1A1]">
                Message
              </label>
              <span className={cn("tabnum text-[11px]", messageLen > MESSAGE_MAX ? "text-red-400" : "text-[#6B6B6B]")}>
                {messageLen.toLocaleString()}/{MESSAGE_MAX.toLocaleString()}
              </span>
            </div>
            <Textarea
              id="broadcast-message"
              value={message}
              onChange={(e) => setMessage(e.target.value)}
              rows={10}
              placeholder="Write your message."
              className="resize-y"
            />
          </div>

          {blockers.length > 0 && (
            <ul className="space-y-1">
              {blockers.map((b) => (
                <li key={b} className="text-[12px] text-amber-400">
                  {b}
                </li>
              ))}
            </ul>
          )}

          <div className="flex justify-end">
            <Button type="submit" disabled={!canSend} className="gap-1.5">
              {sending ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconSend className="h-4 w-4" />}
              {toAll ? "Send to all users" : "Send to this user"}
            </Button>
          </div>
        </form>
      </Panel>

      <Panel
        title="Sent to all users"
        description="The last 20. Emails go out in the background, about five a second."
        bodyClassName="px-0 py-0"
      >
        {!data || data.broadcasts.length === 0 ? (
          <EmptyState title="Nothing sent to all users yet." />
        ) : (
          <Table
            head={
              <>
                <Th>Sent</Th>
                <Th>Message</Th>
                <Th>Where</Th>
                <Th>Delivered</Th>
                <Th>Status</Th>
                <Th />
              </>
            }
          >
            {data.broadcasts.map((b) => (
              <Tr key={b.id}>
                <Td className="whitespace-nowrap align-top text-[#8F8F8F]">
                  <div>{relativeTime(b.createdAt)}</div>
                  <div className="max-w-[160px] truncate text-[12px] text-[#6B6B6B]">{b.sentBy}</div>
                </Td>
                <Td className="max-w-[360px] align-top">
                  <div className="truncate font-medium text-[#EDEDED]">{b.subject}</div>
                  <div className="line-clamp-2 whitespace-pre-line text-[12px] text-[#8F8F8F]">{b.message}</div>
                </Td>
                <Td className="align-top">
                  <div className="flex flex-wrap gap-1">
                    {b.sendNotification && <Pill>bell</Pill>}
                    {b.sendEmail && <Pill>email</Pill>}
                  </div>
                </Td>
                <Td className="whitespace-nowrap align-top text-[12px] text-[#A1A1A1]">
                  {b.sendNotification && <div>{b.notificationsCreated.toLocaleString()} notified</div>}
                  {b.sendEmail && (
                    <div>
                      {b.emailsSent.toLocaleString()} of {b.emailRecipients.toLocaleString()} emailed
                      {b.emailsFailed > 0 && <span className="text-red-400"> · {b.emailsFailed} failed</span>}
                    </div>
                  )}
                </Td>
                <Td className="align-top">
                  {statusPill(b)}
                  {b.lastError && (
                    <div className="mt-1 max-w-[220px] text-[11px] leading-snug text-[#8F8F8F]">{b.lastError}</div>
                  )}
                </Td>
                <Td className="align-top">
                  {isSuper && b.status === "sending" && (
                    <Button size="sm" variant="outline" onClick={() => setStopTarget(b)}>
                      Stop
                    </Button>
                  )}
                </Td>
              </Tr>
            ))}
          </Table>
        )}
      </Panel>

      <ConfirmDialog
        open={confirmOpen}
        onOpenChange={setConfirmOpen}
        title="Send this to all users?"
        description={
          <div className="space-y-2">
            <p className="font-medium text-[#EDEDED]">{subject.trim()}</p>
            <ul className="list-disc space-y-0.5 pl-4">
              {sendNotification && <li>Website notification to {data?.audience.users.toLocaleString() ?? "every"} users.</li>}
              {sendEmail && (
                <li>
                  Email to {data?.audience.emailable.toLocaleString() ?? "every verified"} addresses. This uses that many
                  of your Brevo emails today.
                </li>
              )}
            </ul>
            <p>It can&apos;t be unsent. You can stop emails that haven&apos;t gone out yet.</p>
          </div>
        }
        confirmLabel="Send to all users"
        onConfirm={() => void sendToAll()}
      />

      <ConfirmDialog
        open={!!stopTarget}
        onOpenChange={(o) => {
          if (!o) setStopTarget(null);
        }}
        title="Stop the emails for this message?"
        description={
          <p>
            Emails that haven&apos;t gone out yet are cancelled
            {stopTarget ? ` (${(stopTarget.emailRecipients - stopTarget.emailsSent - stopTarget.emailsFailed).toLocaleString()} left)` : ""}.
            Website notifications already delivered stay.
          </p>
        }
        confirmLabel="Stop emails"
        destructive
        onConfirm={() => {
          if (stopTarget) void stop(stopTarget);
          setStopTarget(null);
        }}
      />
    </div>
  );
}
