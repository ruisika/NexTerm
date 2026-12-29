/** @vitest-environment jsdom */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { click, deferred, flush, mount, waitFor, waitForRendered, type MountedView } from "./reactTestUtils";

const mocks = vi.hoisted(() => {
  (window as unknown as Record<string, unknown>).__NEXTERM_TRANSPORT__ = "desktop";
  return {
    list: vi.fn(),
    search: vi.fn(),
    groupList: vi.fn(),
    inheritancePreview: vi.fn(),
    groupUpdate: vi.fn(),
    groupDelete: vi.fn(),
    snippetList: vi.fn(),
    listCredentials: vi.fn(),
    revealCredential: vi.fn(),
    vaultStatus: vi.fn(),
    probe: vi.fn(),
    connectQuick: vi.fn(),
    ask: vi.fn(),
    askChoice: vi.fn(),
    promptText: vi.fn(),
    writeText: vi.fn(),
    toast: vi.fn(),
  };
});

vi.mock("../../ui/dialogs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../ui/dialogs")>();
  return { ...actual, ask: mocks.ask, askChoice: mocks.askChoice, promptText: mocks.promptText };
});
vi.mock("../../ipc/webFiles", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../ipc/webFiles")>();
  return {
    ...actual,
    browserFilesAvailable: () => false,
    pickBrowserFile: vi.fn(),
  };
});
vi.mock("../../ipc/commands", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../ipc/commands")>();
  return {
    ...actual,
    assetApi: {
      list: mocks.list,
      search: mocks.search,
      create: vi.fn(),
      update: vi.fn(),
      delete: vi.fn(),
      groupList: mocks.groupList,
      inheritancePreview: mocks.inheritancePreview,
      groupUpdate: mocks.groupUpdate,
      groupDelete: mocks.groupDelete,
      snippetList: mocks.snippetList,
      readKeyFile: vi.fn(),
    },
    vaultApi: { listCredentials: mocks.listCredentials, status: mocks.vaultStatus, revealCredential: mocks.revealCredential },
    sessionApi: { probe: mocks.probe, connect: vi.fn(), connectQuick: mocks.connectQuick, list: vi.fn() },
    terminalApi: {},
    dbApi: {},
  };
});

import { AssetTree } from "../../features/explorer/AssetTree";
import { useAssetVisibility } from "../../features/explorer/assetVisibility";
import { useUi } from "../../app/store";
import type { Asset } from "../../ipc/commands";

function assetOf(extra: Partial<Asset> & { id: string; name: string }): Asset {
  return {
    groupId: null,
    kind: "ssh",
    host: "10.0.0.8",
    port: 22,
    username: "root",
    authKind: "password",
    keyPath: null,
    credId: null,
    options: {},
    tags: "",
    note: "",
    sort: 0,
    createdAt: 1,
    updatedAt: 1,
    deletedAt: null,
    builtin: false,
    ...extra,
  };
}

const WEB = assetOf({ id: "a1", name: "web-1" });
const EDGE = assetOf({ id: "a2", name: "edge-1", host: "edge.example.com", port: 2222, username: "deploy" });
const WINRM = assetOf({ id: "a3", name: "win-1", kind: "winrm", host: "10.0.0.9", port: 5985 });

const QUICK_SESSION = {
  id: "s-quick",
  assetId: null,
  name: "ops@10.0.0.8",
  kind: "ssh",
  status: "connected" as const,
  tabs: [],
  createdAt: 0,
};

let mounted: MountedView | undefined;

function mountWithClient(node: ReactNode): MountedView {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return mount(createElement(QueryClientProvider, { client }, node));
}

function rowByText(container: HTMLElement, text: string): HTMLElement {
  const row = [...container.querySelectorAll<HTMLElement>('[role="treeitem"][title]')].find((r) =>
    (r.getAttribute("title") ?? "").startsWith(text),
  );
  if (!row) throw new Error(`Asset row not found: ${text}`);
  return row;
}

