// A single POSIX shell word. An apostrophe must be escaped outside the quoted spans.
export function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`;
}
