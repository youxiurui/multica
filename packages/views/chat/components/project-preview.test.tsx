import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ProjectPreview } from "./project-preview";

const previewChatFile = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { previewChatFile } }));
vi.mock("../../i18n", () => ({ useT: () => ({ t: () => "preview" }) }));
vi.mock("../../editor/diff-preview", () => ({ DiffPreview: ({ text }: { text: string }) => <pre>{text}</pre> }));

it("compares repeated reads and clears the previous file when the path changes", async () => {
  previewChatFile.mockResolvedValueOnce({status:"ready",text:"before"}).mockResolvedValueOnce({status:"ready",text:"after"});
  render(<QueryClientProvider client={new QueryClient()}><ProjectPreview sessionId="session" create={vi.fn()} /></QueryClientProvider>);
  const path = screen.getByRole("textbox");
  fireEvent.change(path, {target:{value:"a.txt"}});
  fireEvent.click(screen.getByRole("button"));
  await screen.findByText("before");
  expect(previewChatFile).toHaveBeenCalledWith("session","a.txt");
  fireEvent.click(screen.getByRole("button"));
  await screen.findByText(/-before.*\+after/s);
  fireEvent.change(path, {target:{value:"b.txt"}});
  expect(screen.queryByText(/before|after/)).toBeNull();
});

it("shows the exact session to authorize only while access is denied", () => {
  const client = new QueryClient();
  const view = (accessDenied: boolean) => (
    <QueryClientProvider client={client}>
      <ProjectPreview sessionId="original-session" create={vi.fn()} accessDenied={accessDenied} />
    </QueryClientProvider>
  );
  const { rerender } = render(view(true));
  expect(screen.getByRole("status")).toHaveTextContent("original-session");
  rerender(view(false));
  expect(screen.queryByRole("status")).toBeNull();
});
