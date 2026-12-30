import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ChatFileApprovals } from "./chat-file-approvals";
import en from "../../locales/en/chat.json";

const api = vi.hoisted(() => ({ listChatFileApprovals: vi.fn(), decideChatFileApproval: vi.fn() }));
vi.mock("@multica/core/api", () => ({ api }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace" }));
vi.mock("../../i18n", () => ({ useT: () => ({ t: (select: (data: typeof en) => string) => select(en) }) }));

it("requires an explicit decision and refreshes withdrawal after approval", async () => {
  const item = { code: "deadbeef", detail: "read fixture", approved: false, expires: new Date(Date.now()+60000).toISOString() };
  api.listChatFileApprovals.mockResolvedValueOnce([item]).mockResolvedValueOnce([{ ...item, approved: true }]).mockResolvedValue([]);
  render(<QueryClientProvider client={new QueryClient()}><ChatFileApprovals sessionId="session" /></QueryClientProvider>);
  await screen.findByText("read fixture");
  expect(api.decideChatFileApproval).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("Approve"));
  fireEvent.click(await screen.findByText("Withdraw before collection"));
  await waitFor(() => expect(screen.queryByText("read fixture")).toBeNull());
  expect(api.decideChatFileApproval.mock.calls).toEqual([["session", "deadbeef", "approve"], ["session", "deadbeef", "revoke"]]);
});

it("waits for device confirmation after requesting a turn stop", async () => {
  const client = new QueryClient();
  const item = { code: "cafebabe", detail: "write fixture", approved: true, expires: new Date(Date.now()+60000).toISOString() };
  api.decideChatFileApproval.mockClear();
  api.listChatFileApprovals.mockResolvedValueOnce([{ ...item, state: "active" }]).mockResolvedValue([{ ...item, state: "revoking" }]);
  render(<QueryClientProvider client={client}><ChatFileApprovals sessionId="original" /></QueryClientProvider>);
  fireEvent.click(await screen.findByText("Revoke and stop turn"));
  await screen.findByText(en.file_approval.revoking);
  expect(screen.queryByText("Stopped and revoked")).toBeNull();
  expect(screen.queryByText("Revoke and stop turn")).toBeNull();
  expect(api.decideChatFileApproval.mock.calls).toEqual([["original", "cafebabe", "revoke"]]);
  client.setQueryData(["chat-file-approvals", "workspace", "original"], [{ ...item, state: "stopped" }]);
  await screen.findByText("Stopped and revoked");
});

it.each(["task", "session"] as const)("sends explicit %s consent", async (scope) => {
  const item = { code: "abcd1234", scope: "once", reusable: true, approved: false, expires: new Date().toISOString() };
  api.listChatFileApprovals.mockResolvedValue([item]);
  render(<QueryClientProvider client={new QueryClient()}><ChatFileApprovals sessionId="chat" /></QueryClientProvider>);
  fireEvent.click(await screen.findByRole("button", { name: en.file_approval[scope] }));
  await waitFor(() => expect(api.decideChatFileApproval).toHaveBeenCalledWith("chat", item.code, scope));
});
