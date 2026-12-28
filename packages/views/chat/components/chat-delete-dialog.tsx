"use client";

import { useRef } from "react";
import { toast } from "sonner";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useBulkDeleteChatSessions } from "@multica/core/chat/mutations";
import type { ChatSession } from "@multica/core/types";
import { useT } from "../../i18n";

export function ChatDeleteDialog({
  sessions,
  open,
  onOpenChange,
  onResult,
}: {
  sessions: readonly ChatSession[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onResult?: (failedIds: string[]) => void;
}) {
  const { t } = useT("chat");
  const remove = useBulkDeleteChatSessions();
  const submitting = useRef(false);
  const total = sessions.length;

  const confirm = async () => {
    if (submitting.current || !total) return;
    submitting.current = true;
    try {
      const { failedIds } = await remove.mutateAsync(sessions);
      if (failedIds.length) toast.error(t(($) => $.list.delete_failed));
      onOpenChange(false);
      onResult?.(failedIds);
    } catch {
      toast.error(t(($) => $.list.delete_failed));
    } finally {
      submitting.current = false;
    }
  };

  return (
    <AlertDialog
      open={open && total > 0}
      onOpenChange={(next) => {
        if (!submitting.current) onOpenChange(next);
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {total === 1
              ? t(($) => $.session_history.delete_dialog.title)
              : t(($) => $.list.confirm_bulk_title)}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {total === 1
              ? t(($) => $.list.confirm_delete_body)
              : t(($) => $.list.confirm_bulk_body, { total })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <ul className="max-h-40 min-w-0 overflow-y-auto rounded-md bg-muted px-3 py-2 text-body">
          {sessions.map((session) => (
            <li key={session.id} className="wrap-anywhere py-0.5">
              {session.title?.trim() || t(($) => $.window.untitled)}
            </li>
          ))}
        </ul>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={remove.isPending}>
            {t(($) => $.session_history.delete_dialog.cancel)}
          </AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={confirm} disabled={remove.isPending}>
            {remove.isPending
              ? t(($) => $.session_history.delete_dialog.confirming)
              : t(($) => $.session_history.delete_dialog.confirm)}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
