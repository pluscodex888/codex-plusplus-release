import * as path from 'node:path';
import jpeg from 'jpeg-js';
import { PNG } from 'pngjs';

export const ASSET_JPEG_QUALITY = 30;

export interface PreparedDesktopAssetImageV1 {
  bytes: Buffer;
  filename: string;
  mediaType: string;
  compressed: boolean;
}

export function prepareDesktopAssetImageV1(
  input: Buffer,
  filename: string,
  mediaType: string,
): PreparedDesktopAssetImageV1 {
  const normalizedType = mediaType.toLowerCase();
  if (normalizedType !== 'image/png' && normalizedType !== 'image/jpeg') {
    return { bytes: input, filename, mediaType, compressed: false };
  }

  let decoded: { width: number; height: number; data: Uint8Array };
  try {
    decoded = normalizedType === 'image/png'
      ? PNG.sync.read(input)
      : jpeg.decode(input, {
        useTArray: true,
        formatAsRGBA: true,
        tolerantDecoding: false,
        maxResolutionInMP: 40,
        maxMemoryUsageInMB: 256,
      });
  } catch {
    throw Object.assign(new Error('ASSET_IMAGE_DECODE_FAILED'), { code: 'ASSET_IMAGE_DECODE_FAILED' });
  }
  if (!decoded.width || !decoded.height || decoded.data.length !== decoded.width * decoded.height * 4) {
    throw Object.assign(new Error('ASSET_IMAGE_DECODE_FAILED'), { code: 'ASSET_IMAGE_DECODE_FAILED' });
  }

  // JPEG has no alpha channel. Composite transparent PNG pixels onto white so
  // generated diagrams do not acquire black boxes after transcoding.
  const rgba = Buffer.from(decoded.data);
  for (let index = 0; index < rgba.length; index += 4) {
    const alpha = rgba[index + 3];
    if (alpha < 255) {
      rgba[index] = Math.round((rgba[index] * alpha + 255 * (255 - alpha)) / 255);
      rgba[index + 1] = Math.round((rgba[index + 1] * alpha + 255 * (255 - alpha)) / 255);
      rgba[index + 2] = Math.round((rgba[index + 2] * alpha + 255 * (255 - alpha)) / 255);
      rgba[index + 3] = 255;
    }
  }
  const encoded = jpeg.encode({ width: decoded.width, height: decoded.height, data: rgba }, ASSET_JPEG_QUALITY);
  rgba.fill(0);
  return {
    bytes: Buffer.from(encoded.data),
    filename: replaceWithJpegExtension(filename),
    mediaType: 'image/jpeg',
    compressed: true,
  };
}

export function replaceWithJpegExtension(filename: string): string {
  const extension = path.extname(filename);
  const stem = extension ? filename.slice(0, -extension.length) : filename;
  return `${stem || 'image'}.jpg`;
}