function openRowMenu(container: HTMLElement, name: string): void {
  click(
    [...container.querySelectorAll("button")].find(
      (b) => b.getAttribute("aria-label") === `More actions for ${name}`,
    ) ??
      (() => {
        throw new Error(`More button not found: ${name}`);
      })(),
  );
}

function menuLabels(container: ParentNode): string[] {
  return [...container.querySelectorAll('[role="menuitem"]')].map((b) => b.textContent ?? "");
}

function clickMenuItem(container: ParentNode, label: string): void {
  const item = [...container.querySelectorAll('[role="menuitem"]')].find((b) =>
    b.textContent?.includes(label),
  );
  if (!item) throw new Error(`Menu item not found: ${label}`);
  click(item);
}

beforeEach(() => {
  vi.resetAllMocks();
  document.body.replaceChildren();
  localStorage.clear();
  vi.stubGlobal("navigator", {
    ...navigator,
    clipboard: {
      writeText: mocks.writeText,
      readText: () => Promise.resolve(mocks.writeText.mock.calls.at(-1)?.[0] ?? ""),
    },
  });
  useAssetVisibility.setState({ hiddenIds: [], showHidden: false });
  mocks.list.mockResolvedValue([{ ...WEB }, { ...EDGE }, { ...WINRM }]);
  mocks.search.mockResolvedValue([]);
  mocks.groupList.mockResolvedValue([]);
  mocks.listCredentials.mockResolvedValue([]);
  mocks.vaultStatus.mockResolvedValue({ initialized: true, unlocked: true });
  mocks.snippetList.mockResolvedValue([]);
  mocks.writeText.mockResolvedValue(undefined);
  mocks.connectQuick.mockResolvedValue(QUICK_SESSION);
  useUi.setState({
    leftOpen: true,
    sessions: [],
    workspaces: [],
    activeWorkspaceId: null,
    connectingAssetIds: [],
    pushToast: mocks.toast,
  });
});

afterEach(() => {
  mounted?.unmount();
  mounted = undefined;
  vi.unstubAllGlobals();
  useAssetVisibility.setState({ hiddenIds: [], showHidden: false });
  useUi.setState({ workspaces: [], activeWorkspaceId: null, connectingAssetIds: [] });
});

describe("copy SSH command", () => {
  beforeEach(async () => {
    mounted = mountWithClient(createElement(AssetTree));
    await waitFor(() => expect(rowByText(mounted!.container, "web-1")).toBeTruthy());
  });

  it("copies ssh user@host for the default port and shows a toast", async () => {
    openRowMenu(mounted!.container, "web-1");
    clickMenuItem(mounted!.container, "Copy SSH command");
    await waitFor(() =>
      expect(mocks.writeText).toHaveBeenCalledWith("ssh root@10.0.0.8"),
    );
    expect(mocks.toast).toHaveBeenCalledWith("success", "Copied SSH command: ssh root@10.0.0.8");
  });

  it("includes -p for a non-default port", async () => {
    openRowMenu(mounted!.container, "edge-1");
    clickMenuItem(mounted!.container, "Copy SSH command");
    await waitFor(() =>
      expect(mocks.writeText).toHaveBeenCalledWith("ssh deploy@edge.example.com -p 2222"),
    );
  });

  it("does not offer copy or connect-as-user actions for non-SSH assets", async () => {
    openRowMenu(mounted!.container, "win-1");
    await flush();
    const labels = menuLabels(mounted!.container);
    expect(labels.some((l) => l.includes("Clone"))).toBe(true);
    expect(labels.some((l) => l.includes("Copy SSH command"))).toBe(false);
    expect(labels.some((l) => l.includes("Connect with a different username"))).toBe(false);
  });

  it("shows a copy failure toast when clipboard writing fails", async () => {
    mocks.writeText.mockRejectedValueOnce(new Error("denied"));
    openRowMenu(mounted!.container, "web-1");
    clickMenuItem(mounted!.container, "Copy SSH command");
    await waitFor(() =>
      expect(mocks.toast).toHaveBeenCalledWith("error", expect.stringContaining("Cannot copy")),
    );
  });
});

