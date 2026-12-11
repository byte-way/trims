import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, queryKeys, type CreateLinkPayload } from "@/lib/api";

// Links

export function useCreateLink() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (payload: CreateLinkPayload) => api.links.create(payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      queryClient.invalidateQueries({ queryKey: queryKeys.analytics.all });
    },
  });
}
