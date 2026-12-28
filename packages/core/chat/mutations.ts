import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { useWorkspaceId } from "../hooks";
import { getCurrentWsId } from "../platform/workspace-storage";
import { useChatStore } from "./index";
import { chatKeys, sortChatSessions, QUICK_ACTIONS_PENDING_TIMEOUT_MS } from "./queries";
import { createLogger } from "../logger";
import type {
  ChatSession,
  ChatPinnedAgent,
  ChatWakeup,
  ChatWakeupTiming,
  ChatDraftRestoresResponse,
  ChatQuickActionsPendingState,
} from "../types";

const logger = createLogger("chat.mut");

/**
 * Consume a deferred-cancellation draft restore (#5219) after the composer has
 * applied it. The endpoint is idempotent, so consuming twice — or consuming a
 * row a previous attempt already deleted — is safe, which is what lets this
 * retry at all (mutations are `retry: false` app-wide).
 *
 * A lost consume must never re-restore a prompt the user has since sent, so the
 * "applied" decision is not carried by this request: the caller records it in
 * the persisted ledger (`markDraftRestoreApplied`) before firing, and reconciles
 * any row that outlives its ledger entry by consuming it again. This mutation
 * only has to make that reconciliation converge quickly.
 */
export function useConsumeChatDraftRestore() {
  const qc = useQueryClient();

  return useMutation({
    mutationFn: ({ sessionId, restoreId }: { sessionId: string; restoreId: string }) =>
      api.consumeChatDraftRestore(sessionId, restoreId),
    // Not past a rate limit: retrying would only spend more of it.
    retry: (failureCount, error) => failureCount < 3 && (error as { status?: unknown }).status !== 429,
    retryDelay: (attempt) => Math.min(1000 * 2 ** attempt, 8000),
    onMutate: async ({ sessionId, restoreId }) => {
      const key = chatKeys.draftRestores(sessionId);
      qc.setQueryData<ChatDraftRestoresResponse>(key, (old) =>
        old
          ? { ...old, restores: old.restores.filter((r) => r.id !== restoreId) }
          : old,
      );
      await qc.cancelQueries({ queryKey: key });
    },
    onSuccess: (_data, { sessionId, restoreId }) => {
      // Re-prune before caller onSuccess forgets appliedRestoreIds so a racing
      // GET /draft-restores that landed mid-consume can never re-offer the row.
      qc.setQueryData<ChatDraftRestoresResponse>(
        chatKeys.draftRestores(sessionId),
        (old) =>
          old
            ? { ...old, restores: old.restores.filter((r) => r.id !== restoreId) }
            : old,
      );
    },
    onError: (err, { sessionId, restoreId }) => {
      // Exhausted the retries. The draft is safe (it is in the composer) and the
      // ledger keeps the row from being re-offered; the next mount reconciles it.
      logger.warn("consumeChatDraftRestore.error", { sessionId, restoreId, err });
    },
  });
}

/**
 * Cancel a wakeup an agent created in this conversation. Optimistically drops
 * it from the active set; chat:wakeup_changed then brings back the ended row.
 */
export function useCancelChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.cancelChatWakeup(sessionId, wakeupId),
    onMutate: async ({ sessionId, wakeupId }) => {
      await qc.cancelQueries({ queryKey: chatKeys.wakeups(sessionId) });
      const prev = qc.getQueryData<ChatWakeup[]>(chatKeys.wakeups(sessionId));
      qc.setQueryData<ChatWakeup[]>(chatKeys.wakeups(sessionId), (old) =>
        old?.map((w) =>
          w.id === wakeupId
            ? { ...w, status: "cancelled", end_reason: "cancelled_by_user", ended_at: new Date().toISOString() }
            : w,
        ),
      );
      return { prev };
    },
    onError: (err, { sessionId }, ctx) => {
      logger.warn("cancelChatWakeup.error", { sessionId, err });
      if (ctx?.prev) qc.setQueryData(chatKeys.wakeups(sessionId), ctx.prev);
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/**
 * Change when an active wakeup runs. Not optimistic: the server applies the
 * limits, and chat:wakeup_changed plus the refetch bring the new timing.
 */
export function useRescheduleChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId, timing }: { sessionId: string; wakeupId: string; timing: ChatWakeupTiming }) =>
      api.rescheduleChatWakeup(sessionId, wakeupId, timing),
    onError: (err, { sessionId }) => {
      logger.warn("rescheduleChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/**
 * Re-run a wakeup whose report turn failed. The new turn arrives through
 * chat:wakeup_changed like any other wakeup turn.
 */
export function useRetryChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.retryChatWakeup(sessionId, wakeupId),
    onError: (err, { sessionId }) => {
      logger.warn("retryChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
    },
  });
}

