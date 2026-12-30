"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";

export function ChatFileApprovals({ sessionId }: { sessionId: string }) {
  const { t } = useT("chat");
  const wsId = useWorkspaceId();
  const client = useQueryClient();
  const queryKey = ["chat-file-approvals", wsId, sessionId];
  const requests = useQuery({
    queryKey,
    enabled: Boolean(wsId),
    queryFn: () => api.listChatFileApprovals(sessionId),
    retry: false,
    gcTime: 0,
    refetchInterval: 5000,
  });
  const decision = useMutation({
    mutationFn: ({ code, action }: { code: string; action: "approve" | "deny" | "revoke" | "task" | "session" }) =>
      api.decideChatFileApproval(sessionId, code, action),
    retry: false,
    onSettled: () => client.invalidateQueries({ queryKey }),
  });
  if (requests.isError || (!requests.data?.length && !decision.isError)) return null;
  return (
    <div className="max-h-48 min-w-0 overflow-auto px-3">
      {decision.isError && <p role="alert">{t(($) => $.file_approval.error)}</p>}
      {requests.data?.map(({ code, approved, detail, expires, runtime, task, state, scope, reusable }) => (
        <section key={code} className="space-y-1 py-2">
          <strong>{t(($) => $.file_approval[scope === "turn" ? "title" : scope])} · {code}</strong>
          <pre className="whitespace-pre-wrap break-all text-caption">{detail}</pre>
          <p className="break-all text-caption text-muted-foreground">
            {runtime} · {task} · {new Date(expires).toLocaleString()}
          </p>
          {reusable && <p className="text-caption">{t(($) => $.file_approval.repeat)}</p>}
          {state && <p role="status">{t(($) => $.file_approval[state])}</p>}
          {(!state || state === "active" || state === "offline") && <div className="flex flex-wrap gap-2">
            {(approved ? (["revoke"] as const) : reusable ? (["deny", "approve", "task", "session"] as const) : (["deny", "approve"] as const)).map((action) => (
              <Button key={action} type="button" variant="outline" disabled={decision.isPending}
                onClick={() => decision.mutate({ code, action })}>
                {t(($) => $.file_approval[state ? "stop" : approved && reusable && scope !== "once" ? "cancelReuse" : action])}
              </Button>
            ))}
          </div>}
        </section>
      ))}
    </div>
  );
}
