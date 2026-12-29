import type { Credential, CredentialAccount } from "../../ipc/commands";

export function accountAddress({ host, port }: CredentialAccount): string {
  if (!host || !port) return host;
  const address = host.includes(":") && !host.startsWith("[") ? `[${host}]` : host;
  return `${address}:${port}`;
}

export function accountLogin(account: CredentialAccount): string {
  return [account.username, accountAddress(account)].filter(Boolean).join("@");
}

export function passwordAccounts(credentials: Credential[]) {
  return credentials
    .flatMap((credential) =>
      credential.kind === "password" && credential.accounts
        ? credential.accounts.map((account) => ({ credential, account }))
        : [],
    )
    .sort((a, b) => a.account.name.localeCompare(b.account.name));
}
