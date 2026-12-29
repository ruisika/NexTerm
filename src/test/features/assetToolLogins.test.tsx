/** @vitest-environment jsdom */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { lockApp, unlockApp } from "../../app/appLockState";
import { applyAiEvent, beginRun, createConversation, historyToItems, type ChatItem } from "../../features/ai/conversation";
import { ChatBubble } from "../../features/ai/panel/AiMessageBubbles";
import { ConversationReadView } from "../../features/ai/workbench/ConversationReadView";
import { vaultApi } from "../../ipc/commands";
import { click, clickButton, deferred, flushUntil, mount, type MountedView } from "./reactTestUtils";

const account = { id: "a", name: "Gateway", kind: "ssh", username: "deploy", host: "edge.example", port: 2222 };
const other = { ...account, id: "b", name: "Reports", username: "analyst", host: "reports.example" };
const credential = { id: "shared", kind: "password", accounts: [account, other], updatedAt: 1 };
const status = { initialized: true, unlocked: true, mode: "master" };
const password = { kind: "password", value: "fixture-only", source: null, refPath: null, passphrase: null };
let client: QueryClient;
let view: MountedView;

function result(name: string, assetIds: unknown, saved = false, ok = true): ChatItem {
  const call = { type: "toolCall", name, id: "call", display: name };
  const output = { type: "toolResult", id: "call", summary: "result", text: "result (asset_id=b)", ok, assetIds };
  if (saved) {
    return historyToItems(createConversation(), [call, output].map((content) => ({ role: content.type, content })))[0];
  }
  const start = applyAiEvent(beginRun(createConversation(), 1), 1, call);
  return applyAiEvent(start.state, 1, output).state.items[0];
}

function renderResult(item: ChatItem) {
  view = mount(
    <QueryClientProvider client={client}>
      <ChatBubble item={item} streaming={false} planApproved={false} onApprovePlan={vi.fn()} onRetry={vi.fn()} onEdit={vi.fn()} />
    </QueryClientProvider>,
  );
}

function expandOrCollapse() {
  click(view.container.querySelector("button[aria-expanded]")!);
}

function text() {
  return view.container.textContent ?? "";
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  client.setQueryData(["vault-status"], status);
  client.setQueryData(["credentials"], [credential]);
  vi.spyOn(vaultApi, "revealCredential").mockResolvedValue(password);
});

afterEach(() => {
  view?.unmount();
  client.clear();
  unlockApp();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("asset tool logins", () => {
  it.each(["list_assets", "asset_get"])("reveals only the selected %s login and keeps it out of tool data", async (name) => {
    vi.useFakeTimers();
    const item = result(name, ["a"], name === "asset_get");
    renderResult(item);
    expect(text()).not.toContain("Gateway");
    expandOrCollapse();
    expect(text()).toContain("deploy@edge.example:2222");
    expect(text()).not.toContain("Reports");
    expect(vaultApi.revealCredential).not.toHaveBeenCalled();
    clickButton(view.container, "Show password");
    await flushUntil(() => text().includes(password.value));
    expect(vaultApi.revealCredential).toHaveBeenCalledWith("shared");
    expect(JSON.stringify([item, client.getQueryData(["credentials"])])).not.toContain(password.value);
    act(() => { vi.advanceTimersByTime(15_000); });
    expect(text()).not.toContain(password.value);
  });

  it("keeps shared passwords in the selected row and masks them on collapse or app lock", async () => {
    renderResult(result("list_assets", ["a", "b"]));
    expandOrCollapse();
    const rows = [...view.container.querySelectorAll("li")];
    const selected = rows.find((row) => row.textContent?.includes("Reports"))!;
    clickButton(selected, "Show password");
    await flushUntil(() => !!selected.textContent?.includes(password.value));
    expect(rows.find((row) => row.textContent?.includes("Gateway"))?.textContent).not.toContain(password.value);
    expandOrCollapse();
    expandOrCollapse();
    expect(text()).not.toContain(password.value);
    clickButton(view.container, "Show password");
    await flushUntil(() => text().includes(password.value));
    act(() => lockApp());
    act(() => unlockApp());
    expect(text()).not.toContain(password.value);
  });

  it("discards a pending response if the binding changes, and hides logins on vault lock", async () => {
    const pending = deferred<typeof password>();
    vi.mocked(vaultApi.revealCredential).mockReturnValueOnce(pending.promise);
    renderResult(result("asset_get", ["a"]));
    expandOrCollapse();
    clickButton(view.container, "Show password");
    client.setQueryData(["credentials"], [{ ...credential, id: "new", accounts: [{ ...account, username: "new-user" }] }]);
    await flushUntil(() => text().includes("new-user"));
    await act(async () => pending.resolve(password));
    expect(text()).not.toContain(password.value);
    clickButton(view.container, "Show password");
    await flushUntil(() => text().includes(password.value));
    expect(vaultApi.revealCredential).toHaveBeenLastCalledWith("new");
    client.setQueryData(["vault-status"], { ...status, unlocked: false });
    await flushUntil(() => text().includes("Unlock"));
    expect(text()).not.toContain(password.value);
    expect(text()).not.toContain("new-user");
  });

  it("clears a revealed password when the workbench tab is hidden without unmounting the conversation", async () => {
    const record = { items: [result("asset_get", ["a"], true)], loading: false, error: null, reload: vi.fn() };
    const workbench = (visible: boolean) => (
      <QueryClientProvider client={client}>
        <ConversationReadView record={record} running={false} visible={visible} />
      </QueryClientProvider>
    );
    view = mount(workbench(true));
    expandOrCollapse();
    clickButton(view.container, "Show password");
    await flushUntil(() => text().includes(password.value));
    act(() => view.root.render(workbench(false)));
    expect(text()).not.toContain(password.value);
    act(() => view.root.render(workbench(true)));
    expect(text()).toContain("Show password");
    expect(text()).not.toContain(password.value);
  });

  it("rejects a credential that changed type since the listing", async () => {
    vi.mocked(vaultApi.revealCredential).mockResolvedValueOnce({ ...password, kind: "private_key" });
    renderResult(result("asset_get", ["a"]));
    expandOrCollapse();
    await act(async () => { clickButton(view.container, "Show password"); });
    expect(vaultApi.revealCredential).toHaveBeenCalledOnce();
    expect(text()).not.toContain(password.value);
    expect(text()).toContain("Show password");
  });

  it("does not treat other credential kinds as login passwords", () => {
    client.setQueryData(["credentials"], [{ ...credential, kind: "private_key" }]);
    renderResult(result("asset_get", ["a"]));
    expandOrCollapse();
    expect(text()).toContain("No assets use a saved password.");
    expect(text()).not.toContain("Show password");
    expect(vaultApi.revealCredential).not.toHaveBeenCalled();
  });

  it.each([
    ["asset_update", ["a"], true],
    ["list_assets", undefined, true],
    ["list_assets", ["a", 42], true],
    ["asset_get", ["a"], false],
  ] as const)("ignores unlinked or unsuccessful results for %s", (tool, ids, ok) => {
    renderResult(result(tool, ids, false, ok));
    expandOrCollapse();
    expect(text()).not.toContain("Show password");
    expect(vaultApi.revealCredential).not.toHaveBeenCalled();
  });
});
