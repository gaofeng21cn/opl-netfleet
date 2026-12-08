export type FetchLikeResponse = {
  headers?: { get?(name: string): string | null } | null;
  body?: ReadableStream<Uint8Array> | null;
  arrayBuffer?: () => Promise<ArrayBuffer>;
  text?: () => Promise<string>;
};

export async function readResponseBytesWithLimit(
  response: FetchLikeResponse,
  maxBytes: number,
  tooLargeError = "payload_too_large",
): Promise<Buffer> {
  const rawLen = response.headers?.get?.("content-length");
  if (rawLen) {
    const declared = Number(rawLen);
    if (Number.isFinite(declared) && declared > maxBytes) {
      if (response.body && typeof response.body.cancel === "function") {
        await response.body.cancel().catch(() => undefined);
      }
      throw new Error(tooLargeError);
    }
  }

  if (response.body && typeof response.body.getReader === "function") {
    const reader = response.body.getReader();
    const chunks: Buffer[] = [];
    let total = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (value && value.byteLength > 0) {
          total += value.byteLength;
          if (total > maxBytes) {
            await reader.cancel().catch(() => undefined);
            throw new Error(tooLargeError);
          }
          chunks.push(
            Buffer.from(value.buffer, value.byteOffset, value.byteLength),
          );
        }
      }
    } finally {
      try {
        reader.releaseLock();
      } catch {
        // Ignore if stream lock already released
      }
    }
    return Buffer.concat(chunks, total);
  }

  if (typeof response.arrayBuffer === "function") {
    const buf = Buffer.from(await response.arrayBuffer());
    if (buf.byteLength > maxBytes) throw new Error(tooLargeError);
    return buf;
  }

  if (typeof response.text === "function") {
    const buf = Buffer.from(await response.text(), "utf8");
    if (buf.byteLength > maxBytes) throw new Error(tooLargeError);
    return buf;
  }

  return Buffer.alloc(0);
}

export async function readResponseTextWithLimit(
  response: FetchLikeResponse,
  maxBytes: number,
  tooLargeError = "payload_too_large",
): Promise<string> {
  const bytes = await readResponseBytesWithLimit(
    response,
    maxBytes,
    tooLargeError,
  );
  return bytes.toString("utf8");
}
