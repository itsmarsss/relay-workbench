// The terminal API accepts up to 8192 UTF-8 bytes. Keep the old 4096-character
// bound for ASCII and never cut a surrogate pair at a chunk boundary.
export function terminalChunk(value: string) {
  let bytes = 0,
    end = 0;
  for (const character of value) {
    const code = character.codePointAt(0)!;
    bytes += code <= 0x7f ? 1 : code <= 0x7ff ? 2 : code <= 0xffff ? 3 : 4;
    if (bytes > 8192 || end + character.length > 4096) break;
    end += character.length;
  }
  return value.slice(0, end);
}
