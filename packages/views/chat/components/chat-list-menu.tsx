"use client";

import { toast } from "sonner";
import { CheckCheck, MoreHorizontal, Trash2 } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useMarkAllChatSessionsRead } from "@multica/core/chat/mutations";
import type { ChatSession } from "@multica/core/types";
import { useT } from "../../i18n";

export function ChatListMenu({
  sessions,
  onSelect,
}: {
  sessions: ChatSession[];
  onSelect: () => void;
}) {
  const { t } = useT("chat");
  const markRead = useMarkAllChatSessionsRead();
  const unreadIds = sessions.filter((s) => (s.unread_count ?? 0) > 0).map((s) => s.id);

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<IconButton label={t(($) => $.list.manage)} className="text-muted-foreground" />}
      >
        <MoreHorizontal className="size-4" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto">
        <DropdownMenuItem
          disabled={!unreadIds.length || markRead.isPending}
          onClick={() => {
            markRead.mutate(unreadIds, {
              onError: () => toast.error(t(($) => $.list.mark_read_failed)),
            });
          }}
        >
          <CheckCheck className="size-4" />
          {t(($) => $.list.mark_all_read)}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={onSelect}>
          <Trash2 className="size-4" />
          {t(($) => $.list.bulk_delete)}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
