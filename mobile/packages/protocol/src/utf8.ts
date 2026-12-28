/**
 * UTF-8 helpers that work in Node, browsers and React Native/Hermes.
 * They intentionally do not depend on the optional global TextEncoder/TextDecoder.
 */
export function encodeUtf8(value: string): Uint8Array {
  const output: number[] = [];
  for (let index = 0; index < value.length; index += 1) {
    let codePoint = value.charCodeAt(index);
    if (codePoint >= 0xd800 && codePoint <= 0xdbff) {
      const next = value.charCodeAt(index + 1);
      if (next >= 0xdc00 && next <= 0xdfff) {
        codePoint = 0x10000 + ((codePoint - 0xd800) << 10) + (next - 0xdc00);
        index += 1;
      } else {
        codePoint = 0xfffd;
      }
    } else if (codePoint >= 0xdc00 && codePoint <= 0xdfff) {
      codePoint = 0xfffd;
    }

    if (codePoint <= 0x7f) {
      output.push(codePoint);
    } else if (codePoint <= 0x7ff) {
      output.push(0xc0 | (codePoint >> 6), 0x80 | (codePoint & 0x3f));
    } else if (codePoint <= 0xffff) {
      output.push(
        0xe0 | (codePoint >> 12),
        0x80 | ((codePoint >> 6) & 0x3f),
        0x80 | (codePoint & 0x3f),
      );
    } else {
      output.push(
        0xf0 | (codePoint >> 18),
        0x80 | ((codePoint >> 12) & 0x3f),
        0x80 | ((codePoint >> 6) & 0x3f),
        0x80 | (codePoint & 0x3f),
      );
    }
  }
  return Uint8Array.from(output);
}

export function decodeUtf8Strict(bytes: Uint8Array): string {
  let output = '';
  let index = 0;
  while (index < bytes.length) {
    const first = bytes[index++];
    let codePoint: number;
    let continuationCount: number;

    if (first <= 0x7f) {
      codePoint = first;
      continuationCount = 0;
    } else if (first >= 0xc2 && first <= 0xdf) {
      codePoint = first & 0x1f;
      continuationCount = 1;
    } else if (first >= 0xe0 && first <= 0xef) {
      codePoint = first & 0x0f;
      continuationCount = 2;
    } else if (first >= 0xf0 && first <= 0xf4) {
      codePoint = first & 0x07;
      continuationCount = 3;
    } else {
      throw new Error('Invalid UTF-8 leading byte');
    }

    if (index + continuationCount > bytes.length) {
      throw new Error('Truncated UTF-8 sequence');
    }
    for (let offset = 0; offset < continuationCount; offset += 1) {
      const next = bytes[index++];
      if ((next & 0xc0) !== 0x80) throw new Error('Invalid UTF-8 continuation byte');
      codePoint = (codePoint << 6) | (next & 0x3f);
    }
    if (
      (continuationCount === 1 && codePoint < 0x80)
      || (continuationCount === 2 && codePoint < 0x800)
      || (continuationCount === 3 && codePoint < 0x10000)
      || (codePoint >= 0xd800 && codePoint <= 0xdfff)
      || codePoint > 0x10ffff
    ) {
      throw new Error('Invalid UTF-8 code point');
    }
    output += String.fromCodePoint(codePoint);
  }
  return output;
}