describe("copy SSH command with a saved password", () => {
  const saved = { ...WEB, username: null, credId: "login" };
  const credential = { kind: "password", value: "test $HOME 'secret'" };

  async function copy(asset: Asset) {
    mocks.list.mockResolvedValue([asset]);
    mounted = mountWithClient(createElement(AssetTree));
    await waitForRendered(() => expect(rowByText(mounted!.container, asset.name)).toBeTruthy());
    openRowMenu(mounted.container, asset.name);
    clickMenuItem(mounted.container, "Copy SSH command");
    await flush();
    expect(mocks.askChoice).not.toHaveBeenCalled();
    expect(mocks.ask).not.toHaveBeenCalled();
  }

  it("copies the saved password and default username in one click without displaying the secret", async () => {
    mocks.revealCredential.mockResolvedValueOnce(credential);
    await copy(saved);
    expect(mocks.promptText).not.toHaveBeenCalled();
    expect(mocks.revealCredential).toHaveBeenCalledWith("login");
    expect(mocks.writeText).toHaveBeenCalledWith("SSHPASS='test $HOME '\\''secret'\\''' sshpass -e ssh root@10.0.0.8");
    expect(mocks.toast).toHaveBeenCalledWith("success", "Copied SSH command with password");
    expect(JSON.stringify(mocks.toast.mock.calls)).not.toContain("secret");
  });

  it("uses the applied username and the password from the group selected by the backend", async () => {
    mocks.groupList.mockResolvedValue([
      { id: "parent", name: "Parent", parentId: null, defaultAuthKind: "keyboard-interactive", defaultCredId: "inherited" },
      { id: "child", name: "Child", parentId: "parent", defaultUsername: "ops" },
    ]);
    mocks.inheritancePreview.mockResolvedValue({
      fields: [
        { field: "username", applied: true, groupId: "child", value: "ops" },
        { field: "auth", applied: true, groupId: "parent", value: "Keyboard interactive · server" },
        { field: "jump", applied: true, groupId: "parent", value: "Bastion" },
      ],
    });
    mocks.revealCredential.mockResolvedValueOnce({ kind: "password", value: "demo" });
    await copy({ ...EDGE, groupId: "child", username: null, authKind: null });
    expect(mocks.toast).toHaveBeenCalledWith("info", expect.stringContaining("jump host and proxy"));
    expect(mocks.revealCredential).toHaveBeenCalledWith("inherited");
    expect(mocks.writeText).toHaveBeenCalledWith("SSHPASS='demo' sshpass -e ssh ops@edge.example.com -p 2222");
  });

  it("supports an inline password when no credential is bound", async () => {
    await copy({ ...WEB, kind: "docker", options: { password: "  demo  " } });
    expect(mocks.revealCredential).not.toHaveBeenCalled();
    expect(mocks.writeText).toHaveBeenCalledWith("SSHPASS='  demo  ' sshpass -e ssh root@10.0.0.8");
  });

  it("does not guess root or choose a password when inheritance fails", async () => {
    mocks.inheritancePreview.mockResolvedValueOnce({ fields: [], error: "Credential unavailable" });
    await copy({ ...saved, groupId: "g1" });
    expect(mocks.toast).toHaveBeenCalledWith("error", expect.stringContaining("Credential unavailable"));
    expect(mocks.revealCredential).not.toHaveBeenCalled();
    expect(mocks.writeText).not.toHaveBeenCalled();
  });

  it("never substitutes a plain command if a saved password cannot be read", async () => {
    mocks.revealCredential.mockRejectedValueOnce({ code: "forbidden" });
    await copy(saved);
    expect(mocks.toast).toHaveBeenCalledWith("error", expect.stringContaining("Cannot copy"));
    expect(mocks.writeText).not.toHaveBeenCalled();
  });

  it("stops when the user cancels the vault unlock", async () => {
    mocks.vaultStatus.mockResolvedValueOnce({ initialized: true, unlocked: false });
    mocks.promptText.mockResolvedValueOnce(null);
    await copy(saved);
    expect(mocks.promptText).toHaveBeenCalled();
    expect(mocks.revealCredential).not.toHaveBeenCalled();
    expect(mocks.writeText).not.toHaveBeenCalled();
  });

  it.each(["key", "agent"])("never requests credentials for %s authentication", async (authKind) => {
    await copy({ ...saved, authKind });
    expect(mocks.revealCredential).not.toHaveBeenCalled();
    expect(mocks.writeText).toHaveBeenCalledWith("ssh root@10.0.0.8");
  });

  it("rejects an unrelated credential instead of falling back to an old inline password", async () => {
    mocks.revealCredential.mockResolvedValueOnce({ kind: "private_key", value: "private material" });
    await copy({ ...saved, options: { password: "old" } });
    expect(mocks.writeText).not.toHaveBeenCalled();
    expect(mocks.toast).toHaveBeenCalledWith("error", expect.stringContaining("Credential unavailable"));
  });

  it("discards a late password if the signed-in account changed", async () => {
    const pending = deferred<typeof credential>();
    mocks.revealCredential.mockReturnValueOnce(pending.promise);
    await copy(saved);
    expect(mocks.revealCredential).toHaveBeenCalled();
    useUi.setState((state) => ({ accountEpoch: state.accountEpoch + 1 }));
    pending.resolve(credential);
    await flush();
    expect(mocks.writeText).not.toHaveBeenCalled();
    expect(mocks.toast).not.toHaveBeenCalled();
  });

  it("does not echo a rejected clipboard payload in the error", async () => {
    mocks.revealCredential.mockResolvedValueOnce(credential);
    mocks.writeText.mockRejectedValueOnce(new Error(credential.value));
    await copy(saved);
    await waitFor(() => expect(mocks.toast).toHaveBeenCalledWith("error", "Cannot copy: Failed to write to the clipboard"));
  });
});

