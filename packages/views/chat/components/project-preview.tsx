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

export function ProjectPreview({ sessionId, create, accessDenied, offline }: {
  accessDenied?: ProjectAccessDenied;
  offline?: boolean;
  sessionId: string | null | undefined;
  create: () => Promise<void>;
}) {
  const { t } = useT("chat");
  const [file, setFile] = useState("");
  const [previous, setPrevious] = useState<string>();
  const preview = useMutation({
    gcTime: 0,
    retry: false,
    mutationFn: async () => sessionId ? api.previewChatFile(sessionId, file) : create(),
  });
  const result = preview.data;
  const patch = previous !== undefined && result?.status === "ready" && previous !== result.text
    ? createPatch(file, previous, result.text, undefined, undefined, { maxEditLength: 2000, timeout: 100 })
    : undefined;
  return (
    <div className="min-w-0 px-3 py-1">
      {offline && <p role="status" className="text-caption text-warning">{t(($) => $.input.project_files.missing)}</p>}
      {sessionId && accessDenied && (
        <p role="status" className="text-caption text-warning">
          {typeof accessDenied === "string" && (
            <>{t(($) => $.input.project_denial[accessDenied])} </>
          )}
          {t(($) => $.input.project_read_only)} <code className="select-text break-all">{sessionId}</code>
        </p>
      )}
      <div className="flex gap-2">
        {sessionId && (
          <Input value={file} disabled={preview.isPending}
            placeholder={t(($) => $.input.project_files.path)}
            aria-label={t(($) => $.input.project_files.path)}
            onChange={(event) => { setPrevious(undefined); preview.reset(); setFile(event.target.value); }} />
        )}
        <Button type="button" variant="outline" disabled={preview.isPending} onClick={() => {
          setPrevious(file && result?.status === "ready" ? result.text : undefined);
          preview.mutate();
        }}>
          {sessionId ? t(($) => $.input.project_files.preview) : t(($) => $.input.project_files.create)}
        </Button>
      </div>
      {patch && <div className="max-h-48 overflow-auto"><DiffPreview text={patch} wrap /></div>}
      {preview.isError || result?.status === "invalid_directory" ? (
        <p role="alert">{t(($) => $.input.project_files.missing)}</p>
      ) : result?.status === "ready" ? (
        <pre className="max-h-48 overflow-auto text-caption">{file ? result.text : t(($) => $.input.project_files.ready)}</pre>
      ) : result ? <p role="alert">{t(($) => $.input.project_files.denied)}</p> : null}
    </div>
  );
}
