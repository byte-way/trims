"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAppStore } from "@/lib/store";
import {
  CampaignFormDialog, EMPTY_CAMPAIGN_FORM, campaignFormToInput, createStatusFor, type CampaignFormValues,
} from "./campaign-form-dialog";
import { errorText } from "./campaign-shared";

/**
 * Wraps a trigger and opens the shared campaign form in create mode.
 */
export function NewCampaignModal({ children, parentId }: { children: React.ReactNode; parentId?: string }) {
  const router = useRouter();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";
  const [open, setOpen] = useState(false);

  const create = useMutation({
    mutationFn: (v: CampaignFormValues) => {
      const input = campaignFormToInput(v);
      // A new campaign's status follows its dates: one that starts later is
      // scheduled, and one whose end date has passed is ended. Active past its end
      // date is refused by the server, and the create form has no status field.
      return api.campaigns.create({
        ...input,
        workspaceId,
        name: input.name ?? "",
        status: createStatusFor(v.startDate, v.endDate),
      });
    },
    onSuccess: (c) => {
      queryClient.invalidateQueries({ queryKey: ["campaigns"] });
      toast.success("Campaign created");
      setOpen(false);
      if (c?.id) router.push(`/campaigns/${c.id}`);
    },
    onError: (err) => toast.error(errorText(err, "Couldn't create the campaign")),
  });

  return (
    <>
      <span
        onClickCapture={(e) => {
          e.preventDefault();
          if (!workspaceId) { toast.error("Choose a workspace first"); return; }
          setOpen(true);
        }}
        className="contents"
      >
        {children}
      </span>
      <CampaignFormDialog
        open={open}
        onOpenChange={setOpen}
        mode="create"
        workspaceId={workspaceId}
        initial={{ ...EMPTY_CAMPAIGN_FORM, parentId: parentId ?? "" }}
        saving={create.isPending}
        onSubmit={(v) => create.mutate(v)}
      />
    </>
  );
}