describe("connect as another user", () => {
  beforeEach(async () => {
    mounted = mountWithClient(createElement(AssetTree));
    await waitFor(() => expect(rowByText(mounted!.container, "web-1")).toBeTruthy());
  });

  it("uses quick connect with agent authentication after entering a username and leaving the password blank", async () => {
    mocks.promptText.mockResolvedValueOnce("ops").mockResolvedValueOnce("");
    openRowMenu(mounted!.container, "web-1");
    clickMenuItem(mounted!.container, "Connect with a different username");
    await waitFor(() =>
      expect(mocks.connectQuick).toHaveBeenCalledWith({
        host: "10.0.0.8",
        port: 22,
        username: "ops",
        authKind: "agent",
      }),
    );
    expect(mocks.promptText).toHaveBeenNthCalledWith(1, 'Connect to "web-1" with a different username', "root");
  });

  it("uses password authentication when a password is entered", async () => {
    mocks.promptText.mockResolvedValueOnce("ops").mockResolvedValueOnce("secret");
    openRowMenu(mounted!.container, "edge-1");
    clickMenuItem(mounted!.container, "Connect with a different username");
    await waitFor(() =>
      expect(mocks.connectQuick).toHaveBeenCalledWith({
        host: "edge.example.com",
        port: 2222,
        username: "ops",
        authKind: "password",
        password: "secret",
      }),
    );
  });

  it("does not connect when username input is cancelled", async () => {
    mocks.promptText.mockResolvedValueOnce(null);
    openRowMenu(mounted!.container, "web-1");
    clickMenuItem(mounted!.container, "Connect with a different username");
    await flush();
    expect(mocks.connectQuick).not.toHaveBeenCalled();
    expect(mocks.promptText).toHaveBeenCalledTimes(1);
  });

  it("does not connect for a blank username", async () => {
    mocks.promptText.mockResolvedValueOnce("   ");
    openRowMenu(mounted!.container, "web-1");
    clickMenuItem(mounted!.container, "Connect with a different username");
    await flush();
    expect(mocks.connectQuick).not.toHaveBeenCalled();
  });
});
