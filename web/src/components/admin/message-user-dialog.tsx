"use client";

import { useState } from "react";
import { toast } from "sonner";
import { IconBell, IconCheck, IconLoader2, IconMail, IconSend } from "@tabler/icons-react";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";

// The server's caps (internal/email/operator_message.go), in characters. The
// server enforces them; these keep the counters and the Send button accurate.
// Shared with the Messages page (/admin/messages).
export const SUBJECT_MAX = 120;
export const MESSAGE_MAX = 5000;

/** Characters, not UTF-16 units, so an emoji counts once, as on the server. */
export const charCount = (s: string) => Array.from(s.trim()).length;

/** One "send as" choice: a checkbox drawn as a card. */
export function ChannelOption({
  on,
  onToggle,
  icon: Icon,
  title,
  detail,
}: {
  on: boolean;
  onToggle: () => void;
  icon: typeof IconMail;
  title: string;
  detail: string;
}) {
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={on}
      onClick={onToggle}
      className={cn(
        "flex min-w-0 items-start gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/30",
        on ? "border-white/[0.28] bg-white/[0.06]" : "border-white/[0.08] hover:bg-white/[0.03]"
      )}
    >
      <span
        className={cn(
          "mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded border",
          on ? "border-white bg-white text-black" : "border-white/[0.3]"
        )}
        aria-hidden="true"
      >
        {on && <IconCheck className="h-3 w-3" stroke={3} />}
      </span>
      <span className="min-w-0">
        <span className="flex items-center gap-1.5 text-[13px] font-medium text-[#EDEDED]">
          <Icon className="h-3.5 w-3.5 text-[#A1A1A1]" aria-hidden="true" />
          {title}
        </span>
        <span className="mt-0.5 block truncate text-[12px] text-[#8F8F8F]">{detail}</span>
      </span>
    </button>
  );
}

/**
 * Compose a message to one customer: a website notification (the bell), an
 * email through Brevo, or both.
 *
 * The server picks the recipient from the account, requires superadmin and a
 * fresh 2FA step-up (the api client opens the 2FA prompt and replays the send),
 * caps how many go out, and writes each one to the audit log.
 */
export function MessageUserDialog({
  open,
  onOpenChange,
  userId,
  email,
  emailVerified,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  userId: string;
  email: string;
  emailVerified: boolean;
}) {
  const [sendNotification, setSendNotification] = useState(true);
  const [sendEmail, setSendEmail] = useState(true);
  const [subject, setSubject] = useState("");
  const [message, setMessage] = useState("");
  const [sending, setSending] = useState(false);

  const subjectLen = charCount(subject);
  const messageLen = charCount(message);
  const noChannel = !sendEmail && !sendNotification;
  const canSend =
    !sending &&
    !noChannel &&
    subjectLen > 0 &&
    subjectLen <= SUBJECT_MAX &&
    messageLen > 0 &&
    messageLen <= MESSAGE_MAX;

  const send = async () => {
    if (!canSend) return;
    setSending(true);
    try {
      const res = await api.admin.messageUser({ userId, subject, message, sendEmail, sendNotification });
      if (res.warning) {
        toast.warning(res.warning);
      } else {
        const via = [res.emailSent && "email", res.notificationSent && "website notification"]
          .filter(Boolean)
          .join(" and ");
        toast.success(`Sent to ${res.to} by ${via}`);
      }
      // The draft is kept until it is sent, so closing by mistake loses nothing.
      setSubject("");
      setMessage("");
      onOpenChange(false);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "The message was not sent");
    } finally {
      setSending(false);
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        // Closing mid-send would hide whether it went out.
        if (!o && sending) return;
        onOpenChange(o);
      }}
    >
      {/* `admin-shell`: Radix portals this outside the console layout. */}
      <DialogContent className="admin-shell max-h-[92vh] w-[calc(100%-2rem)] overflow-y-auto border-white/[0.1] bg-black text-[#EDEDED] sm:max-w-[620px]">
        <DialogHeader className="pr-8">
          <DialogTitle className="flex items-center gap-2 text-[15px]">
            <IconSend className="h-4 w-4 text-[#A1A1A1]" aria-hidden="true" />
            Message this user
          </DialogTitle>
          <DialogDescription className="text-[12.5px] leading-relaxed text-[#8F8F8F]">
            Goes only to <span className="break-all text-[#EDEDED]">{email}</span>. Sending asks for your
            2FA code and is saved in the audit log.
          </DialogDescription>
        </DialogHeader>

        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            void send();
          }}
        >
          <fieldset className="space-y-2">
            <legend className="mb-2 text-[12px] font-medium text-[#A1A1A1]">Send as</legend>
            <div className="grid gap-2 sm:grid-cols-2">
              <ChannelOption
                on={sendNotification}
                onToggle={() => setSendNotification((v) => !v)}
                icon={IconBell}
                title="Website notification"
                detail="Under the bell in TRIMS"
              />
              <ChannelOption
                on={sendEmail}
                onToggle={() => setSendEmail((v) => !v)}
                icon={IconMail}
                title="Email"
                detail={email}
              />
            </div>
            {noChannel && <p className="text-[12px] text-amber-400">Pick at least one.</p>}
            {sendEmail && !emailVerified && (
              <p className="text-[12px] text-amber-400">
                This address isn&apos;t verified, so the email may not arrive.
              </p>
            )}
          </fieldset>

          <div className="space-y-1.5">
            <div className="flex items-baseline justify-between gap-2">
              <label htmlFor="admin-msg-subject" className="text-[12px] font-medium text-[#A1A1A1]">
                Subject
              </label>
              <span className={cn("tabnum text-[11px]", subjectLen > SUBJECT_MAX ? "text-red-400" : "text-[#6B6B6B]")}>
                {subjectLen}/{SUBJECT_MAX}
              </span>
            </div>
            <Input
              id="admin-msg-subject"
              value={subject}
              onChange={(e) => setSubject(e.target.value)}
              placeholder="e.g. Your plan has been upgraded"
              autoComplete="off"
            />
            <p className="text-[11px] text-[#6B6B6B]">Also the notification title.</p>
          </div>

          <div className="space-y-1.5">
            <div className="flex items-baseline justify-between gap-2">
              <label htmlFor="admin-msg-body" className="text-[12px] font-medium text-[#A1A1A1]">
                Message
              </label>
              <span className={cn("tabnum text-[11px]", messageLen > MESSAGE_MAX ? "text-red-400" : "text-[#6B6B6B]")}>
                {messageLen.toLocaleString()}/{MESSAGE_MAX.toLocaleString()}
              </span>
            </div>
            <Textarea
              id="admin-msg-body"
              value={message}
              onChange={(e) => setMessage(e.target.value)}
              rows={9}
              placeholder="Write your message. Line breaks are kept."
              className="resize-y"
            />
            <p className="text-[11px] text-[#6B6B6B]">Plain text. Any HTML is shown as text, never run.</p>
          </div>

          <DialogFooter className="gap-2 sm:gap-2">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={sending}>
              Cancel
            </Button>
            <Button type="submit" disabled={!canSend} className="gap-1.5">
              {sending ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconSend className="h-4 w-4" />}
              Send message
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
