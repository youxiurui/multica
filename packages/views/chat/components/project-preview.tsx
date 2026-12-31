"use client";

import { createPatch } from "diff";
import { DiffPreview } from "../../editor/diff-preview";
import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";

export type ProjectAccessDenied = boolean | NonNullable<Awaited<ReturnType<typeof api.chatExecutionAccess>>["reason"]>;

export function ProjectPreview({ sessionId, accessDenied, offline, onLeaveProject }: {
  accessDenied?: ProjectAccessDenied;
  offline?: boolean;
  onLeaveProject?: () => void;
  sessionId: string;
}) {
  const { t } = useT("chat");
  const [file, setFile] = useState("");
  const [previous, setPrevious] = useState<string>();
  const preview = useMutation({
    gcTime: 0,
    retry: false,
    mutationFn: () => api.previewChatFile(sessionId, file),
  });
  const result = preview.data;
  const patch = previous !== undefined && result?.status === "ready" && previous !== result.text
    ? createPatch(file, previous, result.text, undefined, undefined, { maxEditLength: 2000, timeout: 100 })
    : undefined;
  const controls = (
    <>
      <div className="flex gap-2">
        <Input value={file} disabled={preview.isPending}
            placeholder={t(($) => $.input.project_files.path)}
            aria-label={t(($) => $.input.project_files.path)}
            onChange={(event) => { setPrevious(undefined); preview.reset(); setFile(event.target.value); }} />
        <Button type="button" variant="outline" disabled={preview.isPending} onClick={() => {
          setPrevious(file && result?.status === "ready" ? result.text : undefined);
          preview.mutate();
        }}>
          {t(($) => $.input.project_files.preview)}
        </Button>
      </div>
      {patch && <div className="max-h-48 overflow-auto"><DiffPreview text={patch} wrap /></div>}
      {preview.isError || result?.status === "invalid_directory" ? (
        <p role="alert">{t(($) => $.input.project_files.missing)}</p>
      ) : result?.status === "ready" ? (
        <pre className="max-h-48 overflow-auto text-caption">{file ? result.text : t(($) => $.input.project_files.ready)}</pre>
      ) : result ? <p role="alert">{t(($) => $.input.project_files.denied)}</p> : null}
    </>
  );
  return (
    <div className="min-w-0 space-y-1.5 py-2">
      {offline && accessDenied !== "offline" && (
        <p role="status" className="text-caption text-warning">{t(($) => $.input.project_files.missing)}</p>
      )}
      {accessDenied ? (
        <>
          <p role="status" className="text-caption text-warning">
            {typeof accessDenied === "string" && (
              <>{t(($) => $.input.project_denial[accessDenied])} </>
            )}
            {t(($) => $.input.project_read_only)} <code className="select-text break-all">{sessionId}</code>
          </p>
          {onLeaveProject && (
            <Button type="button" variant="outline" size="sm" onClick={onLeaveProject}>
              {t(($) => $.input.new_chat_without_project)}
            </Button>
          )}
          <details>
            <summary className="cursor-pointer text-caption text-muted-foreground">
              {t(($) => $.input.project_files.preview)}
            </summary>
            {controls}
          </details>
        </>
      ) : controls}
    </div>
  );
}