/**
 * Trigger an active wakeup immediately ("Wake now") at the user's request.
 */
export function useFireChatWakeup() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: ({ sessionId, wakeupId }: { sessionId: string; wakeupId: string }) =>
      api.fireChatWakeup(sessionId, wakeupId),
    onError: (err, { sessionId }) => {
      logger.warn("fireChatWakeup.error", { sessionId, err });
    },
    onSettled: (_data, _err, { sessionId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.wakeups(sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
    },
  });
}

/** Pin an agent to the quick-agent bar (optimistic append). */
export function usePinChatAgent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (agentId: string) => api.pinChatAgent(agentId),
    onMutate: async (agentId) => {
      await qc.cancelQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
      const prev = qc.getQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId));
      qc.setQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId), (old) => {
        if (old?.some((p) => p.agent_id === agentId)) return old;
        const maxPos = old?.reduce((m, p) => Math.max(m, p.position), 0) ?? 0;
        return [...(old ?? []), { agent_id: agentId, position: maxPos + 1 }];
      });
      return { prev };
    },
    onError: (err, agentId, ctx) => {
      logger.error("pinChatAgent.error.rollback", { agentId, err });
      if (ctx?.prev) qc.setQueryData(chatKeys.pinnedAgents(wsId), ctx.prev);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
    },
  });
}

/** Unpin an agent from the quick-agent bar (optimistic removal). */
export function useUnpinChatAgent() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (agentId: string) => api.unpinChatAgent(agentId),
    onMutate: async (agentId) => {
      await qc.cancelQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
      const prev = qc.getQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId));
      qc.setQueryData<ChatPinnedAgent[]>(chatKeys.pinnedAgents(wsId), (old) =>
        old?.filter((p) => p.agent_id !== agentId),
      );
      return { prev };
    },
    onError: (err, agentId, ctx) => {
      logger.error("unpinChatAgent.error.rollback", { agentId, err });
      if (ctx?.prev) qc.setQueryData(chatKeys.pinnedAgents(wsId), ctx.prev);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.pinnedAgents(wsId) });
    },
  });
}

export function useCreateChatSession() {
  const qc = useQueryClient();

  return useMutation({
    // The workspace comes in with each call, not from this hook's render: a
    // pending mutation picks up the options of later renders, so a controller
    // that survives a workspace switch (Desktop's floating chat) would
    // otherwise create — or refresh the list of — the newly active workspace.
    mutationFn: ({
      workspaceId,
      ...data
    }: {
      workspaceId: string;
      agent_id: string;
      title?: string;
      project_id?: string | null;
    }) => {
      logger.info("createChatSession.start", {
        agent_id: data.agent_id,
        project_id: data.project_id,
        titleLength: data.title?.length ?? 0,
      });
      return api.createChatSession(data, { workspaceId });
    },
    onSuccess: (session) => {
      logger.info("createChatSession.success", { sessionId: session.id, agentId: session.agent_id });
    },
    onError: (err) => {
      logger.error("createChatSession.error", err);
    },
    onSettled: (_session, _err, { workspaceId }) => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(workspaceId) });
    },
  });
}

