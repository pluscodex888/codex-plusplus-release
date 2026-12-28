interface DirectOssUploadResult {
  status: number;
}

interface DirectOssUploadNativeModule {
  uploadFileDirect(
    url: string,
    fileUri: string,
    headers: Record<string, string>,
    timeoutMs: number,
  ): Promise<DirectOssUploadResult>;
}

export async function uploadOssFileDirect(
  url: string,
  fileUri: string,
  headers: Record<string, string>,
  timeoutMs: number,
  onProgress?: (progress: number) => void,
): Promise<number> {
  const { NativeModules } = await import('react-native');
  const native = NativeModules.SystemProxy as DirectOssUploadNativeModule | undefined;
  if (!native?.uploadFileDirect) throw new Error('DIRECT_OSS_UPLOAD_UNAVAILABLE');
  onProgress?.(0);
  const result = await native.uploadFileDirect(
    url,
    fileUri,
    headers,
    timeoutMs,
  );
  onProgress?.(1);
  return result.status;
}
