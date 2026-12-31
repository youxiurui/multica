"use client";

import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useAuthStore } from "@multica/core/auth";
import { useIssueTimeline } from "../../issues/hooks/use-issue-timeline";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { IssueAppRequests } from "../../common/app-requests";
import { useStatusLabel } from "../../issues/utils/status-label";
import { CommentInput } from "../../issues/components/comment-input";
import { descriptionPreview } from "../../issues/components/description-preview";
import { useT } from "../../i18n";
import { issueTasksOptions } from "@multica/core/issues/queries";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { AgentQuestionBody, commentQuestion } from "../../issues/components/agent-question-card";
import { AppLink } from "../../navigation";

type OriginIssue = Awaited<ReturnType<typeof api.listChatOriginIssues>>[number];

function OriginIssueCard({ issue, sessionId }: { issue: OriginIssue; sessionId: string }) {
  const paths = useWorkspacePaths();
  const { t } = useT("issues");
  const statusLabel = useStatusLabel(useWorkspaceId());
  const userId = useAuthStore((state) => state.user?.id);
  const tasks = useQuery(issueTasksOptions(issue.id));
  const { timeline, error, submitComment } = useIssueTimeline(issue.id, userId, undefined, sessionId);
  if (error) return null;
  const latest = timeline.findLast((entry) =>
    entry.type === "comment" && entry.actor_type === "agent" && !isDeletedComment(entry) && !entry.question,
  );
  const preview = latest?.content && descriptionPreview(latest.content);
  const run = tasks.data?.reduce((a, b) => a && a.created_at > b.created_at ? a : b, tasks.data[0]);
  return (
    <section className="min-w-0 space-y-2 [overflow-wrap:anywhere]">
      <AppLink className="block truncate text-caption text-muted-foreground hover:underline" href={paths.issueDetail(issueRouteRef(issue))}>
        {issue.identifier} · {issue.title} · {statusLabel(issue.status)}
      </AppLink>
      {run?.status === "failed" && run.error && <p className="line-clamp-3 text-caption text-destructive">{run.error}</p>}
      {preview && <p className="line-clamp-2 text-body">{preview}</p>}
      <IssueAppRequests issueId={issue.id} />
      {timeline.map((entry) => {
        const question = commentQuestion(entry);
        return question ? (
          <AgentQuestionBody key={entry.id} issueId={issue.id} entry={entry} question={question} sourceSessionId={sessionId} />
        ) : null;
      })}
      <details>
        <summary className="cursor-pointer text-caption text-muted-foreground">
          {issue.identifier} · {t(($) => $.comment.leave_comment_placeholder)}
        </summary>
        <CommentInput issueId={issue.id} onSubmit={submitComment} />
      </details>
    </section>
  );
}

export function ChatOriginIssues({ sessionId }: { sessionId: string }) {
  const wsId = useWorkspaceId();
  const issues = useQuery({
    queryKey: ["chat-origin-issues", wsId, sessionId],
    queryFn: () => api.listChatOriginIssues(sessionId),
    enabled: Boolean(wsId && sessionId),
    refetchInterval: 30000,
    retry: false,
  });
  if (issues.isError || !issues.data?.length) return null;
  return (
    <div className="min-w-0 space-y-3 py-2">
      {issues.data.map((issue) => <OriginIssueCard key={issue.id} issue={issue} sessionId={sessionId} />)}
    </div>
  );
}