/**
 * Clears the session's unread state server-side. Optimistically flips
 * has_unread to false in the cached list so the FAB badge drops
 * immediately. The server broadcasts chat:session_read so other devices
 * also sync.
 */
export function useMarkChatSessionRead() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (sessionId: string) => {
      logger.info("markChatSessionRead.start", { sessionId });
      return api.markChatSessionRead(sessionId);
    },
    onMutate: async (sessionId) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const clear = (old?: ChatSession[]) =>
        old?.map((s) => (s.id === sessionId ? { ...s, has_unread: false, unread_count: 0 } : s));
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), clear);

      return { prevSessions };
    },
    onError: (err, sessionId, ctx) => {
      logger.error("markChatSessionRead.error.rollback", { sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

// The server handles one session at a time. Share a bounded queue and retain
// input order in failure reports, even when requests finish out of order.
async function runChatBatch(sessionIds: readonly string[], request: (id: string) => Promise<void>) {
  const ids = [...new Set(sessionIds)];
  const queue = ids.values();
  const succeeded = new Set<string>();
  async function worker() {
    for (const id of queue) {
      try {
        await request(id);
        succeeded.add(id);
      } catch {
        // Continue with the other sessions. Only acknowledged writes patch the cache.
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(4, ids.length) }, worker));
  return { succeeded, failedIds: ids.filter((id) => !succeeded.has(id)) };
}

export class MarkChatSessionsReadError extends Error {
  constructor(readonly failedIds: string[], total: number) {
    super(`failed to mark ${failedIds.length} of ${total} chats read`);
  }
}

/**
 * Keep the rail's rejection contract for partial failures. A newer reply that
 * arrived during the batch must not be cleared by the earlier read.
 */
export function useMarkAllChatSessionsRead() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationKey: [...chatKeys.sessions(wsId), "mark-all-read"],
    retry: false,
    mutationFn: async (sessionIds: readonly string[]) => {
      logger.info("markAllChatSessionsRead.start", { count: sessionIds.length });
      const key = chatKeys.sessions(wsId);
      const before = qc.getQueryData<ChatSession[]>(key);
      const previous = new Map(before?.map((s) => [s.id, s]));
      const { succeeded, failedIds } = await runChatBatch(sessionIds, (id) =>
        api.markChatSessionRead(id, { workspaceId: wsId }),
      );
      if (succeeded.size) {
        await qc.cancelQueries({ queryKey: key });
        qc.setQueryData<ChatSession[]>(key, (old) =>
          old?.map((s) => {
            const prev = previous.get(s.id);
            if (!succeeded.has(s.id) || !prev || prev.unread_count !== s.unread_count ||
                prev.last_message?.created_at !== s.last_message?.created_at) return s;
            return { ...s, has_unread: false, unread_count: 0 };
          }),
        );
      }
      if (failedIds.length) throw new MarkChatSessionsReadError(failedIds, succeeded.size + failedIds.length);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Renames a chat session. Optimistically swaps the title in the cached
 * list so the dropdown reflects the new label immediately; rolls back on
 * error. The matching `chat:session_updated` WS event keeps other
 * tabs/devices in sync — see use-realtime-sync.ts.
 */
export function useUpdateChatSession() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; title: string }) => {
      logger.info("updateChatSession.start", {
        sessionId: data.sessionId,
        titleLength: data.title.length,
      });
      return api.updateChatSession(data.sessionId, { title: data.title });
    },
    onMutate: async ({ sessionId, title }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const patch = (old?: ChatSession[]) =>
        old?.map((s) => (s.id === sessionId ? { ...s, title } : s));
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("updateChatSession.error.rollback", { sessionId: vars.sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Changes the project context of an existing chat without replacing the
 * session. The optimistic patch keeps the context chip in place while the
 * server validates the soft project reference; failures restore the old row.
 */
export function useSetChatSessionProject() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; projectId: string | null }) => {
      logger.info("setChatSessionProject.start", data);
      return api.updateChatSession(data.sessionId, { project_id: data.projectId });
    },
    onMutate: async ({ sessionId, projectId }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));
      const patch = (old?: ChatSession[]) =>
        old?.map((session) =>
          session.id === sessionId ? { ...session, project_id: projectId } : session,
        );
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("setChatSessionProject.error.rollback", {
        sessionId: vars.sessionId,
        err,
      });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Pins or unpins a chat. Optimistically flips `pinned` and re-sorts the cached
 * list (pinned first, then by activity) so the row jumps to / from the top
 * instantly; rolls back on error. The matching `chat:session_updated` WS event
 * carries the new pin state to other tabs/devices — see use-realtime-sync.ts.
 */
export function useSetChatSessionPinned() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; pinned: boolean }) => {
      logger.info("setChatSessionPinned.start", data);
      return api.setChatSessionPinned(data.sessionId, data.pinned);
    },
    onMutate: async ({ sessionId, pinned }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const patch = (old?: ChatSession[]) =>
        old &&
        sortChatSessions(old.map((s) => (s.id === sessionId ? { ...s, pinned } : s)));
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("setChatSessionPinned.error.rollback", { sessionId: vars.sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Archives or unarchives a chat session. Optimistically flips `status` in the
 * cached list so the row moves between the active list and the "Archived" view
 * instantly (both filter on status locally); rolls back on error. Bumps
 * `updated_at` so the row re-sorts by activity in whichever view it lands.
 * The matching `chat:session_updated` WS event carries the new status to other
 * tabs/devices — see use-realtime-sync.ts.
 *
 * Archiving also zeroes the row's unread locally so every badge (FAB, sidebar
 * Chat tab, chat-window header) drops it in the same frame the row moves to the
 * Archived view. The backend already forces unread to 0 for archived rows (see
 * ListAllChatSessionsByCreator / MUL-4360); this is the optimistic half so there
 * is no window where the header/sidebar still count a just-archived session
 * before the refetch lands. Unarchive does NOT restore a count here — the true
 * unread state comes back from the server refetch (last_read_at is untouched).
 */
export function useSetChatSessionArchived() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (data: { sessionId: string; archived: boolean }) => {
      logger.info("setChatSessionArchived.start", data);
      return api.setChatSessionArchived(data.sessionId, data.archived);
    },
    onMutate: async ({ sessionId, archived }) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const nowIso = new Date().toISOString();
      const patch = (old?: ChatSession[]) =>
        old &&
        sortChatSessions(
          old.map((s) =>
            s.id === sessionId
              ? {
                  ...s,
                  status: archived ? "archived" : "active",
                  updated_at: nowIso,
                  ...(archived ? { unread_count: 0, has_unread: false } : {}),
                }
              : s,
          ),
        );
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), patch);

      return { prevSessions };
    },
    onError: (err, vars, ctx) => {
      logger.error("setChatSessionArchived.error.rollback", { sessionId: vars.sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Hard-deletes a chat session. Optimistically removes the row from the
 * sessions list so the dropdown updates instantly; rolls back on error.
 * The matching `chat:session_deleted` WS event keeps other tabs/devices
 * in sync — see use-realtime-sync.ts.
 */
export function useDeleteChatSession() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationFn: (sessionId: string) => {
      logger.info("deleteChatSession.start", { sessionId });
      return api.deleteChatSession(sessionId);
    },
    onMutate: async (sessionId) => {
      await qc.cancelQueries({ queryKey: chatKeys.sessions(wsId) });

      const prevSessions = qc.getQueryData<ChatSession[]>(chatKeys.sessions(wsId));

      const drop = (old?: ChatSession[]) => old?.filter((s) => s.id !== sessionId);
      qc.setQueryData<ChatSession[]>(chatKeys.sessions(wsId), drop);

      logger.debug("deleteChatSession.optimistic", { sessionId });
      return { prevSessions };
    },
    onError: (err, sessionId, ctx) => {
      logger.error("deleteChatSession.error.rollback", { sessionId, err });
      if (ctx?.prevSessions) qc.setQueryData(chatKeys.sessions(wsId), ctx.prevSessions);
    },
    onSettled: (_data, _err, sessionId) => {
      logger.debug("deleteChatSession.settled", { sessionId });
      qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/** The confirmed selection belongs to one workspace, even if the user switches
 * while later requests are waiting for a slot. Leave failed chats selected. */
export function useBulkDeleteChatSessions() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();

  return useMutation({
    mutationKey: [...chatKeys.sessions(wsId), "bulk-delete"],
    retry: false,
    mutationFn: async (sessions: readonly ChatSession[]) => {
      const selected = new Map(sessions.map((s) => [s.id, s.workspace_id]));
      const { succeeded, failedIds } = await runChatBatch([...selected.keys()], async (id) => {
        if (selected.get(id) !== wsId) throw new Error("Chat belongs to another workspace");
        await api.deleteChatSession(id, { workspaceId: wsId });
      });
      if (succeeded.size) {
        const key = chatKeys.sessions(wsId);
        await qc.cancelQueries({ queryKey: key });
        qc.setQueryData<ChatSession[]>(key, (old) => old?.filter((s) => !succeeded.has(s.id)));
        for (const id of succeeded) {
          for (const sessionKey of [
            chatKeys.messages, chatKeys.messagesPage, chatKeys.pendingTask, chatKeys.wakeups,
            chatKeys.draftRestores, chatKeys.quickActionsPending, chatKeys.quickActionsFailure,
          ]) {
            qc.removeQueries({ queryKey: sessionKey(id) });
          }
        }
        const chat = useChatStore.getState?.();
        if (getCurrentWsId() === wsId && chat?.activeSessionId && succeeded.has(chat.activeSessionId)) {
          chat.setActiveSession(null);
        }
        void qc.invalidateQueries({ queryKey: chatKeys.pendingTasks(wsId) });
        void qc.invalidateQueries({ queryKey: chatKeys.myWakeups(wsId) });
      }
      return { failedIds };
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });
    },
  });
}

/**
 * Refresh the quick-action suggestions for a session's latest assistant turn
 * (MUL-5149). Optimistically raises the pending marker for that turn — its pills
 * go inert and the refresh icon spins — and rolls it back on failure. The
 * refreshed pills arrive over the chat:quick_actions realtime event, which
 * clears the marker (applyChatQuickActionsToCache). Never retried: a refresh is
 * an explicit, quota-spending user action.
 */
export function useRegenerateChatQuickActions() {
  const qc = useQueryClient();

  return useMutation({
    mutationFn: ({ sessionId, messageId }: { sessionId: string; messageId: string }) =>
      api.regenerateChatQuickActions(sessionId, messageId),
    onMutate: ({ sessionId, messageId }) => {
      const previous = qc.getQueryData<ChatQuickActionsPendingState | null>(
        chatKeys.quickActionsPending(sessionId),
      );
      // The server confirms messageId IS the latest turn (else 409 → onError
      // rollback), so the marker's message_id is guaranteed to match the
      // chat:quick_actions that resolves it — no ack reconciliation needed.
      // task_id is unknown here and unused for resolution (applyChatQuickActionsToCache
      // matches on message_id).
      qc.setQueryData<ChatQuickActionsPendingState | null>(
        chatKeys.quickActionsPending(sessionId),
        {
          message_id: messageId,
          task_id: "",
          expires_at: Date.now() + QUICK_ACTIONS_PENDING_TIMEOUT_MS,
        },
      );
      return { previous, sessionId };
    },
    onError: (error, _vars, ctx) => {
      logger.error("regenerateChatQuickActions.error", { error });
      if (ctx) {
        qc.setQueryData<ChatQuickActionsPendingState | null>(
          chatKeys.quickActionsPending(ctx.sessionId),
          ctx.previous ?? null,
        );
      }
    },
  });
}
