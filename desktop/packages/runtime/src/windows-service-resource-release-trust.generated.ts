// No release is trusted by default. A host build must provide independently verified values.
export const WINDOWS_SERVICE_RESOURCE_RELEASE_TRUST_V1: Readonly<{
  releaseVersion: string; resourceSetSha256: string; manifestSha256: string;
}> = Object.freeze({ releaseVersion: "", resourceSetSha256: "", manifestSha256: "" });
