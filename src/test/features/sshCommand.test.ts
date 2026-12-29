import { describe, expect, it } from "vitest";
import { formatSshCommand, sshCommandCopyable, withSshPassword } from "../../features/explorer/sshCommand";
import { tokenizeShell } from "../../app/quickConnectTarget";

describe("formatSshCommand", () => {
  it("joins user@host and omits -p for default port 22", () => {
    expect(formatSshCommand({ host: "10.0.0.8", port: 22, username: "root" })).toBe(
      "ssh root@10.0.0.8",
    );
  });

  it("appends -p port for non-default ports", () => {
    expect(formatSshCommand({ host: "edge.example.com", port: 2222, username: "deploy" })).toBe(
      "ssh deploy@edge.example.com -p 2222",
    );
  });

  it("matches the connector's root default for missing or empty usernames", () => {
    expect(formatSshCommand({ host: "example.com", port: null, username: null })).toBe(
      "ssh root@example.com",
    );
    expect(formatSshCommand({ host: "example.com", port: 2222, username: "" })).toBe(
      "ssh root@example.com -p 2222",
    );
  });

  it("trims fields before joining them", () => {
    expect(formatSshCommand({ host: " 10.0.0.8 ", port: 22, username: " root " })).toBe(
      "ssh root@10.0.0.8",
    );
  });

  it("quotes a destination with shell syntax as one argument", () => {
    const command = formatSshCommand({ host: "edge.example.com", username: "O'Brien $USER", port: 22 });
    expect(tokenizeShell(command)).toEqual(["ssh", "O'Brien $USER@edge.example.com"]);
    expect(command).toContain("'Brien $USER@edge.example.com'");
  });

  it("keeps spaces and shell metacharacters in the password out of the ssh arguments", () => {
    const password = " 'p$HOME! `date` $(echo test) \\ ";
    const command = withSshPassword("ssh root@example.com -p 2222", password);
    expect(tokenizeShell(command)).toEqual([`SSHPASS=${password}`, "sshpass", "-e", "ssh", "root@example.com", "-p", "2222"]);
  });

  it("rejects control characters instead of copying a multi-line command", () => {
    expect(() => withSshPassword("ssh root@example.com", "line1\nline2")).toThrow();
    expect(() => formatSshCommand({ host: "host", username: "user\u001b[0m", port: 22 })).toThrow();
  });

  it("does not let a username become an ssh option or a host replace the destination", () => {
    expect(() => formatSshCommand({ host: "host", username: "-V", port: 22 })).toThrow();
    expect(() => formatSshCommand({ host: "host@other", username: "ops", port: 22 })).toThrow();
  });
});

describe("sshCommandCopyable", () => {
  it("allows copying SSH and Docker commands only when a host is present", () => {
    expect(sshCommandCopyable({ kind: "ssh", host: "10.0.0.8" })).toBe(true);
    expect(sshCommandCopyable({ kind: "docker", host: "10.0.0.8" })).toBe(true);
  });

  it("does not offer copying without a host or for non-SSH transports", () => {
    expect(sshCommandCopyable({ kind: "ssh", host: null })).toBe(false);
    expect(sshCommandCopyable({ kind: "ssh", host: "   " })).toBe(false);
    expect(sshCommandCopyable({ kind: "winrm", host: "10.0.0.8" })).toBe(false);
    expect(sshCommandCopyable({ kind: "mysql", host: "10.0.0.8" })).toBe(false);
    expect(sshCommandCopyable({ kind: "local", host: null })).toBe(false);
  });
});
